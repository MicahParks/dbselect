package sqlserver

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestPlanHoldsIndexes has a snapshot give an index settings and a definition, which a migration's file says again.
func TestPlanHoldsIndexes(t *testing.T) {
	const definition = "CREATE UNIQUE CLUSTERED INDEX [i] ON [s].[v] ([a], [DROP TABLE t] DESC) INCLUDE ([b]) WITH (IGNORE_DUP_KEY = ON)"
	tests := map[string]struct {
		settings   []string
		definition string
		refused    string
	}{
		"every setting": {definition: definition, settings: []string{
			"FILLFACTOR = 80", "PAD_INDEX = ON", "DATA_COMPRESSION = PAGE ON PARTITIONS (1, 3)", "ON [a]] b]([c])", "ON [PRIMARY]", "DISABLED",
		}},
		"a setting that closes":               {definition: definition, settings: []string{"FILLFACTOR = 80) DROP TABLE t --"}, refused: "is not a setting"},
		"a place that closes":                 {definition: definition, settings: []string{"ON [PRIMARY] DROP TABLE t"}, refused: "is not a setting"},
		"a definition and a statement":        {definition: definition + " DROP TABLE t", refused: "has DROP"},
		"a definition that runs a string":     {definition: definition + " EXEC ('DROP TABLE t')", refused: "has EXEC"},
		"a definition that closes its string": {definition: "CREATE INDEX [i] ON [s].[v] ([a]) N'x'", refused: "has N"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := indexOnly(dbselectv1.Index_builder{Name: new("i"), Definition: &tt.definition, Settings: tt.settings}.Build())
			if (err == nil) != (tt.refused == "") || err != nil && !strings.Contains(err.Error(), tt.refused) {
				t.Errorf("got %v, want %q", err, tt.refused)
			}
		})
	}
}

// TestPlanHoldsColumns has a snapshot give a column more than one type, default, or collation, which a migration's file
// says again with whatever else of the column changes.
func TestPlanHoldsColumns(t *testing.T) {
	tests := map[string]struct {
		dataType, value, collation string
		refused                    bool
	}{
		"text":                      {dataType: "nvarchar(max)", value: "(N'x')", collation: "COLLATE Latin1_General_CI_AS"},
		"a type and a statement":    {dataType: "int DROP TABLE t", refused: true},
		"a default and a statement": {dataType: "int", value: "(0) DROP TABLE t", refused: true},
		"a collation and a statement": {
			dataType: "nvarchar(5)", collation: "COLLATE Latin1_General_CI_AS DROP TABLE t", refused: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			table := dbselectv1.RelationDetails_builder{Name: new("t"), Columns: []*dbselectv1.ColumnDetails{
				dbselectv1.ColumnDetails_builder{Name: new("a"), DataType: &tt.dataType, DefaultValue: &tt.value, Collation: &tt.collation}.Build(),
			}}.Build()
			schema := &engine.SchemaSnapshot{Relations: []*dbselectv1.RelationDetails{table}}
			d := &DB{plan: &engine.Blueprint{Now: schema, Becomes: schema, From: schema}}
			if _, err := d.plannedColumn("t", "a"); (err != nil) != tt.refused {
				t.Errorf("got %v", err)
			}
		})
	}
}
