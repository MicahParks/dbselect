package sqlserver

import (
	"net/url"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestTypedCommitHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, _, raw string) {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		settings := u.Query()
		settings.Set("encrypt", "disable")
		u.RawQuery = settings.Encode()
		db := openAs(t, raw, "dbselect")
		const drop = "DROP TABLE IF EXISTS typed_commit"
		const dropRoutine = "DROP PROCEDURE IF EXISTS typed_commit_add"
		enginetest.Exec(t, db, drop, dropRoutine, "CREATE TABLE typed_commit (id INT PRIMARY KEY)",
			"CREATE PROCEDURE typed_commit_add @v INT AS BEGIN BEGIN TRAN; INSERT INTO typed_commit VALUES (@v); COMMIT; END")
		t.Cleanup(func() { enginetest.Exec(t, db, drop, dropRoutine) })
		const insert = "INSERT INTO typed_commit VALUES (%d)"
		enginetest.TypedCommitHeard(t, enginetest.TypedCommits{Driver: Driver{}, URL: u.String(), UTF16: true, Ways: map[string][]string{
			"COMMIT":            {"BEGIN TRANSACTION", insert, "COMMIT %s"},
			"COMMIT TRAN":       {"BEGIN TRAN named", insert, "COMMIT TRAN %s named"},
			"a batch":           {"BEGIN TRAN; " + insert + "; COMMIT %s"},
			"a statement alone": {insert + " %s"},
			"one that returns":  {"INSERT INTO typed_commit %s OUTPUT INSERTED.id VALUES (%d)"},
			"a procedure":       {"EXEC typed_commit_add %s %d"},
		}, Kept: "SELECT id FROM typed_commit WHERE id = %d", Hides: []string{"a procedure"}})
		enginetest.TypedStop(t, db, map[string]string{
			"WAITFOR DELAY '00:01:00'":             "the statement was cancelled: " + engine.KeptByThen,
			"BEGIN TRAN; WAITFOR DELAY '00:01:00'": "the statement was cancelled",
			"INSERT INTO typed_commit SELECT TOP 1 CHECKSUM_AGG(CHECKSUM(a.name, b.name, c.name)) FROM sys.all_columns a, sys.all_columns b, sys.all_columns c": "the statement was cancelled",
		})
	})
}

func TestCountedWrite(t *testing.T) {
	eachServer(t, func(t *testing.T, _, raw string) {
		db := openAs(t, raw, "dbselect")
		const drop = "DROP TABLE IF EXISTS counted_write"
		enginetest.Exec(t, db, drop, "SELECT TOP 20000 ROW_NUMBER() OVER (ORDER BY a.object_id) AS i, REPLICATE('x', 1000) AS v INTO counted_write FROM sys.all_columns a, sys.all_columns b")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		enginetest.CountedWrite(t, db, "DELETE FROM counted_write OUTPUT DELETED.*", "SELECT i FROM counted_write", 20000)
	})
}
