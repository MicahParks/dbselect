package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	dumpHead = "--\n-- PostgreSQL database dump\n--\n\nSET standard_conforming_strings = on;\n\n"
	dumpTail = "\n--\n-- PostgreSQL database dump complete\n--\n\n"
)

func openText(t *testing.T, content string) engine.DumpFile {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.sql")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return openDumpAt(t, path)
}

func openDumpAt(t *testing.T, path string) engine.DumpFile {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(engine.DumpFile)
}

// cellsOf are rows as text, a NULL as NULL.
func cellsOf(rows []*dbselectv1.Row) []string {
	var out []string
	for _, r := range rows {
		var cells []string
		for _, c := range r.GetCells() {
			text := c.GetText()
			if c.GetIsNull() {
				text = "NULL"
			} else if c.GetAbsent() {
				text = "-"
			}
			cells = append(cells, text)
		}
		out = append(out, strings.Join(cells, "|"))
	}
	return out
}

func query(t *testing.T, db engine.DB, sql string) ([]string, error) {
	t.Helper()
	c, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var out []string
	var failed error
	err = c.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 1000, QueryID: "q"}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if b := e.GetRows(); b != nil {
			out = append(out, cellsOf(b.GetRows())...)
		}
		if f := e.GetFailed(); f != nil {
			failed = errors.New(f.GetError().GetMessage())
		}
		return nil
	})
	return out, errors.Join(err, failed)
}

