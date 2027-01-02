package mysql

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLateCancel cancels a statement that the server has not got yet.
func TestLateCancel(t *testing.T) {
	for name, env := range map[string]string{"mysql": "DBSELECT_TEST_MYSQL_URL", "mariadb": "DBSELECT_TEST_MARIADB_URL"} {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skip(env + " is not set")
			}
			// Over TLS the proxy can't tell the statement. A SLEEP alone answers 1 when it is killed, and no error.
			const statement = "SELECT 1 AS late_select FROM DUAL WHERE SLEEP(30)"
			enginetest.LateCancel{URL: raw + "?tls=disabled", SQL: statement, Marker: "late_select", Open: func(t *testing.T, raw string) engine.DB {
				t.Helper()
				db, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 4, ConnectTimeout: 10 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(db.Close)
				return db
			}}.Run(t)
		})
	}
}

// TestCancelSparesNext cancels a statement as it ends, and while only its rows are still open: the kills find the
// connection idle, and none may stop its next statement.
func TestCancelSparesNext(t *testing.T) {
	for name, env := range map[string]string{"mysql": "DBSELECT_TEST_MYSQL_URL", "mariadb": "DBSELECT_TEST_MARIADB_URL"} {
		t.Run(name, func(t *testing.T) {
			conn, err := open(t, env, false).db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			next := func(after string) {
				t.Helper()
				// SLEEP answers 1 when it is stopped.
				var stopped int
				if err := conn.QueryRowContext(t.Context(), "SELECT SLEEP(0.01)").Scan(&stopped); err != nil || stopped != 0 {
					t.Fatalf("the statement after %s: stopped %d, %v", after, stopped, err)
				}
			}
			for i := range 100 {
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(15+i%10)*time.Millisecond)
				var stopped int
				_ = conn.QueryRowContext(ctx, "SELECT SLEEP(0.02)").Scan(&stopped)
				cancel()
				next("one cancelled as it ended")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rows, err := conn.QueryContext(ctx, "SELECT 1")
			if err != nil {
				t.Fatal(err)
			}
			cancel()
			time.Sleep(400 * time.Millisecond)
			_ = rows.Close()
			next("one whose rows were open")
		})
	}
}
