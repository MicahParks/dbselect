package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Plan renders a table's pending changes, looking its row key up only when a change needs one.
func (r *Runner) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	var key []string
	if c.NeedsKey() {
		var err error
		if key, err = r.needRowKey(ctx, schema, name); err != nil {
			return nil, err
		}
	}
	dialect, err := r.dialectFor(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	if r.kit.DefaultRow != nil && slices.ContainsFunc(c.Inserts, func(row *dbselectv1.NewRow) bool { return len(row.GetValues()) == 0 }) {
		var err error
		if dialect.EmptyInsert, err = r.kit.DefaultRow(ctx, schema, name); err != nil {
			return nil, err
		}
	}
	if err := r.keepsWhole(ctx, schema, name, c); err != nil {
		return nil, err
	}
	rel := dialect.Quote(schema, name)
	if r.kit.EachTyped == nil || len(c.Updates) == 0 {
		return dialect.Changes(rel, key, c)
	}
	each, err := r.kit.EachTyped(ctx, schema, name, key, c.Updates)
	if err != nil {
		return nil, err
	}
	if each == nil {
		return dialect.Changes(rel, key, c)
	}
	out, err := dialect.Changes(rel, key, engine.Changes{Deletes: c.Deletes})
	for i, u := range c.Updates {
		var one []engine.Statement
		if err == nil {
			one, err = each[i].Changes(rel, key, engine.Changes{Updates: []*dbselectv1.RowUpdate{u}})
		}
		out = append(out, one...)
	}
	if err != nil {
		return nil, err
	}
	inserts, err := dialect.Changes(rel, key, engine.Changes{Inserts: c.Inserts})
	return append(out, inserts...), err
}

func (r *Runner) needRowKey(ctx context.Context, schema, name string) ([]string, error) {
	key, err := r.kit.RowKey(ctx, schema, name)
	if err == nil && len(key) == 0 {
		err = fmt.Errorf("%w: %s.%s", engine.ErrNoRowKey, schema, name)
	}
	return key, err
}

// PreviewDelete walks the foreign keys that reach the keyed rows and counts what a cascade would delete, in a
// transaction rolled back after.
func (r *Runner) PreviewDelete(ctx context.Context, schema, name string, keys []*dbselectv1.RowKey) ([]*dbselectv1.DependentRows, error) {
	var out []*dbselectv1.DependentRows
	err := r.cascade(ctx, schema, name, keys, func(_ *KeptTx, walk *engine.Cascade) error {
		out = walk.Dependents()
		return nil
	})
	return out, err
}

// ApplyCascade deletes the keyed rows and everything that references them, deepest tables first, then runs the
// updates and the inserts, in one transaction.
func (r *Runner) ApplyCascade(ctx context.Context, schema, name string, c engine.Changes) (uint64, []string, []*dbselectv1.DependentRows, error) {
	rest, err := r.Plan(ctx, schema, name, engine.Changes{Updates: c.Updates, Inserts: c.Inserts})
	if err != nil {
		return 0, nil, nil, err
	}
	var total uint64
	var log []string
	var reached []*dbselectv1.DependentRows
	err = r.cascade(ctx, schema, name, c.Deletes, func(tx *KeptTx, walk *engine.Cascade) error {
		var err error
		if total, log, err = walk.Delete(ctx); err != nil {
			return err
		}
		reached = walk.Dependents()
		if err := r.applyOn(ctx, tx.Tx, rest); err != nil {
			return err
		}
		walk.Close(ctx)
		return tx.Commit(ctx)
	})
	if err != nil {
		return 0, nil, nil, err
	}
	return total + uint64(len(rest)), append(log, engine.Displays(rest)...), reached, nil
}

// cascade walks from the keyed rows in a transaction, which fn may commit; it is rolled back otherwise, and the
// walk's temporary tables are dropped first, since on MySQL and SQL Server they outlive it.
func (r *Runner) cascade(ctx context.Context, schema, name string, keys []*dbselectv1.RowKey, fn func(*KeptTx, *engine.Cascade) error) error {
	key, err := r.needRowKey(ctx, schema, name)
	if err != nil {
		return err
	}
	dialect, err := r.dialectFor(ctx, schema, name)
	if err != nil {
		return err
	}
	tx, end, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer end()
	cascader := r.kit.Cascade(tx.Tx)
	cascader.Dialect = dialect
	walk, err := cascader.Walk(ctx, txConn{r: r, tx: tx.Tx}, schema, name, key, keys)
	if walk != nil {
		defer walk.Close(ctx)
	}
	if err != nil {
		return err
	}
	return fn(tx, walk)
}

// txConn runs a walk's statements in its transaction, counting what a statement changed as the engine's edits do.
// A walk that keeps its rows in Go (engine.Cascader.Kept) reads and binds the driver's values, and counts the rows
// a statement changed as the driver reports them, Kit.Changed aside.
type txConn struct {
	r  *Runner
	tx *sql.Tx
}

var _ engine.KeptConn = txConn{}

func (c txConn) Values(ctx context.Context, query string, args []any) ([][]any, error) {
	rows, err := c.tx.QueryContext(Exactly(ctx), query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(values))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, values)
	}
	return out, rows.Err()
}

func (c txConn) ExecValues(ctx context.Context, query string, args []any) (int64, error) {
	result, err := c.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (c txConn) Exec(ctx context.Context, query string, args []*dbselectv1.Cell) (int64, error) {
	return c.r.changed()(ctx, c.tx, engine.Statement{SQL: query, Args: args})
}

func (c txConn) Count(ctx context.Context, query string, args []*dbselectv1.Cell) (uint64, error) {
	var n uint64
	err := c.tx.QueryRowContext(ctx, query, Args(args)...).Scan(&n)
	return n, err
}

func (c txConn) Texts(ctx context.Context, query string, args []*dbselectv1.Cell, limit int) ([][]string, error) {
	rows, err := c.tx.QueryContext(Exactly(ctx), query, Args(args)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for len(out) < limit && rows.Next() {
		values := make([]sql.NullString, len(columns))
		dest := make([]any, len(values))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := make([]string, len(values))
		for i, v := range values {
			row[i] = "NULL"
			if v.Valid {
				row[i] = v.String
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ForeignKeys reads the keys that point at a table from a query with a row per column of each key, in key order:
// the key's name, schema, and table, the column, the column it references, and its delete action.
func ForeignKeys(ctx context.Context, q Queryer, query string, args ...any) ([]engine.ForeignKey, error) {
	var out []engine.ForeignKey
	err := Each(ctx, q, query, args, func(rows *sql.Rows) error {
		var name, schema, table, column, referenced, action string
		if err := rows.Scan(&name, &schema, &table, &column, &referenced, &action); err != nil {
			return err
		}
		last := len(out) - 1
		if last < 0 || out[last].Name != name || out[last].Schema != schema || out[last].Table != table {
			out = append(out, engine.ForeignKey{Name: name, Schema: schema, Table: table, OnDelete: strings.ToLower(strings.ReplaceAll(action, "_", " "))})
			last++
		}
		out[last].Columns = append(out[last].Columns, column)
		out[last].Referenced = append(out[last].Referenced, referenced)
		return nil
	})
	return out, err
}
