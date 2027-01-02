package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	none = dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	open = dbselectv1.TransactionState_TRANSACTION_STATE_OPEN
)

// consoles is an engine.DB that opens fake consoles and keeps each.
type consoles struct {
	database
	opened []*fakeConsole
	// waiting is told when a console starts to WAIT.
	waiting chan struct{}
	// opening is called as a console opens, and placing as one is asked for its database.
	opening, placing func()
}

func (d *consoles) Console(context.Context) (engine.Console, error) {
	if d.opening != nil {
		d.opening()
	}
	c := &fakeConsole{tx: none, waiting: d.waiting, placing: d.placing}
	d.opened = append(d.opened, c)
	return c, nil
}

// fakeConsole runs words: BEGIN opens a transaction, END ends it, USE takes it to the database other, LOSE loses the
// connection, and WAIT waits for the run's context to end. Its Commit answers unheard, where that is set.
type fakeConsole struct {
	tx      dbselectv1.TransactionState
	current string
	lost    bool
	closed  bool
	runs    []string
	waiting chan struct{}
	placing func()
	unheard error
	kept    engine.RunCommits
}

func (c *fakeConsole) Execute(ctx context.Context, p engine.ExecParams, _ engine.Send) error {
	c.runs = append(c.runs, p.SQL)
	switch p.SQL {
	case "BEGIN":
		c.tx = open
	case "END":
		c.tx = none
	case "USE":
		c.current = "other"
	case "LOSE":
		c.lost, c.tx = true, none
	case "COMMIT; LOSE":
		c.lost, c.tx, c.kept.Some = true, none, true
	case "COMMIT unheard":
		c.lost, c.tx, c.kept = true, none, engine.RunCommits{Some: true, Unheard: true}
	case "WAIT":
		c.waiting <- struct{}{}
		<-ctx.Done()
	}
	return nil
}

func (c *fakeConsole) RunCommits() engine.RunCommits            { return c.kept }
func (c *fakeConsole) Transaction() dbselectv1.TransactionState { return c.tx }
func (c *fakeConsole) Commit(context.Context) error {
	c.tx, c.lost = none, c.unheard != nil
	return c.unheard
}
func (c *fakeConsole) Rollback(context.Context) error { c.tx = none; return nil }
func (c *fakeConsole) Lost() bool                     { return c.lost }
func (c *fakeConsole) Close()                         { c.closed = true }
func (c *fakeConsole) CurrentDatabase() string {
	if c.placing != nil {
		c.placing()
	}
	return c.current
}

func run(conn *Conn, id, sql string) error {
	return conn.UseConsole(context.Background(), id, true, func(ctx context.Context, console engine.Console) error {
		return console.Execute(ctx, engine.ExecParams{SQL: sql}, nil)
	})
}

