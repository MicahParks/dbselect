package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.Replacer = (*Cockroach)(nil)

// backWait is how long the statement that takes another back may run.
const backWait = time.Minute

// beside is a new constraint or index that stands beside the one it replaces until that one is dropped.
type beside struct {
	add, back, rename, comment string
}

// PlanReplace adds the new one beside the old, under a name of its own where both have one, and then drops the old. One
// that is given no name takes the old one's. Only a primary key changes in one ALTER TABLE: of a check, CockroachDB keeps
// the drop though it refuses the new one.
func (d *Cockroach) PlanReplace(ctx context.Context, schema, table string, r engine.Replacement) ([]engine.Statement, error) {
	if len(r.Held) > 0 {
		return nil, heldBy(r.Held[0].Was.GetName(), ident(schema, r.Held[0].Table))
	}
	primary := dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
	was, name := r.Was.GetName(), r.New.GetName()
	gone := dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(was), Kind: r.Was.GetKind().Enum()}.Build()}.Build()
	if r.WasIndex != nil {
		was, name = r.WasIndex.GetName(), engine.AddedIndexName(table, r.NewIndex)
		gone = dbselectv1.TableChange_builder{DropIndex: new(was)}.Build()
	}
	drop, err := d.PlanAlter(ctx, schema, table, []*dbselectv1.TableChange{gone})
	if err != nil || r.WasIndex == nil && r.New == nil {
		return drop, err
	}
	if name == "" {
		name = was
	}
	if r.Was.GetKind() == primary && r.New.GetKind() == primary {
		return d.replacePrimary(ctx, schema, table, drop[0].SQL, was, name, r.New)
	}
	now := name
	if now == was {
		now += "_new"
	}
	var b beside
	if r.WasIndex != nil {
		b, err = d.indexBeside(ctx, schema, table, r.NewIndex, now, name)
	} else {
		b, err = constraintBeside(schema, table, r.New, now, name)
	}
	if err != nil {
		return nil, err
	}
	out := []engine.Statement{engine.DDL(b.add), drop[0]}
	out[0].Back = b.back
	if now != name {
		out = append(out, engine.DDL(b.rename))
	}
	return d.commented(ctx, schema, table, was, name, b.comment, out)
}

func (d *Cockroach) indexBeside(ctx context.Context, schema, table string, index *dbselectv1.IndexSpec, now, name string) (beside, error) {
	index = proto.CloneOf(index)
	index.SetName(now)
	add, err := d.PlanAlter(ctx, schema, table, []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddIndex: index}.Build()})
	if err != nil {
		return beside{}, err
	}
	on := ident(schema, table) + "@"
	return beside{
		add: add[0].SQL,
		// A unique index goes by CASCADE alone.
		back:    "DROP INDEX " + on + ident(now) + " CASCADE",
		rename:  "ALTER INDEX " + on + ident(now) + " RENAME TO " + ident(name),
		comment: "COMMENT ON INDEX " + on + ident(name),
	}, nil
}

func constraintBeside(schema, table string, c *dbselectv1.ConstraintSpec, now, name string) (beside, error) {
	clause, err := clauseNamed(c, now)
	if err != nil {
		return beside{}, err
	}
	alter := "ALTER TABLE " + ident(schema, table)
	return beside{
		add:     alter + " ADD " + clause,
		back:    alter + " DROP CONSTRAINT " + ident(now),
		rename:  alter + " RENAME CONSTRAINT " + ident(now) + " TO " + ident(name),
		comment: "COMMENT ON CONSTRAINT " + ident(name) + " ON " + ident(schema, table),
	}, nil
}

func clauseNamed(c *dbselectv1.ConstraintSpec, name string) (string, error) {
	c = proto.CloneOf(c)
	c.SetName(name)
	return dialect.ConstraintClause(c)
}

// heldBy refuses a key's change before anything is dropped. Every step of it runs by itself, and what other tables lean on
// would be without its key between two.
func heldBy(foreign, table string) error {
	return fmt.Errorf("the foreign key %q of %s references this key: drop it and apply that first, then change the key and add the foreign key again", foreign, table)
}

// A foreign key may reference more columns than the key that keeps them unique.
const cockroachHeldSQL = `
SELECT con.conname, n.nspname, c.relname
FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class c ON c.oid = con.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_constraint key ON key.conrelid = con.confrelid AND key.contype = 'p'
JOIN pg_catalog.pg_class t ON t.oid = key.conrelid JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace
WHERE con.contype = 'f' AND tn.nspname = $1 AND t.relname = $2 AND con.confkey @> key.conkey
ORDER BY n.nspname, c.relname, con.conname
LIMIT 1`

