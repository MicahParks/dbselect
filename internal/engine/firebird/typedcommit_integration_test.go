package firebird

import (
	"os"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// Firebird refuses a schema change beside another, so this runs beside no test that makes one.
func TestTypedCommitHeard(t *testing.T) {
	db := open(t)
	const drop = "DROP TABLE typed_commit"
	enginetest.Try(t, db, drop)
	enginetest.Exec(t, db, "CREATE TABLE typed_commit (id INT PRIMARY KEY)")
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	const insert = "INSERT INTO typed_commit VALUES (%d)"
	enginetest.TypedCommitHeard(t, enginetest.TypedCommits{Driver: Driver{}, URL: os.Getenv(env), Ways: map[string][]string{
		"COMMIT":            {"SET TRANSACTION", insert, "COMMIT %s"},
		"a statement alone": {insert + " %s"},
		"one that returns":  {insert + " %s RETURNING id"},
	}, Kept: "SELECT id FROM typed_commit WHERE id = %d", Told: func(string) bool { return true }})
	enginetest.TypedStop(t, db, map[string]string{
		"INSERT INTO typed_commit SELECT COUNT(*) FROM " + strings.Repeat("rdb$fields, ", 5) + "rdb$types": "the statement was cancelled",
	})
}

func TestCountedWrite(t *testing.T) {
	db := open(t)
	const drop = "DROP TABLE counted_write"
	enginetest.Try(t, db, drop)
	enginetest.Exec(t, db, "CREATE TABLE counted_write (i INT)", "INSERT INTO counted_write WITH RECURSIVE n AS (SELECT 1 AS i FROM rdb$database UNION ALL SELECT i + 1 FROM n WHERE i < 1000) SELECT i FROM n")
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	enginetest.CountedWrite(t, db, "DELETE FROM counted_write RETURNING i", "SELECT i FROM counted_write", 1000)
}
