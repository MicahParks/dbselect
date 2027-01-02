package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestRefusedCatalogQuery: a catalog query that the server refuses, or that is canceled, gives its connection back.
func TestRefusedCatalogQuery(t *testing.T) {
	for name, env := range map[string]string{"PostgreSQL": "DBSELECT_TEST_DATABASE_URL", "CockroachDB": "DBSELECT_TEST_COCKROACHDB_URL"} {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skipf("%s is not set", env)
			}
			pool := poolOf(enginetest.OpenURL(t, Driver{}, raw))
			for range 2 * pool.Config().MaxConns {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				if _, err := pool.Query(ctx, "SELECT nothing FROM of_this_name"); err == nil || ctx.Err() != nil {
					t.Errorf("a query of a table that is not there: %v", err)
				}
				cancel()
				if _, err := pool.Query(ctx, "SELECT 1"); err == nil {
					t.Error("a query whose context has ended ran")
				}
			}
			if n := pool.Stat().AcquiredConns(); n != 0 {
				t.Errorf("%d connections are not back in the pool", n)
			}
		})
	}
}