func TestConsoles(t *testing.T) {
	t.Run("a tab's first run opens its console, and the next runs on it", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		for _, sql := range []string{"BEGIN", "SELECT"} {
			if err := run(c, "tab", sql); err != nil {
				t.Fatal(err)
			}
		}
		if len(db.opened) != 1 || !slices.Equal(db.opened[0].runs, []string{"BEGIN", "SELECT"}) {
			t.Fatalf("opened %d consoles", len(db.opened))
		}
		if got := c.Consoles(); len(got) != 1 || got[0].ID != "tab" || got[0].Transaction != open {
			t.Errorf("consoles = %+v", got)
		}
	})

	t.Run("a commit on a tab that never ran opens nothing", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		called := false
		err := c.UseConsole(context.Background(), "tab", false, func(context.Context, engine.Console) error {
			called = true
			return nil
		})
		if err != nil || called || len(db.opened) != 0 || len(c.Consoles()) != 0 {
			t.Errorf("err = %v, called = %t, opened %d", err, called, len(db.opened))
		}
	})

	t.Run("a tab closed while its console opens stops its run", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		db.opening = func() { c.CloseConsole("tab") }
		stopped := false
		_ = c.UseConsole(context.Background(), "tab", true, func(ctx context.Context, _ engine.Console) error {
			stopped = ctx.Err() != nil
			return nil
		})
		if !stopped || !db.opened[0].closed {
			t.Errorf("stopped = %t, closed = %t", stopped, db.opened[0].closed)
		}
	})

	t.Run("a tab closed as its run ends leaves no console", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		db.placing = func() { c.CloseConsole("tab") }
		if err := run(c, "tab", "BEGIN"); err != nil {
			t.Fatal(err)
		}
		if !db.opened[0].closed {
			t.Error("the console of a closed tab is open, in its transaction")
		}
	})

	t.Run("one request at a time", func(t *testing.T) {
		db := &consoles{waiting: make(chan struct{})}
		c := &Conn{DB: db}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- c.UseConsole(ctx, "tab", true, func(ctx context.Context, console engine.Console) error {
				return console.Execute(ctx, engine.ExecParams{SQL: "WAIT"}, nil)
			})
		}()
		<-db.waiting
		if err := run(c, "tab", "SELECT"); !errors.Is(err, ErrConsoleBusy) {
			t.Errorf("a second request: %v", err)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := run(c, "tab", "SELECT"); err != nil {
			t.Errorf("a request afterwards: %v", err)
		}
	})

	t.Run("its database is known without a request, while one runs too, and is the connection's own once lost", func(t *testing.T) {
		db := &consoles{waiting: make(chan struct{})}
		c := &Conn{DB: db}
		if got := c.ConsoleDatabase("tab"); got != "" {
			t.Errorf("before a run: %q", got)
		}
		if err := run(c, "tab", "USE"); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- c.UseConsole(ctx, "tab", true, func(ctx context.Context, console engine.Console) error {
				return console.Execute(ctx, engine.ExecParams{SQL: "WAIT"}, nil)
			})
		}()
		<-db.waiting
		if got := c.ConsoleDatabase("tab"); got != "other" {
			t.Errorf("while one runs: %q", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := run(c, "tab", "LOSE"); err != nil {
			t.Fatal(err)
		}
		if got := c.ConsoleDatabase("tab"); got != "" {
			t.Errorf("once lost: %q", got)
		}
	})

	t.Run("a transaction is said to be rolled back only where nothing of it can have been committed", func(t *testing.T) {
		for sql, want := range map[string]string{"LOSE": "was rolled back when", "COMMIT; LOSE": "had committed by then is kept", "COMMIT unheard": ""} {
			c := &Conn{DB: &consoles{}}
			for _, sql := range []string{"BEGIN", sql} {
				if err := run(c, "tab", sql); err != nil {
					t.Fatal(err)
				}
			}
			err := run(c, "tab", "SELECT")
			if want == "" && err != nil || want != "" && (!errors.Is(err, ErrTransactionEnded) || !strings.Contains(err.Error(), want)) {
				t.Errorf("after %s: %v", sql, err)
			}
		}
	})

	t.Run("a lost connection with a transaction refuses the tab's next request once", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		for _, sql := range []string{"BEGIN", "LOSE"} {
			if err := run(c, "tab", sql); err != nil {
				t.Fatal(err)
			}
		}
		if !db.opened[0].closed {
			t.Error("the lost console was not closed")
		}
		if err := run(c, "tab", "COMMIT"); !errors.Is(err, ErrTransactionEnded) || !strings.Contains(err.Error(), "lost") {
			t.Errorf("the next request: %v", err)
		}
		if err := run(c, "tab", "SELECT"); err != nil || len(db.opened) != 2 {
			t.Errorf("the one after: %v, opened %d", err, len(db.opened))
		}
	})

	t.Run("a commit that was not answered is not said to be rolled back", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		if err := run(c, "tab", "BEGIN"); err != nil {
			t.Fatal(err)
		}
		db.opened[0].unheard = fmt.Errorf("%w (EOF)", engine.ErrCommitUnheard)
		err := c.UseConsole(t.Context(), "tab", false, func(ctx context.Context, console engine.Console) error {
			return console.(engine.Transactor).Commit(ctx)
		})
		if !errors.Is(err, engine.ErrCommitUnheard) || !db.opened[0].closed {
			t.Errorf("the commit: %v, closed %t", err, db.opened[0].closed)
		}
		if err := run(c, "tab", "SELECT"); err != nil || len(db.opened) != 2 {
			t.Errorf("the next request: %v, opened %d", err, len(db.opened))
		}
	})

	t.Run("a lost connection without one does not", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		if err := run(c, "tab", "LOSE"); err != nil {
			t.Fatal(err)
		}
		if err := run(c, "tab", "SELECT"); err != nil || len(db.opened) != 2 {
			t.Errorf("the next request: %v, opened %d", err, len(db.opened))
		}
	})

	t.Run("closing the tab stops its run and closes its console", func(t *testing.T) {
		db := &consoles{waiting: make(chan struct{})}
		c := &Conn{DB: db}
		done := make(chan error, 1)
		go func() { done <- run(c, "tab", "WAIT") }()
		<-db.waiting
		c.CloseConsole("tab")
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the run was not stopped")
		}
		if !db.opened[0].closed || len(c.Consoles()) != 0 {
			t.Errorf("closed = %t, consoles = %+v", db.opened[0].closed, c.Consoles())
		}
	})

	t.Run("closing the connection closes every console", func(t *testing.T) {
		db := &consoles{}
		c := &Conn{DB: db}
		for _, id := range []string{"a", "b"} {
			if err := run(c, id, "BEGIN"); err != nil {
				t.Fatal(err)
			}
		}
		c.Close()
		if !db.opened[0].closed || !db.opened[1].closed || !db.closed {
			t.Error("a console or the database was left open")
		}
	})
}

func TestSweepTransactions(t *testing.T) {
	now := time.Now()
	m := NewManager(Idle{
		Session:     func() time.Duration { return time.Hour },
		Import:      func() time.Duration { return time.Minute },
		Transaction: func() time.Duration { return 15 * time.Minute },
	})
	m.now = func() time.Time { return now }
	db := &consoles{}
	c := m.Create().Add("conn", db, "", Marks{})
	for id, sql := range map[string]string{"idle": "BEGIN", "none": "SELECT"} {
		if err := run(c, id, sql); err != nil {
			t.Fatal(err)
		}
	}

	now = now.Add(10 * time.Minute)
	m.Sweep()
	if got := c.Consoles(); got[0].Transaction != open {
		t.Fatalf("rolled back before it was idle: %+v", got)
	}

	now = now.Add(10 * time.Minute)
	m.Sweep()
	idle, untouched := db.opened[0], db.opened[1]
	if db.opened[0].runs[0] != "BEGIN" {
		idle, untouched = untouched, idle
	}
	if !idle.closed || untouched.closed {
		t.Fatalf("idle closed = %t, the one without a transaction closed = %t", idle.closed, untouched.closed)
	}
	if got := c.Consoles(); got[0].ID != "idle" || got[0].Transaction != none {
		t.Errorf("consoles = %+v", got)
	}
	if err := run(c, "idle", "COMMIT"); !errors.Is(err, ErrTransactionEnded) || !strings.Contains(err.Error(), "15m without a request") {
		t.Errorf("the next request: %v", err)
	}
	if err := run(c, "idle", "SELECT"); err != nil || len(db.opened) != 3 {
		t.Errorf("the one after: %v, opened %d", err, len(db.opened))
	}
}
