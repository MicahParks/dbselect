package sqlite

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestOneConnection(t *testing.T) {
	file := filepath.Join(t.TempDir(), "one.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{File: file, PoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	enginetest.OneConnection(t, enginetest.Narrow{DB: db, Schema: Schema})
}
