package mysql

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// eventServer is a server whose scheduler runs, with an empty schema for events.
func eventServer(t *testing.T, name, schema string) (db *DB, mariadb bool) {
	t.Helper()
	server := servers[name]
	server.ends(t)
	raw := os.Getenv(server.env)
	if raw == "" {
		t.Skipf("%s is not set", server.env)
	}
	opened, err := Driver{}.Open(t.Context(), engine.Params{URL: enginetest.As(t, raw, "root", "dbselect"), PoolSize: 6, ConnectTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.Close)
	db = serverOf(t, opened)
	var state string
	if err := db.db.QueryRowContext(t.Context(), "SELECT @@GLOBAL.event_scheduler").Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ON" {
		t.Skip("the event scheduler is off")
	}
	enginetest.Exec(t, db, "DROP DATABASE IF EXISTS "+schema, "CREATE DATABASE "+schema)
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP DATABASE "+schema) })
	return db, server.want == dbselectv1.Engine_ENGINE_MARIADB
}

// TestEventDisabledAsItStarts holds the scheduler between taking an event up and writing its state, for longer than
// the disable takes. It stops every write on the server for a second, so it is not parallel.
func TestEventDisabledAsItStarts(t *testing.T) {
	const schema = "dbselect_jobs_held"
	for name := range servers {
		t.Run(name, func(t *testing.T) {
			db, mariadb := eventServer(t, name, schema)
			enginetest.Exec(t, db, "CREATE EVENT "+schema+".nightly ON SCHEDULE EVERY 1 DAY STARTS CURRENT_TIMESTAMP + INTERVAL 3 SECOND DO DO 0")
			key := dbselectv1.ServerJobKey_builder{Schema: new(schema), Name: new("nightly")}.Build()
			session := func(statements ...string) *sql.Conn {
				conn, err := db.db.Conn(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { conn.Close() })
				onConn(t, conn, statements...)
				return conn
			}
			waiting := func(what, where string) {
				t.Helper()
				for range 400 {
					var n int
					if err := db.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE STATE LIKE 'Waiting for%lock' AND "+where).Scan(&n); err != nil {
						t.Fatal(err)
					}
					if n > 0 {
						return
					}
					time.Sleep(25 * time.Millisecond)
				}
				t.Fatalf("%s never waited", what)
			}

			// The disable waits for first, every write but its own then waits for second, the scheduler's too.
			hold, release := []string{"START TRANSACTION", "SHOW CREATE EVENT " + schema + ".nightly"}, "ROLLBACK"
			if mariadb {
				hold, release = []string{"LOCK TABLES mysql.event READ"}, "UNLOCK TABLES"
			}
			first := session(hold...)
			type result struct {
				said string
				err  error
			}
			disabled := make(chan result, 1)
			go func() {
				said, err := db.SetJobEnabled(t.Context(), key, false)
				disabled <- result{said, err}
			}()
			waiting("the disable", "INFO LIKE 'ALTER DEFINER%"+schema+"%'")
			second := session("SET lock_wait_timeout = 10")
			locked := make(chan error, 1)
			go func() {
				_, err := second.ExecContext(t.Context(), "FLUSH TABLES WITH READ LOCK")
				locked <- err
			}()
			waiting("the global lock", "INFO LIKE 'FLUSH TABLES%'")
			waiting("the scheduler", "USER = 'event_scheduler'")
			onConn(t, first, release)
			if err := <-locked; err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			onConn(t, second, "UNLOCK TABLES")
			if got := <-disabled; got.err != nil || got.said != "" {
				t.Errorf("the disable said %q, %v", got.said, got.err)
			}
			for range 200 {
				var status string
				var ran sql.NullString
				if err := db.db.QueryRowContext(t.Context(), "SELECT STATUS, LAST_EXECUTED FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?", schema).Scan(&status, &ran); err != nil {
					t.Fatal(err)
				}
				if ran.Valid {
					if status != "DISABLED" {
						t.Errorf("the event was disabled and is %s", status)
					}
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
			t.Error("the scheduler did not take the event up")
		})
	}
}

// TestEventDisableEnds disables events that the scheduler did not take up: it says nothing and does not wait.
func TestEventDisableEnds(t *testing.T) {
	const schema = "dbselect_jobs_idle"
	t.Parallel()
	for name := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, _ := eventServer(t, name, schema)
			enginetest.Exec(t, db, "CREATE EVENT "+schema+".daily ON SCHEDULE EVERY 1 DAY STARTS '2020-01-01 00:00:00' DO DO 0",
				"CREATE EVENT "+schema+".once ON SCHEDULE AT '2037-05-06 07:08:09' DO DO 0")
			time.Sleep(eventPatience + time.Second)
			for _, event := range []string{"daily", "once"} {
				began := time.Now()
				said, err := db.SetJobEnabled(t.Context(), dbselectv1.ServerJobKey_builder{Schema: new(schema), Name: new(event)}.Build(), false)
				if took := time.Since(began); err != nil || said != "" || took > eventPatience/2 {
					t.Errorf("the disable of %s took %s and said %q, %v", event, took, said, err)
				}
			}
		})
	}
}

// TestEventKeepsItsCharset turns an event made by a latin1 client on and off, and its text is still read as latin1.
func TestEventKeepsItsCharset(t *testing.T) {
	const schema = "dbselect_jobs_latin"
	t.Parallel()
	for name := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, _ := eventServer(t, name, schema)
			conn, err := db.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			onConn(t, conn, "CREATE TABLE "+schema+".said (s VARCHAR(20) CHARACTER SET utf8mb4)", "SET character_set_client = latin1, collation_connection = latin1_german1_ci",
				"CREATE EVENT "+schema+".`\xe9t\xe9` ON SCHEDULE EVERY 1 SECOND DISABLE DO INSERT INTO "+schema+".said VALUES ('caf\xe9')",
				"SET character_set_client = utf8mb4, collation_connection = utf8mb4_general_ci")
			before := describedIn(t, db, schema)
			set := func(enabled bool) {
				t.Helper()
				if _, err := db.SetJobEnabled(t.Context(), dbselectv1.ServerJobKey_builder{Schema: new(schema), Name: new("été")}.Build(), enabled); err != nil {
					t.Fatalf("enabled %v: %v", enabled, err)
				}
				if after := describedIn(t, db, schema); !slices.Equal(after, before) {
					t.Errorf("enabled %v changed\n%q\nto\n%q", enabled, before, after)
				}
			}
			set(true)
			var said sql.NullString
			for range 400 {
				if err := conn.QueryRowContext(t.Context(), "SELECT GROUP_CONCAT(DISTINCT s) FROM "+schema+".said").Scan(&said); err != nil {
					t.Fatal(err)
				}
				if said.Valid {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if said.String != "café" {
				t.Errorf("the event wrote %q", said.String)
			}
			set(false)
		})
	}
}

func onConn(t *testing.T, conn *sql.Conn, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := conn.ExecContext(context.WithoutCancel(t.Context()), statement); err != nil {
			t.Fatalf("%s: %v", strings.ToValidUTF8(statement, "?"), err)
		}
	}
}
