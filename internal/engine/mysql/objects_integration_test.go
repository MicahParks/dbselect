package mysql

import (
	"strconv"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestObjects(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			setup := []string{
				"CREATE TABLE objects_t (id INT PRIMARY KEY, note VARCHAR(40) NOT NULL DEFAULT 'n' COMMENT 'was here')",
				"CREATE TABLE objects_log (note VARCHAR(40))",
				"CREATE SQL SECURITY INVOKER VIEW objects_v AS SELECT id, note FROM objects_t WITH CHECK OPTION",
			}
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				setup = append(setup, "CREATE SEQUENCE objects_seq")
			}
			enginetest.ObjectsSuite(t, enginetest.Objects{
				DB:     open(t, server.env, false).wrap(),
				Syntax: sqlsplit.MySQL,
				Drop: []string{
					"DROP VIEW IF EXISTS objects_v",
					"DROP TABLE IF EXISTS objects_t, objects_log",
					"DROP SEQUENCE IF EXISTS objects_seq",
				},
				Setup:     setup,
				ViewQuery: "SELECT id, note FROM objects_t WHERE id > 1",
				Trigger:   "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t FOR EACH ROW INSERT INTO objects_log VALUES ('first')",
				Replaced:  "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t FOR EACH ROW BEGIN INSERT INTO objects_log VALUES ('second'); END",
				Insert: func(id int) string {
					return "INSERT INTO objects_t (id) VALUES (" + strconv.Itoa(id) + ")"
				},
			})
		})
	}
}
