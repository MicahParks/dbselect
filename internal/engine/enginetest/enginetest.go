// Package enginetest holds what every engine's suite runs alike against its own database.
package enginetest

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// EveryVersion skips a test of a version between the newest and the oldest, unless every version is asked for, as
// `just test-all` does: for a test that waits for the clock or the disk, and that a version between seldom changes.
func EveryVersion(t *testing.T) {
	t.Helper()
	if os.Getenv("DBSELECT_TEST_EVERY_VERSION") == "" {
		t.Skip("DBSELECT_TEST_EVERY_VERSION is not set")
	}
}

// Consoles is a database for the console suite.
type Consoles struct {
	DB engine.DB
	// Schema and Name are a table of one text column, v, which the suite writes rows of its own to. Table is the
	// two quoted, as the engine's SQL names it.
	Schema, Name, Table string
	// Begin is the statement that begins a transaction: BEGIN where empty.
	Begin string
	// Sleep is a statement that runs for seconds.
	Sleep string
	// Cancelled is the transaction a cancelled statement leaves: failed on PostgreSQL, open on the others.
	Cancelled dbselectv1.TransactionState
	// CancelLoses is a database that ends the console with the statement it cancels, and its transaction with it.
	CancelLoses bool
	// ReadsWait is an engine whose read of a row another transaction has written waits for that transaction to
	// end, CockroachDB's serializable read: the suite sees the read wait where the others see no row.
	ReadsWait bool
	// Many is a statement that only reads, of more rows than a run of the suite keeps.
	Many Reads
	// Returning is a statement that writes ten rows to the table, each v = 'console', and returns them: empty
	// where the engine's writes return no rows.
	Returning string
}

// Reads is a statement that only reads.
type Reads struct {
	SQL string
	// Rows is how many rows it returns: more than kept.
	Rows uint64
}

// kept is how many rows of a statement a run of the suite keeps.
const kept = 3

const (
	none   = dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	open   = dbselectv1.TransactionState_TRANSACTION_STATE_OPEN
	failed = dbselectv1.TransactionState_TRANSACTION_STATE_FAILED
)

// Declares checks that each engine the driver opens declares every capability once, and full or partial exactly
// where db implements it. db is a nil pointer of the engine's DB type: no database is needed.
func Declares(t *testing.T, driver engine.Driver, db engine.DB) {
	traits := driver.Traits()
	if len(traits) == 0 {
		t.Fatal("the driver declares no engine")
	}
	for _, tr := range traits {
		if err := engine.CheckDeclaration(tr, db); err != nil {
			t.Error(err)
		}
	}
}

// Holds checks an open database against its engine's declaration: on MySQL's driver, MariaDB's own.
func Holds(t *testing.T, driver engine.Driver, db engine.DB) {
	t.Helper()
	for _, tr := range driver.Traits() {
		if tr.Engine == db.Info().Engine {
			if err := engine.CheckDeclaration(tr, db); err != nil {
				t.Error(err)
			}
			return
		}
	}
	t.Errorf("the driver declares no %s", db.Info().Engine)
}

// txConsole is the console of a Transactional engine.
type txConsole interface {
	engine.Console
	engine.Transactor
}

// Stops checks that a console's statement that only reads ends at the rows its run keeps, its count capped
// there, that it counts every row for a run that asks, and that the console runs on after either.
func Stops(t *testing.T, db engine.DB, many Reads) {
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	tests := []struct {
		name     string
		countAll bool
	}{
		{name: "stopped"},
		{name: "counted", countAll: true},
		{name: "stopped again"},
	}
	for _, tt := range tests {
		rows, done := statement(t, console, engine.ExecParams{SQL: many.SQL, MaxRows: kept, CountAll: tt.countAll})
		if console.Lost() {
			t.Fatalf("%s: the console lost its connection", tt.name)
		}
		count, tagged := uint64(kept), false
		if tt.countAll {
			count, tagged = many.Rows, true
		}
		if rows != kept || done.GetRowCount() != count || !done.GetTruncated() || done.GetRowCountCapped() == tt.countAll || (done.GetCommandTag() != "") != tagged {
			t.Errorf("%s: %d rows, done = %v", tt.name, rows, done)
		}
	}
}