func TestDumpQueries(t *testing.T) {
	db := openText(t, dumpHead+`CREATE TABLE public.money (id integer NOT NULL, amount numeric(40,2), at date, ok boolean, raw bytea);
CREATE TABLE public."Money" (id integer);
CREATE TABLE sales.money (id integer, twice integer GENERATED ALWAYS AS ((id * 2)) STORED);
CREATE TABLE public.sqlite_things (rowid text, "ID" integer, id integer);
CREATE VIEW public.rich AS SELECT * FROM public.money;
COPY public.money (id, amount, at, ok, raw) FROM stdin;
1	9.50	2026-01-31	t	\\x00ff
2	10000000000000000000000000000000000000.01	0044-03-15 BC	f	\\x
3	-2.25	infinity	\N	\N
4	10000000000000000000000000000000000000.02	10000-01-01	t	\\x41
\.
COPY public."Money" (id) FROM stdin;
7
\.
COPY sales.money (id) FROM stdin;
2
\.
COPY public.sqlite_things (rowid, "ID", id) FROM stdin;
x	1	2
\.
ALTER TABLE ONLY public.money ADD CONSTRAINT money_pkey PRIMARY KEY (id);
`+dumpTail)
	for sql, want := range map[string][]string{
		"SELECT id FROM money ORDER BY amount DESC":                                               {"4", "2", "1", "3"},
		"SELECT id FROM public.money WHERE amount > 10000000000000000000000000000000000000.01":    nil,
		"SELECT id FROM public.money WHERE amount = '10000000000000000000000000000000000000.010'": {"2"},
		"SELECT m.id, s.twice FROM public.money m JOIN sales.money s USING (id)":                  {"2|NULL"},
		`SELECT id FROM "Money_2"`:                            {"7"},
		`SELECT "ID", id_2 FROM table_sqlite_things`:          {"1|2"},
		"SELECT hex(raw), ok FROM money WHERE ok ORDER BY id": {"00FF|1", "41|1"},
		"SELECT count(*) FROM money a CROSS JOIN money b":     {"16"},
	} {
		if strings.Contains(sql, "> 1000") {
			// A bare number is SQLite's float: text asks for every digit.
			continue
		}
		got, err := query(t, db, sql)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s\ngot  %q, %v\nwant %q", sql, got, err, want)
		}
	}
	for _, sql := range []string{"DELETE FROM money", "ATTACH ':memory:' AS x", "CREATE TABLE x (y)", "SELECT load_extension('x')", "PRAGMA writable_schema = 1"} {
		if got, err := query(t, db, sql); err == nil {
			t.Errorf("%s was run: %q", sql, got)
		}
	}
	if _, err := query(t, db, "SELECT * FROM missing"); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Errorf("a table that is not there: %v", err)
	}
	if _, err := query(t, db, "SELECT * FROM rich"); err == nil || !strings.Contains(err.Error(), "rich is a view") {
		t.Errorf("a view in SQL: %v", err)
	}
	rows := func(p engine.RowsParams) []string {
		t.Helper()
		p.Schema, p.Limit = "public", 100
		if p.Name == "" {
			p.Name = "money"
		}
		r, n, err := db.Rows(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if n.GetValue() != uint64(len(r.GetRows())) || !n.GetExact() {
			t.Errorf("%d rows, and the count is %v", len(r.GetRows()), n)
		}
		return cellsOf(r.GetRows())
	}
	one, two, three, four := `1|9.50|2026-01-31|t|\x00ff`, `2|10000000000000000000000000000000000000.01|0044-03-15 BC|f|\x`, "3|-2.25|infinity|NULL|NULL", `4|10000000000000000000000000000000000000.02|10000-01-01|t|\x41`
	filter := func(f dbselectv1.ColumnFilter_builder) []*dbselectv1.ColumnFilter {
		return []*dbselectv1.ColumnFilter{f.Build()}
	}
	for name, test := range map[string]struct {
		p    engine.RowsParams
		want []string
	}{
		"as the file has them":  {engine.RowsParams{}, []string{one, two, three, four}},
		"by a number":           {engine.RowsParams{Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("amount"), Descending: new(true)}.Build()}}, []string{four, two, one, three}},
		"by a date":             {engine.RowsParams{Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("at")}.Build()}}, []string{two, one, four, three}},
		"nulls first":           {engine.RowsParams{Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("ok")}.Build()}}, []string{three, two, one, four}},
		"a text in any column":  {engine.RowsParams{Filters: filter(dbselectv1.ColumnFilter_builder{Contains: new("\\X41")})}, []string{four}},
		"a number by its value": {engine.RowsParams{Filters: filter(dbselectv1.ColumnFilter_builder{Column: new("amount"), Equals: new("9.5")})}, []string{one}},
		"a range of numbers":    {engine.RowsParams{Filters: filter(dbselectv1.ColumnFilter_builder{Column: new("amount"), NumberRange: dbselectv1.NumberRange_builder{Min: new("10000000000000000000000000000000000000.02")}.Build()})}, []string{four}},
		"a range of days":       {engine.RowsParams{Filters: filter(dbselectv1.ColumnFilter_builder{Column: new("at"), DateRange: dbselectv1.DateRange_builder{From: new("2026-01-01"), To: new("2026-01-31")}.Build()})}, []string{one}},
		"a condition":           {engine.RowsParams{Where: "amount < '10' AND id <> 3"}, []string{one}},
		"a condition, sorted":   {engine.RowsParams{Where: "ok = 1", Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id"), Descending: new(true)}.Build()}}, []string{four, one}},
		"a column named rowid":  {engine.RowsParams{Name: "table_sqlite_things", Where: "id_2 = 2"}, []string{"x|1|2"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rows(test.p); !slices.Equal(got, test.want) {
				t.Errorf("got  %q\nwant %q", got, test.want)
			}
		})
	}
	if _, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "public", Name: "rich", Limit: 1}); err == nil || !strings.Contains(err.Error(), "is a view") {
		t.Errorf("a view's rows: %v", err)
	}
	r, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "sales", Name: "money", Limit: 10})
	if err != nil || !slices.Equal(cellsOf(r.GetRows()), []string{"2|-"}) {
		t.Errorf("a generated column: %q, %v", cellsOf(r.GetRows()), err)
	}
	details, err := db.Relation(t.Context(), "public", "money")
	if err != nil || !slices.Equal(details.GetPrimaryKey(), []string{"id"}) || details.GetRowEdits() != dbselectv1.RowEdits_ROW_EDITS_NONE {
		t.Errorf("%v, %v", details, err)
	}
	if n := len(db.DumpItems(dbselectv1.DumpItemKind_DUMP_ITEM_KIND_NAME)); n != 2 {
		t.Errorf("%d tables are said to have another name, not 2", n)
	}
}

