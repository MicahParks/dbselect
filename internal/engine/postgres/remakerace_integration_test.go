package postgres

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// TestRemakeRace changes a view from another session while a remake stands between its reading of the views and its
// DROP, and once it has dropped them. A change the other session was told was made is there afterwards.
func TestRemakeRace(t *testing.T) {
	const key = "7203411"
	tests := map[string]struct{ change, back, made string }{
		"a grant": {
			change: "GRANT TRUNCATE ON remade.beside TO remade_other", back: "REVOKE TRUNCATE ON remade.beside FROM remade_other",
			made: "has_table_privilege('remade_other', 'remade.beside', 'TRUNCATE')",
		},
		"a revoke": {
			change: "REVOKE SELECT ON remade.order_totals FROM remade_reader CASCADE", back: "GRANT SELECT ON remade.order_totals TO remade_reader WITH GRANT OPTION",
			made: "NOT has_table_privilege('remade_reader', 'remade.order_totals', 'SELECT')",
		},
		"a grant on a column": {
			change: "GRANT SELECT (code) ON remade.order_totals TO remade_other", back: "REVOKE SELECT (code) ON remade.order_totals FROM remade_other",
			made: "has_column_privilege('remade_other', 'remade.order_totals', 'code', 'SELECT')",
		},
		"a comment": {
			change: "COMMENT ON VIEW remade.beside IS 'theirs'", back: "COMMENT ON VIEW remade.beside IS NULL",
			made: "obj_description('remade.beside'::regclass, 'pg_class') = 'theirs'",
		},
		"an owner": {
			change: "ALTER VIEW remade.beside OWNER TO remade_owner", back: "ALTER VIEW remade.beside OWNER TO CURRENT_USER",
			made: "(SELECT relowner::regrole::text = 'remade_owner' FROM pg_class WHERE oid = 'remade.beside'::regclass)",
		},
	}
	eachServer(t, func(t *testing.T, url string) {
		db := remadeDB(t, url)
		is := func(t *testing.T, sql string) bool {
			t.Helper()
			var out bool
			if err := db.pool.QueryRow(t.Context(), "SELECT COALESCE("+sql+", false)").Scan(&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		// until returns once a session waits for what is locked, or done has the statement's end.
		until := func(t *testing.T, waits string, done chan error) {
			t.Helper()
			for deadline := time.Now().Add(15 * time.Second); len(done) == 0 && !is(t, "EXISTS ("+waits+")"); time.Sleep(2 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("never so: %s", waits)
				}
			}
		}
		for name, tt := range tests {
			for _, dropped := range []bool{false, true} {
				t.Run(name+map[bool]string{false: " before the drop", true: " after the drop"}[dropped], func(t *testing.T) {
					stmts, remake := planned(t, db)
					at := 0
					if dropped {
						for i, st := range stmts {
							if strings.HasPrefix(st.SQL, "DROP VIEW") {
								at = i + 1
							}
						}
					}
					stmts = slices.Insert(stmts, at, engine.DDL("SELECT pg_advisory_xact_lock("+key+")"))
					holder, err := db.pool.Begin(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					defer holder.Rollback(t.Context())
					if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_xact_lock("+key+")"); err != nil {
						t.Fatal(err)
					}
					applied, changed := make(chan error, 1), make(chan error, 1)
					go func() {
						_, err := remake.Applier.ApplyDDL(t.Context(), stmts)
						applied <- err
					}()
					until(t, "SELECT FROM pg_locks WHERE locktype = 'advisory' AND objid = "+key+" AND NOT granted", applied)
					go func() {
						_, err := db.pool.Exec(t.Context(), "/* theirs */ "+tt.change)
						changed <- err
					}()
					until(t, "SELECT FROM pg_stat_activity WHERE query LIKE '/* theirs */ %' AND wait_event_type = 'Lock'", changed)
					if err := holder.Rollback(t.Context()); err != nil {
						t.Fatal(err)
					}
					applyErr, changeErr := <-applied, <-changed
					if applyErr != nil && !errors.Is(applyErr, engine.ErrViewsChanged) {
						t.Errorf("the remake: %v", applyErr)
					}
					if made := is(t, tt.made); made != (changeErr == nil) {
						t.Errorf("the other session was told %v, and its change is there: %v; the remake: %v", changeErr, made, applyErr)
					}
					setUp(t, db, tt.back)
				})
			}
		}
	})
}
