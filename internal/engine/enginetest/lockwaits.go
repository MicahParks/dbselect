package enginetest

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Chain is an engine's lock chain for LockWaits: a table of one row, and the statements that lock it.
type Chain struct {
	// DB lists the sessions and opens the chain's consoles, as a login that may read the server's lock waits.
	DB engine.DB
	// Other opens the waiting update's console where it is another node of DB's cluster; nil is DB.
	Other engine.DB
	// Make makes the table with its one row, committed, and Drop removes it.
	Make, Drop []string
	// Begin opens a console's transaction; empty where a statement opens one.
	Begin string
	// ID is a query of one cell: the session's own id, as BackendActivity's pid or query_id lists it.
	ID string
	// Update changes the row, so it holds the row's lock until its transaction ends, and waits for another's.
	Update string
	// Alter is a schema change of the table, its last statement the one that waits behind the sessions using
	// the table; empty where the engine ties no such wait to a holder.
	Alter []string
	// Every reports an engine that lists every session a schema change waits behind, not one of them.
	Every bool
}

// LockWaits holds a row's lock in one console's open transaction, has a second's update wait for it, and a third's
// schema change wait behind both, and checks that the listing ties each waiter to the sessions it waits for.
func LockWaits(t *testing.T, c Chain) {
	t.Helper()
	ctx := t.Context()
	lister, ok := c.DB.(engine.ActivityLister)
	if _, waits := c.DB.(engine.LockWaitLister); !ok || !waits {
		t.Fatal("the database lists no lock waits")
	}
	Try(t, c.DB, c.Drop...)
	ExecCommitted(t, c.DB, c.Make...)
	t.Cleanup(func() { Try(t, c.DB, c.Drop...) })

	session := func(db engine.DB) (engine.Console, string) {
		t.Helper()
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(console.Close)
		// A pooler lends a transaction one server connection, so the id is read inside it.
		if c.Begin != "" {
			Run(t, console, c.Begin)
		}
		id := Value(t, console, c.ID)
		if id == "" {
			t.Fatalf("%s: no session id", c.ID)
		}
		return console, id
	}
	// waiting runs statements on a console, the last of which waits, and reports when it returned.
	waiting := func(console engine.Console, statements ...string) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, statement := range statements {
				_ = console.Execute(context.WithoutCancel(ctx), engine.ExecParams{SQL: statement, MaxRows: 1}, discard)
			}
		}()
		return done
	}
	// listed polls the listing until the session waits for what want accepts, and fails the test with what it
	// last waited for.
	listed := func(who, id string, want func([]string) bool) {
		t.Helper()
		var got []string
		// MariaDB reads its lock waits anew only once nobody has read them for 100 ms.
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
			activity, err := lister.Activity(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got = nil
			for _, b := range activity.Backends {
				switch id {
				case strconv.FormatInt(b.GetPid(), 10):
					for _, holder := range b.GetBlockedBy() {
						got = append(got, strconv.FormatInt(holder, 10))
					}
				case b.GetQueryId():
					got = b.GetBlockedByQueryIds()
				}
			}
			if want(got) {
				return
			}
		}
		t.Errorf("%s, session %s, waits for %v", who, id, got)
	}

	other := c.Other
	if other == nil {
		other = c.DB
	}
	holder, a := session(c.DB)
	waiter, b := session(other)
	Run(t, holder, c.Update)
	rollback := func(console engine.Console) {
		if tx, ok := console.(engine.Transactor); ok {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}
	updated := waiting(waiter, c.Update)
	var altered <-chan struct{}
	defer func() {
		rollback(holder)
		<-updated
		rollback(waiter)
		if altered != nil {
			<-altered
		}
	}()

	listed("the waiting update", b, func(got []string) bool { return slices.Equal(got, []string{a}) })
	listed("the holder", a, func(got []string) bool { return len(got) == 0 })
	if len(c.Alter) == 0 {
		return
	}
	changer, id := session(c.DB)
	altered = waiting(changer, c.Alter...)
	listed("the waiting schema change", id, func(got []string) bool {
		if c.Every && len(got) != 2 {
			return false
		}
		return len(got) > 0 && !slices.ContainsFunc(got, func(holder string) bool { return holder != a && holder != b })
	})
}

// Value is the first cell of the first row sql returns on the console.
func Value(t *testing.T, console engine.Console, sql string) string {
	t.Helper()
	var cell string
	err := console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			t.Errorf("%s: %v", sql, e.GetFailed().GetError())
		}
		if rows := e.GetRows().GetRows(); len(rows) > 0 && len(rows[0].GetCells()) > 0 {
			cell = rows[0].GetCells()[0].GetText()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return cell
}
