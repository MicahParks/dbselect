package oracle

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLockWaits builds a lock chain. A console's statement opens its transaction, a schema change waits for a
// table's lock only under ddl_lock_timeout, and a session names one session it waits for.
func TestLockWaits(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		enginetest.LockWaits(t, enginetest.Chain{
			DB:     open(t, s),
			Make:   []string{"CREATE TABLE lock_chain (id NUMBER PRIMARY KEY, n NUMBER NOT NULL)", "INSERT INTO lock_chain VALUES (1, 0)"},
			Drop:   []string{"DROP TABLE lock_chain PURGE"},
			ID:     "SELECT SYS_CONTEXT('USERENV', 'SID') FROM dual",
			Update: "UPDATE lock_chain SET n = n + 1 WHERE id = 1",
			Alter:  []string{"ALTER SESSION SET ddl_lock_timeout = 60", "ALTER TABLE lock_chain ADD (extra NUMBER)"},
		})
	})
}
