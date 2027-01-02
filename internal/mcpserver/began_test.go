package mcpserver

import (
	"context"
	"sync"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// began is SQLite that tells when a run's second statement has begun, and whose runs no deadline ends before that: how
// long the first one takes is the machine's to say, and no test's.
type began struct {
	sqlite.Driver
	second chan struct{}
	once   *sync.Once
}

func newBegan() began { return began{second: make(chan struct{}), once: &sync.Once{}} }

func (b began) drivers() engine.Drivers {
	return engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: b}
}

func (b began) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := b.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return beganDB{db.(*sqlite.DB), b}, nil
}

type beganDB struct {
	*sqlite.DB
	began began
}

func (d beganDB) Console(ctx context.Context) (engine.Console, error) {
	console, err := d.DB.Console(d.began.patient(ctx))
	if err != nil {
		return nil, err
	}
	return beganConsole{console, d.began}, nil
}

type beganConsole struct {
	engine.Console
	began began
}

func (c beganConsole) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	return c.Console.Execute(c.began.patient(ctx), p, func(event *dbselectv1.ExecuteQueryResponse) error {
		if event.HasStarted() && event.GetStarted().GetIndex() == 1 {
			c.began.once.Do(func() { close(c.began.second) })
		}
		return send(event)
	})
}

// patient is ctx, whose end comes once the second statement has begun.
func (b began) patient(ctx context.Context) context.Context {
	out := patient{ctx, make(chan struct{})}
	go func() {
		<-ctx.Done()
		<-b.second
		close(out.done)
	}()
	return out
}

type patient struct {
	context.Context
	done chan struct{}
}

func (p patient) Done() <-chan struct{} { return p.done }

func (p patient) Err() error {
	select {
	case <-p.done:
		return p.Context.Err()
	default:
		return nil
	}
}

// wait returns once the second statement has begun.
func (b began) wait(t *testing.T) {
	t.Helper()
	select {
	case <-b.second:
	case <-t.Context().Done():
		t.Fatal("no second statement began")
	}
}
