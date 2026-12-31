package manyrun

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// fleet is databases that count who is on them.
type fleet struct {
	mu             sync.Mutex
	open, most     map[string]int
	all, mostAll   int
	opened, closed int
	// rows are what each answers with, a batch at a time, a second apart.
	rows  int
	width int
	// reads is what its databases say of the statement.
	reads bool
}

type database struct {
	engine.DB
	fleet  *fleet
	server string
}

type console struct {
	engine.Console
	db *database
}

func (f *fleet) target(server string) Target {
	return Target{
		Server:   server,
		Describe: func(error) *dbselectv1.QueryError { return nil },
		Open: func(context.Context) (engine.DB, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.opened++
			f.all++
			f.open[server]++
			f.most[server] = max(f.most[server], f.open[server])
			f.mostAll = max(f.mostAll, f.all)
			return &database{fleet: f, server: server}, nil
		},
	}
}

func newFleet() *fleet {
	return &fleet{open: map[string]int{}, most: map[string]int{}, rows: 1, width: 1, reads: true}
}

func (d *database) Info() engine.Info {
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_SQLSERVER}
}
func (d *database) ParameterSyntax() sqlsplit.Syntax                { return sqlsplit.TSQL }
func (d *database) OnlyReads(string) bool                           { return d.fleet.reads }
func (d *database) Reopen(string) engine.Params                     { return engine.Params{} }
func (d *database) Describe(error) *dbselectv1.QueryError           { return nil }
func (d *database) Console(context.Context) (engine.Console, error) { return &console{db: d}, nil }
func (d *database) Close() {
	f := d.fleet
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	f.all--
	f.open[d.server]--
}

func (c *console) Close() {}
func (c *console) Execute(ctx context.Context, _ engine.ExecParams, send engine.Send) error {
	if err := send(dbselectv1.ExecuteQueryResponse_builder{Columns: &dbselectv1.ResultColumns{}}.Build()); err != nil {
		return err
	}
	for range c.db.fleet.rows {
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := send(dbselectv1.ExecuteQueryResponse_builder{Rows: dbselectv1.RowBatch_builder{Rows: []*dbselectv1.Row{row(c.db.fleet.width)}}.Build()}.Build()); err != nil {
			return err
		}
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: &dbselectv1.StatementDone{}}.Build())
}

func row(width int) *dbselectv1.Row {
	return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: new(strings.Repeat("x", width))}.Build()}}.Build()
}

// ends are how many targets ended each way.
type ends map[string]int

func (f *fleet) run(ctx context.Context, gate *Gate, targets []Target, change func(*Run)) (ends, error) {
	got := ends{}
	r := &Run{
		Gate: gate, Engine: dbselectv1.Engine_ENGINE_SQLSERVER, SQL: "SELECT 1", Targets: targets,
		MaxRows: 1000, MaxBytes: 1 << 20, ConnectTimeout: time.Second,
		Send: func(e *dbselectv1.RunOnManyResponse) error {
			switch {
			case e.HasRows():
				got["rows"] += len(e.GetRows().GetRows())
			case e.HasDone() && e.GetDone().GetCutShort():
				got["cut"]++
			case e.HasDone():
				got["done"]++
			case e.HasFailed():
				got[strings.TrimPrefix(e.GetFailed().GetReason().String(), "TARGET_FAILURE_")]++
			}
			return nil
		},
	}
	if change != nil {
		change(r)
	}
	err := r.Do(ctx)
	return got, err
}

func (f *fleet) settled(t *testing.T, opened int) {
	t.Helper()
	if f.opened != opened || f.closed != opened || f.all != 0 {
		t.Errorf("opened %d and closed %d, want %d of each", f.opened, f.closed, opened)
	}
}

func onServers(f *fleet, databases int, servers ...string) []Target {
	var out []Target
	for i := range databases {
		out = append(out, f.target(servers[i%len(servers)]))
	}
	return out
}

