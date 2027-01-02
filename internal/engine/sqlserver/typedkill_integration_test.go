package sqlserver

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestTypedCommitKilled: the error of a session that SQL Server ends as a typed statement commits is never told as the
// database's answer, since the row may be there.
func TestTypedCommitKilled(t *testing.T) {
	const insert = "INSERT INTO typed_killed VALUES (%d)"
	ways := map[string]struct {
		scripts []string
		// cut is when the session is killed after the last script is sent, and within how long.
		cut, within time.Duration
		times       int
		// kept is one whose row is there before the kill.
		kept bool
	}{
		"COMMIT":                   {scripts: []string{"BEGIN TRANSACTION", insert, "COMMIT"}, within: 2 * time.Millisecond, times: 40},
		"a statement alone":        {scripts: []string{insert}, within: 2 * time.Millisecond, times: 40},
		"a batch past its commit":  {scripts: []string{"BEGIN TRAN; " + insert + "; COMMIT; WAITFOR DELAY '00:00:30'"}, cut: time.Second, times: 1, kept: true},
		"a batch past a statement": {scripts: []string{insert + "; WAITFOR DELAY '00:00:30'"}, cut: time.Second, times: 1, kept: true},
	}
	eachOwned(t, func(t *testing.T, _, raw string) {
		enginetest.Exec(t, openAs(t, raw, "dbselect"), "CREATE TABLE typed_killed (id INT PRIMARY KEY)")
		admin, err := sql.Open("sqlserver", enginetest.As(t, raw, "sa", "Dbselect-sa-1"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = admin.Close() }()
		// The commit waits for the log's disk, as a customer's does.
		if _, err := admin.ExecContext(t.Context(), "ALTER DATABASE CURRENT SET DELAYED_DURABILITY = DISABLED"); err != nil {
			t.Fatal(err)
		}
		db := openAs(t, raw, "dbselect")
		id := 0
		for name, way := range ways {
			t.Run(name, func(t *testing.T) {
				var heard, lost, unheard int
				for range way.times {
					id++
					console, err := db.Console(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					session := ""
					run := func(script string) (failed string) {
						t.Helper()
						err := console.Execute(t.Context(), engine.ExecParams{SQL: script, MaxRows: 1}, func(event *dbselectv1.ExecuteQueryResponse) error {
							if event.HasFailed() {
								failed = event.GetFailed().GetError().GetMessage()
							}
							for _, row := range event.GetRows().GetRows() {
								session = row.GetCells()[0].GetText()
							}
							return nil
						})
						if err != nil {
							t.Fatal(err)
						}
						return failed
					}
					if failed := run("SELECT @@SPID"); failed != "" || session == "" {
						t.Fatalf("the session's number is %q: %s", session, failed)
					}
					last := len(way.scripts) - 1
					for _, script := range way.scripts[:last] {
						if failed := run(strings.ReplaceAll(script, "%d", fmt.Sprint(id))); failed != "" {
							t.Fatal(failed)
						}
					}
					after := way.cut
					if way.within > 0 {
						after += rand.N(way.within)
					}
					killed := make(chan error, 1)
					time.AfterFunc(after, func() {
						_, err := admin.Exec("KILL " + session)
						killed <- err
					})
					failed := run(strings.ReplaceAll(way.scripts[last], "%d", fmt.Sprint(id)))
					if err := <-killed; err != nil {
						t.Fatal(err)
					}
					console.Close()
					// A row whose session is being taken back is waited for.
					var kept bool
					if err := admin.QueryRowContext(t.Context(), "SELECT CAST(COUNT(*) AS BIT) FROM typed_killed WHERE id = @p1", id).Scan(&kept); err != nil {
						t.Fatal(err)
					}
					switch {
					case failed == "":
						heard++
						if !kept {
							t.Errorf("%d was said to be kept, and is not there", id)
						}
					case strings.Contains(failed, engine.ErrCommitUnheard.Error()):
						if unheard++; kept {
							lost++
						}
					default:
						t.Errorf("%d is there, %t, and its run says %q", id, kept, failed)
					}
					if way.kept && !kept {
						t.Errorf("%d was not kept before the kill", id)
					}
				}
				t.Logf("%d kept, %d unknown, %d of them there", heard, unheard, lost)
				if unheard == 0 && !t.Failed() {
					t.Error("no session was ended in time")
				}
			})
		}
	})
}
