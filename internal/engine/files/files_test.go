package files

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func file(t *testing.T, folder, name, text string) *dbselectv1.DataFile {
	t.Helper()
	path := filepath.Join(folder, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dbselectv1.DataFile_builder{Path: &path}.Build()
}

func open(t *testing.T, files ...*dbselectv1.DataFile) *DB {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{Files: files})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

const orders = "id,customer,price,day\n1,Ann,1.50,2026-01-01\n2,007,20,2026-01-02\n3,,\n4,\"\",3,2026-02-01,extra\n"

func TestDeclares(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "orders.csv", orders))
	enginetest.Declares(t, Driver{}, db)
	if engine.TransactionOf(nil) != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		t.Error("a transaction is open")
	}
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	if _, ok := console.(engine.Transactor); ok {
		t.Error("the console holds transactions")
	}
}

func TestOpen(t *testing.T) {
	folder := t.TempDir()
	missing, nothing := filepath.Join(folder, "missing.csv"), t.TempDir()
	db := open(t,
		file(t, folder, "orders.csv", orders), file(t, folder, "a/Orders.tsv", "x\ty\n1\t2\n"), file(t, folder, "sqlite_master.csv", "a\n1\n"),
		file(t, folder, "empty.csv", ""), dbselectv1.DataFile_builder{Path: &missing}.Build(), dbselectv1.DataFile_builder{Path: &nothing}.Build())
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range catalog[0].GetRelations() {
		names = append(names, r.GetName())
	}
	if want := []string{"orders", "Orders_2", "file_sqlite_master"}; !slices.Equal(names, want) {
		t.Errorf("the tables are %q, want %q", names, want)
	}
	opened, unopened := db.OpenFiles()
	if len(opened) != 3 || len(unopened) != 3 {
		t.Fatalf("%d files are open and %d are not", len(opened), len(unopened))
	}
	for i, want := range []string{"it is a folder with no data file directly in it", "it is empty", "there is no such file"} {
		if got := unopened[i].GetReason(); got != want {
			t.Errorf("%s was not opened: %q, want %q", unopened[i].GetPath(), got, want)
		}
	}
	if info := db.Info(); info.Database != "3 files" || !info.ReadOnly || info.DefaultSchema != "main" {
		t.Errorf("the connection is %+v", info)
	}
	_, err = Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &missing}.Build()}})
	if qe := (Driver{}).Describe(err); qe.GetMessage() != missing+" was not opened: there is no such file" {
		t.Errorf("a file that is not there: %v", err)
	}
	if _, err := (Driver{}).Open(t.Context(), engine.Params{}); !errors.Is(err, engine.ErrNoTarget) {
		t.Errorf("no file at all: %v", err)
	}
}

func shown(row *dbselectv1.Row) string {
	var out []string
	for _, c := range row.GetCells() {
		switch {
		case c.GetAbsent():
			out = append(out, "none")
		case c.GetIsNull():
			out = append(out, "NULL")
		default:
			out = append(out, "'"+c.GetText()+"'")
		}
	}
	return strings.Join(out, " ")
}

func TestRows(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "orders.csv", orders))
	if _, err := db.Count(t.Context(), "main", "orders", nil, "1 = 1"); err != nil {
		t.Fatal(err)
	}
	result, count, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "orders", Limit: 10})
	if err != nil || count.GetValue() != 4 || !count.GetExact() || count.GetCounting() {
		t.Fatalf("%v, %v", count, err)
	}
	want := []string{"'1' 'Ann' '1.50' '2026-01-01' none", "'2' '007' '20' '2026-01-02' none", "'3' NULL NULL none none", "'4' '' '3' '2026-02-01' 'extra'"}
	problems := []dbselectv1.RowProblem{0, 0, dbselectv1.RowProblem_ROW_PROBLEM_SHORT, dbselectv1.RowProblem_ROW_PROBLEM_LONG}
	for i, row := range result.GetRows() {
		if shown(row) != want[i] || row.GetNumber() != uint64(i+1) || row.GetProblem() != problems[i] {
			t.Errorf("row %d is %s, number %d, %v; want %s", i, shown(row), row.GetNumber(), row.GetProblem(), want[i])
		}
	}
	var types []string
	for _, c := range result.GetColumns() {
		types = append(types, c.GetName()+" "+c.GetDataType())
	}
	if want := []string{"id integer", "customer text", "price real", "day date", "extra_1 text"}; !slices.Equal(types, want) {
		t.Errorf("the columns are %q, want %q", types, want)
	}
	status, err := db.OpenFile("orders")
	if err != nil || !status.GetDone() || status.GetRows() != 4 || status.GetShortRows() != 1 || status.GetLongRows() != 1 || status.GetFile().GetCsv().GetDelimiter() != "," || status.GetChanged() != "" {
		t.Errorf("the file is %v, %v", status, err)
	}
	problem, err := db.FileProblems(t.Context(), "orders")
	if err != nil || len(problem) != 2 || problem[0].GetRow() != 4 || problem[0].GetText() != `4,"",3,2026-02-01,extra` || problem[1].GetText() != "3,," {
		t.Errorf("its problems are %v, %v", problem, err)
	}
}

