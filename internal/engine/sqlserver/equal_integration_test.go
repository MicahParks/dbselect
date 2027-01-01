package sqlserver

import (
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestShownIsTaken: what the grid shows of a value that SQL Server has no equality for, or keeps as bytes of its own,
// finds the value, is taken back by an edit and an import, and leaves it as it was.
func TestShownIsTaken(t *testing.T) {
	eachServer(t, func(t *testing.T, version, url string) {
		db := openAs(t, url, "dbselect")
		const drop = "DROP TABLE IF EXISTS shown"
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		types := map[string][2]string{
			"text": {"'a b'", "'ab'"}, "ntext": {"N'日本'", "N'日'"}, "image": {"0x00FF", "0x"}, "xml": {"'<a> x<b/></a>'", "'<a/>'"},
			"geometry":    {"geometry::STGeomFromText('POINT(1 2 3 4)', 4326)", "geometry::STGeomFromText('POINT(1 2 3 4)', 0)"},
			"geography":   {"geography::STGeomFromText('POINT(1.1 2.2)', 4269)", "geography::STGeomFromText('POINT(1.1 2.3)', 4269)"},
			"hierarchyid": {"'/1.5/2/'", "'/'"}, "varbinary(4)": {"0x0102", "0x01"},
		}
		if strings.Contains(version, "2025") {
			types["json"] = [2]string{`'{"a":1}'`, "'[1,2]'"}
			types["vector(3)"] = [2]string{"'[1.5,-2,0.1]'", "'[1,2,3]'"}
		}
		for typ, values := range types {
			t.Run(typ, func(t *testing.T) {
				enginetest.Exec(t, db, drop, "CREATE TABLE shown (id INT PRIMARY KEY, c "+typ+" NULL)", "INSERT INTO shown VALUES (1, "+values[0]+"), (2, "+values[1]+"), (3, NULL)")
				kept := func(id string) string {
					return one(t, db, "SELECT CONCAT(CONVERT(NVARCHAR(MAX), c), ' ', "+map[bool]string{true: "c.STSrid", false: "''"}[strings.HasPrefix(typ, "geo")]+") FROM shown WHERE id = "+id)
				}
				if typ == "image" || typ == "varbinary(4)" {
					kept = func(id string) string {
						return one(t, db, "SELECT CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), c), 1) FROM shown WHERE id = "+id)
					}
				}
				want := kept("1")
				rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "dbo", Name: "shown", Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				shown := rows.GetRows()[0].GetCells()[1].GetText()
				for name, filter := range map[string]*dbselectv1.ColumnFilter{
					"equals": dbselectv1.ColumnFilter_builder{Column: proto.String("c"), Equals: proto.String(shown)}.Build(),
					"in":     dbselectv1.ColumnFilter_builder{Column: proto.String("c"), In: dbselectv1.ValueSet_builder{Values: []string{shown, shown}}.Build()}.Build(),
				} {
					found, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "dbo", Name: "shown", Limit: 10, Filters: []*dbselectv1.ColumnFilter{filter}})
					if err != nil || len(found.GetRows()) != 1 || found.GetRows()[0].GetCells()[0].GetText() != "1" {
						t.Errorf("%s %q finds %v, %v", name, shown, found.GetRows(), err)
					}
				}
				if err := commit(t.Context(), db, "shown", engine.Changes{Updates: []*dbselectv1.RowUpdate{
					dbselectv1.RowUpdate_builder{Key: key("3"), Changes: []*dbselectv1.CellChange{change("c", cell(shown))}}.Build(),
				}}); err != nil {
					t.Errorf("an edit to %q: %v", shown, err)
				} else if got := kept("3"); got != want {
					t.Errorf("an edit to %q made %s of %s", shown, got, want)
				}
				for first, n := range map[int]int{100: 1, 200: 120} {
					im, err := db.BeginImport(t.Context(), "dbo", "shown", []string{"id", "c"})
					if err != nil {
						t.Fatal(err)
					}
					defer im.Rollback()
					batch := make([]*dbselectv1.Row, n)
					for i := range batch {
						batch[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(strconv.Itoa(first + i)), cell(shown)}}.Build()
					}
					if err = im.Insert(t.Context(), batch); err != nil {
						t.Errorf("an import of %d: %v", n, err)
						continue
					}
					if err = im.Commit(t.Context()); err != nil {
						t.Fatal(err)
					}
					if got := kept(strconv.Itoa(first + n - 1)); got != want {
						t.Errorf("an import of %d made %s of %s", n, got, want)
					}
				}
			})
		}
	})
}

// TestKeyInItsCodePage: a key of a column that holds its characters in another code page than the database finds its own
// row, and not the one whose key the database's would make of it.
func TestKeyInItsCodePage(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		const drop = "DROP TABLE IF EXISTS paged"
		enginetest.Exec(t, db, drop, "CREATE TABLE paged (c VARCHAR(20) COLLATE Turkish_CI_AS PRIMARY KEY, j CHAR(20) COLLATE Japanese_CI_AS)", "INSERT INTO paged VALUES (N'i', N'??'), (N'ı', N'日本')")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		table, err := db.DataTable(t.Context(), "dbo", "paged")
		if err != nil {
			t.Fatal(err)
		}
		for i, value := range []string{"N'ı'", "N'日本'"} {
			if got := one(t, db, "SELECT STRING_AGG(CONVERT(NVARCHAR(20), c), ',') FROM paged WHERE "+[]string{"c", "j"}[i]+" = "+table.Columns[i].Match(value)); got != "ı" {
				t.Errorf("%s finds %s", value, got)
			}
		}
	})
}
