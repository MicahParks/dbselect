package trino

import (
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLateCancel cancels a statement that the coordinator has not got yet, or whose first page is not asked for yet.
func TestLateCancel(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skip(env + " is not set")
	}
	open := func(t *testing.T, raw string) engine.DB {
		t.Helper()
		db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return db
	}
	for name, marker := range map[string]string{
		"the statement":                 "late_select",
		"its first page's request":      "GET /v1/statement/queued/",
		"a page's request once it runs": "GET /v1/statement/executing/",
	} {
		t.Run(name, func(t *testing.T) {
			enginetest.LateCancel{URL: raw, Open: open, SQL: slow("late_select"), Marker: "late_select", Keeps: marker}.Run(t)
		})
	}
}
