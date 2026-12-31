package sqlite

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestRunOnMany(t *testing.T) {
	dir := t.TempDir()
	file := func(t *testing.T, name, content string) engine.Params {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return engine.Params{File: path}
	}
	enginetest.RunsOnMany(t, enginetest.Fleet{
		Driver: Driver{},
		Make: func(t *testing.T, n int, statements ...string) engine.Params {
			p := file(t, strconv.Itoa(n)+".db", "")
			db, err := Driver{}.Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			enginetest.Exec(t, db, statements...)
			return p
		},
		// A file has no login: one that is no database is what it refuses to open.
		Refused: func(engine.Params) engine.Params {
			return file(t, "refused.db", "this file is no database, whatever its name says")
		},
		Down:   func(engine.Params) engine.Params { return engine.Params{File: filepath.Join(dir, "gone.db")} },
		Writes: []string{"PRAGMA user_version = 3", "REPLACE INTO accounts VALUES (9, 'w')", "VACUUM", "ATTACH ':memory:' AS x"},
	})
}
