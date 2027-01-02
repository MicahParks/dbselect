package mysql

import (
	"net/url"
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestTypedCommitHeard(t *testing.T) {
	for name, s := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s.ends(t)
			db := open(t, s.env, false)
			const drop = "DROP TABLE IF EXISTS typed_commit, typed_commit_0, typed_commit_1"
			const dropRoutine = "DROP PROCEDURE IF EXISTS typed_commit_add"
			enginetest.Exec(t, db, dropRoutine, drop, "CREATE TABLE typed_commit (id INT PRIMARY KEY)",
				"CREATE PROCEDURE typed_commit_add(v INT) BEGIN START TRANSACTION; INSERT INTO typed_commit VALUES (v); COMMIT; END")
			t.Cleanup(func() { enginetest.Exec(t, db, dropRoutine, drop) })
			const insert = "INSERT INTO typed_commit VALUES (%d)"
			ways := map[string][]string{
				"COMMIT":                    {"START TRANSACTION", insert, "COMMIT %s"},
				"COMMIT without autocommit": {"SET autocommit = 0", insert, "COMMIT WORK %s"},
				"a script":                  {"BEGIN; " + insert + "; COMMIT %s"},
				"a statement alone":         {insert + " %s"},
				"a procedure":               {"CALL typed_commit_add(%d) %s"},
				"a distributed one":         {"XA START 'typed_%d'; " + insert + "; XA END 'typed_%d'; XA PREPARE 'typed_%d'", "XA COMMIT %s 'typed_%d'"},
				"a schema change":           {"START TRANSACTION", insert, "CREATE TABLE IF NOT EXISTS typed_commit_0 %s (id INT)"},
				"autocommit turned on":      {"SET autocommit = 0", insert, "SET %s autocommit = 1"},
			}
			if name == "MariaDB" {
				ways["one that returns"] = []string{insert + " %s RETURNING id"}
				ways["a block"] = []string{"DELIMITER //\nBEGIN NOT ATOMIC %s INSERT INTO typed_commit VALUES (%d); COMMIT; END//"}
			}
			enginetest.TypedCommitHeard(t, enginetest.TypedCommits{Driver: Driver{}, URL: plain(t, os.Getenv(s.env)), Ways: ways, Kept: "SELECT id FROM typed_commit WHERE id = %d"})
			// SLEEP returns as it is stopped, and the statement goes on to its end.
			const long = "WITH RECURSIVE n AS (SELECT 1 AS v UNION ALL SELECT v + 1 FROM n WHERE v < 1000) SELECT a.v FROM n a, n b, n c WHERE a.v * b.v * c.v = -1"
			enginetest.TypedStop(t, db, map[string]string{
				"INSERT INTO typed_commit " + long:       "the statement was cancelled",
				"CREATE TABLE typed_commit_1 AS " + long: "the statement was cancelled",
			})
		})
	}
}

// plain is raw without encryption, whose text a proxy reads.
func plain(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	settings := u.Query()
	settings.Set("tls", "disabled")
	u.RawQuery = settings.Encode()
	return u.String()
}

func TestCountedWrite(t *testing.T) {
	s := servers["MariaDB"]
	s.ends(t)
	db := open(t, s.env, false)
	const drop = "DROP TABLE IF EXISTS counted_write"
	enginetest.Exec(t, db, drop, "CREATE TABLE counted_write AS SELECT seq AS i, REPEAT('x', 1000) AS v FROM seq_1_to_20000")
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	enginetest.CountedWrite(t, db, "DELETE FROM counted_write RETURNING *", "SELECT i FROM counted_write", 20000)
}
