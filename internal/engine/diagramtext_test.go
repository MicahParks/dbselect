package engine

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func diagramColumn(name, typ string, primary, nullable bool) *dbselectv1.DiagramColumn {
	return dbselectv1.DiagramColumn_builder{Name: &name, DataType: &typ, PrimaryKey: &primary, Nullable: &nullable}.Build()
}

func diagramKey(name, table, column, schema, to, toColumn string) *dbselectv1.DiagramForeignKey {
	return dbselectv1.DiagramForeignKey_builder{
		Name: &name, Table: &table, Columns: []string{column},
		ReferencedSchema: &schema, ReferencedTable: &to, ReferencedColumns: []string{toColumn},
	}.Build()
}

func textDiagram() *dbselectv1.SchemaDiagram {
	table := func(name string, columns ...*dbselectv1.DiagramColumn) *dbselectv1.DiagramTable {
		return dbselectv1.DiagramTable_builder{Name: &name, Columns: columns}.Build()
	}
	return dbselectv1.SchemaDiagram_builder{
		Tables: []*dbselectv1.DiagramTable{
			table("customers",
				diagramColumn("id", "bigint", true, false),
				diagramColumn("display name", "character varying(40)", false, true),
			),
			table("order items",
				diagramColumn("order_id", "bigint", true, false),
				diagramColumn("line", "", true, false),
			),
			table("orders",
				diagramColumn("id", "bigint", true, false),
				diagramColumn("customer_id", "bigint", false, false),
				diagramColumn("region", "text", false, true),
				diagramColumn("parent_id", "bigint", false, true),
				diagramColumn("total", "numeric(10,2)", false, false),
			),
		},
		ForeignKeys: []*dbselectv1.DiagramForeignKey{
			diagramKey("items_order", "order items", "order_id", "", "orders", "id"),
			diagramKey("orders_customer", "orders", "customer_id", "", "customers", "id"),
			diagramKey("orders_region", "orders", "region", "geo", "regions", "code"),
			diagramKey("orders_parent", "orders", "parent_id", "", "orders", "id"),
		},
	}.Build()
}

const mermaidAll = `---
title: app
---
erDiagram
  customers {
    bigint id PK
    character_varying(40) display_name "display name"
  }
  "order items" {
    bigint order_id PK, FK
    untyped line PK
  }
  orders {
    bigint id PK
    bigint customer_id FK
    text region FK
    bigint parent_id FK
    numeric(10-2) total
  }
  "order items" }o--|| orders : "items_order"
  orders }o--|| customers : "orders_customer"
  orders }o--o| "geo.regions" : "orders_region"
  orders }o--o| orders : "orders_parent"
`

const plantUMLNamed = `@startuml
title app
hide circle
skinparam linetype ortho

entity "customers" as e1 {
  * id : bigint <<PK>>
  --
  display name : character varying(40)
}
entity "orders" as e2 {
  * id : bigint <<PK>>
  --
  * customer_id : bigint <<FK>>
  region : text <<FK>>
  parent_id : bigint <<FK>>
  * total : numeric(10,2)
}
entity "geo.regions" as e3

e2 }o--|| e1 : orders_customer
e2 }o--o| e3 : orders_region
e2 }o--o| e2 : orders_parent
@enduml
`

func TestDiagramText(t *testing.T) {
	mermaidFormat, plantUMLFormat := dbselectv1.DiagramFormat_DIAGRAM_FORMAT_MERMAID, dbselectv1.DiagramFormat_DIAGRAM_FORMAT_PLANTUML
	tests := map[string]struct {
		schema string
		tables []string
		format dbselectv1.DiagramFormat
		want   string
		err    string
	}{
		"Mermaid, every table": {schema: "app", format: mermaidFormat, want: mermaidAll},
		"PlantUML, the tables named, a key to one not named left out": {
			schema: "app", tables: []string{"orders", "customers"}, format: plantUMLFormat, want: plantUMLNamed,
		},
		"a title Mermaid's front matter quotes": {
			schema: "my app: prod", tables: []string{"customers"}, format: mermaidFormat,
			want: "---\ntitle: \"my app: prod\"\n---\nerDiagram\n  customers {\n    bigint id PK\n    character_varying(40) display_name \"display name\"\n  }\n",
		},
		"a table not in the schema": {schema: "app", tables: []string{"orders", "nope"}, format: mermaidFormat, err: "app has no table nope"},
		"no format":                 {schema: "app", err: "Mermaid or PlantUML"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := DiagramText(textDiagram(), tt.schema, tt.tables, tt.format)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestMermaidAttribute(t *testing.T) {
	tests := map[string]string{
		"id":                       "id",
		"character varying(255)":   "character_varying(255)",
		"numeric(10,2)":            "numeric(10-2)",
		"timestamp with time zone": "timestamp_with_time_zone",
		"2nd":                      "_2nd",
		"":                         "_",
		"int[]":                    "int[]",
		"\"quoted\".name":          "_quoted_name",
		"double precision":         "double_precision",
		"примечание":               "примечание",
		"ποσό total":               "ποσό_total",
		"🙂":                        "_",
	}
	for in, want := range tests {
		t.Run(in, func(t *testing.T) {
			if got := mermaidAttribute(in); got != want {
				t.Errorf("mermaidAttribute(%q) = %q, want %q", in, got, want)
			}
		})
	}
}
