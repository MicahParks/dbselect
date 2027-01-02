package filedb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// memory is a table held in memory. row is its row n, and before is called ahead of each.
type memory struct {
	name    string
	columns []Column
	count   int64
	row     func(n int64) []Value
	before  func(n int64) error
	scans   int
	fail    error
	changed error
}

func (m *memory) Name() string                { return m.name }
func (m *memory) Comment() string             { return "/data/" + m.name }
func (m *memory) Columns() []Column           { return m.columns }
func (m *memory) Ready(context.Context) error { return m.fail }
func (m *memory) Count() int64                { return m.count }
func (m *memory) Changed() error              { return m.changed }

func (m *memory) Scan(_ context.Context, from int64) (Rows, error) {
	m.scans++
	return &scan{memory: m, at: from - 1}, nil
}

type scan struct {
	*memory
	at  int64
	err error
}

func (s *scan) Next(ctx context.Context) bool {
	if s.at++; s.at >= s.count {
		return false
	}
	if s.before != nil {
		if s.err = errors.Join(s.before(s.at), ctx.Err()); s.err != nil {
			return false
		}
	}
	return true
}

func (s *scan) Value(i int) Value { return s.row(s.at)[i] }
func (s *scan) Err() error        { return s.err }
func (s *scan) Close()            {}

type tables []Table

func (s tables) Info() engine.Info {
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_FILES, Database: "files"}
}
func (s tables) Tables() []Table { return s }
func (s tables) Close()          {}

func literal(columns []Column, rows ...[]Value) *memory {
	return &memory{columns: columns, count: int64(len(rows)), row: func(n int64) []Value { return rows[n] }}
}

func str(s string) Value { return TextValue([]byte(s)) }