// statement runs one statement on the console and returns how many rows it sent and how the statement ended. A
// statement the database refuses fails the test.
func statement(t *testing.T, console engine.Console, p engine.ExecParams) (rows int, done *dbselectv1.StatementDone) {
	t.Helper()
	err := console.Execute(t.Context(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasFailed():
			t.Fatalf("%s: %v", p.SQL, e.GetFailed().GetError())
		case e.HasRows():
			rows += len(e.GetRows().GetRows())
		case e.HasDone():
			done = e.GetDone()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if done == nil {
		t.Fatalf("%s: the statement did not end", p.SQL)
	}
	return rows, done
}

// Console checks that a console's read ends at the rows its run keeps, that it holds a transaction exactly where
// its engine is Transactional, keeps what a run leaves open for its next run and for no other connection, ends
// its transaction by commit, rollback, and close, and survives a cancelled statement and a read that ended early.
func Console(t *testing.T, c Consoles) {
	ctx := t.Context()
	table := c.Table
	probe, err := c.DB.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, holds := probe.(engine.Transactor)
	probe.Close()
	if _, declared := c.DB.(engine.Transactional); holds != declared {
		t.Fatalf("the engine is Transactional: %v; its console is a Transactor: %v", declared, holds)
	}
	t.Run("a read ends at the rows its run keeps", func(t *testing.T) {
		Stops(t, c.DB, c.Many)
	})
	if !holds {
		t.Skip("the engine holds no transaction")
	}
	count := func(t *testing.T) uint64 {
		t.Helper()
		n, err := c.DB.Count(ctx, c.Schema, c.Name, nil, "v = 'console'")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	t.Cleanup(func() {
		_ = engine.Run(context.Background(), c.DB, engine.ExecParams{SQL: "DELETE FROM " + table + " WHERE v = 'console'", MaxRows: 1}, discard)
	})
	// begun is a console with a transaction holding one row of the suite's.
	begun := func(t *testing.T) txConsole {
		t.Helper()
		opened, err := c.DB.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(opened.Close)
		console := opened.(txConsole)
		begin := c.Begin
		if begin == "" {
			begin = "BEGIN"
		}
		if done := Run(t, console, begin); done.GetTransaction() != open {
			t.Fatalf("after BEGIN: %v", done)
		}
		if done := Run(t, console, "INSERT INTO "+table+" (v) VALUES ('console')"); done.GetTransaction() != open {
			t.Fatalf("after INSERT: %v", done)
		}
		if c.ReadsWait {
			waiting, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
			if n, err := c.DB.Count(waiting, c.Schema, c.Name, nil, "v = 'console'"); waiting.Err() == nil {
				t.Fatalf("another connection's read did not wait: %d rows, %v", n, err)
			}
		} else if n := count(t); n != 0 {
			t.Fatalf("another connection sees %d uncommitted rows", n)
		}
		return console
	}

	t.Run("commit keeps the transaction's rows", func(t *testing.T) {
		console := begun(t)
		if err := console.Commit(ctx); err != nil || console.Transaction() != none {
			t.Fatalf("commit: %v, %s", err, console.Transaction())
		}
		if n := count(t); n != 1 {
			t.Errorf("%d rows after the commit", n)
		}
		// A console may hold what it writes until Commit, as Oracle's does.
		Run(t, console, "DELETE FROM "+table+" WHERE v = 'console'")
		if err := console.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("rollback keeps none", func(t *testing.T) {
		console := begun(t)
		if err := console.Rollback(ctx); err != nil || console.Transaction() != none {
			t.Fatalf("rollback: %v, %s", err, console.Transaction())
		}
		if n := count(t); n != 0 {
			t.Errorf("%d rows after the rollback", n)
		}
	})

	t.Run("close keeps none", func(t *testing.T) {
		console := begun(t)
		console.Close()
		if n := count(t); n != 0 {
			t.Errorf("%d rows after the close", n)
		}
		if err := engine.Run(ctx, c.DB, engine.ExecParams{SQL: "INSERT INTO " + table + " (v) VALUES ('console')", MaxRows: 1}, discard); err != nil || count(t) != 1 {
			t.Errorf("a write after the close: %v", err)
		}
		_ = engine.Run(ctx, c.DB, engine.ExecParams{SQL: "DELETE FROM " + table + " WHERE v = 'console'", MaxRows: 1}, discard)
	})

	t.Run("a cancelled statement keeps the connection and its transaction", func(t *testing.T) {
		console := begun(t)
		done := make(chan error, 1)
		go func() {
			done <- console.Execute(ctx, engine.ExecParams{QueryID: "console", SQL: c.Sleep, MaxRows: 1}, discard)
		}()
		deadline := time.Now().Add(5 * time.Second)
		for !c.DB.Cancel("console") {
			if time.Now().After(deadline) {
				t.Fatal("the statement never ran")
			}
			time.Sleep(10 * time.Millisecond)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the cancel did not stop the statement")
		}
		if c.CancelLoses {
			if !console.Lost() || console.Transaction() != none {
				t.Fatalf("lost = %v, transaction = %s", console.Lost(), console.Transaction())
			}
			if n := count(t); n != 0 {
				t.Errorf("%d rows after the session ended", n)
			}
			return
		}
		if console.Lost() || console.Transaction() != c.Cancelled {
			t.Fatalf("lost = %v, transaction = %s, want %s", console.Lost(), console.Transaction(), c.Cancelled)
		}
		if c.Cancelled == failed {
			if err := console.Commit(ctx); !errors.Is(err, engine.ErrTransactionFailed) {
				t.Errorf("commit of a failed transaction: %v", err)
			}
		}
		if err := console.Rollback(ctx); err != nil || console.Transaction() != none {
			t.Fatalf("rollback: %v, %s", err, console.Transaction())
		}
		if n := count(t); n != 0 {
			t.Errorf("%d rows after the rollback", n)
		}
	})

	// committed ends the console's transaction and checks the rows it kept, which it then deletes.
	committed := func(t *testing.T, console txConsole, want uint64) {
		t.Helper()
		if console.Lost() || console.Transaction() != open {
			t.Fatalf("lost = %v, transaction = %s", console.Lost(), console.Transaction())
		}
		if err := console.Commit(ctx); err != nil || console.Transaction() != none {
			t.Fatalf("commit: %v, %s", err, console.Transaction())
		}
		if n := count(t); n != want {
			t.Errorf("%d rows after the commit, want %d", n, want)
		}
		Run(t, console, "DELETE FROM "+table+" WHERE v = 'console'")
		if err := console.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a read that ended at the rows its run keeps leaves its transaction to commit", func(t *testing.T) {
		console := begun(t)
		if rows, done := statement(t, console, engine.ExecParams{SQL: c.Many.SQL, MaxRows: kept}); rows != kept || done.GetRowCount() != kept || !done.GetRowCountCapped() {
			t.Fatalf("%d rows, done = %v", rows, done)
		}
		committed(t, console, 1)
	})

	t.Run("a write that returns more rows than its run keeps runs to its end", func(t *testing.T) {
		if c.Returning == "" {
			t.Skip("the engine's writes return no rows")
		}
		console := begun(t)
		if rows, done := statement(t, console, engine.ExecParams{SQL: c.Returning, MaxRows: kept}); rows != kept || done.GetRowCount() != 10 || !done.GetTruncated() || done.GetRowCountCapped() {
			t.Fatalf("%d rows, done = %v", rows, done)
		}
		committed(t, console, 11)
	})

	t.Run("commit and rollback with no transaction do nothing", func(t *testing.T) {
		opened, err := c.DB.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		console := opened.(txConsole)
		if err := console.Commit(ctx); err != nil {
			t.Error(err)
		}
		if err := console.Rollback(ctx); err != nil {
			t.Error(err)
		}
	})
}

func discard(*dbselectv1.ExecuteQueryResponse) error {
	return nil
}

// Run runs sql on the console and returns how its run finished. A statement the database refuses fails the test.
func Run(t *testing.T, console engine.Console, sql string) *dbselectv1.QueryDone {
	t.Helper()
	var finished *dbselectv1.QueryDone
	err := console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 100}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			t.Errorf("%s: %v", sql, e.GetFailed().GetError())
		}
		if e.HasFinished() {
			finished = e.GetFinished()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return finished
}
