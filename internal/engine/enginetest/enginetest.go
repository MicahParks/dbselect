// Package enginetest holds what every engine's suite runs alike against its own database.
package enginetest

import (
	"context"
	"errors"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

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
	// ReadsWait is an engine whose read of a row another transaction has written waits for that transaction to
	// end, CockroachDB's serializable read: the suite sees the read wait where the others see no row.
	ReadsWait bool
}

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

// Console checks that a console holds a transaction exactly where its engine is Transactional, keeps what a run
// leaves open for its next run and for no other connection, ends its transaction by commit, rollback, and close,
// and survives a cancelled statement.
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
