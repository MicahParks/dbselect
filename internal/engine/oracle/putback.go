package oracle

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/sijms/go-ora/v3/network"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// putBackWithin is how long a change that was cut short is waited for and put right, and putBackAgain how long until what
// had no answer is asked again.
const (
	putBackWithin = 30 * time.Second
	putBackAgain  = 200 * time.Millisecond
)

// Owes is what the table lacks of a constraint that goes in one statement and comes back in another.
func (d *DB) Owes(schema, table string, r engine.Replacement) engine.Owed {
	return owes(schema, table, r.Was, r.Again, r.New)
}

// owes is a constraint, which is there by its columns as it was or as the new one has them, whatever it is called.
func owes(schema, table string, was *dbselectv1.Constraint, again, now *dbselectv1.ConstraintSpec) engine.Owed {
	what := map[dbselectv1.ConstraintKind]string{ofPrimary: "primary key", ofUnique: "unique key", ofForeign: "foreign key"}[was.GetKind()]
	where := func(c *dbselectv1.ConstraintSpec) string {
		of := c.GetReferencedSchema()
		if of == "" {
			of = schema
		}
		return "(" + foundWhere(schema, table, dbselectv1.Constraint_builder{Kind: c.GetKind().Enum(), Columns: c.GetColumns(), ReferencedSchema: new(of), ReferencedTable: new(c.GetReferencedTable())}.Build()) + ")"
	}
	out := engine.Owed{
		What:  "the " + what + " " + was.GetName() + " of " + table,
		There: "SELECT COUNT(*) FROM sys.all_constraints c WHERE " + where(again) + " OR " + where(now),
	}
	// The old key's index is there until the new key holds, and Oracle takes it.
	add := func(c *dbselectv1.ConstraintSpec) []string {
		clause, err := dialect.ConstraintClause(c)
		if err != nil {
			return nil
		}
		return []string{"ALTER TABLE " + quote(schema, table) + " ADD " + clause}
	}
	out.Back = add(again)
	if was.GetKind() == ofForeign {
		out.Next = add(now)
	}
	return out
}

// triggerOwes is a trigger that goes for a new one, and that it is off where both are. One that doesn't compile fails
// every write to its table.
func triggerOwes(schema, table string, was *dbselectv1.Trigger, definition string, off bool) []engine.Owed {
	old, now := "("+engine.Literal(schema)+", "+engine.Literal(was.GetName())+")", ""
	out := engine.Owed{What: "the trigger " + was.GetName() + " of " + table}
	owner, name, _ := triggerName(definition)
	if owner == "" {
		owner = schema
	}
	if name != was.GetName() {
		now = ", (" + engine.Literal(owner) + ", " + engine.Literal(name) + ")"
		out.Back = append(out.Back, dropTrigger(quote(owner, name)))
	}
	out.There = "SELECT COUNT(*) FROM sys.all_triggers t WHERE t.table_owner = " + engine.Literal(schema) + " AND t.table_name = " + engine.Literal(table) + " AND (t.owner, t.trigger_name) IN (" + old + now +
		")\n  AND NOT EXISTS (SELECT 1 FROM sys.all_errors e WHERE e.owner = t.owner AND e.name = t.trigger_name AND e.type = 'TRIGGER')"
	out.Back = append(out.Back, was.GetDefinition())
	if was.GetEnabled() {
		return []engine.Owed{out}
	}
	out.Back = append(out.Back, "ALTER TRIGGER "+quote(schema, was.GetName())+" DISABLE")
	if !off {
		return []engine.Owed{out}
	}
	return []engine.Owed{out, offOwes(owner, name)}
}

// offOwes is a trigger's DISABLE, which a trigger made again is without at first.
func offOwes(owner, trigger string) engine.Owed {
	return engine.Owed{What: "the DISABLE of the trigger " + trigger,
		There: "SELECT COUNT(*) FROM sys.dual WHERE NOT EXISTS (SELECT 1 FROM sys.all_triggers t WHERE t.owner = " + engine.Literal(owner) + " AND t.trigger_name = " + engine.Literal(trigger) + " AND t.status = 'ENABLED')",
		Back:  []string{"ALTER TRIGGER " + quote(owner, trigger) + " DISABLE"}}
}

