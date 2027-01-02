package oracle

import (
	"bytes"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCommitHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const drop = "DROP TABLE commit_heard PURGE"
		enginetest.Try(t, db, drop)
		enginetest.Exec(t, db, "CREATE TABLE commit_heard (id NUMBER PRIMARY KEY)", "CREATE OR REPLACE PROCEDURE commit_heard_add(v NUMBER) IS BEGIN INSERT INTO commit_heard VALUES (v); END;")
		t.Cleanup(func() { enginetest.Exec(t, db, drop, "DROP PROCEDURE commit_heard_add") })
		enginetest.CommitHeard(t, enginetest.Commits{Driver: Driver{}, URL: s.url(), Schema: schema, Name: "COMMIT_HEARD", ID: "ID", Routine: "COMMIT_HEARD_ADD", Sent: sentCommit})
	})
}

// sentCommit reports a commit: the driver's own is the call 14 of the server's functions, 3, with a byte of its number
// between.
func sentCommit(sent []byte) bool {
	const headed, data = 10, 6
	return bytes.Contains(sent, []byte("COMMIT")) && !bytes.Contains(sent, []byte("COMMIT_HEARD")) ||
		len(sent) > headed+2 && sent[4] == data && sent[headed] == 3 && sent[headed+1] == 14
}

func TestAloneHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		a := enginetest.AloneDDL(Driver{}, s.url(), schema, "CREATE TABLE %s (id NUMBER PRIMARY KEY)", strings.ToUpper)
		a.Waits = true
		enginetest.AloneHeard(t, a)
	})
}
