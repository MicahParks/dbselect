package engine

import (
	"slices"
	"testing"
)

func TestBuildDiagram(t *testing.T) {
	columns := []DiagramColumn{
		{Table: "orders", Name: "id", Type: "int", PrimaryKey: true},
		{Table: "orders", Name: "customer_id", Type: "int"},
		{Table: "orders", Name: "note", Type: "text", Nullable: true},
		{Table: "orders", Name: "region", Type: "text"},
		{Table: "plain", Name: "v", Type: "text", Nullable: true},
		{Table: "void"},
	}
	tests := map[string]struct {
		keys       []DiagramKey
		refSchemas []string
	}{
		"no keys": {},
		"keys in and out of the schema": {
			keys: []DiagramKey{
				{Name: "fk_region", Table: "orders", Columns: []string{"region"}, RefSchema: "geo", RefTable: "regions", Referenced: []string{"code"}},
				{Name: "fk_customer", Table: "orders", Columns: []string{"customer_id"}, RefSchema: "app", RefTable: "customers", Referenced: []string{"id"}},
			},
			refSchemas: []string{"geo", ""},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d := BuildDiagram("app", columns, tt.keys)
			if len(d.GetTables()) != 3 || d.GetTables()[1].GetName() != "plain" || len(d.GetTables()[1].GetColumns()) != 1 ||
				d.GetTables()[2].GetName() != "void" || len(d.GetTables()[2].GetColumns()) != 0 {
				t.Fatalf("tables = %v", d.GetTables())
			}
			orders := d.GetTables()[0]
			var listed []string
			for _, c := range orders.GetColumns() {
				listed = append(listed, c.GetName())
			}
			if !slices.Equal(listed, []string{"id", "customer_id", "note", "region"}) {
				t.Errorf("orders = %v", listed)
			}
			if c := orders.GetColumns()[2]; c.GetDataType() != "text" || !c.GetNullable() || c.GetPrimaryKey() {
				t.Errorf("note = %v", c)
			}
			if !orders.GetColumns()[0].GetPrimaryKey() {
				t.Error("id is not the primary key")
			}
			var refs []string
			for _, k := range d.GetForeignKeys() {
				refs = append(refs, k.GetReferencedSchema())
			}
			if !slices.Equal(refs, tt.refSchemas) {
				t.Errorf("referenced schemas = %q", refs)
			}
		})
	}
}