// viewOwes is what Oracle drops with a view's old query, and its block makes again.
func viewOwes(ctx context.Context, schema, name string, was *dbselectv1.RelationDetails, changes []*dbselectv1.TableChange, keys []string) []engine.Owed {
	rel, of := quote(schema, name), " WHERE x.owner = "+engine.Literal(schema)+" AND x.table_name = "+engine.Literal(name)
	var out []engine.Owed
	if was.GetComment() != "" {
		out = append(out, engine.Owed{What: "the description of " + name, There: "SELECT COUNT(x.comments) FROM sys.all_tab_comments x" + of,
			Back: []string{"COMMENT ON TABLE " + rel + " IS " + engine.Literal(was.GetComment())}})
	}
	for _, c := range was.GetColumns() {
		if c.GetComment() != "" {
			// The new query may have no such column.
			out = append(out, engine.Owed{What: "the description of " + name + "'s column " + c.GetName(),
				There: "SELECT COUNT(*) FROM sys.dual WHERE NOT EXISTS (SELECT 1 FROM sys.all_col_comments x" + of + " AND x.column_name = " + engine.Literal(c.GetName()) + " AND x.comments IS NULL)",
				Back:  []string{"COMMENT ON COLUMN " + rel + "." + quote(c.GetName()) + " IS " + engine.Literal(c.GetComment())}})
		}
	}
	for i, key := range keys {
		out = append(out, engine.Owed{What: fmt.Sprintf("the key %d of %s", i+1, name),
			There: fmt.Sprintf("SELECT CASE WHEN COUNT(*) > %d THEN 1 ELSE 0 END FROM sys.all_constraints x%s AND x.constraint_type IN ('P', 'U', 'R')", i, of), Back: []string{key}})
	}
	for _, t := range was.GetTriggers() {
		if engine.Remains(ctx, name, t.GetName()) && !slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool { return c.GetDropTrigger() == t.GetName() }) {
			out = append(out, engine.Owed{What: "the trigger " + t.GetName() + " of " + name,
				There: "SELECT COUNT(*) FROM sys.all_triggers x WHERE x.owner = " + engine.Literal(schema) + " AND x.trigger_name = " + engine.Literal(t.GetName()), Back: []string{t.GetDefinition()}})
			if !t.GetEnabled() {
				out = append(out, offOwes(schema, t.GetName()))
			}
		}
	}
	return out
}

// sentTo is the last statement sent, and its session, put where a context has it at sentKey.
type (
	sentTo  struct{ query, session string }
	sentKey struct{}
)

// putBack makes again what a statement owes that was cut short: by a lost connection, by a server that went down, or as
// Oracle ended its session or canceled it, for which no handler of PL/SQL's runs. It returns err where nothing is missing
// then. session is the one that may still run it, empty where Oracle has answered.
func (d *DB) putBack(ctx context.Context, owed []engine.Owed, session string, err error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cmp.Or(d.putsBackWithin, putBackWithin))
	defer cancel()
	if back := d.ended(ctx, session); back != nil {
		return &engine.LeftOut{Owed: owed, Unsure: true, Err: err, Back: back}
	}
	var missing []engine.Owed
	var refused error
	for i, o := range owed {
		unsure, back := d.again(ctx, o)
		if unsure {
			return &engine.LeftOut{Owed: append(missing, owed[i:]...), Unsure: true, Err: err, Back: back}
		}
		if back != nil {
			missing = append(missing, o)
			refused = errors.Join(refused, back)
		}
	}
	if len(missing) > 0 {
		return &engine.LeftOut{Owed: missing, Err: err, Back: refused}
	}
	return err
}

// again makes what is owed again where it isn't there. The pool can hold connections that ended with the change, and the
// server may be starting, so what has no answer is asked again until ctx ends, which leaves it unsure.
func (d *DB) again(ctx context.Context, o engine.Owed) (unsure bool, err error) {
	for {
		var n int
		if err = d.one(ctx, o.There).Scan(&n); err == nil {
			if n > 0 {
				return false, nil
			}
			if err = d.runs(ctx, o.Back); err != nil && len(o.Next) > 0 && d.runs(ctx, o.Next) == nil {
				err = nil
			}
			if err == nil || answered(err) {
				return false, err
			}
		}
		if !outlasts(ctx, putBackAgain) {
			return true, err
		}
	}
}

// answered reports a refusal of the statement, and not a session that is gone or a server that isn't there yet.
func answered(err error) bool {
	var refused *network.OracleError
	return errors.As(err, &refused) && !refused.Bad()
}

// runs runs statements, and waits for a table whose rows another session has changed.
func (d *DB) runs(ctx context.Context, statements []string) error {
	for _, sql := range statements {
		for {
			_, err := d.db.ExecContext(ctx, sql)
			var refused *network.OracleError
			if errors.As(err, &refused) && refused.ErrCode == 54 && outlasts(ctx, time.Second) {
				continue
			}
			// A trigger that did not compile before is made again as it was.
			if err != nil && (refused == nil || refused.ErrCode != 24344) {
				return err
			}
			break
		}
	}
	return nil
}

// ended waits until the session has ended that ran the statement: Oracle stops it some time after its client is gone,
// and what it does until then is done.
func (d *DB) ended(ctx context.Context, session string) error {
	if session == "" {
		return nil
	}
	const alive = 20000
	for {
		_, err := d.db.ExecContext(ctx, fmt.Sprintf("BEGIN\n  IF SYS.DBMS_SESSION.IS_SESSION_ALIVE(%s) THEN\n    RAISE_APPLICATION_ERROR(-%d, 'The change still runs.');\n  END IF;\nEND;", engine.Literal(session), alive))
		if err == nil || !outlasts(ctx, putBackAgain) {
			return err
		}
	}
}

// sessionID is a session as DBMS_SESSION names it.
func sessionID(properties map[string]string) string {
	part := func(name string) int {
		n, _ := strconv.Atoi(properties[name])
		return n
	}
	return fmt.Sprintf("%04X%04X%04X", part("AUTH_SESSION_ID"), part("AUTH_SERIAL_NUM"), part("AUTH_SC_INSTANCE_ID"))
}
