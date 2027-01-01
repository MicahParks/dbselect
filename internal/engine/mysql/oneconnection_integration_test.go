package mysql

import (
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestOneConnection(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 1, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			enginetest.OneConnection(t, enginetest.Narrow{DB: db, Schema: schema})
		})
	}
}
