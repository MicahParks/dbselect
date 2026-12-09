package sqlserver

import (
	"strconv"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestObjects(t *testing.T) { eachServer(t, testObjects) }

func testObjects(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	enginetest.ObjectsSuite(t, enginetest.Objects{
		DB:     db,
		Syntax: sqlsplit.TSQL,
		Drop: []string{
			"DROP VIEW IF EXISTS objects_v",
			"DROP TABLE IF EXISTS objects_t, objects_log",
			"DROP SEQUENCE IF EXISTS objects_seq",
		},
		Setup: []string{
			"CREATE TABLE objects_t (id INT PRIMARY KEY, note VARCHAR(40) NOT NULL DEFAULT 'n')",
			"CREATE TABLE objects_log (note VARCHAR(40))",
			"CREATE VIEW objects_v (id, note) WITH SCHEMABINDING AS SELECT id, note FROM dbo.objects_t",
			"CREATE SEQUENCE objects_seq AS BIGINT START WITH 1 INCREMENT BY 1",
		},
		ViewQuery: "SELECT id, note FROM dbo.objects_t WHERE id > 1",
		Trigger:   "CREATE TRIGGER objects_trg ON objects_t AFTER INSERT AS INSERT INTO objects_log VALUES ('first')",
		Replaced:  "CREATE TRIGGER objects_trg ON objects_t AFTER INSERT AS BEGIN SET NOCOUNT ON; INSERT INTO objects_log VALUES ('second'); END",
		Insert: func(id int) string {
			return "INSERT INTO objects_t (id) VALUES (" + strconv.Itoa(id) + ")"
		},
	})
	// ALTER VIEW kept the view's header: its columns and its options.
	view, err := db.Relation(t.Context(), "dbo", "objects_v")
	if err != nil {
		t.Fatal(err)
	}
	if d := view.GetDefinition(); !strings.Contains(d, "SCHEMABINDING") || !strings.Contains(d, "(id, note)") {
		t.Errorf("the view's definition is %q", d)
	}
}
