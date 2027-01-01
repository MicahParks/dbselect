package firebird

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestOneConnection(t *testing.T) {
	url := os.Getenv(env)
	if url == "" {
		t.Skipf("%s is not set", env)
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, PoolSize: 1, ConnectTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	enginetest.OneConnection(t, enginetest.Narrow{DB: db, Schema: db.Info().DefaultSchema, Fold: strings.ToUpper})
}
