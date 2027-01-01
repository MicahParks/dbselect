package postgres

import (
	"errors"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// With standard_conforming_strings off, which PostgreSQL takes up to 18, a backslash escapes in '…'. SQL read without
// that takes what follows such a string, a write too, for a part of it.
func TestBackslashStrings(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := openDB(t, url)
		if strings.HasPrefix(db.Info().ServerVersion, "19") {
			t.Skip("the setting is gone")
		}
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		// asked is how many statements the customer is asked about, and read the last value of a run that is not.
		run := func(sql string) (asked int, read string) {
			t.Helper()
			err := console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 10, ConfirmWrites: true, CountAll: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
				if e.GetFailed() != nil {
					t.Errorf("%s: %v", sql, e.GetFailed())
				}
				for _, row := range e.GetRows().GetRows() {
					read = row.GetCells()[0].GetText()
				}
				return nil
			})
			var refusal *engine.WritesNeedConfirming
			if errors.As(err, &refusal) {
				return len(refusal.Statements), ""
			}
			if err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return 0, read
		}
		const off, on = "SET standard_conforming_strings = off", "SET standard_conforming_strings = on"
		for _, writes := range []string{
			`WITH a AS (SELECT 'it\'s' AS v), made AS (INSERT INTO nowhere VALUES (1)) SELECT * FROM a`,
			`SELECT 'it\'s' AS v; DELETE FROM nowhere`,
		} {
			if n, _ := run(off + "; " + writes); n != 1 {
				t.Errorf("asked of %d statements of a run that sets how it is read, want 1: %s", n, writes)
			}
			run(off)
			if n, _ := run(writes); n != 1 {
				t.Errorf("asked of %d statements, want 1: %s", n, writes)
			}
			run(on)
		}
		run(off)
		if n, read := run(`SELECT 'it\'s; DELETE'`); n != 0 || read != "it's; DELETE" {
			t.Errorf("a string with an escaped quote: asked of %d statements, read %q", n, read)
		}
		run(on)
		if n, read := run(`SELECT 'C:\' || ' DELETE'`); n != 0 || read != `C:\ DELETE` {
			t.Errorf("a string that ends in a backslash: asked of %d statements, read %q", n, read)
		}
	})
}
