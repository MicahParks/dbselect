package session

import (
	"context"
	"errors"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/undo"
)

// database is an engine.DB of which only Close is called.
type database struct {
	engine.DB
	closed bool
}

func (d *database) Close() { d.closed = true }

// transaction is an import that counts what is asked of it.
type transaction struct {
	refuse     error
	rows       int
	commits    int
	rolledBack int
}

func (t *transaction) Insert(_ context.Context, rows []*dbselectv1.Row) error {
	if t.refuse != nil {
		return t.refuse
	}
	t.rows += len(rows)
	return nil
}

func (t *transaction) Commit(context.Context) error {
	t.commits++
	return nil
}

func (t *transaction) Rollback() { t.rolledBack++ }

func begun(t *testing.T, c *Conn, tx *transaction) string {
	t.Helper()
	id, err := c.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) { return tx, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestImport(t *testing.T) {
	ctx := t.Context()
	rows := make([]*dbselectv1.Row, 3)

	t.Run("a connection has one import at a time", func(t *testing.T) {
		c := &Conn{DB: &database{}}
		failed := errors.New("no such table")
		if _, err := c.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) { return nil, nil, failed }); !errors.Is(err, failed) {
			t.Fatalf("an import that did not begin: %v", err)
		}
		id := begun(t, c, &transaction{})
		opened := false
		_, err := c.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) {
			opened = true
			return &transaction{}, nil, nil
		})
		if !errors.Is(err, ErrImportOpen) || opened {
			t.Fatalf("a second import: %v, opened = %t", err, opened)
		}
		c.CancelImport(id)
		begun(t, c, &transaction{})
	})

	t.Run("rows are counted and the commit ends it", func(t *testing.T) {
		c := &Conn{DB: &database{}}
		tx := &transaction{}
		id := begun(t, c, tx)
		if _, err := c.ImportRows(ctx, "another", rows); !errors.Is(err, ErrNoImport) {
			t.Fatalf("another import's id: %v", err)
		}
		for want := uint64(3); want <= 6; want += 3 {
			if got, err := c.ImportRows(ctx, id, rows); err != nil || got != want {
				t.Fatalf("rows = %d, %v, want %d", got, err, want)
			}
		}
		if got, _, err := c.CommitImport(ctx, id); err != nil || got != 6 || tx.commits != 1 {
			t.Fatalf("commit = %d, %v, commits = %d", got, err, tx.commits)
		}
		if _, _, err := c.CommitImport(ctx, id); !errors.Is(err, ErrNoImport) {
			t.Fatalf("a second commit: %v", err)
		}
		c.CancelImport(id)
		if tx.rolledBack != 0 {
			t.Fatal("a committed import was rolled back")
		}
	})

	t.Run("an insert's error ends it", func(t *testing.T) {
		c := &Conn{DB: &database{}}
		refused := &engine.RowError{Row: 2, Err: errors.New("duplicate")}
		id := begun(t, c, &transaction{refuse: refused})
		if _, err := c.ImportRows(ctx, id, rows); !errors.Is(err, refused) {
			t.Fatalf("err = %v", err)
		}
		if _, err := c.ImportRows(ctx, id, rows); !errors.Is(err, ErrNoImport) {
			t.Fatalf("an insert after it: %v", err)
		}
		begun(t, c, &transaction{})
	})

	t.Run("a cancel rolls back once", func(t *testing.T) {
		c := &Conn{DB: &database{}}
		tx := &transaction{}
		id := begun(t, c, tx)
		c.CancelImport("another")
		c.CancelImport(id)
		c.CancelImport(id)
		if tx.rolledBack != 1 {
			t.Fatalf("rolled back %d times", tx.rolledBack)
		}
	})

	t.Run("closing the connection rolls back and closes the database", func(t *testing.T) {
		db := &database{}
		c := &Conn{DB: db}
		tx := &transaction{}
		begun(t, c, tx)
		c.Close()
		if tx.rolledBack != 1 || !db.closed {
			t.Fatalf("rolled back %d times, closed = %t", tx.rolledBack, db.closed)
		}
	})
}

func TestCloseForgetsUndos(t *testing.T) {
	c := &Conn{DB: &database{}}
	c.Undos.Hold(&undo.Commit{ID: "held", Rows: []undo.Row{{}}})
	c.Close()
	if _, ok := c.Undos.Find("held"); ok {
		t.Error("a closed connection still holds the old values of its commits")
	}
}

func TestSweepImports(t *testing.T) {
	now := time.Now()
	m := NewManager(Idle{Session: func() time.Duration { return time.Hour }, Import: func() time.Duration { return time.Minute }, Transaction: func() time.Duration { return time.Hour }})
	m.now = func() time.Time { return now }
	s := m.Create()
	idle, used := &transaction{}, &transaction{}
	left := s.Add("left", &database{}, "", Marks{})
	begun(t, left, idle)
	kept := s.Add("kept", &database{}, "", Marks{})
	keptID := begun(t, kept, used)

	now = now.Add(30 * time.Second)
	m.Sweep()
	if idle.rolledBack != 0 || used.rolledBack != 0 {
		t.Fatal("an import was rolled back before it was idle")
	}

	steps := 0
	for ; idle.rolledBack == 0 && steps < 10; steps++ {
		now = now.Add(20 * time.Second)
		if _, err := kept.ImportRows(t.Context(), keptID, nil); err != nil {
			t.Fatal(err)
		}
		// A request stamps the machine's clock, which the sweep's has run ahead of here.
		kept.imp.lastUsed = now
		m.Sweep()
	}
	if idle.rolledBack != 1 || used.rolledBack != 0 {
		t.Fatalf("idle rolled back %d times, used %d times, after %d sweeps", idle.rolledBack, used.rolledBack, steps)
	}
	if _, err := left.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) { return &transaction{}, nil, nil }); err != nil {
		t.Fatalf("an import after the sweep: %v", err)
	}
	if m.Len() != 1 {
		t.Fatal("the sweep closed the session")
	}
}
