package postgres

import (
	"net/url"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestTypedCommitHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, raw string) {
		sessionless(t, raw)
		typedCommitHeard(t, raw)
	})
}

func TestCockroachTypedCommitHeard(t *testing.T) {
	raw := cockroachServers(t)["insecure"]
	if raw == "" {
		t.Skip("the insecure node is not there")
	}
	typedCommitHeard(t, raw)
}

func typedCommitHeard(t *testing.T, raw string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	settings := u.Query()
	settings.Set("sslmode", "disable")
	u.RawQuery = settings.Encode()
	db := enginetest.OpenURL(t, Driver{}, raw)
	const drop = "DROP TABLE IF EXISTS typed_commit"
	const dropRoutine = "DROP PROCEDURE IF EXISTS typed_commit_add"
	enginetest.Exec(t, db, dropRoutine, drop, "CREATE TABLE typed_commit (id INT PRIMARY KEY)",
		"CREATE PROCEDURE typed_commit_add(v INT) LANGUAGE plpgsql AS $$ BEGIN INSERT INTO typed_commit VALUES (v); COMMIT; END $$")
	t.Cleanup(func() { enginetest.Exec(t, db, dropRoutine, drop) })
	const insert = "INSERT INTO typed_commit VALUES (%d)"
	ways := map[string][]string{
		"COMMIT":            {"BEGIN", insert, "COMMIT %s"},
		"END":               {"BEGIN", insert, "END %s"},
		"COMMIT WORK":       {"BEGIN; " + insert, "COMMIT WORK %s"},
		"a script":          {"BEGIN; " + insert + "; COMMIT %s"},
		"a statement alone": {insert + " %s"},
		"one that returns":  {insert + " %s RETURNING id"},
		"a procedure":       {"CALL typed_commit_add(%d) %s"},
	}
	if pg, ok := db.(*PostgreSQL); !ok {
		ways["a savepoint's release"] = []string{"BEGIN; SAVEPOINT cockroach_restart; " + insert, "RELEASE SAVEPOINT %s cockroach_restart"}
	} else {
		ways["a block"] = []string{"DO %s $$ BEGIN INSERT INTO typed_commit VALUES (%d); COMMIT; END $$"}
		var prepared string
		if err := pg.pool.QueryRow(t.Context(), "SHOW max_prepared_transactions").Scan(&prepared); err != nil {
			t.Fatal(err)
		}
		if prepared != "0" {
			ways["a prepared transaction"] = []string{"BEGIN; " + insert + "; PREPARE TRANSACTION 'typed_%d'", "COMMIT PREPARED %s 'typed_%d'"}
		}
	}
	enginetest.TypedCommitHeard(t, enginetest.TypedCommits{Driver: Driver{}, URL: u.String(), Ways: ways, Kept: "SELECT id FROM typed_commit WHERE id = %d"})

	const stopped = "the statement was cancelled"
	enginetest.TypedStop(t, db, map[string]string{
		"SELECT pg_sleep(60)": stopped,
		"INSERT INTO typed_commit SELECT 1 FROM pg_sleep(60)": stopped,
		"BEGIN; SELECT pg_sleep(60); COMMIT":                  stopped,
	})
}

func TestCountedWrite(t *testing.T) {
	eachServer(t, func(t *testing.T, raw string) {
		sessionless(t, raw)
		countedWrite(t, raw)
	})
}

func TestCockroachCountedWrite(t *testing.T) {
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) { countedWrite(t, raw) })
	}
}

func countedWrite(t *testing.T, raw string) {
	db := enginetest.OpenURL(t, Driver{}, raw)
	const drop = "DROP TABLE IF EXISTS counted_write"
	enginetest.Exec(t, db, drop, "CREATE TABLE counted_write AS SELECT i, repeat('x', 1000) AS v, false AS done FROM generate_series(1, 20000) i")
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	enginetest.Exec(t, db, "CREATE TABLE IF NOT EXISTS counted_kept (i INT)")
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP TABLE counted_kept") })
	err := engine.Run(t.Context(), db, engine.ExecParams{SQL: "BEGIN; INSERT INTO counted_kept VALUES (1); SELECT * FROM counted_write; COMMIT", MaxRows: 5, CountLimit: 10}, func(event *dbselectv1.ExecuteQueryResponse) error {
		if event.HasFailed() || event.GetDone().GetCommandTag() == "ROLLBACK" {
			t.Errorf("a read in a transaction: %v", event)
		}
		if done := event.GetDone(); done.GetIndex() == 2 && (done.GetRowCount() != 10 || !done.GetRowCountCapped()) && event.HasDone() {
			t.Errorf("the read: %v", done)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	enginetest.CountedWrite(t, db, "UPDATE counted_write SET done = true RETURNING *", "SELECT i FROM counted_write WHERE NOT done", 20000)
}
