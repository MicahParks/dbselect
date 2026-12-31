package clickhouse

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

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
	// moments are the types of the columns that hold a date and a time, "" for the others.
	moments []moment
	batch   int
	rows    uint64
	ended   bool
}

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
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	types := map[string]string{}
	all, err := d.columns(ctx, schema, name)
	if err != nil {
		_ = conn.Close()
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
		moments: make([]moment, len(columns)),
		batch:   max(1, min(importBatch, maxParams/len(columns))),
	}
	for n, c := range columns {
		i.values[n] = place(types[c])
		if f := family(types[c]); f == "DateTime" || f == "DateTime64" {
			i.moments[n] = moment(base(types[c]))
		}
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

// utcOffset ends the text of a moment in UTC. ClickHouse reads no offset, but takes a moment with its zone beside it.
const utcOffset = " +00:00"

// moment is a DateTime's or a DateTime64's type, which holds a moment by a count from 1970: its zone is only how it is
// shown.
type moment string

// holds refuses a time in UTC that the type would store as another one without a word, and says how many digits of a
// second carry it there.
func (m moment) holds(text string) (digits int, err error) {
	at, err := time.Parse(time.DateTime, text)
	if err != nil {
		return 0, fmt.Errorf("%s is no date and time", text)
	}
	digits = 6
	if at.Nanosecond()%1000 != 0 {
		digits = 9
	}
	first, last := time.Unix(0, 0), time.Unix(math.MaxUint32, 999_999_999)
	if family(string(m)) == "DateTime64" {
		first, last = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2299, 12, 31, 23, 59, 59, 999_999_999, time.UTC)
		digits = max(digits, precision(string(m)))
	}
	// Nine digits count past 64 bits after this moment.
	if most := time.Unix(0, math.MaxInt64); digits == 9 && last.After(most) {
		last = most
	}
	if at.Before(first) || at.After(last) {
		return 0, fmt.Errorf("%s UTC is not from %s to %s, the days a %s holds", text, first.UTC().Format(time.DateOnly), last.UTC().Format(time.DateOnly), m)
	}
	return digits, nil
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
			if at, ok := strings.CutSuffix(text, utcOffset); ok && i.moments[n] != "" {
				digits, err := i.moments[n].holds(at)
				if err != nil {
					return &engine.RowError{Row: i.rows + uint64(r) + 1, Err: err}
				}
				places[n], text = "toDateTime64(?, "+strconv.Itoa(digits)+", 'UTC')", at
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
	return i.end(err)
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
