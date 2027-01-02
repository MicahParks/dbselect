package postgres

import (
	"net/url"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCommitHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, raw string) {
		sessionless(t, raw)
		commitHeard(t, raw)
	})
}

func TestCockroachCommitHeard(t *testing.T) {
	raw := cockroachServers(t)["insecure"]
	if raw == "" {
		t.Skip("the insecure node is not there")
	}
	commitHeard(t, raw)
}

func commitHeard(t *testing.T, raw string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	settings := u.Query()
	settings.Set("sslmode", "disable")
	u.RawQuery = settings.Encode()
	db := enginetest.OpenURL(t, Driver{}, raw)
	const drop = "DROP TABLE IF EXISTS commit_heard"
	enginetest.Exec(t, db, drop, "CREATE TABLE commit_heard (id INT PRIMARY KEY)")
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	c := enginetest.Commits{Driver: Driver{}, URL: u.String(), Schema: "public", Name: "commit_heard", ID: "id", Begin: "BEGIN", Sent: enginetest.SaysCommit}
	if _, ok := db.(engine.TransactionalDDL); ok {
		c.Create = "CREATE TABLE %s (id INT PRIMARY KEY)"
	}
	if _, ok := db.(*PostgreSQL); ok {
		// The app opens a transaction around a call that returns a cursor.
		enginetest.Exec(t, db, `CREATE OR REPLACE FUNCTION commit_heard_add(v int) RETURNS refcursor LANGUAGE plpgsql AS
			$$ DECLARE c refcursor := 'c'; BEGIN INSERT INTO commit_heard VALUES (v); OPEN c FOR SELECT 1; RETURN c; END $$`)
		t.Cleanup(func() { enginetest.Exec(t, db, "DROP FUNCTION commit_heard_add") })
		c.Routine = "commit_heard_add(integer)"
	}
	enginetest.CommitHeard(t, c)
}

// CockroachDB runs each statement of a schema change alone.
func TestCockroachAloneHeard(t *testing.T) {
	raw := cockroachServers(t)["insecure"]
	if raw == "" {
		t.Skip("the insecure node is not there")
	}
	enginetest.AloneHeard(t, enginetest.AloneDDL(Driver{}, raw, "public", "CREATE TABLE %s (id INT PRIMARY KEY)", func(name string) string { return name }))
}
