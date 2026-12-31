package mcpserver

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

func TestSchemaDiagram(t *testing.T) {
	session := start(t, offered(t)).client(t)
	tests := map[string]struct {
		args map[string]any
		want []string
		not  []string
	}{
		"Mermaid by default, every column": {
			args: map[string]any{"connection": "notes", "schema": "main"},
			want: []string{"erDiagram", "people {", "JSON extra", "pets }o--|| people"},
		},
		"PlantUML": {
			args: map[string]any{"connection": "notes", "schema": "main", "format": "plantuml"},
			want: []string{"@startuml", `entity "pets" as`, "* owner_id : INTEGER <<FK>>", "@enduml"},
		},
		"DBML": {
			args: map[string]any{"connection": "notes", "schema": "main", "format": "dbml"},
			want: []string{"Table pets {", "owner_id INTEGER", "pets.owner_id > people.id"},
		},
		"DBML of the tables named": {
			args: map[string]any{"connection": "notes", "schema": "main", "format": "dbml", "tables": []string{"people"}},
			want: []string{"Table people {"},
			not:  []string{"pets"},
		},
		"the tables named": {
			args: map[string]any{"connection": "notes", "schema": "main", "tables": []string{"people"}},
			want: []string{"people {"},
			not:  []string{"pets"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var out schemaDiagramOut
			if text, failed := call(t, session, "schema_diagram", tt.args, &out); failed {
				t.Fatal(text)
			}
			for _, want := range tt.want {
				if !strings.Contains(out.Text, want) {
					t.Errorf("no %q in\n%s", want, out.Text)
				}
			}
			for _, not := range tt.not {
				if strings.Contains(out.Text, not) {
					t.Errorf("%q in\n%s", not, out.Text)
				}
			}
		})
	}
}

func TestSchemaDiagramRefused(t *testing.T) {
	session := start(t, offered(t)).client(t)
	tests := map[string]struct {
		args map[string]any
		want string
	}{
		"a connection turned off": {args: map[string]any{"connection": "private", "schema": "main"}, want: "list_connections"},
		"a connection not saved":  {args: map[string]any{"connection": "nope", "schema": "main"}, want: "list_connections"},
		"a schema with no tables": {args: map[string]any{"connection": "notes", "schema": "nope"}, want: "list_tables"},
		"a table not in it":       {args: map[string]any{"connection": "notes", "schema": "main", "tables": []string{"nope"}}, want: "main has no table nope"},
		"a format not offered":    {args: map[string]any{"connection": "notes", "schema": "main", "format": "dot"}, want: "mermaid, plantuml, or dbml"},
		"DBML of no schema":       {args: map[string]any{"connection": "notes", "schema": "nope", "format": "dbml"}, want: "list_tables"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, "schema_diagram", tt.args, nil)
			if !failed || !strings.Contains(text, tt.want) || strings.Contains(text, "erDiagram") {
				t.Errorf("failed = %v: %s", failed, text)
			}
		})
	}
}

func TestSchemaDiagramWithoutTheCapability(t *testing.T) {
	session := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}}).client(t)
	text, failed := call(t, session, "schema_diagram", map[string]any{"connection": "ledger", "schema": "main"}, nil)
	if !failed || !strings.Contains(text, "draws no ER diagram") {
		t.Errorf("failed = %v: %s", failed, text)
	}
}
