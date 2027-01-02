package oracle

import (
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// dropping is a block that drops what may not be there.
func dropping(statement string) string {
	return "BEGIN EXECUTE IMMEDIATE '" + statement + "'; EXCEPTION WHEN OTHERS THEN NULL; END;"
}

func TestObjects(t *testing.T) { eachServer(t, testObjects) }

func testObjects(t *testing.T, s server) {
	db := open(t, s)
	enginetest.ObjectsSuite(t, enginetest.Objects{
		DB:     db,
		Fold:   strings.ToUpper,
		Syntax: sqlsplit.Oracle,
		Drop: []string{
			dropping("DROP VIEW objects_v"),
			dropping("DROP TABLE objects_t"),
			dropping("DROP TABLE objects_log"),
			dropping("DROP SEQUENCE objects_seq"),
		},
		Setup: []string{
			"CREATE TABLE objects_t (id INT PRIMARY KEY, note VARCHAR2(40) DEFAULT 'n' NOT NULL)",
			"CREATE TABLE objects_log (note VARCHAR2(40))",
			"CREATE VIEW objects_v (id, note) AS SELECT id, note FROM objects_t WITH READ ONLY",
			"CREATE SEQUENCE objects_seq",
		},
		ViewQuery: "SELECT id, note FROM objects_t WHERE id > 1 WITH READ ONLY",
		Trigger:   "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t FOR EACH ROW BEGIN INSERT INTO objects_log VALUES ('first'); END;",
		Replaced:  "CREATE OR REPLACE TRIGGER objects_trg AFTER INSERT ON objects_t FOR EACH ROW WHEN (NEW.id > 0) BEGIN INSERT INTO objects_log VALUES ('second'); END;",
		Insert: func(id int) string {
			return "INSERT INTO objects_t (id) VALUES (" + strconv.Itoa(id) + ")"
		},
	})

	var next string
	if err := db.db.QueryRowContext(t.Context(), "SELECT TO_CHAR(objects_seq.NEXTVAL) FROM dual").Scan(&next); err != nil || next != "500" {
		t.Errorf("the restarted sequence's next value is %q: %v", next, err)
	}

	// A trigger that does not compile is refused and dropped, so the table still takes writes.
	stmts, err := db.PlanAlter(t.Context(), "DBSELECT", "OBJECTS_T", []*dbselectv1.TableChange{
		dbselectv1.TableChange_builder{AddTrigger: proto.String("CREATE TRIGGER objects_bad AFTER INSERT ON objects_t FOR EACH ROW BEGIN no_such_call; END;")}.Build(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := db.ApplyDDL(t.Context(), stmts); err == nil || !strings.Contains(err.Error(), "did not compile") || applied != 0 {
		t.Fatalf("applied %d: %v", applied, err)
	}
	r, err := db.Relation(t.Context(), "DBSELECT", "OBJECTS_T")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetTriggers()) != 0 {
		t.Fatalf("triggers %v", r.GetTriggers())
	}
	enginetest.ExecCommitted(t, db, "INSERT INTO objects_t (id) VALUES (99)")
	view, err := db.Relation(t.Context(), "DBSELECT", "OBJECTS_V")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view.GetViewQuery(), "READ ONLY") {
		t.Errorf("the view's query is %q", view.GetViewQuery())
	}
}

// TestTriggerName reads the trigger a CREATE TRIGGER makes.
func TestTriggerName(t *testing.T) {
	tests := map[string]struct {
		definition, owner, name string
		ok                      bool
	}{
		"bare":      {definition: "CREATE TRIGGER t1 AFTER INSERT ON x", owner: "S", name: "T1", ok: true},
		"replace":   {definition: "create or replace editionable trigger t$1#\nBEFORE", owner: "S", name: "T$1#", ok: true},
		"quoted":    {definition: `CREATE TRIGGER "Mixed" AFTER`, owner: "S", name: "Mixed", ok: true},
		"qualified": {definition: `CREATE TRIGGER app."Mixed" AFTER`, owner: "APP", name: "Mixed", ok: true},
		"none":      {definition: "CREATE VIEW v AS SELECT 1"},
		"a comment": {definition: "-- The trigger orders_audit does the rest.\nCREATE /* trigger */ TRIGGER /* of */ t1 AFTER", owner: "S", name: "T1", ok: true},
		"new alone": {definition: "CREATE TRIGGER IF NOT EXISTS t1 AFTER", owner: "S", name: "T1", ok: true},
		"a word":    {definition: "CREATE TRIGGER body AFTER", owner: "S", name: "BODY", ok: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			owner, trigger, ok := triggerName(tc.definition, "S")
			if owner != tc.owner || trigger != tc.name || ok != tc.ok {
				t.Errorf("triggerName = %q, %q, %v", owner, trigger, ok)
			}
		})
	}
}
