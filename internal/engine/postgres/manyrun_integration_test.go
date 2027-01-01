package postgres

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/manyrun"
)

func TestRunOnMany(t *testing.T) { eachServer(t, testRunOnMany) }

func testRunOnMany(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("a pooler lists the databases it reaches, and the server's own run makes them")
	}
	admin := enginetest.OpenURL(t, Driver{}, url)
	enginetest.RunsOnMany(t, enginetest.Fleet{
		Driver: Driver{},
		Make: func(t *testing.T, n int, statements ...string) engine.Params {
			name := "dbselect_many_" + strconv.Itoa(n)
			drop := "DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"
			enginetest.Exec(t, admin, drop, "CREATE DATABASE "+name)
			t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
			made := enginetest.Database(t, url, name)
			db := enginetest.OpenURL(t, Driver{}, made)
			enginetest.Exec(t, db, statements...)
			db.Close()
			return engine.Params{URL: made}
		},
		Refused: enginetest.SignedOut(t),
		Down:    enginetest.Unreachable(t),
		Beside:  "dbselect_many_1",
		Bump:    "CREATE FUNCTION bump() RETURNS int LANGUAGE sql AS $$ INSERT INTO accounts VALUES (9, 'f') RETURNING 1 $$",
		Call:    "SELECT bump()",
		Writes:  []string{"COPY accounts TO PROGRAM 'true'", "DO $$ BEGIN END $$", "VACUUM", "SELECT 1; DELETE FROM accounts", "NOTIFY x"},
	})
}

// TestRunOnTwoHundred counts, on the server itself, the connections of a run on two hundred databases: never more
// than a server's few while it runs, and none once it has returned, whether it ended, was cancelled, or lost its
// window.
func TestRunOnTwoHundred(t *testing.T) {
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("DBSELECT_TEST_DATABASE_URL is not set")
	}
	const databases, application = 200, "dbselect/two-hundred"
	admin := enginetest.OpenURL(t, Driver{}, url)
	enginetest.Exec(t, admin, "DROP DATABASE IF EXISTS dbselect_two_hundred WITH (FORCE)", "CREATE DATABASE dbselect_two_hundred")
	model := enginetest.OpenURL(t, Driver{}, enginetest.Database(t, url, "dbselect_two_hundred"))
	enginetest.Exec(t, model, "CREATE TABLE accounts AS SELECT i AS id, repeat('x', 1000) AS note FROM generate_series(1, 100) i")
	model.Close()
	t.Cleanup(func() { enginetest.Exec(t, admin, "DROP DATABASE dbselect_two_hundred WITH (FORCE)") })
	targets := make([]manyrun.Target, databases)
	for i := range targets {
		name := "dbselect_two_hundred_" + strconv.Itoa(i)
		drop := "DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"
		enginetest.Exec(t, admin, drop, "CREATE DATABASE "+name+" TEMPLATE dbselect_two_hundred STRATEGY wal_log")
		t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
		targets[i] = manyrun.Target{
			Server:   "one",
			Describe: Driver{}.Describe,
			Open: func(ctx context.Context) (engine.DB, error) {
				return Driver{}.Open(ctx, engine.Params{
					URL: enginetest.Database(t, url, name), OneConnection: true, PoolSize: 1, ConnectTimeout: 10 * time.Second, ApplicationName: application,
				})
			},
		}
	}
	watcher, err := admin.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	held := func() int {
		n, err := strconv.Atoi(enginetest.Value(t, watcher, "SELECT count(*) FROM pg_stat_activity WHERE application_name = '"+application+"'"))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	run := func(ctx context.Context, sql string, send func(*dbselectv1.RunOnManyResponse) error) (most int, heap uint64, err error) {
		r := manyrun.Run{
			Gate: &manyrun.Gate{}, Engine: dbselectv1.Engine_ENGINE_POSTGRESQL, SQL: sql, Targets: targets,
			MaxRows: 10000, MaxBytes: manyrun.MaxBytes, ConnectTimeout: 10 * time.Second, Send: send,
		}
		ended := make(chan error, 1)
		go func() { ended <- r.Do(ctx) }()
		for {
			select {
			case err := <-ended:
				return most, heap, err
			default:
				var mem runtime.MemStats
				runtime.ReadMemStats(&mem)
				most, heap = max(most, held()), max(heap, mem.HeapAlloc)
			}
		}
	}
	lost := errors.New("the window is lost")
	for name, tc := range map[string]struct {
		sql   string
		after int
		stop  func(cancel func()) error
		want  error
		rows  int
	}{
		"to its end":  {sql: "SELECT * FROM accounts", rows: databases * 50},
		"cancelled":   {sql: "SELECT * FROM accounts, pg_sleep(0.2)", after: 20, stop: func(cancel func()) error { cancel(); return nil }, want: context.Canceled},
		"its window":  {sql: "SELECT * FROM accounts, pg_sleep(0.2)", after: 20, stop: func(func()) error { return lost }, want: lost},
		"at its open": {sql: "SELECT pg_sleep(600)", after: 1, stop: func(cancel func()) error { cancel(); return nil }, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ran, rows := 0, 0
			start := time.Now()
			most, heap, err := run(ctx, tc.sql, func(e *dbselectv1.RunOnManyResponse) error {
				rows += len(e.GetRows().GetRows())
				if e.HasRunning() {
					if ran++; ran == tc.after {
						return tc.stop(cancel)
					}
				}
				return nil
			})
			left := held()
			t.Logf("%d databases, %d rows, %d connections at most, %d left, heap %d MB, %s", ran, rows, most, left, heap>>20, time.Since(start).Round(time.Millisecond))
			// One stopped at the first database's open may end before a connection is seen.
			unseen := most == 0 && tc.after != 1
			if !errors.Is(err, tc.want) || unseen || most > manyrun.PerServer || left != 0 {
				t.Errorf("%d connections at most and %d left: %v", most, left, err)
			}
			if tc.rows != 0 && rows != tc.rows {
				t.Errorf("%d rows, want %d", rows, tc.rows)
			}
		})
	}
}
