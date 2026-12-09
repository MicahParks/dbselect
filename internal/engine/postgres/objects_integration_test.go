package postgres

import (
	"strconv"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestObjects(t *testing.T) { eachServer(t, testObjects) }

func testObjects(t *testing.T, url string) {
	enginetest.ObjectsSuite(t, enginetest.Objects{
		DB:     testDB(t, url).wrap(),
		Syntax: sqlsplit.PostgreSQL,
		Drop: []string{
			"DROP VIEW IF EXISTS objects_v",
			"DROP TABLE IF EXISTS objects_t, objects_log",
			"DROP FUNCTION IF EXISTS objects_log_first(), objects_log_second()",
			"DROP SEQUENCE IF EXISTS objects_seq",
		},
		Setup: []string{
			"CREATE TABLE objects_t (id INT PRIMARY KEY, note VARCHAR(40) NOT NULL DEFAULT 'n')",
			"CREATE TABLE objects_log (note VARCHAR(40))",
			"CREATE VIEW objects_v WITH (security_barrier) AS SELECT id, note FROM objects_t",
			"CREATE SEQUENCE objects_seq",
			"CREATE FUNCTION objects_log_first() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO objects_log VALUES ('first'); RETURN NEW; END$$",
			"CREATE FUNCTION objects_log_second() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO objects_log VALUES ('second'); RETURN NEW; END$$",
		},
		ViewQuery: "SELECT id, note FROM objects_t WHERE id > 1",
		Trigger:   "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t FOR EACH ROW EXECUTE FUNCTION objects_log_first()",
		Replaced:  "CREATE TRIGGER objects_trg AFTER INSERT ON objects_t FOR EACH ROW EXECUTE FUNCTION objects_log_second()",
		Insert: func(id int) string {
			return "INSERT INTO objects_t VALUES (" + strconv.Itoa(id) + ", 'n')"
		},
	})
}