func TestSummarize(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "orders.csv", "id,price\n1,1.50\n2,0.1\n3,\n"))
	s, err := db.SummarizeColumn(t.Context(), "orders", "price")
	if err != nil || s.GetNullRows() != 1 || s.GetDistinct() != 2 || s.GetLeast() != "0.1" || s.GetGreatest() != "1.50" || s.GetSum() != "1.60" {
		t.Errorf("the prices are %v, %v", s, err)
	}
	if _, err := db.SummarizeColumn(t.Context(), "orders", "cost"); err == nil {
		t.Error("a column the file lacks was read")
	}
}

// TestUnclosed shows the rows before a quote that takes in the rest of the file, in the file's own order alone.
func TestUnclosed(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "orders.csv", "id,name\n1,Ann\n2,Bob\n3,\"Cy\n4,Di\n"))
	rows, count, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "orders", Limit: 25})
	if err != nil || len(rows.GetRows()) != 2 || count.GetValue() != 2 || !count.GetExact() {
		t.Errorf("%d rows of %v, %v", len(rows.GetRows()), count, err)
	}
	if n, err := db.Count(t.Context(), "main", "orders", nil, ""); err == nil {
		t.Errorf("%d rows are counted of a file that was not read to its end", n)
	}
	f, err := db.OpenFile("orders")
	if err != nil || f.GetUnclosedRow() != 3 {
		t.Errorf("the quote opens in row %d, %v", f.GetUnclosedRow(), err)
	}
	sorted := engine.RowsParams{Schema: "main", Name: "orders", Limit: 25, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("name")}.Build()}}
	if _, _, err := db.Rows(t.Context(), sorted); err == nil {
		t.Error("a sort left out what the quote took in, and said nothing")
	}
}

func TestLayout(t *testing.T) {
	given := file(t, t.TempDir(), "orders.csv", "1;a\n2;b\n")
	given.SetCsv(dbselectv1.CsvLayout_builder{Delimiter: new(","), Header: new(false), Quote: new(""), Encoding: new("windows-1252")}.Build())
	db := open(t, given)
	status, err := db.OpenFile("orders")
	if err != nil {
		t.Fatal(err)
	}
	layout, detected := status.GetFile().GetCsv(), status.GetDetected()
	if layout.GetDelimiter() != "," || layout.GetHeader() || layout.GetQuote() != "" || layout.GetEncoding() != "windows-1252" || detected.GetDelimiter() != ";" || detected.GetQuote() != `"` || detected.GetEncoding() != "utf-8" {
		t.Errorf("read as %v, detected as %v", layout, detected)
	}
	preview, err := Driver{}.PreviewFile(t.Context(), given, 1)
	if err != nil || len(preview.GetResult().GetRows()) != 1 || shown(preview.GetResult().GetRows()[0]) != "'1;a'" || preview.GetResult().GetColumns()[0].GetName() != "column_1" {
		t.Errorf("the preview is %v, %v", preview, err)
	}
	for _, bad := range []*dbselectv1.CsvLayout{
		dbselectv1.CsvLayout_builder{Delimiter: new("")}.Build(), dbselectv1.CsvLayout_builder{Delimiter: new("ab")}.Build(), dbselectv1.CsvLayout_builder{Delimiter: new("é")}.Build(),
		dbselectv1.CsvLayout_builder{Delimiter: new("\n")}.Build(), dbselectv1.CsvLayout_builder{Quote: new(","), Delimiter: new(",")}.Build(), dbselectv1.CsvLayout_builder{Encoding: new("utf-9")}.Build(),
	} {
		given.SetCsv(bad)
		if _, err := (Driver{}).PreviewFile(t.Context(), given, 1); (Driver{}).Describe(err) == nil {
			t.Errorf("a layout of %v: %v", bad, err)
		}
	}
}

func contains(column, text string) *dbselectv1.ColumnFilter {
	return dbselectv1.ColumnFilter_builder{Column: &column, Contains: &text}.Build()
}

