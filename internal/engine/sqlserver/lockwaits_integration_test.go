package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLockWaits builds a lock chain. A request names one session it waits behind, so the schema change names
// either of the two using the table.
func TestLockWaits(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		enginetest.LockWaits(t, enginetest.Chain{
			DB:     openAs(t, url, "dbselect"),
			Make:   []string{"CREATE TABLE lock_chain (id INT PRIMARY KEY, n INT NOT NULL)", "INSERT INTO lock_chain VALUES (1, 0)"},
			Drop:   []string{"DROP TABLE IF EXISTS lock_chain"},
			Begin:  "BEGIN TRANSACTION",
			ID:     "SELECT @@SPID",
			Update: "UPDATE lock_chain SET n = n + 1 WHERE id = 1",
			Alter:  []string{"ALTER TABLE lock_chain ADD extra INT"},
		})
	})
}
