package clickhouse

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// importBatch bounds the rows of one statement where the parameter limit would allow more.
const importBatch = 500

// importer stages a file's rows in a temporary table on one connection of the pool, made as the target is with
// its checks, so a row the table would refuse is refused there and nothing reaches the table. Commit moves them
// in one INSERT … SELECT: ClickHouse has no transaction to hold them in, so a failure of that statement can leave
// part of them in the table.
type importer struct {
	conn    *sql.Conn
	staging string
	target  string
	columns []string
	// values are each column's place in a row: the parameter, cast to the type within Nullable where the column
	// takes NULL, since ClickHouse makes NULL of text it cannot read as a Nullable's type.
	values []string
	// checkers check each column's values, nil for a column that keeps every text or refuses it.
	checkers []*checker
	types    []string
	cut      engine.Cuts
	batch    int
	rows     uint64
	ended    bool
	left     engine.RowRange
}

var _ engine.Leaver = (*importer)(nil)

// inserting runs an import's statements as they are sent, past the server's asynchronous insert queue, which
// would hold each batch for its flush, and refuses NULL for a column that does not take it, which ClickHouse would
// make the column's default.
func inserting(ctx context.Context) context.Context {
	return context.WithValue(ctx, settingsKey{}, clickhouse.Settings{"async_insert": 0, "input_format_null_as_default": 0})
}

func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	if len(columns) == 0 {
		return nil, engine.ErrNoImportColumns
	}
	t, err := d.table(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	types := map[string]string{}
	all, err := d.columns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range all {
		types[c.name] = c.dataType
	}
	i := &importer{
		conn:    conn,
		staging: "dbselect_import_" + strings.ReplaceAll(newID(), "-", ""),
		target:  quote(schema, name),
		columns: columns,
		values:  make([]string, len(columns)),
		types:   make([]string, len(columns)),
		batch:   max(1, min(importBatch, maxParams/len(columns))),
	}
	for n, c := range columns {
		i.types[n], i.values[n] = types[c], place(types[c])
	}
	i.cut = engine.NewCuts(i.columns, i.types)
	if i.checkers, err = checkers(ctx, conn, i.types); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, stage(t, i.staging, i.target)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return i, nil
}

func (i *importer) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	if err := engine.ImportWidth(rows, len(i.columns), i.rows+1); err != nil {
		return i.end(err)
	}
	for len(rows) > 0 {
		batch := rows[:min(len(rows), i.batch)]
		if err := i.insertBatch(ctx, batch); err != nil {
			return i.end(err)
		}
		i.rows += uint64(len(batch))
		rows = rows[len(batch):]
	}
	return nil
}

// stage makes a temporary table named staging as target is, with its checks and defaults, so a row the table would
// refuse is refused there and nothing reaches the table until one INSERT … SELECT moves the rows.
func stage(t table, staging, target string) string {
	order := "tuple()"
	if t.sortingKey != "" {
		order = "(" + t.sortingKey + ")"
	}
	create := "CREATE TEMPORARY TABLE " + quote(staging) + " AS " + target + " ENGINE = MergeTree ORDER BY " + order
	if t.primaryKey != "" {
		create += " PRIMARY KEY (" + t.primaryKey + ")"
	}
	return create
}

// place is a value's parameter in an INSERT into a column of typeName: cast to the type within Nullable where the
// column takes NULL, since ClickHouse makes NULL of text it cannot read as a Nullable's type.
func place(typeName string) string {
	if typeName != "" && nullable(typeName) {
		return "CAST(? AS " + withNull(typeName, false) + ")"
	}
	return "?"
}

// insertBatch inserts rows in one statement. When the database refuses it, the error does not say which row was
// at fault: its rows are inserted one at a time until one is refused. Those it keeps go with the import.
func (i *importer) insertBatch(ctx context.Context, rows []*dbselectv1.Row) error {
	err := i.insert(ctx, rows)
	if err == nil || ctx.Err() != nil || describe(err) == nil {
		return err
	}
	for n := range rows {
		if one := i.insert(ctx, rows[n:n+1]); one != nil {
			if ctx.Err() != nil {
				return one
			}
			return &engine.RowError{Row: i.rows + uint64(n) + 1, Err: one}
		}
	}
	return err
}

// insert inserts rows in one statement, a NULL as itself and each value a parameter.
func (i *importer) insert(ctx context.Context, rows []*dbselectv1.Row) error {
	for n, c := range i.checkers {
		if c == nil || c.picks == nil {
			continue
		}
		var texts []string
		for _, row := range rows {
			if cell := row.GetCells()[n]; !cell.GetIsNull() {
				texts = append(texts, cell.GetText())
			}
		}
		if err := c.learn(ctx, i.conn, texts); err != nil {
			return err
		}
	}
	args := make([]any, 0, len(rows)*len(i.columns))
	tuples := make([]string, len(rows))
	for r, row := range rows {
		places := make([]string, len(i.columns))
		for n, c := range row.GetCells() {
			if c.GetIsNull() {
				places[n] = "NULL"
				continue
			}
			places[n] = i.values[n]
			text := c.GetText()
			if column := i.checkers[n]; column != nil {
				at := i.rows + uint64(r) + 1
				v, err := column.value(text)
				if err != nil {
					return &engine.RowError{Row: at, Err: err}
				}
				if v.cut {
					i.cut.Add(n, at)
				}
				if v.place != "" {
					places[n] = v.place
				}
				text = v.text
			}
			args = append(args, text)
		}
		tuples[r] = "(" + strings.Join(places, ", ") + ")"
	}
	query := "INSERT INTO " + quote(i.staging) + " (" + dialect.Columns(i.columns) + ") VALUES " + strings.Join(tuples, ", ")
	_, err := i.conn.ExecContext(inserting(ctx), query, args...)
	return err
}

func (i *importer) Commit(ctx context.Context) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	columns := dialect.Columns(i.columns)
	_, err := i.conn.ExecContext(inserting(ctx), fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s", i.target, columns, columns, quote(i.staging)))
	if err != nil {
		// The refusal may be a materialized view's, which runs once the table has the rows.
		i.left = engine.RowRange{First: 1, Last: i.rows}
	}
	return i.end(err)
}

func (i *importer) Left() engine.RowRange {
	return i.left
}

// Cut are the columns that keep less of some values than the file has.
func (i *importer) Cut() []*dbselectv1.CutValues {
	return i.cut.Values()
}

func (i *importer) Rollback() {
	if !i.ended {
		_ = i.end(nil)
	}
}

// end drops the staged rows and returns err. A connection that cannot drop them is closed, which does.
func (i *importer) end(err error) error {
	i.ended = true
	if _, dropErr := i.conn.ExecContext(context.Background(), "DROP TEMPORARY TABLE IF EXISTS "+quote(i.staging)); dropErr != nil {
		_ = i.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = i.conn.Close()
	return err
}
