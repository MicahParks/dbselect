package firebird

import (
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCommitHeard(t *testing.T) {
	t.Parallel()
	db := open(t)
	const drop = "DROP TABLE commit_heard"
	enginetest.Try(t, db, drop)
	enginetest.Exec(t, db, "CREATE TABLE commit_heard (id INT PRIMARY KEY)")
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	enginetest.CommitHeard(t, enginetest.Commits{Driver: Driver{}, URL: os.Getenv(env), Schema: publicSchema, Name: "COMMIT_HEARD", ID: "ID", Begin: "SET TRANSACTION",
		Create: "CREATE TABLE %s (id INT PRIMARY KEY)"})
}