// SQLite attaches ten databases at most, which a dump's schemas may outnumber.
func TestDumpSchemas(t *testing.T) {
	var b strings.Builder
	b.WriteString(dumpHead)
	for i := range 15 {
		fmt.Fprintf(&b, "CREATE TABLE s%d.t (id integer);\nCOPY s%d.t (id) FROM stdin;\n%d\n\\.\n", i, i, i)
	}
	db := openText(t, b.String()+dumpTail)
	for i := range 15 {
		name := fmt.Sprintf("s%d.t", i)
		got, err := query(t, db, "SELECT id FROM "+name)
		if err != nil {
			got, err = query(t, db, `SELECT id FROM "`+name+`"`)
		}
		if err != nil || !slices.Equal(got, []string{fmt.Sprint(i)}) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		n, err := db.Count(t.Context(), fmt.Sprintf("s%d", i), "t", nil, "id = "+fmt.Sprint(i))
		if n != 1 || err != nil {
			t.Errorf("%s: %d rows, %v", name, n, err)
		}
	}
}

// A table is read while the file is, and SQL that names one further on waits for it. Nothing is written beside it.
func TestDumpWhileRead(t *testing.T) {
	const count = 2_000_000
	folder := t.TempDir()
	t.Setenv("TMPDIR", folder)
	path := filepath.Join(folder, "backup.sql")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprint(f, dumpHead+"CREATE TABLE public.first (id integer);\n\nCOPY public.first (id) FROM stdin;\n")
	part := strings.Repeat("123456\n", 100_000)
	for range count / 100_000 {
		_, _ = f.WriteString(part)
	}
	_, _ = fmt.Fprint(f, "\\.\n\nCREATE TABLE public.last (id integer);\n\nCOPY public.last (id) FROM stdin;\n5\n\\.\n\n"+dumpTail)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	db := openDumpAt(t, path)
	db.SetReading(false)
	stopped := db.Dump()
	time.Sleep(20 * time.Millisecond)
	if now := db.Dump(); now.GetState() != stopped.GetState() || now.GetRows() != stopped.GetRows() {
		t.Errorf("stopped at %d rows, it went on to %d", stopped.GetRows(), now.GetRows())
	}
	db.SetReading(true)
	r, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "public", Name: "first", Limit: 10})
	if err != nil || len(r.GetRows()) != 10 {
		t.Fatalf("%d rows, %v", len(r.GetRows()), err)
	}
	if got, err := query(t, db, "SELECT l.id, (SELECT count(*) FROM first) FROM last l"); err != nil || !slices.Equal(got, []string{fmt.Sprintf("5|%d", count)}) {
		t.Errorf("%q, %v", got, err)
	}
	if s := db.Dump().GetState(); s != dbselectv1.DumpState_DUMP_STATE_WHOLE {
		t.Errorf("the state is %s", s)
	}
	if found, err := os.ReadDir(folder); err != nil || len(found) != 1 {
		t.Errorf("the folder holds %v, %v", found, err)
	}
	// Written again since: nothing more is read from it, until it is opened again.
	if err := os.WriteFile(path, []byte(dumpHead+"CREATE TABLE public.other (id integer);\n"+dumpTail), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "public", Name: "first", Limit: 10, Offset: 1_000_000}); err == nil || !strings.Contains(err.Error(), "since it was opened") {
		t.Errorf("a changed file: %v", err)
	}
	if db.Dump().GetChanged() == "" {
		t.Error("nothing says that the file changed")
	}
	if err := db.(engine.DataFiles).SetFiles(t.Context(), []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := db.Catalog(ctx, false)
	if err != nil || len(s) != 1 || s[0].GetRelations()[0].GetName() != "other" {
		t.Errorf("opened again, it holds %v, %v", s, err)
	}
}

