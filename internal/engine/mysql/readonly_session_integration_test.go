//go:build integration

package mysql

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// TestReadOnlySessionNotHeld opens read-only what answers as MySQL and holds no session to reading. Neither is one of
// the suite's servers: run vitess/vttestserver or pingcap/tidb and name it in the variable, TiDB with server-version set
// to "8.0.36" and tidb_enable_noop_functions on, where it passes for a MySQL that took the setting.
func TestReadOnlySessionNotHeld(t *testing.T) {
	for name, env := range map[string]string{"Vitess": "DBSELECT_TEST_VITESS_URL", "TiDB": "DBSELECT_TEST_TIDB_URL"} {
		t.Run(name, func(t *testing.T) {
			if os.Getenv(env) == "" {
				t.Skipf("%s is not set", env)
			}
			p := engine.Params{URL: os.Getenv(env), ConnectTimeout: 10 * time.Second}
			db, err := Driver{}.Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			p.ReadOnly = true
			db, err = Driver{}.Open(t.Context(), p)
			if err == nil {
				db.Close()
			}
			if !errors.Is(err, errNotHeld) {
				t.Errorf("read-only opened with %v, want it refused", err)
			}
			if (Driver{}).Describe(err) == nil {
				t.Error("the refusal is not one the customer reads")
			}
		})
	}
}
