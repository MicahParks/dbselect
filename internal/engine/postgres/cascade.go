package postgres

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// referencingSQL lists the foreign keys that point at a relation.
const referencingSQL = `
SELECT con.conname, n.nspname, c.relname,
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum ORDER BY k.ord),
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.confkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.attnum ORDER BY k.ord),
       con.confdeltype::text,
       ARRAY(SELECT CASE WHEN n.nspname = 'pg_catalog' THEN '' ELSE n.nspname END FROM pg_catalog.unnest(con.conpfeqop) WITH ORDINALITY k(op, ord)
             JOIN pg_catalog.pg_operator o ON o.oid = k.op JOIN pg_catalog.pg_namespace n ON n.oid = o.oprnamespace ORDER BY k.ord),
       ARRAY(SELECT CASE WHEN o.oprcanhash THEN '' ELSE pg_catalog.quote_ident(n.nspname) || '.' || pg_catalog.quote_ident(t.typname) END
             FROM pg_catalog.unnest(con.conpfeqop) WITH ORDINALITY k(op, ord) JOIN pg_catalog.pg_operator o ON o.oid = k.op
             JOIN pg_catalog.pg_type t ON t.oid = o.oprleft JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace ORDER BY k.ord)
FROM pg_catalog.pg_constraint con
JOIN pg_catalog.pg_class c ON c.oid = con.conrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_class r ON r.oid = con.confrelid
JOIN pg_catalog.pg_namespace rn ON rn.oid = r.relnamespace
WHERE con.contype = 'f' AND rn.nspname = $1 AND r.relname = $2
ORDER BY n.nspname, c.relname, con.conname`

var deleteActions = map[string]string{
	"a": "no action",
	"r": "restrict",
	"c": "cascade",
	"n": "set null",
	"d": "set default",
}

// cascader walks on the transaction's own connection: CockroachDB's catalog, read from another, waits for the
// temporary tables the transaction made. columns are those of the table whose rows are named.
func (d *DB) cascader(tx pgx.Tx, columns map[string]heldColumn) engine.Cascader {
	return engine.Cascader{
		Dialect: d.dialect().WithLoose(looseOf(columns)),
		Temp: func(t engine.TempTable) string {
			return "CREATE TEMP TABLE " + t.Name + " AS SELECT " + t.Select + " FROM " + t.Rel + " c WHERE false"
		},
		// Another's table of the name, in a schema the login's path has before the temporary ones, is not it.
		TempName: func(name string) string { return "pg_temp." + name },
		DropTemp: func(name string) string { return "DROP TABLE IF EXISTS " + name },
		Referencing: func(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
			return referencingKeys(ctx, tx, schema, name)
		},
		RecursiveUnion: true,
		Text:           "pg_catalog.text",
	}
}

// PreviewDelete walks the foreign keys referencing the keyed rows and counts what a cascade would delete, in a
// transaction rolled back after.
func (d *DB) PreviewDelete(ctx context.Context, schema, name string, keys []*dbselectv1.RowKey) ([]*dbselectv1.DependentRows, error) {
	key, err := d.needRowKey(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	columns, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	var dependents []*dbselectv1.DependentRows
	err = d.within(ctx, func(tx pgx.Tx) error {
		walk, err := d.cascader(tx, columns).Walk(ctx, cascadeConn{tx.Conn().PgConn()}, schema, name, key, keys)
		if err == nil {
			dependents = walk.Dependents()
		}
		return err
	})
	return dependents, err
}

// ApplyCascade runs the changes in one transaction: the keyed rows and everything that references them are deleted,
// deepest tables first, then the updates and the inserts run.
func (d *DB) ApplyCascade(ctx context.Context, schema, name string, c engine.Changes) (uint64, []string, []*dbselectv1.DependentRows, error) {
	key, err := d.needRowKey(ctx, schema, name)
	if err != nil {
		return 0, nil, nil, err
	}
	columns, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return 0, nil, nil, err
	}
	rest, err := d.Plan(ctx, schema, name, engine.Changes{Updates: c.Updates, Inserts: c.Inserts})
	if err != nil {
		return 0, nil, nil, err
	}
	var total uint64
	var log []string
	var dependents []*dbselectv1.DependentRows
	err = d.inTx(ctx, func(tx pgx.Tx) error {
		pc := tx.Conn().PgConn()
		walk, err := d.cascader(tx, columns).Walk(ctx, cascadeConn{pc}, schema, name, key, c.Deletes)
		if err != nil {
			return err
		}
		total, log, err = walk.Delete(ctx)
		if err == nil {
			err = d.run(ctx, pc, rest)
		}
		walk.Close(ctx)
		dependents = walk.Dependents()
		return err
	})
	if err != nil {
		return 0, nil, nil, err
	}
	return total + uint64(len(rest)), append(log, engine.Displays(rest)...), dependents, nil
}

// cascadeConn runs a walk's statements on the transaction's connection.
type cascadeConn struct {
	pc *pgconn.PgConn
}

func (c cascadeConn) Exec(ctx context.Context, query string, args []*dbselectv1.Cell) (int64, error) {
	res := c.pc.ExecParams(ctx, query, cellArgs(args), nil, nil, nil).Read()
	return res.CommandTag.RowsAffected(), res.Err
}

func (c cascadeConn) Count(ctx context.Context, query string, args []*dbselectv1.Cell) (uint64, error) {
	res := c.pc.ExecParams(ctx, query, cellArgs(args), nil, nil, nil).Read()
	if res.Err != nil {
		return 0, res.Err
	}
	return strconv.ParseUint(string(res.Rows[0][0]), 10, 64)
}

func (c cascadeConn) Texts(ctx context.Context, query string, args []*dbselectv1.Cell, limit int) ([][]string, error) {
	res := c.pc.ExecParams(ctx, query, cellArgs(args), nil, nil, nil).Read()
	if res.Err != nil {
		return nil, res.Err
	}
	var out [][]string
	for _, values := range res.Rows[:min(limit, len(res.Rows))] {
		row := make([]string, len(values))
		for i, v := range values {
			row[i] = "NULL"
			if v != nil {
				row[i] = string(v)
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func referencingKeys(ctx context.Context, q queryer, schema, name string) ([]engine.ForeignKey, error) {
	var out []engine.ForeignKey
	err := each(ctx, q, referencingSQL, []any{schema, name}, func(row pgx.CollectableRow) error {
		var fk engine.ForeignKey
		var action string
		err := row.Scan(&fk.Name, &fk.Schema, &fk.Table, &fk.Columns, &fk.Referenced, &action, &fk.Operators, &fk.Unhashed)
		fk.OnDelete = deleteActions[action]
		out = append(out, fk)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