func openTables(t *testing.T, list ...Table) *DB {
	t.Helper()
	d, err := Open(t.Context(), tables(list))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func orders() (*memory, *memory) {
	people := literal([]Column{{Name: "id", Type: Integer}, {Name: "name", Type: Text}, {Name: "height", Type: Real}, {Name: "born", Type: Date}},
		[]Value{IntegerValue(1), str("Ann"), RealValue(1.7), str("1990-01-31")},
		[]Value{IntegerValue(2), str("Bob"), RealValue(0.1234567890123456), {}},
		[]Value{IntegerValue(3), {}, RealValue(2), str("1980-12-01")})
	people.name = "people"
	list := literal([]Column{{Name: "person", Type: Text}, {Name: "Total price", Type: Real}},
		[]Value{str("1"), RealValue(10.5)}, []Value{str("2"), RealValue(20)}, []Value{str("1"), RealValue(4)}, []Value{{}, RealValue(1)}, []Value{str("x"), RealValue(9)})
	list.name = "my orders"
	return people, list
}

// run is a statement's rows as text, its values by a bar, or why it was refused.
func run(t *testing.T, d *DB, p engine.ExecParams) (rows []string, refused *dbselectv1.QueryError) {
	t.Helper()
	console, err := d.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	err = console.Execute(t.Context(), p, func(r *dbselectv1.ExecuteQueryResponse) error {
		for _, row := range r.GetRows().GetRows() {
			var cells []string
			for _, c := range row.GetCells() {
				if c.GetIsNull() {
					cells = append(cells, "NULL")
				} else {
					cells = append(cells, c.GetText())
				}
			}
			rows = append(rows, strings.Join(cells, "|"))
		}
		if r.HasFailed() {
			refused = r.GetFailed().GetError()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows, refused
}

func TestSQL(t *testing.T) {
	people, list := orders()
	d := openTables(t, people, list)
	tests := map[string]struct {
		sql  string
		want []string
	}{
		"every value as it is":       {"SELECT * FROM people", []string{"1|Ann|1.7|1990-01-31", "2|Bob|0.1234567890123456|NULL", "3|NULL|2|1980-12-01"}},
		"a filter and an order":      {"SELECT name FROM people WHERE height > 0.2 ORDER BY height DESC", []string{"NULL", "Ann"}},
		"dates":                      {"SELECT id FROM people WHERE born < date('1985-01-01')", []string{"3"}},
		"groups":                     {`SELECT person, count(*), sum("Total price") FROM "my orders" GROUP BY person ORDER BY person`, []string{"NULL|1|1", "1|2|14.5", "2|1|20", "x|1|9"}},
		"a row by its number":        {"SELECT rowid, name FROM people WHERE rowid = 2", []string{"2|Bob"}},
		"rows from a number on":      {"SELECT rowid FROM people WHERE rowid > 1 AND rowid < 3", []string{"2"}},
		"a number text is not":       {"SELECT id FROM people WHERE rowid = 'x'", nil},
		"a join of text and number":  {`SELECT p.name, o."Total price" FROM "my orders" o JOIN people p ON p.id = o.person ORDER BY 2`, []string{"Ann|4", "Ann|10.5", "Bob|20"}},
		"a join that keeps the rest": {`SELECT p.id, o."Total price" FROM people p LEFT JOIN "my orders" o ON o.person = p.id ORDER BY 1, 2`, []string{"1|4", "1|10.5", "2|20", "3|NULL"}},
		"a value that is not there":  {"SELECT count(*) FROM people WHERE id = 9", []string{"0"}},
		"what the tables are":        {"SELECT name, type FROM pragma_table_xinfo('people')", []string{"id|INTEGER", "name|TEXT", "height|REAL", "born|DATE"}},
	}
	for name, tt := range tests {
		for _, readOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, read-only %v", name, readOnly), func(t *testing.T) {
				rows, refused := run(t, d, engine.ExecParams{SQL: tt.sql, MaxRows: 100, ReadOnly: readOnly})
				if refused != nil || !slices.Equal(rows, tt.want) {
					t.Errorf("%q, %v; want %q", rows, refused, tt.want)
				}
			})
		}
	}
}

// TestRefused runs every statement that would write or reach a file, each of which a read-only session of SQLite's
// own would run at least one of.
func TestRefused(t *testing.T) {
	people, _ := orders()
	d := openTables(t, people)
	folder := t.TempDir()
	secret, made := filepath.Join(folder, "secret.db"), filepath.Join(folder, "made.db")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"ATTACH '" + secret + "' AS other", "ATTACH DATABASE '" + made + "' AS other", "ATTACH ':memory:' AS other", "ATTACH '' AS other",
		"VACUUM INTO '" + made + "'", "VACUUM main INTO '" + made + "'", "VACUUM", "DETACH main",
		"CREATE TABLE t (a)", "CREATE TEMP TABLE t AS SELECT * FROM people", "CREATE VIEW v AS SELECT 1", "CREATE TEMP VIEW v AS SELECT 1",
		"CREATE VIRTUAL TABLE t USING dbselect(0)", "CREATE VIRTUAL TABLE t USING fts5(a)", "CREATE INDEX i ON people (id)", "CREATE TEMP TRIGGER g AFTER INSERT ON people BEGIN SELECT 1; END",
		"INSERT INTO people VALUES (1, 'x', 1, 1)", "UPDATE people SET name = 'x'", "DELETE FROM people", "DROP TABLE people", "ALTER TABLE people RENAME TO t",
		"INSERT INTO sqlite_schema VALUES (1, 1, 1, 1, 1)", "ANALYZE",
		"PRAGMA temp_store_directory = '" + folder + "'", "PRAGMA data_store_directory = '" + folder + "'", "PRAGMA temp_store = FILE", "PRAGMA writable_schema = ON", "PRAGMA journal_mode = WAL",
		"PRAGMA user_version = 1", "SELECT * FROM pragma_temp_store_directory", "SELECT load_extension('" + made + "')",
		"EXPLAIN ATTACH '" + secret + "' AS other", "WITH x AS (SELECT 1) INSERT INTO people SELECT 1, 'x', 1, 1 FROM x",
	} {
		for _, readOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, read-only %v", sql, readOnly), func(t *testing.T) {
				rows, refused := run(t, d, engine.ExecParams{SQL: sql, MaxRows: 100, ReadOnly: readOnly})
				if refused == nil {
					t.Fatalf("it ran: %q", rows)
				}
				if files, err := os.ReadDir(folder); err != nil || len(files) != 1 {
					t.Errorf("the folder holds %v, %v", files, err)
				}
			})
		}
	}
	_, refused := run(t, d, engine.ExecParams{SQL: "ATTACH '" + secret + "' AS other", MaxRows: 1})
	if refused.GetMessage() != errWrites.Error() {
		t.Errorf("ATTACH is refused with %q", refused.GetMessage())
	}
	if rows, refused := run(t, d, engine.ExecParams{SQL: "SELECT count(*) FROM people", MaxRows: 1}); refused != nil || !slices.Equal(rows, []string{"3"}) {
		t.Errorf("after them all: %q, %v", rows, refused)
	}
}

func numbers(name string, count int64) *memory {
	return &memory{
		name: name, columns: []Column{{Name: "id", Type: Integer}, {Name: "label", Type: Text}}, count: count,
		row: func(n int64) []Value { return []Value{IntegerValue(n * 7919 % count), str(fmt.Sprintf("row %d", n))} },
	}
}