// TestSameAsSQL holds the reader's filters and sorts to what SQL answers for the same, over random rows.
func TestSameAsSQL(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 10))
	var b strings.Builder
	b.WriteString("n,amount,name,day\n")
	for range 5000 {
		cell := func(text string) string {
			if rng.IntN(20) == 0 {
				return ""
			}
			return text
		}
		fmt.Fprintf(&b, "%s,%s,%s,%s\n", cell(fmt.Sprint(rng.IntN(200)-100)), cell(fmt.Sprintf("%.1f", rng.Float64()*20-10)),
			cell([]string{"ann", "Bob", "\"x, \"\"y\"\"\"", "Zoë", "a b", `""`}[rng.IntN(6)]), cell(fmt.Sprintf("2026-%02d-%02d", rng.IntN(12)+1, rng.IntN(28)+1)))
	}
	db := open(t, file(t, t.TempDir(), "random.csv", b.String()))
	ids := func(sql string) []string {
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		var out []string
		err = console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 10000}, func(r *dbselectv1.ExecuteQueryResponse) error {
			if r.HasFailed() {
				return errors.New(r.GetFailed().GetError().GetMessage())
			}
			for _, row := range r.GetRows().GetRows() {
				out = append(out, row.GetCells()[0].GetText())
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	tests := map[string]struct {
		filters []*dbselectv1.ColumnFilter
		sort    []*dbselectv1.SortKey
		where   string
		sql     string
	}{
		"text":        {filters: []*dbselectv1.ColumnFilter{contains("name", "B")}, sql: "WHERE name LIKE '%b%'"},
		"a number":    {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: new("amount"), Equals: new("5")}.Build()}, sql: "WHERE amount = 5"},
		"numbers":     {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: new("n"), NumberRange: dbselectv1.NumberRange_builder{Min: new("-5"), Max: new("5.5")}.Build()}.Build()}, sql: "WHERE n BETWEEN -5 AND 5.5"},
		"days":        {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: new("day"), DateRange: dbselectv1.DateRange_builder{From: new("2026-02-01"), To: new("2026-02-28")}.Build()}.Build()}, sql: "WHERE day LIKE '2026-02-%'"},
		"values":      {filters: []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: new("name"), In: dbselectv1.ValueSet_builder{Values: []string{"ann", ""}, IncludeNull: new(true)}.Build()}.Build()}, sql: "WHERE name IN ('ann', '') OR name IS NULL"},
		"a condition": {where: "n % 7 = 0 AND name > 'b' -- odd", filters: []*dbselectv1.ColumnFilter{contains("day", "-1")}, sql: "WHERE n % 7 = 0 AND name > 'b' AND day LIKE '%-1%'"},
		"a search":    {filters: []*dbselectv1.ColumnFilter{contains("", "10")}, sql: "WHERE n LIKE '%10%' OR printf('%.1f', amount) LIKE '%10%' OR name LIKE '%10%' OR day LIKE '%10%'"},
		"a sort":      {sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("amount")}.Build(), dbselectv1.SortKey_builder{Column: new("name"), Descending: new(true)}.Build()}, sql: "ORDER BY amount, name DESC, rowid"},
		"all of them": {where: "n > 0", filters: []*dbselectv1.ColumnFilter{contains("name", "o")}, sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("day"), Descending: new(true)}.Build()}, sql: "WHERE n > 0 AND name LIKE '%o%' ORDER BY day DESC, rowid"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			want := ids("SELECT rowid FROM random " + tt.sql)
			result, count, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "random", Limit: 10000, Filters: tt.filters, Sort: tt.sort, Where: tt.where})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range result.GetRows() {
				got = append(got, fmt.Sprint(row.GetNumber()))
			}
			if !slices.Equal(got, want) || count.GetValue() != uint64(len(want)) || len(want) == 0 {
				t.Errorf("%d rows of %d, want %d", len(got), count.GetValue(), len(want))
			}
			if n, err := db.Count(t.Context(), "main", "random", tt.filters, tt.where); err != nil || n != uint64(len(want)) {
				t.Errorf("counted %d, %v; want %d", n, err, len(want))
			}
			page, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "random", Limit: 7, Offset: 11, Filters: tt.filters, Sort: tt.sort, Where: tt.where})
			if err != nil || len(page.GetRows()) != 7 || fmt.Sprint(page.GetRows()[0].GetNumber()) != want[11] {
				t.Errorf("the page from 11 is %d rows, %v", len(page.GetRows()), err)
			}
		})
	}
	if _, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "random", Limit: 1, Where: "nothing = 1"}); db.Describe(err) == nil {
		t.Errorf("a condition of no column: %v", err)
	}
}

func TestDistinct(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "f.csv", "a,b\nx,1\nx,2\n,3\n\"\",4\n"))
	values, more, err := db.DistinctValues(t.Context(), "main", "f", "a", 2)
	if err != nil || !more || len(values) != 2 || values[0].GetValue().GetText() != "x" || values[0].GetCount() != 2 || !values[1].GetValue().GetIsNull() {
		t.Errorf("%v, %v, %v", values, more, err)
	}
}

