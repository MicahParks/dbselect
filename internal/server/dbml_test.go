package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
)

// TestCompareSchemasDBML reads a schema's file from its path: one that cannot be is told of, and one path is no
// more than a path.
func TestCompareSchemasDBML(t *testing.T) {
	b, id := sqliteBrowser(t)
	target := dbselectv1.SchemaRef_builder{ConnectionId: &id, Schema: new("main")}.Build()
	compare := func(path string, schema *string) (*dbselectv1.CompareSchemasResponse, error) {
		return b.db.CompareSchemas(t.Context(), dbselectv1.CompareSchemasRequest_builder{Dbml: dbselectv1.DbmlFile_builder{Path: &path, Schema: schema}.Build(), Target: target}.Build())
	}
	written, err := b.db.ExportSchemaDiagram(t.Context(), dbselectv1.ExportSchemaDiagramRequest_builder{
		ConnectionId: &id, Schema: new("main"), Format: dbselectv1.DiagramFormat_DIAGRAM_FORMAT_DBML.Enum(),
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if written.GetDbml().GetTables() == 0 {
		t.Fatalf("report %s", written.GetDbml())
	}
	dir := t.TempDir()
	const gone, unreadable, empty = dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_GONE,
		dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_UNREADABLE, dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_EMPTY
	tests := map[string]struct {
		text    string
		kind    dbselectv1.SchemaFileProblemKind
		message string
		line    uint32
		adds    []string
		schemas int
	}{
		"its own":        {text: written.GetText(), schemas: 1},
		"a new table":    {text: "Table made { id integer [pk] }", schemas: 1, adds: []string{"made"}},
		"two schemas":    {text: "Table a.one { id integer [pk] }\nTable main.two { id integer [pk] }", schemas: 2, adds: []string{"two"}},
		"not DBML":       {text: "Table made {\n  id\n}", kind: unreadable, message: "needs a type", line: 3},
		"not text":       {text: "Table \xff", kind: unreadable, message: "UTF-8"},
		"no table":       {text: "// nothing", kind: empty, message: "no table"},
		"too large":      {text: strings.Repeat(" ", dbml.MaxSize+1), kind: unreadable, message: "4 MB"},
		"missing":        {kind: gone, message: "not there"},
		"a folder alone": {text: "/", kind: unreadable, message: "not a file"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".dbml")
			switch {
			case tt.text == "/":
				path = dir
			case tt.text != "":
				if err := os.WriteFile(path, []byte(tt.text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := compare(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			problem := got.GetFile().GetProblem()
			if problem.GetKind() != tt.kind || !strings.Contains(problem.GetMessage(), tt.message) || problem.GetLine() != tt.line {
				t.Fatalf("problem %s", problem)
			}
			var adds []string
			for _, d := range got.GetDifferences() {
				adds = append(adds, d.GetObject())
			}
			if strings.Join(adds, " ") != strings.Join(tt.adds, " ") || len(got.GetFile().GetSchemas()) != tt.schemas {
				t.Errorf("differences %s of schemas %q", got.GetDifferences(), got.GetFile().GetSchemas())
			}
		})
	}
	_, err = compare("schema.dbml", nil)
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = compare(filepath.Join(dir, "two-schemas.dbml"), new("nope"))
	wantCode(t, err, connect.CodeInvalidArgument)
	if got, err := compare(filepath.Join(dir, "two-schemas.dbml"), new("a")); err != nil || len(got.GetDifferences()) != 1 || got.GetDifferences()[0].GetObject() != "one" {
		t.Errorf("the schema picked: %v, %s", err, got)
	}
}
