package mcpserver

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// changed is a seeded SQLite file that differs from seedSQL's by statements.
func changed(t *testing.T, statements ...string) string {
	t.Helper()
	file := seeded(t)
	db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: file})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	enginetest.Exec(t, db, statements...)
	return file
}

func compareArgs(source, target string) map[string]any {
	return map[string]any{"source_connection": source, "source_schema": "main", "target_connection": target, "target_schema": "main"}
}

func TestCompareSchemas(t *testing.T) {
	cfg := offered(t)
	// ledger, the source, has a column, a check, and an index that notes, the target, lacks.
	cfg.Connections[1].File = changed(t,
		"ALTER TABLE pets ADD COLUMN born TEXT",
		"CREATE INDEX people_score ON people (score)",
		"DROP VIEW scored",
		"CREATE VIEW scored AS SELECT name FROM people WHERE score > 5",
	)
	session := start(t, cfg).client(t)

	t.Run("what the target needs, and its DDL", func(t *testing.T) {
		var out compareSchemasOut
		if text, failed := call(t, session, "compare_schemas", compareArgs("ledger", "notes"), &out); failed {
			t.Fatal(text)
		}
		var got []string
		for _, d := range out.Differences {
			got = append(got, d.ObjectKind+" "+d.Object+" "+d.Part+" "+d.Action)
			if !d.Applicable {
				t.Errorf("%+v is not applicable", d)
			}
		}
		if want := []string{"table pets column born add", "table people index people_score add", "view scored query change"}; !slices.Equal(got, want) {
			t.Errorf("differences = %q", got)
		}
		joined := strings.Join(out.Statements, "\n")
		for _, want := range []string{`ADD COLUMN "born" TEXT`, `CREATE INDEX "main"."people_score" ON "people" ("score")`, "score > 5"} {
			if !strings.Contains(joined, want) {
				t.Errorf("the statements hold no %q: %s", want, joined)
			}
		}
	})

	t.Run("two schemas alike", func(t *testing.T) {
		var out compareSchemasOut
		if text, failed := call(t, session, "compare_schemas", compareArgs("notes", "notes"), &out); failed || len(out.Differences) != 0 || len(out.Statements) != 0 {
			t.Errorf("failed = %v, %+v: %s", failed, out, text)
		}
	})

	t.Run("a schema that is not there", func(t *testing.T) {
		args := compareArgs("ledger", "notes")
		args["target_schema"] = "nope"
		if text, failed := call(t, session, "compare_schemas", args, nil); !failed || !strings.Contains(text, "list_tables") {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})
}

// A change SQLite plans by writing, in a transaction rolled back, cannot be planned on a file opened read-only, as a
// read-only connection's is: it is listed, and left out of the statements with why.
func TestCompareSchemasReadOnly(t *testing.T) {
	cfg := offered(t)
	cfg.Connections[1].File = changed(t,
		"DROP TABLE pets",
		"CREATE TABLE pets (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL REFERENCES people (id), name TEXT, born TEXT, CHECK (length(name) > 0))",
		"CREATE INDEX pets_owner ON pets (owner_id)",
	)
	session := start(t, cfg).client(t)
	var out compareSchemasOut
	if text, failed := call(t, session, "compare_schemas", compareArgs("ledger", "notes"), &out); failed {
		t.Fatal(text)
	}
	applicable := map[string]bool{}
	for _, d := range out.Differences {
		applicable[d.Part] = d.Applicable
		if !d.Applicable && !strings.Contains(d.Reason, "cannot be planned") {
			t.Errorf("%+v", d)
		}
	}
	if len(applicable) != 2 || !applicable["column born"] || applicable["check pets_check"] {
		t.Errorf("differences = %+v", out.Differences)
	}
	if len(out.Statements) != 1 || !strings.Contains(out.Statements[0], `ADD COLUMN "born"`) {
		t.Errorf("statements = %q", out.Statements)
	}
}

// compare_schemas reads only connections turned on for AI access, on either side, as every tool does.
func TestCompareSchemasGuard(t *testing.T) {
	session := start(t, offered(t)).client(t)
	tests := map[string]map[string]any{
		"a source turned off": compareArgs("private", "notes"),
		"a target turned off": compareArgs("notes", "private"),
		"a target not saved":  compareArgs("notes", "nope"),
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, "compare_schemas", args, nil)
			if !failed || !strings.Contains(text, "list_connections") || strings.Contains(text, "people") {
				t.Errorf("failed = %v: %s", failed, text)
			}
		})
	}
}

func TestCompareSchemasWithoutTheCapability(t *testing.T) {
	session := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}}).client(t)
	text, failed := call(t, session, "compare_schemas", compareArgs("ledger", "ledger"), nil)
	if !failed || !strings.Contains(text, "does not compare schemas") {
		t.Errorf("failed = %v: %s", failed, text)
	}
}