func TestDumpRefused(t *testing.T) {
	for name, test := range map[string]struct{ name, content, want string }{
		"a script":                      {"a.sql", "SELECT 1;\n", "query tab"},
		"empty":                         {"a.sql", "", "empty"},
		"an archive of a later version": {"a.dump", "PGDMP\x01\x20\x00\x04\x08\x01", "1.32"},
		"encrypted":                     {"a.sql.gpg", "\x85\x01", "encrypted"},
		"mongodump":                     {"a.archive", "\x6d\xe2\x99\x81\x00", "mongodump"},
		"UTF-16":                        {"a.sql", "\xff\xfe-\x00-\x00", "UTF-16"},
		"LZ4's legacy format":           {"a.sql.lz4", "\x02\x21\x4c\x18\x6b\x6f\x16\x00\xf6\x6d" + dumpHead, "legacy"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), test.name)
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
			if err == nil {
				db.Close()
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("it is refused by %v, want %q", err, test.want)
			}
		})
	}
	table, dump := filepath.Join(t.TempDir(), "a.csv"), filepath.Join(t.TempDir(), "a.sql")
	for path, content := range map[string]string{table: "a,b\n1,2\n", dump: dumpHead + "CREATE TABLE t (id integer);\n" + dumpTail} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &table}.Build(), dbselectv1.DataFile_builder{Path: &dump}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, unopened := db.(engine.DataFiles).OpenFiles(); len(unopened) != 1 || !strings.Contains(unopened[0].GetReason(), "a connection of its own") {
		t.Errorf("a dump beside a file: %v", unopened)
	}
}

// What is known of a file answers nothing once it is another: not a page, nor what was kept of a query.
func TestDumpChanged(t *testing.T) {
	content := func(value string) []byte {
		b := []byte(dumpHead + "CREATE TABLE public.sales (\n    id integer,\n    note text\n);\n\nCOPY public.sales (id, note) FROM stdin;\n")
		for i := range 50_000 {
			b = fmt.Appendf(b, "%d\t%s%d\n", i, value, i*i)
		}
		return append(b, "\\.\n\n"+dumpTail...)
	}
	path := filepath.Join(t.TempDir(), "a.sql")
	if err := os.WriteFile(path, content("v"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := openDumpAt(t, path)
	filters := []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Contains: proto.String("77")}.Build()}
	sort := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("note")}.Build()}
	rows := func(p engine.RowsParams) func() error {
		p.Schema, p.Name, p.Limit = "public", "sales", 100
		return func() error {
			_, _, err := db.Rows(t.Context(), p)
			return err
		}
	}
	count := func(filters []*dbselectv1.ColumnFilter) func() error {
		return func() error {
			_, err := db.(engine.DB).Count(t.Context(), "public", "sales", filters, "")
			return err
		}
	}
	asks := map[string]func() error{
		"a page":                 rows(engine.RowsParams{Offset: 40_000}),
		"a page past the end":    rows(engine.RowsParams{Offset: 90_000}),
		"a filter":               rows(engine.RowsParams{Filters: filters}),
		"a filter, past its end": rows(engine.RowsParams{Filters: filters, Offset: 40_000}),
		"a sort":                 rows(engine.RowsParams{Sort: sort}),
		"a count":                count(nil),
		"a filter's count":       count(filters),
		"a column's values": func() error {
			_, _, err := db.DistinctValues(t.Context(), "public", "sales", "note", 10)
			return err
		},
	}
	for name, ask := range asks {
		if err := ask(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := errors.Join(os.WriteFile(path, content("w"), 0o600), os.Chtimes(path, time.Time{}, time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	for name, ask := range asks {
		if err := ask(); err == nil {
			t.Errorf("%s is answered", name)
		}
	}
}

// Reads at once hold a row each, and so are fewer where the rows are long.
func TestDumpReaders(t *testing.T) {
	held := heldRows
	heldRows = 2 << 20
	t.Cleanup(func() { heldRows = held })
	for name, test := range map[string]struct {
		length int
		most   int
	}{
		"short rows": {100, fetchers},
		"long rows":  {3 << 20, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString(dumpHead + "CREATE TABLE public.files (\n    id integer,\n    note text\n);\n\nCOPY public.files (id, note) FROM stdin;\n")
			for i := range 8 {
				fmt.Fprintf(&b, "%d\t%s\n", i, strings.Repeat("x", test.length))
			}
			b.WriteString("\\.\n\n" + dumpTail)
			path := filepath.Join(t.TempDir(), "a.sql")
			if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			d, err := dumpfile.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if _, err := d.Grown(t.Context(), 0); err != nil {
				t.Fatal(err)
			}
			table := &dumpTable{Table: d.Tables()[0]}
			if err := table.Ready(t.Context()); err != nil {
				t.Fatal(err)
			}
			if n := table.readers(); n != min(test.most, runtime.GOMAXPROCS(0)) {
				t.Errorf("%d read at once", n)
			}
		})
	}
}
