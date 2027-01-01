package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestUndoRace(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		enginetest.UndoRace(t, enginetest.Race{
			DB:     openAs(t, url, "dbselect"),
			Schema: "dbo",
			ID:     "SELECT @@SPID",
			Waits:  "sys.dm_exec_requests WHERE wait_type LIKE 'LCK%' AND session_id",
		})
	})
}