// TestJoin joins two tables of many rows, which reading one for each row of the other would not end.
func TestJoin(t *testing.T) {
	a, b := numbers("a", 200000), numbers("b", 200000)
	d := openTables(t, a, b)
	rows, refused := run(t, d, engine.ExecParams{SQL: "SELECT count(*), sum(a.id = b.id), max(b.label) FROM a JOIN b ON a.id = b.id", MaxRows: 10})
	if refused != nil || !slices.Equal(rows, []string{"200000|200000|row 99999"}) {
		t.Errorf("%q, %v", rows, refused)
	}
	if a.scans+b.scans > 4 {
		t.Errorf("the tables were read %d and %d times", a.scans, b.scans)
	}
}

// TestJoinOrder reads through the table that is too long to be looked up in, whichever is named first.
func TestJoinOrder(t *testing.T) {
	d := openTables(t, numbers("long", 70_000_000), numbers("short", 100_000))
	for _, from := range []string{"long JOIN short", "short JOIN long"} {
		rows, refused := run(t, d, engine.ExecParams{SQL: "EXPLAIN QUERY PLAN SELECT count(*) FROM " + from + " ON long.id = short.id", MaxRows: 10})
		if refused != nil || len(rows) != 2 || !strings.Contains(rows[0], "SCAN long") {
			t.Errorf("%s: %q, %v", from, rows, refused)
		}
	}
}

// TestNothingOnDisk sorts more than SQLite keeps in its cache, and looks for the file it would spill to.
func TestNothingOnDisk(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc to look for open files in")
	}
	spilled := ""
	big := numbers("big", 600000)
	big.before = func(n int64) error {
		if n%50000 != 0 {
			return nil
		}
		open, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			return err
		}
		for _, fd := range open {
			// SQLite's temporary file has no name in its folder from the start.
			if to, _ := os.Readlink("/proc/self/fd/" + fd.Name()); strings.HasSuffix(to, " (deleted)") {
				spilled = to
			}
		}
		return nil
	}
	d := openTables(t, big)
	rows, refused := run(t, d, engine.ExecParams{SQL: "SELECT label FROM big ORDER BY label || id DESC", MaxRows: 1, CountAll: true})
	if refused != nil || len(rows) != 1 || spilled != "" {
		t.Errorf("%q, %v, and a file at %q", rows, refused, spilled)
	}
}

func TestMemoryLimit(t *testing.T) {
	was := sqlMemory
	defer func() { sqlMemory = was }()
	sqlMemory = sqlite.MemoryUsed() + 8<<20
	d := openTables(t, numbers("big", 1000000))
	if _, refused := run(t, d, engine.ExecParams{SQL: "SELECT label FROM big ORDER BY label", MaxRows: 1, CountAll: true}); refused.GetMessage() != errSQLMemory().Error() {
		t.Errorf("a sort past the limit: %v", refused)
	}
	if rows, refused := run(t, d, engine.ExecParams{SQL: "SELECT max(label) FROM big", MaxRows: 1}); refused != nil || len(rows) != 1 {
		t.Errorf("a statement that holds nothing: %v", refused)
	}
}

func TestFailures(t *testing.T) {
	people, list := orders()
	people.fail = errors.New("people.csv: a quoted value is never closed")
	list.before = func(n int64) error {
		if n == 2 {
			return errors.New("orders.csv was cut short")
		}
		return nil
	}
	d := openTables(t, people, list)
	if _, refused := run(t, d, engine.ExecParams{SQL: "SELECT * FROM people", MaxRows: 9}); refused.GetMessage() != people.fail.Error() {
		t.Errorf("a table that cannot be read: %v", refused)
	}
	if _, refused := run(t, d, engine.ExecParams{SQL: `SELECT count(*) FROM "my orders"`, MaxRows: 9}); refused.GetMessage() != "orders.csv was cut short" {
		t.Errorf("a read that fails: %v", refused)
	}
	_, _, err := d.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "my orders", Limit: 10, Where: "1 = 1"})
	if e := d.Describe(err); e.GetMessage() != "orders.csv was cut short" {
		t.Errorf("a page that fails: %v", err)
	}
	if _, _, err := d.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "gone", Limit: 10}); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Errorf("a table there is not: %v", err)
	}
}

func TestCancel(t *testing.T) {
	big := numbers("big", 1<<40)
	d := openTables(t, big)
	console, err := d.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	go func() {
		for !d.Cancel("q") {
			time.Sleep(time.Millisecond)
		}
	}()
	done := false
	err = console.Execute(t.Context(), engine.ExecParams{QueryID: "q", SQL: "SELECT count(*) FROM big", MaxRows: 1}, func(r *dbselectv1.ExecuteQueryResponse) error {
		done = done || r.HasFinished()
		return nil
	})
	if err != nil || !done {
		t.Errorf("a statement cancelled: %v", err)
	}
}