func TestChanged(t *testing.T) {
	given := file(t, t.TempDir(), "orders.csv", orders)
	db := open(t, given)
	if _, err := db.Count(t.Context(), "main", "orders", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(given.GetPath(), time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	status, err := db.OpenFile("orders")
	if err != nil || status.GetChanged() != "was changed" || status.GetGone() || status.GetCurrentSize() != status.GetSize() {
		t.Errorf("the file is %v, %v", status, err)
	}
	_, _, err = db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "orders", Limit: 1})
	if want := given.GetPath() + " was changed since it was opened"; db.Describe(err).GetMessage() != want {
		t.Errorf("a page after it: %v", err)
	}
	console, err := db.Console(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	refused := ""
	err = console.Execute(t.Context(), engine.ExecParams{SQL: "SELECT * FROM orders", MaxRows: 5}, func(r *dbselectv1.ExecuteQueryResponse) error {
		refused += r.GetFailed().GetError().GetMessage()
		return nil
	})
	if err != nil || !strings.HasSuffix(refused, "was changed since it was opened") {
		t.Errorf("a statement after it: %q, %v", refused, err)
	}
	if err := os.Remove(given.GetPath()); err != nil {
		t.Fatal(err)
	}
	if status, err := db.OpenFile("orders"); err != nil || !status.GetGone() {
		t.Errorf("the file gone is %v, %v", status, err)
	}
}

func TestSetFiles(t *testing.T) {
	folder := t.TempDir()
	first, second := file(t, folder, "orders.csv", orders), file(t, folder, "a/orders.csv", "x\n1\n2\n")
	db := open(t, first)
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	run := func(sql string) string {
		t.Helper()
		var out string
		err := console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 5}, func(r *dbselectv1.ExecuteQueryResponse) error {
			out += r.GetFailed().GetError().GetMessage()
			for _, row := range r.GetRows().GetRows() {
				out += shown(row)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	names := func() string {
		catalog, err := db.Catalog(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range catalog[0].GetRelations() {
			out = append(out, r.GetName())
		}
		return strings.Join(out, " ")
	}
	if got := run("SELECT count(*) FROM orders"); got != "'4'" {
		t.Errorf("before: %s", got)
	}

	reader := db.current.source.open[0]
	missing := filepath.Join(folder, "missing.csv")
	if err := db.SetFiles(t.Context(), []*dbselectv1.DataFile{first, second, second, dbselectv1.DataFile_builder{Path: &missing}.Build()}, nil); err != nil {
		t.Fatal(err)
	}
	if _, unopened := db.OpenFiles(); len(unopened) != 1 || names() != "orders orders_2" {
		t.Errorf("after an add: %s, and %v is not open", names(), unopened)
	}
	if db.current.source.open[0] != reader || reader.users.Load() != 1 || len(db.live) != 1 {
		t.Errorf("a file as it was is open anew, or its first files are still held: %d users, %d live", reader.users.Load(), len(db.live))
	}
	if got := run("SELECT count(*) FROM orders_2"); got != "'2'" {
		t.Errorf("a table added: %s", got)
	}

	// The second keeps its name once the first is closed, and is read another way.
	second.SetCsv(dbselectv1.CsvLayout_builder{Header: new(false)}.Build())
	if err := db.SetFiles(t.Context(), []*dbselectv1.DataFile{second}, nil); err != nil {
		t.Fatal(err)
	}
	if got := run("SELECT count(*) FROM orders_2"); got != "'3'" || names() != "orders_2" || reader.users.Load() != 0 {
		t.Errorf("read another way: %s rows, tables %s, %d users of the closed file", got, names(), reader.users.Load())
	}

	if err := os.Remove(second.GetPath()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFiles(t.Context(), []*dbselectv1.DataFile{first, second}, nil); err == nil || names() != "orders_2" {
		t.Errorf("a file gone was opened again: %v, tables %s", err, names())
	}

	// What is held through a change is read to its end.
	before, release := db.hold()
	if err := db.SetFiles(t.Context(), []*dbselectv1.DataFile{first}, nil); err != nil {
		t.Fatal(err)
	}
	if len(db.live) != 2 {
		t.Errorf("%d sets of files are live while one is held", len(db.live))
	}
	if n, err := before.db.Count(t.Context(), "main", "orders_2", nil, ""); err == nil {
		t.Errorf("a file that is gone was counted: %d, %v", n, err)
	}
	release()
	if len(db.live) != 1 {
		t.Errorf("%d sets of files are live after the release", len(db.live))
	}
}
