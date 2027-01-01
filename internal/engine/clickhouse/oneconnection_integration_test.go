package clickhouse

import (
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestOneConnection(t *testing.T) {
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skipf("%s is not set", env)
			}
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if protocol == protocolHTTP {
				u.Host = u.Hostname() + ":" + httpPort
				u.RawQuery = "protocol=http"
			}
			db, err := Driver{}.Open(t.Context(), engine.Params{URL: u.String(), PoolSize: 1, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			enginetest.OneConnection(t, enginetest.Narrow{
				DB: db, Schema: "dbselect",
				Tables: []string{
					"CREATE TABLE one_parents (id Int32, name String) ENGINE = MergeTree ORDER BY id",
					"CREATE TABLE one_children (id Int32, parent_id Int32) ENGINE = MergeTree ORDER BY id",
				},
			})
		})
	}
}