// TestExportRows reads every row of a table that only scans, past a page of them, and stops when it is cancelled.
func TestExportRows(t *testing.T) {
	const count = 2*exportPage + 10
	d := openTables(t, numbers("all", count), numbers("none", 0), numbers("big", 1<<40))
	export := func(p engine.RowsParams, each func(rows int)) error {
		p.Schema, p.Limit, p.Offset = "main", 1, 7
		return d.ExportRows(t.Context(), "x", p, func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
			if len(columns) == 0 {
				t.Error("rows came with no columns")
			}
			each(len(rows))
			return nil
		})
	}
	for name, want := range map[string]int{"all": count, "none": 0} {
		got, sent := 0, 0
		if err := export(engine.RowsParams{Name: name}, func(rows int) { got += rows; sent++ }); err != nil || got != want || sent == 0 {
			t.Errorf("%d rows of %s in %d parts, %v; want %d", got, name, sent, err, want)
		}
	}
	go func() {
		for !d.Cancel("x") {
			time.Sleep(time.Millisecond)
		}
	}()
	if err := export(engine.RowsParams{Name: "big"}, func(int) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("an export cancelled: %v", err)
	}
	if d.Cancel("x") {
		t.Error("an export that ended can be cancelled")
	}
}

// TestBrowse pages a table that only scans, by SQL.
func TestBrowse(t *testing.T) {
	people, list := orders()
	d := openTables(t, people, list)
	catalog, err := d.Catalog(t.Context(), false)
	if err != nil || len(catalog) != 1 || len(catalog[0].GetRelations()) != 2 || catalog[0].GetRelations()[1].GetName() != "my orders" || catalog[0].GetRelations()[0].GetComment() != "/data/people" {
		t.Fatalf("the catalog is %v, %v", catalog, err)
	}
	r, err := d.Relation(t.Context(), "main", "people")
	if err != nil || r.GetComment() != "/data/people" || len(r.GetColumns()) != 4 || r.GetColumns()[2].GetDataType() != "REAL" || len(r.GetRowKey()) != 0 {
		t.Errorf("the relation is %v, %v", r, err)
	}
	result, count, err := d.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "people", Limit: 1, Offset: 1})
	if err != nil || count.GetValue() != 3 || !count.GetExact() || len(result.GetRows()) != 1 || result.GetRows()[0].GetCells()[1].GetText() != "Bob" {
		t.Errorf("a page is %v of %v, %v", result, count, err)
	}
	n, err := d.Count(t.Context(), "main", "people", []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Contains: new("BO")}.Build()}, "id < 3")
	if err != nil || n != 1 {
		t.Errorf("a search of every column finds %d, %v", n, err)
	}
	values, more, err := d.DistinctValues(t.Context(), "main", "my orders", "person", 1)
	if err != nil || !more || len(values) != 1 || values[0].GetValue().GetText() != "1" || values[0].GetCount() != 2 {
		t.Errorf("its values are %v, %v, %v", values, more, err)
	}
	set, err := d.Matching(t.Context(), sqlite.Schema, "my orders", `"Total price" > 5 -- a comment`)
	if err != nil || set.Len() != 3 || !set.Has(0) || !set.Has(1) || set.Has(2) || !set.Has(4) || set.Has(500) {
		t.Errorf("the rows a condition holds for are %v, %v", set, err)
	}
}

// A statement that stops before a table's last row, or reads it from memory, says all the same that the file changed.
func TestChangedMeanwhile(t *testing.T) {
	people, list := orders()
	d := openTables(t, people, list)
	people.before = func(n int64) error {
		people.changed = errors.New("people.csv was changed since it was opened")
		return nil
	}
	for name, p := range map[string]engine.ExecParams{
		"all":       {SQL: "SELECT name FROM people"},
		"a limit":   {SQL: "SELECT name FROM people LIMIT 1"},
		"one row":   {SQL: "SELECT name FROM people WHERE rowid = 1"},
		"a join":    {SQL: `SELECT o."Total price" FROM "my orders" o JOIN people p ON p.id = o.person LIMIT 1`},
		"rows kept": {SQL: "SELECT name FROM people", MaxRows: 1},
		"counted":   {SQL: "SELECT name FROM people", MaxRows: 1, CountLimit: 2},
	} {
		t.Run(name, func(t *testing.T) {
			people.changed = nil
			if _, refused := run(t, d, p); refused.GetMessage() != "people.csv was changed since it was opened" {
				t.Errorf("refused: %v", refused)
			}
		})
	}
	people.changed = nil
	if _, _, err := d.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "people", Limit: 1}); err == nil {
		t.Error("a page of a changed file was given")
	}
	if _, refused := run(t, d, engine.ExecParams{SQL: `SELECT person FROM "my orders"`}); refused != nil {
		t.Errorf("a statement of another file is refused: %v", refused)
	}
}
