package session

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// shutting is a database that tells when it closed.
type shutting struct {
	consoles
	closed chan struct{}
}

func (d *shutting) Close() { close(d.closed) }

func (d *shutting) open() bool {
	select {
	case <-d.closed:
		return false
	default:
		return true
	}
}

func TestWork(t *testing.T) {
	for name, tt := range map[string]struct {
		// undoes is how long the work takes to end once it is stopped.
		undoes time.Duration
		// open is whether it finds the database still open then.
		open bool
	}{
		"a close waits for what the work takes back": {undoes: time.Second, open: true},
		"a close does not wait for ever":             {undoes: 2 * workClose},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				source, target := &shutting{closed: make(chan struct{})}, &shutting{closed: make(chan struct{})}
				from, to := &Conn{DB: source}, &Conn{DB: target}
				ctx, end, err := Work(t.Context(), from, to)
				if err != nil {
					t.Fatal(err)
				}
				var open bool
				go func() {
					defer end()
					<-ctx.Done()
					time.Sleep(tt.undoes)
					open = target.open()
				}()
				to.Close()
				synctest.Wait()
				if target.open() || !source.open() {
					t.Error("the target's close closed another, or not the target")
				}
				time.Sleep(tt.undoes)
				synctest.Wait()
				if open != tt.open {
					t.Errorf("the work found its database open = %t, want %t", open, tt.open)
				}
				if _, _, err := Work(t.Context(), from, to); !errors.Is(err, ErrClosed) {
					t.Errorf("work on a closed connection = %v", err)
				}
				if len(from.works) != 0 {
					t.Error("the source still holds work that ended")
				}
				from.Close()
			})
		})
	}
}

// A request that found its connection before it closed opens nothing on it after: nobody would close that again.
func TestNothingOpensOnAClosedConnection(t *testing.T) {
	db := &consoles{}
	c := &Conn{DB: db}
	c.Close()
	if err := run(c, "tab", "BEGIN"); !errors.Is(err, ErrClosed) {
		t.Errorf("a console = %v", err)
	}
	if _, err := c.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) { return &transaction{}, nil, nil }); !errors.Is(err, ErrClosed) {
		t.Errorf("an import = %v", err)
	}
	if len(db.opened) != 0 || len(c.Consoles()) != 0 {
		t.Errorf("%d consoles opened", len(db.opened))
	}

	// Whichever is first, no console is left open.
	for range 200 {
		db := &consoles{}
		c := &Conn{DB: db}
		var both sync.WaitGroup
		both.Go(func() { _ = run(c, "tab", "BEGIN") })
		both.Go(c.Close)
		both.Wait()
		for _, console := range db.opened {
			if !console.closed {
				t.Fatal("a console was left open")
			}
		}
	}
}
