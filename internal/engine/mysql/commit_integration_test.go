package mysql

import (
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCommitHeard(t *testing.T) {
	for name, s := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s.ends(t)
			db := open(t, s.env, false)
			const drop = "DROP TABLE IF EXISTS commit_heard"
			const dropRoutine = "DROP PROCEDURE IF EXISTS commit_heard_add"
			enginetest.Exec(t, db, drop, dropRoutine, "CREATE TABLE commit_heard (id INT PRIMARY KEY)",
				// It leaves the transaction it begins.
				"CREATE PROCEDURE commit_heard_add(v INT) BEGIN START TRANSACTION; INSERT INTO commit_heard VALUES (v); END")
			t.Cleanup(func() { enginetest.Exec(t, db, drop, dropRoutine) })
			enginetest.CommitHeard(t, enginetest.Commits{Driver: Driver{}, URL: os.Getenv(s.env), Schema: schema, Name: "commit_heard", ID: "id", Begin: "START TRANSACTION", Routine: "PROCEDURE commit_heard_add"})
		})
	}
}