// replacePrimary changes a primary key in one statement, which CockroachDB refuses whole. It would leave a foreign key on
// the old one in place with nothing to keep the columns it references unique, so that is refused here.
func (d *Cockroach) replacePrimary(ctx context.Context, schema, table, drop, was, name string, key *dbselectv1.ConstraintSpec) ([]engine.Statement, error) {
	var foreign, from, by string
	switch err := d.pool.QueryRow(ctx, cockroachHeldSQL, schema, table).Scan(&foreign, &from, &by); {
	case err == nil:
		return nil, heldBy(foreign, ident(from, by))
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	clause, err := clauseNamed(key, name)
	if err != nil {
		return nil, err
	}
	return d.commented(ctx, schema, table, was, name, "COMMENT ON CONSTRAINT "+ident(name)+" ON "+ident(schema, table), []engine.Statement{engine.DDL(drop + ", ADD " + clause)})
}

const cockroachCommentSQL = `
SELECT COALESCE(
  (SELECT pg_catalog.obj_description(con.oid, 'pg_constraint') FROM pg_catalog.pg_constraint con WHERE con.conrelid = c.oid AND con.conname = $3),
  (SELECT pg_catalog.obj_description(x.oid, 'pg_class') FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class x ON x.oid = i.indexrelid
   WHERE i.indrelid = c.oid AND x.relname = $3), '')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2`

// commented is a replacement's statements with the comment of the old one where the new one has its name. Those after the
// first run to their end, for cut short they would leave half of the change.
func (d *Cockroach) commented(ctx context.Context, schema, table, was, name, comment string, stmts []engine.Statement) ([]engine.Statement, error) {
	if name == was {
		var text string
		if err := d.pool.QueryRow(ctx, cockroachCommentSQL, schema, table, was).Scan(&text); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if text != "" {
			stmts = append(stmts, engine.DDL(comment+" IS "+literal(text)))
		}
	}
	for i := 1; i < len(stmts); i++ {
		stmts[i].Uncut = true
	}
	return stmts, nil
}

// PlanFits has nothing to check first: the old one goes only once the new one is there.
func (*Cockroach) PlanFits(string, string, *dbselectv1.ConstraintSpec) (engine.Statement, bool) {
	return engine.Statement{}, false
}

// Owes is nothing: a statement that is cut short here is not put right.
// Owes names a foreign key that goes in one statement and comes back in another.
func (*Cockroach) Owes(schema, table string, r engine.Replacement) engine.Owed {
	out := engine.Owed{
		What: "the foreign key " + r.Was.GetName() + " of " + table,
		There: "SELECT pg_catalog.count(*) FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class t ON t.oid = con.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace WHERE con.contype = 'f' AND n.nspname = " +
			engine.Literal(schema) + " AND t.relname = " + engine.Literal(table) + " AND con.conname IN (" + engine.Literal(r.Was.GetName()) + ", " + engine.Literal(r.New.GetName()) + ")",
	}
	add := func(c *dbselectv1.ConstraintSpec) []string {
		clause, err := dialect.ConstraintClause(c)
		if err != nil {
			return nil
		}
		return []string{"ALTER TABLE " + ident(schema, table) + " ADD " + clause}
	}
	out.Back, out.Next = add(r.Again), add(r.New)
	return out
}

// cockroachBack takes back the statement before the one at i, which was refused, and reports how many stay. Where it is
// not known that the one at i was refused, CockroachDB may still be at it, and the one before stays.
func (d *DB) cockroachBack(ctx context.Context, conn *pgxpool.Conn, stmts []engine.Statement, i int, err error) (int, error) {
	if refused, ok := errors.AsType[*pgconn.PgError](err); !ok || !answered(err) || refused.Code == "57014" {
		return i, &engine.RoutineRefused{What: "CockroachDB may still drop the old one, and the new one is there: look at the table before you apply this again", Err: engine.Alone(err, answered)}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backWait)
	defer cancel()
	if _, berr := conn.Exec(ctx, stmts[i-1].Back, pgx.QueryExecModeSimpleProtocol); berr != nil {
		return i, &engine.RoutineRefused{What: "the old one could not be dropped, and the new one stays beside it. To drop the new one, run " + stmts[i-1].Back, Err: err}
	}
	if strings.Contains(err.Error(), "referenced by foreign key") {
		err = &engine.RoutineRefused{What: "The old one stays, since a foreign key references it. Drop the foreign key and apply that first, then change this one and add the foreign key again", Err: err}
	}
	return i - 1, err
}

// cockroachOwed makes again what the statements before a refused one took, or names it with what makes it again.
func (d *DB) cockroachOwed(ctx context.Context, owed []engine.Owed, err error) error {
	if refused, ok := errors.AsType[*pgconn.PgError](err); !ok || !answered(err) || refused.Code == "57014" {
		return &engine.LeftOut{Owed: owed, Unsure: true, Err: err, Back: errors.New("CockroachDB may still be at it")}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backWait)
	defer cancel()
	var missing []engine.Owed
	var refused error
	for _, o := range owed {
		var there int
		if asked := d.pool.QueryRow(ctx, o.There).Scan(&there); asked != nil {
			return &engine.LeftOut{Owed: owed, Unsure: true, Err: err, Back: asked}
		}
		if there > 0 {
			continue
		}
		back := errors.New("nothing makes it again")
		for _, statements := range [][]string{o.Back, o.Next} {
			for _, sql := range statements {
				if _, back = d.pool.Exec(ctx, sql); back != nil {
					break
				}
			}
			if back == nil {
				break
			}
		}
		if back != nil {
			missing, refused = append(missing, o), errors.Join(refused, back)
		}
	}
	if len(missing) > 0 {
		return &engine.LeftOut{Owed: missing, Err: err, Back: refused}
	}
	return err
}
