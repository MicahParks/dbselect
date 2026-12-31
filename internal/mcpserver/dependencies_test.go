package mcpserver

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

func dependencyArgs(object string, more ...any) map[string]any {
	args := map[string]any{"connection": "notes", "schema": "main", "object": object}
	for i := 0; i < len(more); i += 2 {
		args[more[i].(string)] = more[i+1]
	}
	return args
}

func TestListDependencies(t *testing.T) {
	session := start(t, offered(t)).client(t)
	tests := map[string]struct {
		args map[string]any
		want []string
	}{
		"what uses a table":            {dependencyArgs("people"), []string{"view scored", "foreign key pets"}},
		"what uses a column":           {dependencyArgs("people", "column", "score"), []string{"view scored"}},
		"what a view uses":             {dependencyArgs("scored", "direction", "uses"), []string{"table people"}},
		"a table nothing was found of": {dependencyArgs("scored"), nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var out listDependenciesOut
			if text, failed := call(t, session, "list_dependencies", tt.args, &out); failed {
				t.Fatal(text)
			}
			var got []string
			for _, d := range out.Dependencies {
				if d.Evidence != "recorded" && d.Evidence != "named in its source" {
					t.Errorf("%s: evidence = %q", d.Name, d.Evidence)
				}
				switch d.Kind {
				case "foreign key":
					got = append(got, d.Kind+" "+d.Table)
				case "view", "table":
					got = append(got, d.Kind+" "+d.Name)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if !strings.Contains(out.Note, "no code outside it") || (len(out.Dependencies) == 0) != strings.Contains(out.Note, "not proof") {
				t.Errorf("note = %q", out.Note)
			}
		})
	}

	t.Run("a drop's effects", func(t *testing.T) {
		var out listDependenciesOut
		if text, failed := call(t, session, "list_dependencies", dependencyArgs("people", "if_dropped", true), &out); failed {
			t.Fatal(text)
		}
		at := slices.IndexFunc(out.Dependencies, func(d dependencyOut) bool { return d.Name == "scored" })
		if at < 0 || out.Dependencies[at].Effect != "is left broken" {
			t.Errorf("%+v", out.Dependencies)
		}
	})
}

func TestListDependenciesRefusals(t *testing.T) {
	session := start(t, offered(t)).client(t)
	tests := map[string]struct {
		args map[string]any
		want string
	}{
		"a connection turned off":           {dependencyArgs("people", "connection", "private"), "list_connections"},
		"a connection not saved":            {dependencyArgs("people", "connection", "nope"), "list_connections"},
		"no such object":                    {dependencyArgs("nope"), "list_tables"},
		"no such column":                    {dependencyArgs("people", "column", "nope"), "describe_table"},
		"a direction there is none of":      {dependencyArgs("people", "direction", "sideways"), "used_by or uses"},
		"a new type of no column":           {dependencyArgs("people", "if_type", "TEXT"), "name the column"},
		"a drop and a new type":             {dependencyArgs("people", "column", "score", "if_type", "TEXT", "if_dropped", true), "not both"},
		"a change's effect on what it uses": {dependencyArgs("scored", "direction", "uses", "if_dropped", true), "used_by"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, "list_dependencies", tt.args, nil)
			if !failed || !strings.Contains(text, tt.want) || strings.Contains(text, "scored") {
				t.Errorf("failed = %v: %s", failed, text)
			}
		})
	}
}

func TestListDependenciesWithoutTheCapability(t *testing.T) {
	session := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}}).client(t)
	text, failed := call(t, session, "list_dependencies", dependencyArgs("people", "connection", "ledger"), nil)
	if !failed || !strings.Contains(text, "does not list dependencies") {
		t.Errorf("failed = %v: %s", failed, text)
	}
}

// TestListDependenciesOnPostgres asks of routines, two of one name, and of a column a routine's text names.
func TestListDependenciesOnPostgres(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_DATABASE_URL is not set")
	}
	const schema = "mcp_dependencies"
	owner, err := postgres.Driver{}.Open(t.Context(), engine.Params{URL: raw})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	drop := "DROP SCHEMA IF EXISTS " + schema + " CASCADE"
	enginetest.Try(t, owner, drop)
	t.Cleanup(func() { enginetest.Try(t, owner, drop) })
	enginetest.ExecCommitted(t, owner, "CREATE SCHEMA "+schema, "CREATE TABLE "+schema+".orders (id int, total int)",
		"CREATE VIEW "+schema+".totals AS SELECT total FROM "+schema+".orders",
		"CREATE FUNCTION "+schema+".report() RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT sum(total) FROM "+schema+".orders); END $$",
		"CREATE FUNCTION "+schema+".report(int) RETURNS int LANGUAGE sql AS $$ SELECT 1 $$")
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	cfg.Connections = []config.Connection{{Name: "pg", URL: raw, MCP: config.MCPReadOnly}}
	session := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_POSTGRESQL: postgres.Driver{}}).client(t)
	ask := func(t *testing.T, args map[string]any) []dependencyOut {
		t.Helper()
		args["connection"], args["schema"] = "pg", schema
		var out listDependenciesOut
		if text, failed := call(t, session, "list_dependencies", args, &out); failed {
			t.Fatal(text)
		}
		return out.Dependencies
	}
	view := dependencyOut{Kind: "view", Schema: schema, Name: "totals", Columns: []string{"total"}, Evidence: "recorded", Effect: "stops the change"}
	report := dependencyOut{Kind: "function", Schema: schema, Name: "report()", Columns: []string{"total"}, Evidence: "named in its source", Effect: "may break"}
	if got, want := ask(t, map[string]any{"object": "orders", "column": "total", "if_type": "bigint"}), []dependencyOut{view, report}; !reflect.DeepEqual(got, want) {
		t.Errorf("a new type: %+v", got)
	}
	table := dependencyOut{Kind: "table", Schema: schema, Name: "orders", Columns: []string{"total"}, Evidence: "named in its source"}
	if got := ask(t, map[string]any{"object": "report()", "direction": "uses"}); !reflect.DeepEqual(got, []dependencyOut{table}) {
		t.Errorf("what a routine uses: %+v", got)
	}
	text, failed := call(t, session, "list_dependencies", map[string]any{"connection": "pg", "schema": schema, "object": "report"}, nil)
	if !failed || !strings.Contains(text, "report()") || !strings.Contains(text, "report(integer)") {
		t.Errorf("two of one name: %s", text)
	}
}
