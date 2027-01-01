package oracle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

// TestLockedCommitEnds: a commit that waits for another session's row lock ends soon after its time does, whether the
// login may stop a statement or not, changes nothing then or when the lock is gone, and leaves a pool that works. The
// servers look for a break once in 1,000 waits, so go-ora's alone is never heard.
func TestLockedCommitEnds(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		for login, most := range map[string]time.Duration{"dbselect_admin": 5 * time.Second, "dbselect_plain": severAfter + 5*time.Second} {
			t.Run(login, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				owner := open(t, s)
				table := strings.ToUpper("locked_" + login)
				enginetest.Try(t, owner, "DROP TABLE "+table+" PURGE")
				enginetest.ExecCommitted(t, owner, "CREATE TABLE "+table+" (id NUMBER PRIMARY KEY, note VARCHAR2(20))",
					"INSERT INTO "+table+" VALUES (1, 'one')", "INSERT INTO "+table+" VALUES (2, 'two')",
					"GRANT SELECT, INSERT, UPDATE, DELETE ON "+table+" TO "+login)
				t.Cleanup(func() { enginetest.Exec(t, owner, "DROP TABLE "+table+" PURGE") })
				db := openAs(t, s, login, "")

				for name, c := range map[string]engine.Changes{
					"a row held": {Updates: []*dbselectv1.RowUpdate{
						dbselectv1.RowUpdate_builder{Key: key("2"), Changes: []*dbselectv1.CellChange{change("NOTE", cell("edited"))}}.Build(),
						dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{change("NOTE", cell("edited"))}}.Build(),
					}},
					"a key held": {Inserts: []*dbselectv1.NewRow{
						dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("ID", cell("3")), change("NOTE", cell("edited"))}}.Build(),
					}},
				} {
					holder, err := owner.db.BeginTx(ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = holder.Rollback() }()
					for _, held := range []string{"UPDATE " + table + " SET note = 'held' WHERE id = 1", "INSERT INTO " + table + " VALUES (3, 'held')"} {
						if _, err := holder.ExecContext(ctx, held); err != nil {
							t.Fatal(err)
						}
					}
					stmts, err := db.Plan(ctx, schema, table, c)
					if err != nil {
						t.Fatal(err)
					}
					for way, apply := range map[string]func(context.Context) error{
						"an edit": func(ctx context.Context) error {
							_, err := undo.Apply(ctx, db, schema, table, c, stmts, nil)
							return err
						},
						"a pool's": func(ctx context.Context) error { return db.Apply(ctx, stmts) },
					} {
						// A connection that is closed takes long to be: once each way will do.
						if login == "dbselect_plain" && (name == "a row held") != (way == "an edit") {
							continue
						}
						short, cancel := context.WithTimeout(ctx, time.Second)
						at := time.Now()
						err := apply(short)
						cancel()
						if took := time.Since(at); !errors.Is(err, context.DeadlineExceeded) || took > most {
							t.Errorf("%s that waits for %s ended after %s: %v", way, name, took.Round(time.Millisecond), err)
						}
					}
					if err := holder.Rollback(); err != nil {
						t.Fatal(err)
					}
				}
				// A session left waiting finds its client gone once it has the lock.
				time.Sleep(time.Second)
				for range 8 {
					if got := read(t, db, "SELECT LISTAGG(id || note, ' ') WITHIN GROUP (ORDER BY id) FROM "+schema+"."+table); got != "1one 2two" {
						t.Fatalf("the rows are %s", got)
					}
				}
				if err := commit(ctx, db, table, engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}}); err != nil {
					t.Errorf("a commit after the lock: %v", err)
				}
			})
		}
	})
}

// TestLockedConsoleKept: a query tab's statement that waits for a lock is cancelled where the login may, and the tab
// keeps its session and its transaction.
func TestLockedConsoleKept(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		ctx := t.Context()
		owner := open(t, s)
		enginetest.Try(t, owner, "DROP TABLE locked_tab PURGE")
		enginetest.ExecCommitted(t, owner, "CREATE TABLE locked_tab (id NUMBER PRIMARY KEY)", "INSERT INTO locked_tab VALUES (1)",
			"GRANT SELECT, INSERT, UPDATE, DELETE ON locked_tab TO dbselect_admin")
		t.Cleanup(func() { enginetest.Exec(t, owner, "DROP TABLE locked_tab PURGE") })
		holder, err := owner.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Rollback() }()
		if _, err := holder.ExecContext(ctx, "DELETE FROM locked_tab"); err != nil {
			t.Fatal(err)
		}
		console, err := openAs(t, s, "dbselect_admin", "").Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		run := func(ctx context.Context, sql string) events {
			var out events
			if err := console.Execute(ctx, engine.ExecParams{SQL: sql, MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
				out = append(out, e)
				return nil
			}); err != nil && ctx.Err() == nil {
				t.Fatal(err)
			}
			return out
		}
		if refused := run(ctx, "INSERT INTO "+schema+".locked_tab VALUES (2)").failed(); refused != nil {
			t.Fatal(refused)
		}
		for _, waits := range []string{"UPDATE " + schema + ".locked_tab SET id = 3 WHERE id = 1", "BEGIN DBMS_SESSION.SLEEP(30); END;"} {
			short, cancel := context.WithTimeout(ctx, time.Second)
			at := time.Now()
			run(short, waits)
			cancel()
			if took := time.Since(at); took > 5*time.Second {
				t.Errorf("%s was cancelled after %s", waits, took.Round(time.Millisecond))
			}
		}
		if got := run(ctx, "SELECT 'kept' FROM "+schema+".locked_tab WHERE id = 2"); got.failed() != nil || !strings.Contains(fmt.Sprint(got), "kept") {
			t.Errorf("the tab's own row is gone: %v", got)
		}
	})
}