func TestDo(t *testing.T) {
	t.Run("four at once a server", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			got, err := f.run(t.Context(), &Gate{}, onServers(f, 50, "a", "b"), nil)
			if err != nil || got["done"] != 50 || got["rows"] != 50 {
				t.Errorf("got %v: %v", got, err)
			}
			if f.most["a"] != PerServer || f.most["b"] != PerServer {
				t.Errorf("at once: %v", f.most)
			}
			f.settled(t, 50)
		})
	})
	t.Run("sixteen in all", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			servers := make([]string, 40)
			for i := range servers {
				servers[i] = strconv.Itoa(i)
			}
			got, err := f.run(t.Context(), &Gate{}, onServers(f, 40, servers...), nil)
			if err != nil || got["done"] != 40 || f.mostAll != InAll {
				t.Errorf("got %v, %d at once: %v", got, f.mostAll, err)
			}
		})
	})
	t.Run("two runs share a server's few", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			gate := &Gate{}
			var both sync.WaitGroup
			for range 2 {
				both.Go(func() {
					if got, err := f.run(t.Context(), gate, onServers(f, 20, "a"), nil); err != nil || got["done"] != 20 {
						t.Errorf("got %v: %v", got, err)
					}
				})
			}
			both.Wait()
			if f.most["a"] != PerServer {
				t.Errorf("%d at once", f.most["a"])
			}
			f.settled(t, 40)
		})
	})
	t.Run("a cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			got, err := f.run(ctx, &Gate{}, onServers(f, 12, "a"), nil)
			if !errors.Is(err, context.DeadlineExceeded) || got["done"] != 4 || got["CANCELLED"] != 8 {
				t.Errorf("got %v: %v", got, err)
			}
			f.settled(t, 8)
		})
	})
	t.Run("a window that is gone", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			gone := errors.New("the stream is closed")
			_, err := f.run(t.Context(), &Gate{}, onServers(f, 12, "a"), func(r *Run) {
				r.Send = func(e *dbselectv1.RunOnManyResponse) error {
					if e.HasRows() {
						return gone
					}
					return nil
				}
			})
			if !errors.Is(err, gone) {
				t.Errorf("err = %v", err)
			}
			f.settled(t, 4)
		})
	})
	t.Run("the rows and the bytes are shared", func(t *testing.T) {
		size := engine.SizeOf(row(2))
		for name, tc := range map[string]struct {
			bytes, shares, rows int
		}{
			"two rows each":                  {bytes: 20 * size, rows: 20},
			"an earlier run's shares":        {bytes: 20 * size, shares: 20, rows: 10},
			"a share with no room for a row": {bytes: 1},
		} {
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newFleet()
					f.rows, f.width = 9, 2
					got, err := f.run(t.Context(), &Gate{}, onServers(f, 10, "a", "b"), func(r *Run) { r.MaxBytes, r.Shares = tc.bytes, tc.shares })
					if err != nil || got["cut"] != 10 || got["rows"] != tc.rows {
						t.Errorf("got %v: %v", got, err)
					}
					f.settled(t, 10)
				})
			})
		}
	})
	t.Run("a database that would not say it reads", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			f.reads = false
			got, err := f.run(t.Context(), &Gate{}, onServers(f, 3, "a"), nil)
			if err != nil || got["NOT_RUN"] != 3 || got["rows"] != 0 {
				t.Errorf("got %v: %v", got, err)
			}
			f.settled(t, 3)
		})
	})
	t.Run("an engine that is another", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			got, err := f.run(t.Context(), &Gate{}, onServers(f, 1, "a"), func(r *Run) { r.Engine = dbselectv1.Engine_ENGINE_ORACLE })
			if err != nil || got["NOT_RUN"] != 1 {
				t.Errorf("got %v: %v", got, err)
			}
		})
	})
	t.Run("one that is not tried", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFleet()
			targets := slices.Concat(onServers(f, 1, "a"), []Target{{Open: func(context.Context) (engine.DB, error) { return nil, NotRun("It is no longer saved.") }}})
			got, err := f.run(t.Context(), &Gate{}, targets, nil)
			if err != nil || got["NOT_RUN"] != 1 || got["done"] != 1 {
				t.Errorf("got %v: %v", got, err)
			}
			f.settled(t, 1)
		})
	})
}
