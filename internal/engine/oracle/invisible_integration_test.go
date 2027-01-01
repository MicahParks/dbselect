package oracle

import (
	"slices"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

// TestInvisible: a column that SELECT * leaves out is read, edited, and brought back with its row like any other.
func TestInvisible(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		ctx := t.Context()
		db := openFar(t, s)
		enginetest.Exec(t, db,
			"CREATE TABLE guests (id NUMBER(5) PRIMARY KEY, hid VARCHAR2(20) INVISIBLE DEFAULT 'none' NOT NULL, name VARCHAR2(20))",
			"INSERT INTO guests (id, name, hid) VALUES (1, 'a', 'kept')",
			"CREATE TABLE keyed (name VARCHAR2(20), id NUMBER(5) INVISIBLE PRIMARY KEY)",
			"INSERT INTO keyed (id, name) VALUES (1, 'a')")

		relation, err := db.Relation(ctx, far, "GUESTS")
		if err != nil {
			t.Fatal(err)
		}
		var columns []string
		for _, c := range relation.GetColumns() {
			text := c.GetName()
			if c.GetInvisible() {
				text += " invisible " + c.GetDefaultValue()
			}
			columns = append(columns, text)
		}
		if !slices.Equal(columns, []string{"ID", "NAME", "HID invisible 'none'"}) {
			t.Errorf("the columns are %q", columns)
		}
		if relation, err = db.Relation(ctx, far, "KEYED"); err != nil || !slices.Equal(relation.GetRowKey(), []string{"ID"}) {
			t.Errorf("the rows of a table with an invisible key are found by %q, %v", relation.GetRowKey(), err)
		}
		catalog, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, schema := range catalog {
			for _, r := range schema.GetRelations() {
				if schema.GetName() == far && r.GetName() == "GUESTS" &&
					(!slices.Equal(r.GetColumns(), []string{"ID", "NAME", "HID"}) || !slices.Equal(r.GetStarOmits(), []string{"HID"})) {
					t.Errorf("the catalog has the columns %q, and SELECT * without %q", r.GetColumns(), r.GetStarOmits())
				}
			}
		}

		page, _, err := db.Rows(ctx, engine.RowsParams{Schema: far, Name: "GUESTS", Limit: 10, ExactCountThreshold: 100})
		if err != nil {
			t.Fatal(err)
		}
		if cells := page.GetRows()[0].GetCells(); len(cells) != 3 || cells[2].GetText() != "kept" {
			t.Errorf("the row is read as %v", cells)
		}

		edit := engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
			Key: key("1"), Changes: []*dbselectv1.CellChange{change("HID", cell("edited"))},
		}.Build()}}
		if err := applied(t, db, "GUESTS", edit); err != nil {
			t.Error(err)
		}
		gone := engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}}
		stmts, err := db.Plan(ctx, far, "GUESTS", gone)
		if err != nil {
			t.Fatal(err)
		}
		done, err := undo.Apply(ctx, db, far, "GUESTS", gone, stmts, nil)
		if err != nil {
			t.Fatal(err)
		}
		staged, _, err := undo.Stage(ctx, db, done)
		if err != nil {
			t.Fatal(err)
		}
		if len(staged) != 1 {
			t.Fatalf("%d rows can be put back", len(staged))
		}
		if _, err := undo.Apply(ctx, db, far, "GUESTS", engine.Changes{}, nil, []undo.Back{{Commit: done, Row: staged[0].Row}}); err != nil {
			t.Error(err)
		}
		if got := read(t, db, "SELECT MAX(id || ' ' || name || ' ' || hid) FROM guests"); got != "1 a edited" {
			t.Errorf("a deleted row comes back as %q", got)
		}

		// A row of defaults names a column, which the one visible may be the database's to fill.
		enginetest.Exec(t, db, "CREATE TABLE filled (id NUMBER(5) INVISIBLE DEFAULT 7, twice NUMBER(10) GENERATED ALWAYS AS (id * 2))")
		if err := applied(t, db, "FILLED", engine.Changes{Inserts: []*dbselectv1.NewRow{{}}}); err != nil {
			t.Error(err)
		}
		if got := read(t, db, "SELECT twice FROM filled"); got != "14" {
			t.Errorf("a row of defaults holds %q", got)
		}
	})
}
