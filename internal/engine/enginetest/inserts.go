package enginetest

import (
	"bufio"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/resultfile"
)

// Inserted is a table that holds bytes, which the INSERTs made from its rows are to keep.
type Inserted struct {
	DB     engine.DB
	Schema string
	// Fold is a name in the case the database keeps it in, nil for one kept as it is.
	Fold func(string) string
	// Create makes the table under a name, its first column id, and Fill fills the one named inserted_from.
	Create func(name string) string
	Fill   []string
	// PageOnly is a table whose columns no query reads as they are.
	PageOnly bool
	// Session is run ahead of the INSERTs, in their session.
	Session []string
	// Stored is what the server itself says a row holds, one text: its bytes as the server's own hex.
	Stored string
	// Found are the columns whose literal a condition finds the row by.
	Found []string
}

// InsertsBytes writes a table's rows as INSERTs, from the table's page and from a query's result, runs them on the
// server, and compares what each table holds.
func InsertsBytes(t *testing.T, i Inserted) {
	fold := i.Fold
	if fold == nil {
		fold = func(name string) string { return name }
	}
	const from, to = "inserted_from", "inserted_to"
	drop := func() {
		for _, name := range []string{from, to} {
			Try(t, i.DB, "DROP TABLE "+name)
		}
	}
	drop()
	t.Cleanup(drop)
	ExecCommitted(t, i.DB, append([]string{i.Create(from), i.Create(to)}, i.Fill...)...)
	stored := func(t *testing.T, name string) string {
		t.Helper()
		_, rows := queried(t, i.DB, "SELECT "+i.Stored+" FROM "+name+" ORDER BY id")
		var out []string
		for _, row := range rows {
			out = append(out, row.GetCells()[0].GetText())
		}
		return strings.Join(out, "\n")
	}
	page := func(t *testing.T, name string) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
		t.Helper()
		page, _, err := i.DB.Rows(t.Context(), engine.RowsParams{Schema: i.Schema, Name: fold(name), Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		return page.GetColumns(), page.GetRows()
	}
	shown := func(t *testing.T, name string) string {
		t.Helper()
		_, rows := page(t, name)
		var out []string
		for _, row := range rows {
			cells := make([]string, len(row.GetCells()))
			for n, cell := range row.GetCells() {
				if cells[n] = cell.GetText(); cell.GetIsNull() {
					cells[n] = "NULL"
				}
			}
			out = append(out, strings.Join(cells, "|"))
		}
		slices.Sort(out)
		return strings.Join(out, "\n")
	}
	want, wantShown := stored(t, from), shown(t, from)
	reads := map[string]func(t *testing.T) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row){
		"a table's page": func(t *testing.T) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) { return page(t, from) },
	}
	if !i.PageOnly {
		reads["a query's result"] = func(t *testing.T) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
			return queried(t, i.DB, "SELECT * FROM "+from)
		}
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			columns, rows := read(t)
			if len(rows) == 0 {
				t.Fatal("no rows")
			}
			script := insertsOf(t, i.DB, to, name == "a table's page", storable(i.DB, columns), rows)
			ExecCommitted(t, i.DB, "DROP TABLE "+to, i.Create(to))
			ExecCommitted(t, i.DB, append(slices.Clone(i.Session), script)...)
			if got := stored(t, to); got != want {
				t.Errorf("the INSERTs made\n%.2000s\nof\n%.2000s\n%.3000s", got, want, script)
			}
			if got := shown(t, to); got != wantShown {
				t.Errorf("the INSERTs made rows shown as\n%.2000s\nof\n%.2000s", got, wantShown)
			}
			for n, column := range columns {
				if !containsFold(i.Found, column.GetName()) {
					continue
				}
				for _, row := range rows {
					cell := row.GetCells()[n]
					if cell.GetIsNull() {
						continue
					}
					one := insertsOf(t, i.DB, to, true, []*dbselectv1.ResultColumn{column}, []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell}}.Build()})
					_, literal, _ := strings.Cut(strings.TrimSuffix(one, ");\n"), ") VALUES (")
					if _, found := queried(t, i.DB, "SELECT id FROM "+from+" WHERE "+column.GetName()+" = "+literal); !slices.ContainsFunc(found, func(other *dbselectv1.Row) bool {
						return other.GetCells()[0].GetText() == row.GetCells()[0].GetText()
					}) {
						t.Errorf("%s = %.200s does not find its row", column.GetName(), literal)
					}
				}
			}
		})
	}
}

// storable has a rowversion of SQL Server's, which an INSERT is without, be the plain bytes that the table it goes to
// declares for it.
func storable(db engine.DB, columns []*dbselectv1.ResultColumn) []*dbselectv1.ResultColumn {
	out := slices.Clone(columns)
	for i, column := range columns {
		if db.Info().Engine == dbselectv1.Engine_ENGINE_SQLSERVER && column.GetDataType() == "timestamp" {
			out[i] = proto.CloneOf(column)
			out[i].SetDataType("binary")
		}
	}
	return out
}

func containsFold(names []string, name string) bool {
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// queried is the one result of sql, as a console returns it.
func queried(t *testing.T, db engine.DB, sql string) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	var columns []*dbselectv1.ResultColumn
	var rows []*dbselectv1.Row
	err = console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 1000}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			t.Fatalf("%s: %v", sql, e.GetFailed().GetError())
		}
		if e.HasColumns() {
			columns = e.GetColumns().GetColumns()
		}
		rows = append(rows, e.GetRows().GetRows()...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return columns, rows
}

// insertsOf is rows, of a table's page or of a query's result, as INSERTs into a table.
func insertsOf(t *testing.T, db engine.DB, table string, page bool, columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) string {
	t.Helper()
	var text strings.Builder
	buf := bufio.NewWriter(&text)
	w, err := resultfile.New(buf, resultfile.Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: db.Info().Engine, Table: table, Page: page})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{w.Columns(columns), w.Rows(rows), w.End(), buf.Flush()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return text.String()
}
