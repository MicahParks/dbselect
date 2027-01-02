package oracle

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestOwnedTrigger(t *testing.T) {
	for name, tc := range map[string]struct{ definition, want string }{
		"bare":              {"CREATE OR REPLACE TRIGGER g BEFORE INSERT ON t FOR EACH ROW\nBEGIN NULL; END;", "CREATE OR REPLACE TRIGGER \"o\".g BEFORE INSERT ON \"s\".t FOR EACH ROW\nBEGIN NULL; END;"},
		"quoted":            {`create trigger "g" /* ON x */ AFTER UPDATE OF "ON", b ON "T" BEGIN NULL; END;`, `create trigger "o"."g" /* ON x */ AFTER UPDATE OF "ON", b ON "s"."T" BEGIN NULL; END;`},
		"named":             {`CREATE TRIGGER a.g BEFORE INSERT ON "b" . t BEGIN NULL; END;`, `CREATE TRIGGER a.g BEFORE INSERT ON "b" . t BEGIN NULL; END;`},
		"its name alone":    {"CREATE TRIGGER a.g BEFORE INSERT ON t BEGIN NULL; END;", "CREATE TRIGGER a.g BEFORE INSERT ON \"s\".t BEGIN NULL; END;"},
		"follows":           {"CREATE TRIGGER g BEFORE INSERT ON t REFERENCING NEW AS n FOR EACH ROW FOLLOWS h, a.i, j ENABLE WHEN (n.a > 0) BEGIN NULL; END;", "CREATE TRIGGER \"o\".g BEFORE INSERT ON \"s\".t REFERENCING NEW AS n FOR EACH ROW FOLLOWS \"o\".h, a.i, \"o\".j ENABLE WHEN (n.a > 0) BEGIN NULL; END;"},
		"a word of its own": {"CREATE TRIGGER g BEFORE INSERT ON t DECLARE follows NUMBER; BEGIN NULL; END;", "CREATE TRIGGER \"o\".g BEFORE INSERT ON \"s\".t DECLARE follows NUMBER; BEGIN NULL; END;"},
		"if not exists":     {"CREATE TRIGGER IF NOT EXISTS g BEFORE INSERT ON t BEGIN NULL; END;", "CREATE TRIGGER IF NOT EXISTS \"o\".g BEFORE INSERT ON \"s\".t BEGIN NULL; END;"},
		"a nested table":    {"CREATE TRIGGER g INSTEAD OF INSERT ON NESTED TABLE c OF v BEGIN NULL; END;", "CREATE TRIGGER \"o\".g INSTEAD OF INSERT ON NESTED TABLE c OF \"s\".v BEGIN NULL; END;"},
		"the schema's":      {"CREATE TRIGGER g BEFORE DDL ON SCHEMA BEGIN NULL; END;", "CREATE TRIGGER g BEFORE DDL ON SCHEMA BEGIN NULL; END;"},
		"a login's":         {"CREATE TRIGGER g AFTER LOGON ON a.SCHEMA BEGIN NULL; END;", "CREATE TRIGGER g AFTER LOGON ON a.SCHEMA BEGIN NULL; END;"},
		"the database's":    {"CREATE TRIGGER g AFTER STARTUP ON DATABASE BEGIN NULL; END;", "CREATE TRIGGER g AFTER STARTUP ON DATABASE BEGIN NULL; END;"},
		"cut short":         {"CREATE TRIGGER", "CREATE TRIGGER"},
		"without a table":   {"CREATE TRIGGER g BEFORE INSERT", "CREATE TRIGGER \"o\".g BEFORE INSERT"},
		"no trigger":        {"CREATE VIEW v AS SELECT 1 FROM t", "CREATE VIEW v AS SELECT 1 FROM t"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ownedTrigger(tc.definition, "o", "s"); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

// TestPlannedTriggers: a file's statements name each trigger's own schema, and those that put one back do.
func TestPlannedTriggers(t *testing.T) {
	trigger := func(name, definition string) *dbselectv1.Trigger {
		return dbselectv1.Trigger_builder{Name: new(name), Definition: new(definition), Enabled: new(true)}.Build()
	}
	table := dbselectv1.RelationDetails_builder{Schema: new("S"), Name: new("T"), Triggers: []*dbselectv1.Trigger{
		trigger("G", "CREATE OR REPLACE TRIGGER g BEFORE INSERT ON t BEGIN NULL; END;"),
		trigger("X", `CREATE OR REPLACE TRIGGER "O".x BEFORE INSERT ON "S".t BEGIN NULL; END;`),
		trigger("Y", "CREATE OR REPLACE TRIGGER y BEFORE INSERT ON t BEGIN NULL; END;"),
		trigger("Y", `CREATE OR REPLACE TRIGGER "O".y BEFORE INSERT ON "S".t BEGIN NULL; END;`),
	}}.Build()
	was := table.GetTriggers()[0].GetDefinition()
	db, err := Driver{}.Offline(t.Context(), 0, "23.0", &engine.Blueprint{Now: &engine.SchemaSnapshot{Schema: "S", Relations: []*dbselectv1.RelationDetails{table}}})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	drop := func(name string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{DropTrigger: new(name)}.Build()
	}
	off := dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new("X"), Enabled: new(false)}.Build()}.Build()
	for name, test := range map[string]struct {
		change   *dbselectv1.TableChange
		has      []string
		refusing string
	}{
		"its own":              {drop("G"), []string{`DROP TRIGGER "S"."G"`}, ""},
		"another's":            {drop("X"), []string{`DROP TRIGGER "O"."X"`}, ""},
		"another's turned off": {off, []string{`ALTER TRIGGER "O"."X" DISABLE`}, ""},
		"two of a name":        {drop("Y"), nil, "T has two triggers Y, one in the schema S and one in O"},
		"replaced": {enginetest.ReplaceTrigger("G", "CREATE TRIGGER g BEFORE DELETE ON t BEGIN NULL; END;"),
			[]string{`CREATE TRIGGER "S".g BEFORE DELETE ON "S".t`, `CREATE OR REPLACE TRIGGER "S".g BEFORE INSERT ON "S".t`}, ""},
		"another's replaced": {enginetest.ReplaceTrigger("X", "CREATE TRIGGER x BEFORE DELETE ON t BEGIN NULL; END;"), nil, "its trigger X is in another schema, O"},
	} {
		t.Run(name, func(t *testing.T) {
			stmts, err := db.(engine.TableAlterer).PlanAlter(t.Context(), "S", "T", []*dbselectv1.TableChange{test.change})
			if test.refusing != "" {
				if err == nil || !strings.Contains(err.Error(), test.refusing) {
					t.Errorf("%v, want %s", err, test.refusing)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range test.has {
				if !slices.ContainsFunc(stmts, func(st engine.Statement) bool { return strings.Contains(st.SQL, want) }) {
					t.Errorf("%s is not in %v", want, engine.Displays(stmts))
				}
			}
		})
	}
	if now := table.GetTriggers()[0].GetDefinition(); now != was {
		t.Errorf("planning changed what was read: %s", now)
	}
}
