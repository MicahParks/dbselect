package enginetest

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// cascadeDiagram reads the default schema's diagram and finds the cascade suite's tables in it, each with its
// columns, and their four foreign keys. name folds a name as the engine does.
func cascadeDiagram(t *testing.T, db engine.DB, name func(string) string) {
	t.Helper()
	diagrammer, ok := db.(engine.SchemaDiagrammer)
	if !ok {
		return
	}
	t.Run("the schema's diagram", func(t *testing.T) {
		d, err := diagrammer.SchemaDiagram(t.Context(), db.Info().DefaultSchema)
		if err != nil {
			t.Fatal(err)
		}
		listed := map[string][]string{}
		for _, table := range d.GetTables() {
			for _, c := range table.GetColumns() {
				listed[table.GetName()] = append(listed[table.GetName()], c.GetName())
			}
		}
		want := map[string][]string{
			"cascade_people": {"id", "mentor_id"},
			"cascade_pets":   {"id", "owner_id"},
			"cascade_visits": {"id", "pet_id"},
			"cascade_tags":   {"pet_id"},
		}
		for table, columns := range want {
			folded := make([]string, len(columns))
			for i, c := range columns {
				folded[i] = name(c)
			}
			if got := listed[name(table)]; !slices.Equal(got, folded) {
				t.Errorf("%s lists %v, want %v", table, got, folded)
			}
		}
		keys := map[string]string{}
		for _, k := range d.GetForeignKeys() {
			if len(k.GetColumns()) == 1 && len(k.GetReferencedColumns()) == 1 && k.GetReferencedSchema() == "" {
				keys[k.GetTable()+"."+k.GetColumns()[0]] = k.GetReferencedTable() + "." + k.GetReferencedColumns()[0]
			}
		}
		for from, to := range map[string]string{
			"cascade_people.mentor_id": "cascade_people.id",
			"cascade_pets.owner_id":    "cascade_people.id",
			"cascade_visits.pet_id":    "cascade_pets.id",
			"cascade_tags.pet_id":      "cascade_pets.id",
		} {
			if got := keys[foldPair(from, name)]; got != foldPair(to, name) {
				t.Errorf("%s references %q, want %s", from, got, to)
			}
		}
		for _, table := range d.GetTables() {
			if table.GetName() == name("cascade_people") && !keyed(table, name("id")) {
				t.Errorf("cascade_people's id is not its primary key: %v", table)
			}
		}
	})
}

// foldPair folds both halves of table.column.
func foldPair(pair string, name func(string) string) string {
	table, column, _ := strings.Cut(pair, ".")
	return name(table) + "." + name(column)
}

func keyed(table *dbselectv1.DiagramTable, column string) bool {
	for _, c := range table.GetColumns() {
		if c.GetName() == column {
			return c.GetPrimaryKey()
		}
	}
	return false
}
