package sqlite

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestObjects(t *testing.T) {
	file := filepath.Join(t.TempDir(), "objects.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, file, false)
	enginetest.ObjectsSuite(t, enginetest.Objects{
		DB:     db,
		Syntax: sqlsplit.SQLite,
		Setup: []string{
			"CREATE TABLE objects_t (id INT PRIMARY KEY, note VARCHAR(40) NOT NULL DEFAULT 'n')",
			"CREATE TABLE objects_log (note VARCHAR(40))",
			"CREATE VIEW objects_v (id, note) AS SELECT id, note FROM objects_t",
			// A trigger of the view's, which replacing its query makes again.
			"CREATE TRIGGER objects_v_insert INSTEAD OF INSERT ON objects_v BEGIN INSERT INTO objects_t VALUES (NEW.id, NEW.note); END",
		},
		ViewQuery: "SELECT id, note FROM objects_t WHERE id > 1",
		Trigger:   "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t BEGIN INSERT INTO objects_log VALUES ('first'); END",
		Replaced:  "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t BEGIN INSERT INTO objects_log VALUES ('second'); END",
		Insert: func(id int) string {
			return "INSERT INTO objects_t (id) VALUES (" + strconv.Itoa(id) + ")"
		},
	})
	view, err := db.Relation(t.Context(), "main", "objects_v")
	if err != nil {
		t.Fatal(err)
	}
	if triggers := view.GetTriggers(); len(triggers) != 1 || triggers[0].GetName() != "objects_v_insert" {
		t.Errorf("the view's triggers are %v after its query was replaced", triggers)
	}
}

// TestViewQuery reads a view's query from its CREATE VIEW, past a list of columns and a quoted AS.
func TestViewQuery(t *testing.T) {
	tests := map[string]struct {
		definition, want string
	}{
		"plain":   {definition: "CREATE VIEW v AS SELECT 1", want: "SELECT 1"},
		"columns": {definition: `CREATE VIEW "as" (a, "as") AS SELECT 1, 2`, want: "SELECT 1, 2"},
		"case":    {definition: "create view v as\n  select x as y from t", want: "select x as y from t"},
		"none":    {definition: "CREATE VIEW v", want: ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := viewQuery(tc.definition); got != tc.want {
				t.Errorf("viewQuery = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTriggerInAnotherCase: a trigger may write its table's or its view's name in another case, and SQLite keeps the name
// as the trigger has it.
func TestTriggerInAnotherCase(t *testing.T) {
	file := filepath.Join(t.TempDir(), "case.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, file, false)
	enginetest.Exec(t, db, "CREATE TABLE orders (id INTEGER PRIMARY KEY, n INT)", "CREATE VIEW recent AS SELECT id, n FROM orders",
		"CREATE TRIGGER orders_g AFTER INSERT ON Orders BEGIN SELECT 1; END", "CREATE TRIGGER recent_g INSTEAD OF INSERT ON Recent BEGIN SELECT 1; END")
	has := func(when string) {
		t.Helper()
		for name, want := range map[string]string{"orders": "orders_g", "recent": "recent_g"} {
			r, err := db.Relation(t.Context(), Schema, name)
			if err != nil {
				t.Fatal(err)
			}
			if got := r.GetTriggers(); len(got) != 1 || got[0].GetName() != want {
				t.Errorf("%s, %s has the triggers %v", when, name, got)
			}
		}
	}
	has("at first")
	if err := enginetest.AlterAs(t.Context(), db, Schema, "recent", dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id, n FROM orders WHERE id > 1")}.Build()); err != nil {
		t.Fatal(err)
	}
	has("once the view has changed")
	tables := []*dbselectv1.TableName{dbselectv1.TableName_builder{Schema: new(Schema), Name: new("orders")}.Build()}
	var dumped string
	if err := db.db.QueryRowContext(t.Context(), indexesOf(tables)).Scan(&dumped); err != nil || !strings.Contains(dumped, "orders_g") {
		t.Errorf("a dump of the table has %q, %v", dumped, err)
	}
}
