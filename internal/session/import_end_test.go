package session

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var errRefused = errors.New("refused")

// answering is a database whose refusals alone are described.
type answering struct{ database }

func (*answering) Describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errRefused) {
		return &dbselectv1.QueryError{}
	}
	return nil
}

// slow is an import whose commit takes a while, and ends with err.
type slow struct {
	transaction
	takes time.Duration
	err   error
}

func (s *slow) Commit(ctx context.Context) error {
	s.commits++
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.takes):
		return s.err
	}
}

// leaving is an import that cannot take its rows back.
type leaving struct{ slow }

func (*leaving) Left() engine.RowRange { return engine.RowRange{First: 2, Last: 3} }

// skipping is an import whose database skipped all its rows but one.
type skipping struct{ slow }

func (*skipping) Kept() uint64 { return 1 }

func TestImportEnd(t *testing.T) {
	every := engine.RowRange{First: 1, Last: 3}
	for name, c := range map[string]struct {
		imp engine.Import
		// cancel is when the commit's request ends,
		// and close when its connection's Close gives up on it, each counted from its start.
		cancel, close time.Duration
		want          ImportEnd
		commits       int
	}{
		"a request that ended before its commit":   {imp: &slow{}, cancel: -1, want: ImportEnd{}},
		"a trigger that skipped rows":              {imp: &skipping{}, want: ImportEnd{Committed: 1}, commits: 1},
		"a request that ends within its commit":    {imp: &slow{takes: time.Minute}, cancel: time.Second, want: ImportEnd{Committed: 3}, commits: 1},
		"a commit that never ends":                 {imp: &slow{takes: 24 * time.Hour}, cancel: time.Second, want: ImportEnd{Left: every}, commits: 1},
		"a connection closed within its commit":    {imp: &slow{takes: time.Hour}, close: time.Second, want: ImportEnd{Left: every}, commits: 1},
		"a refused commit":                         {imp: &slow{err: errRefused}, want: ImportEnd{}, commits: 1},
		"a commit without an answer":               {imp: &slow{err: errors.New("connection reset")}, want: ImportEnd{Left: every}, commits: 1},
		"a refused commit that may have left rows": {imp: &leaving{slow{err: errRefused}}, want: ImportEnd{Left: engine.RowRange{First: 2, Last: 3}}, commits: 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn := &Conn{DB: &answering{}}
				id, err := conn.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) { return c.imp, nil, nil })
				if err != nil {
					t.Fatal(err)
				}
				if _, err := conn.ImportRows(t.Context(), id, make([]*dbselectv1.Row, 3)); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if c.cancel < 0 {
					cancel()
				} else if c.cancel > 0 {
					time.AfterFunc(c.cancel, cancel)
				}
				if c.close > 0 {
					// As Close does once it has waited: Close itself waits on a lock, where the bubble's clock stands still.
					time.AfterFunc(c.close, conn.imp.close)
				}
				_ = commitOf(ctx, conn, id)
				if got := conn.CancelImport(id); got != c.want {
					t.Errorf("the import ended with %+v, want %+v", got, c.want)
				}
				var commits int
				switch imp := c.imp.(type) {
				case *slow:
					commits = imp.commits
				case *leaving:
					commits = imp.commits
				case *skipping:
					commits = imp.commits
				}
				if commits != c.commits {
					t.Errorf("%d commits, want %d", commits, c.commits)
				}
				synctest.Wait()
			})
		})
	}

	t.Run("a cancel tells what it could not take back", func(t *testing.T) {
		conn := &Conn{DB: &answering{}}
		id, err := conn.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) { return &leaving{}, nil, nil })
		if err != nil {
			t.Fatal(err)
		}
		want := ImportEnd{Left: engine.RowRange{First: 2, Last: 3}}
		for range 2 {
			if got := conn.CancelImport(id); got != want {
				t.Errorf("the import ended with %+v, want %+v", got, want)
			}
		}
		if got := conn.CancelImport("another"); got != (ImportEnd{}) {
			t.Errorf("another import ended with %+v", got)
		}
	})
}

func commitOf(ctx context.Context, c *Conn, id string) error {
	_, _, err := c.CommitImport(ctx, id)
	return err
}
