package postgres

import (
	"slices"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// diagramColumns is each table of d by name with its columns' names, in ordinal order.
func diagramColumns(d *dbselectv1.SchemaDiagram) map[string][]string {
	out := map[string][]string{}
	for _, table := range d.GetTables() {
		out[table.GetName()] = []string{}
		for _, c := range table.GetColumns() {
			out[table.GetName()] = append(out[table.GetName()], c.GetName())
		}
	}
	return out
}

func TestSchemaDiagram(t *testing.T) { eachServer(t, testSchemaDiagram) }

func testSchemaDiagram(t *testing.T, url string) {
	db := testDB(t, url)
	if _, err := db.pool.Exec(t.Context(), "CREATE TABLE pgtest.void ()"); err != nil {
		t.Fatal(err)
	}
	d, err := db.SchemaDiagram(t.Context(), "pgtest")
	if err != nil {
		t.Fatal(err)
	}
	columns := diagramColumns(d)
	if got := columns["people"]; !slices.Equal(got, []string{"id", "name", "mood", "score", "born", "profile", "tags", "mentor_id"}) {
		t.Errorf("people = %v", got)
	}
	if got, ok := columns["void"]; !ok || len(got) != 0 {
		t.Errorf("void = %v, %v", got, ok)
	}
}

// A table whose one column is CockroachDB's hidden rowid is drawn with none.
func TestCockroachSchemaDiagram(t *testing.T) {
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := cockroachDB(t, raw)
			if _, err := db.pool.Exec(t.Context(), "CREATE TABLE crtest.void ()"); err != nil {
				t.Fatal(err)
			}
			d, err := db.SchemaDiagram(t.Context(), "crtest")
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := diagramColumns(d)["void"]; !ok || len(got) != 0 {
				t.Errorf("void = %v, %v", got, ok)
			}
		})
	}
}
