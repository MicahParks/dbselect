package enginetest

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Rare is a value of a type, as SQL, and what its cell says of its text written back, in a table's page and in a query's
// result: nothing where the text stores the same.
type Rare struct {
	Type, Value, Page, Query string
}

// Inexactness is an engine whose rare values say that their text stores another.
type Inexactness struct {
	DB     engine.DB
	Schema string
	// Fold is a name in the case the database keeps it in, nil for one kept as it is.
	Fold func(string) string
	// Create makes the table of a type's column, nil for the plain statement.
	Create func(table, columnType string) string
	// Session is run ahead of the statements that fill the table, in their session.
	Session []string
	// InsertOnly is an engine that changes no row: the text is stored in a new one.
	InsertOnly bool
	// Stored is what the server itself says that the column c of a type holds.
	Stored func(columnType string) string
	Values []Rare
}

// Inexact writes the text a page shows of each value back in an edit, and holds the cell to whether that stored the same.
func Inexact(t *testing.T, in Inexactness) {
	fold := in.Fold
	if fold == nil {
		fold = func(name string) string { return name }
	}
	create := in.Create
	if create == nil {
		create = func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, c " + columnType + ")"
		}
	}
	const name = "rare_values"
	t.Cleanup(func() { Try(t, in.DB, "DROP TABLE "+name) })
	cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
	for _, v := range in.Values {
		t.Run(v.Type+" "+engine.Clip(v.Value), func(t *testing.T) {
			Try(t, in.DB, "DROP TABLE "+name)
			ExecCommitted(t, in.DB, append(slices.Clone(in.Session), create(name, v.Type), "INSERT INTO "+name+" (id, c) VALUES (1, "+v.Value+")")...)
			_, shown, err := rowOne(t, in, fold(name))
			if err != nil {
				t.Fatal(err)
			}
			if got := shown.GetInexact(); got != v.Page {
				t.Errorf("the page says %q of %q, and not %q", got, shown.GetText(), v.Page)
			}
			columns, rows := queried(t, in.DB, "SELECT * FROM "+name)
			result := rows[0].GetCells()[1]
			if got := result.GetInexact(); got != v.Query {
				t.Errorf("a query says %q of %q, and not %q", got, result.GetText(), v.Query)
			}
			insert := insertsOf(t, in.DB, name, false, columns, rows)
			if v.Query != "" && !strings.Contains(insert, v.Query+" */") {
				t.Errorf("the INSERT does not say so: %s", insert)
			}
			stored := in.Stored(v.Type)
			held := func(id string) string {
				_, rows := queried(t, in.DB, "SELECT "+stored+" FROM "+name+" WHERE id = "+id)
				return heldText(rows[0].GetCells()[0])
			}
			want, id := held("1"), "1"
			change := func(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
				return dbselectv1.CellChange_builder{Column: proto.String(fold(column)), Value: value}.Build()
			}
			update := func(value *dbselectv1.Cell) engine.Changes {
				return engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
					Key: dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1")}}.Build(), Changes: []*dbselectv1.CellChange{change("c", value)},
				}.Build()}}
			}
			edits := []engine.Changes{update(dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()), update(cell(shown.GetText()))}
			if in.InsertOnly {
				id = "2"
				edits = []engine.Changes{{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("id", cell(id)), change("c", cell(shown.GetText()))}}.Build()}}}
			}
			editor := in.DB.(engine.Editor)
			for _, edit := range edits {
				plan, err := editor.Plan(t.Context(), in.Schema, fold(name), edit)
				if err == nil {
					err = editor.Apply(t.Context(), plan)
				}
				if err != nil {
					t.Fatalf("%q: %v", shown.GetText(), err)
				}
			}
			if got := held(id); (got == want) != (v.Page == "") {
				t.Errorf("the page says %q, and the edit stored\n%s\nof\n%s", v.Page, got, want)
			}
		})
	}
}

func rowOne(t *testing.T, in Inexactness, name string) (*dbselectv1.ResultColumn, *dbselectv1.Cell, error) {
	t.Helper()
	result, _, err := in.DB.Rows(t.Context(), engine.RowsParams{Schema: in.Schema, Name: name, Limit: 10})
	if err != nil {
		return nil, nil, err
	}
	return result.GetColumns()[1], result.GetRows()[0].GetCells()[1], nil
}
