package clickhouse

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// errFoundNone is a change of a row: ClickHouse keeps no key unique, so no row is found to change or delete.
var errFoundNone = fmt.Errorf("%w: ClickHouse keeps no key unique, so dbSelect finds no row to change or delete", engine.ErrInsertOnly)

// insertableSQL lists the columns an INSERT names, with their types: neither computed from others nor kept out
// of the table.
const insertableSQL = `
SELECT name, type FROM system.columns
WHERE database = ? AND table = ? AND default_kind NOT IN ('MATERIALIZED', 'ALIAS', 'EPHEMERAL')
ORDER BY position`

// insertable are the columns of a table an INSERT names.
func (d *DB) insertable(ctx context.Context, schema, name string) ([]column, error) {
	var out []column
	err := d.each(ctx, insertableSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var c column
		if err := rows.Scan(&c.name, &c.dataType); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list the columns: %w", err)
	}
	return out, nil
}

// Plan renders new rows so that ClickHouse, which holds no transaction, keeps all of them or none. Rows that name
// the same columns are one INSERT. Rows that name different ones, each leaving the rest to their defaults, wait
// in a temporary table made as the table is, which computes those defaults and checks every row, until one
// INSERT … SELECT moves them: ClickHouse's VALUES takes DEFAULT only in a row of DEFAULTs alone, and drops or
// refuses it beside a value it must evaluate, as a cast. A row that names no column is that row of one DEFAULT.
func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	if c.NeedsKey() {
		return nil, errFoundNone
	}
	if len(c.Inserts) == 0 {
		return nil, nil
	}
	all, err := d.insertable(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("%s.%s has no column an INSERT names", schema, name)
	}
	types := make(map[string]string, len(all))
	for _, col := range all {
		types[col.name] = col.dataType
	}
	target := quote(schema, name)
	// sets are the rows by the columns they name, in the order each set is first named.
	var order []string
	sets := map[string][]*dbselectv1.NewRow{}
	for _, row := range c.Inserts {
		var names []string
		for _, v := range row.GetValues() {
			if _, ok := types[v.GetColumn()]; !ok {
				return nil, fmt.Errorf("%s.%s has no column %s", schema, name, v.GetColumn())
			}
			names = append(names, v.GetColumn())
		}
		slices.SortFunc(names, func(a, b string) int {
			return slices.IndexFunc(all, func(c column) bool { return c.name == a }) - slices.IndexFunc(all, func(c column) bool { return c.name == b })
		})
		set := strings.Join(names, "\x00")
		if _, ok := sets[set]; !ok {
			order = append(order, set)
		}
		sets[set] = append(sets[set], row)
	}
	first := all[0].name
	if len(order) == 1 {
		return []engine.Statement{values(target, order[0], first, sets[order[0]], types)}, nil
	}
	t, err := d.table(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	insertable := make([]string, len(all))
	for i, c := range all {
		insertable[i] = c.name
	}
	name = "dbselect_insert_" + strings.ReplaceAll(newID(), "-", "")
	staging := quote(name)
	create := stage(t, name, target)
	stmts := []engine.Statement{{SQL: create, Display: create + ";"}}
	for _, set := range order {
		stmts = append(stmts, values(staging, set, first, sets[set], types))
	}
	columns := dialect.Columns(insertable)
	move := "INSERT INTO " + target + " (" + columns + ") SELECT " + columns + " FROM " + staging
	drop := "DROP TEMPORARY TABLE " + staging
	return append(stmts, engine.Statement{SQL: move, Display: move + ";"}, engine.Statement{SQL: drop, Display: drop + ";"}), nil
}

// values is one INSERT of rows that name the columns of set, each value a parameter and a NULL itself; rows that
// name none are first's DEFAULT.
func values(rel, set, first string, rows []*dbselectv1.NewRow, types map[string]string) engine.Statement {
	var st engine.Statement
	if set == "" {
		defaults := strings.TrimSuffix(strings.Repeat("(DEFAULT), ", len(rows)), ", ")
		st.SQL = "INSERT INTO " + rel + " (" + quote(first) + ") VALUES " + defaults
		st.Display = st.SQL + ";"
		return st
	}
	names := strings.Split(set, "\x00")
	tuples := make([]string, len(rows))
	shown := make([]string, len(rows))
	for r, row := range rows {
		cells := make(map[string]*dbselectv1.Cell, len(row.GetValues()))
		for _, v := range row.GetValues() {
			cells[v.GetColumn()] = v.GetValue()
		}
		places := make([]string, len(names))
		texts := make([]string, len(names))
		for i, column := range names {
			cell := cells[column]
			if cell.GetIsNull() {
				places[i], texts[i] = "NULL", "NULL"
				continue
			}
			places[i], texts[i] = place(types[column]), quoteValue(cell.GetText())
			if categoryOf(types[column]) == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER && engine.Numeral(cell.GetText()) {
				texts[i] = cell.GetText()
			}
			st.Args = append(st.Args, cell)
		}
		tuples[r] = "(" + strings.Join(places, ", ") + ")"
		shown[r] = "(" + strings.Join(texts, ", ") + ")"
	}
	into := "INSERT INTO " + rel + " (" + dialect.Columns(names) + ") VALUES "
	st.SQL = into + strings.Join(tuples, ", ")
	st.Display = into + strings.Join(shown, ", ") + ";"
	return st
}

// Apply runs Plan's statements on one connection, past the server's asynchronous insert queue, so the rows are in
// the table, or refused, when it returns. A connection left holding a temporary table is closed, which drops it.
func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) == 0 {
		return errors.New("nothing to change")
	}
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for _, st := range stmts {
		if _, err := conn.ExecContext(inserting(ctx), st.SQL, sqldb.Args(st.Args)...); err != nil {
			if len(stmts) > 1 {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
			return err
		}
	}
	return nil
}
