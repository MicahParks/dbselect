package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// Each release locks alike, and a case takes a second: the newest stands for them.
func TestUndoRace(t *testing.T) {
	s := servers[0]
	if s.url() == "" {
		t.Skipf("%s is not set", s.env)
	}
	enginetest.UndoRace(t, enginetest.Race{
		DB:     open(t, s),
		Schema: schema,
		Fold:   strings.ToUpper,
		ID:     "SELECT SYS_CONTEXT('USERENV', 'SID') FROM dual",
		Waits:  "v$session WHERE blocking_session_status = 'VALID' AND sid",
	})
}
