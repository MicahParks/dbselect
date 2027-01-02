package sqlite

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// A statement that commits waits for rows that another connection reads, and is canceled, or loses its server, there.
func TestTypedCommitHeard(t *testing.T) {
	shellHere(t)
	ways := map[string][]string{
		"COMMIT":                {"BEGIN", "INSERT INTO t VALUES ('kept')", "COMMIT"},
		"END":                   {"BEGIN; INSERT INTO t VALUES ('kept')", "END TRANSACTION"},
		"a savepoint's release": {"SAVEPOINT s; INSERT INTO t VALUES ('kept')", "RELEASE s"},
		"a statement alone":     {"INSERT INTO t VALUES ('kept')"},
		"one that returns":      {"INSERT INTO t VALUES ('kept') RETURNING v"},
	}
	for name, scripts := range ways {
		for where, far := range map[string]bool{"here": false, "on a server": true} {
			for what, killed := range map[string]bool{"canceled": false, "whose connection is lost": true} {
				if killed && !far {
					continue
				}
				t.Run(name+" "+where+", "+what, func(t *testing.T) {
					t.Parallel()
					near, file := made(t, []string{"CREATE TABLE t (v)", "CREATE TABLE read AS SELECT 1 AS v UNION ALL SELECT 2"})
					db, kill := near, func() {}
					if far {
						db, kill = typedFar(t, file)
					}
					console, err := db.Console(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					defer console.Close()
					for _, sql := range scripts[:len(scripts)-1] {
						if got := runOn(t, console, engine.ExecParams{SQL: sql, MaxRows: 1}); got.failure() != nil {
							t.Fatal(got.failure())
						}
					}
					reading, err := openHere(t, file).db.QueryContext(t.Context(), "SELECT v FROM read")
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = reading.Close() }()
					if !reading.Next() {
						t.Fatal(reading.Err())
					}
					done := make(chan events, 1)
					go func() {
						done <- runOn(t, console, engine.ExecParams{QueryID: "typed", SQL: scripts[len(scripts)-1], MaxRows: 1})
					}()
					for {
						if _, err := os.Stat(file + "-journal"); err == nil {
							break
						}
						time.Sleep(time.Millisecond)
					}
					time.Sleep(busyFor / 10)
					if killed {
						kill()
						if got := (<-done).failure().GetMessage(); !strings.Contains(got, engine.ErrCommitUnheard.Error()) {
							t.Errorf("one without an answer: %q", got)
						}
						if !console.(engine.CommitTeller).RunCommits().Unheard {
							t.Error("the console does not tell it")
						}
						return
					}
					if !db.Cancel("typed") {
						t.Error("nothing was canceled")
					}
					time.Sleep(busyFor / 10)
					_ = reading.Close()
					got := <-done
					rows, err := near.Count(t.Context(), Schema, "t", nil, "")
					if err != nil {
						t.Fatal(err)
					}
					// One that commits by itself may be stopped, and says so where it was. A sqlite3 that is stopped ends, and
					// may have committed before it did.
					failed := got.failure()
					unheard := far && strings.Contains(failed.GetMessage(), engine.ErrCommitUnheard.Error())
					if (failed == nil) != (rows == 1) && !unheard || failed != nil && (name == "COMMIT" || name == "END") {
						t.Errorf("%d rows were kept, and it says %v", rows, failed)
					}
				})
			}
		}
	}
}

// typedFar is file opened as one on a server, and what kills the sqlite3 that reads it.
func typedFar(t *testing.T, file string) (*DB, func()) {
	t.Helper()
	start, last := startHere(t, shellHere(t), "/bin/sh"), (*here)(nil)
	db, err := openFar(t.Context(), engine.Params{File: file}, file, func(ctx context.Context, command string) (process, error) {
		p, err := start(ctx, command)
		if err == nil && command == shellCommand {
			last = p.(*here)
		}
		return p, err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db, func() {
		last.Signal(t.Context(), "KILL", last.cmd.Process.Pid)
		<-last.Exited()
	}
}

func TestCommitsIn(t *testing.T) {
	for query, want := range map[string][2]engine.Commits{
		// Out of a transaction, and in one.
		"COMMIT":                     {engine.CommitsNothing, engine.IsCommit},
		"end transaction":            {engine.CommitsNothing, engine.IsCommit},
		"RELEASE s":                  {engine.CommitsNothing, engine.CommitsItself},
		"INSERT INTO t VALUES (1)":   {engine.CommitsItself, engine.CommitsNothing},
		"/* c */ CREATE TABLE u (v)": {engine.CommitsItself, engine.CommitsNothing},
		"SELECT 'COMMIT'":            {engine.CommitsNothing, engine.CommitsNothing},
		"ROLLBACK":                   {engine.CommitsNothing, engine.CommitsNothing},
		"-- a comment":               {engine.CommitsNothing, engine.CommitsNothing},
	} {
		for i, open := range []bool{false, true} {
			if got := commitsIn(query, sqlsplit.SQLite, open); got != want[i] {
				t.Errorf("%s, open %t: %d, want %d", query, open, got, want[i])
			}
		}
	}
}

func TestCountedWrite(t *testing.T) {
	db, _ := made(t, []string{"CREATE TABLE t AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000) SELECT i, hex(zeroblob(500)) AS v FROM n"})
	enginetest.CountedWrite(t, db, "DELETE FROM t RETURNING *", "SELECT i FROM t", 20000)
}
