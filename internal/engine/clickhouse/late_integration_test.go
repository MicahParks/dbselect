package clickhouse

import (
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLateCancel cancels a statement that the server has not got yet.
func TestLateCancel(t *testing.T) {
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skip(env + " is not set")
			}
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if protocol == protocolHTTP {
				u.Host, u.RawQuery = u.Hostname()+":"+httpPort, "protocol=http"
			}
			enginetest.LateCancel{URL: u.String(), SQL: "SELECT sleepEachRow(0.5) AS late_select FROM numbers(100) SETTINGS max_block_size = 1", Marker: "late_select", Open: func(t *testing.T, raw string) engine.DB {
				t.Helper()
				db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(db.Close)
				return db
			}}.Run(t)
		})
	}
}
