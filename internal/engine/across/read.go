package across

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// Source is a connection whose tables a query may name.
type Source struct {
	// ID tells the connection from another of the same name.
	ID     string
	Name   string
	DB     engine.DB
	Engine dbselectv1.Engine
}

// source is a Source as one statement reads it: on connections of its own, never the customer's.
type source struct {
	Source
	// files are its tables where they are files', held open while the statement runs.
	files filedb.Source

	mu sync.Mutex
	// idle are the connections no read uses.
	idle   []engine.DataReader
	closed bool
	// moves is why a read may miss a row that is written while it runs, empty where none does.
	moves string
}

// reader is a connection to read on, and what gives it back. A read that failed or was stopped may have left it in no
// state to go on, so then it is closed.
func (s *source) reader(ctx context.Context) (r engine.DataReader, done func(good bool), err error) {
	s.mu.Lock()
	if n := len(s.idle); n > 0 {
		r, s.idle = s.idle[n-1], s.idle[:n-1]
	}
	s.mu.Unlock()
	if r == nil {
		if r, err = s.DB.(engine.DataComparer).DataReader(ctx, false); err != nil {
			return nil, nil, err
		}
		s.mu.Lock()
		s.moves = r.Moves()
		s.mu.Unlock()
	}
	return r, func(good bool) {
		s.mu.Lock()
		if good = good && !s.closed; good {
			s.idle = append(s.idle, r)
		}
		s.mu.Unlock()
		if !good {
			r.Close()
		}
	}, nil
}

// rest closes the connections no read uses, whose snapshots a server holds old rows for.
func (s *source) rest(closed bool) {
	s.mu.Lock()
	idle := s.idle
	s.idle, s.closed = nil, s.closed || closed
	s.mu.Unlock()
	for _, r := range idle {
		r.Close()
	}
}

// Error is a source's own error, which ends the statement: what was read before it is no answer.
type Error struct {
	Label string
	// Said is what the source's engine says of it.
	Said *dbselectv1.QueryError
	Err  error
}

func (e *Error) Error() string { return e.Label + ": " + e.Said.GetMessage() }
func (e *Error) Unwrap() error { return e.Err }

// failed is err as the source's, unless the statement was stopped.
func (s *source) failed(ctx context.Context, label string, err error) error {
	var own *Error
	if err == nil || ctx.Err() != nil || errors.As(err, &own) {
		return err
	}
	said := s.DB.Describe(err)
	if said == nil {
		said = dbselectv1.QueryError_builder{Message: new(err.Error())}.Build()
	}
	return &Error{Label: label, Said: said, Err: err}
}

// crash is a panic of a goroutine that reads a source, which would end the program there. The statement's own goroutine
// panics with it instead, where the request's recovery answers for it.
type crash struct {
	value any
	stack []byte
}

func (c *crash) Error() string { return fmt.Sprintf("%v\n\n%s", c.value, c.stack) }

func caught(err *error) {
	if v := recover(); v != nil {
		*err = &crash{value: v, stack: debug.Stack()}
	}
}

func rethrown(err error) error {
	if c := (*crash)(nil); errors.As(err, &c) {
		panic(c)
	}
	return err
}

// read hands over the rows a query asks for, a batch at a time, each a new one. An error of emit's ends it, and is its
// own.
func (r *relation) read(ctx context.Context, q query, emit func(*batch) error) error {
	b := &batch{}
	var refused error
	ended := func() error {
		b.end()
		if !b.full() {
			return nil
		}
		full := b
		b = &batch{data: make([]byte, 0, min(len(full.data), batchBytes)), ends: make([]int, 0, len(full.ends))}
		refused = emit(full)
		return refused
	}
	var err error
	if r.file != nil {
		err = r.readFile(ctx, q, &b, ended)
	} else {
		err = r.readServer(ctx, q, &b, ended)
	}
	if refused != nil {
		return refused
	}
	if err != nil {
		return r.source.failed(ctx, r.label, err)
	}
	if b.rows() > 0 {
		return emit(b)
	}
	return nil
}

func (r *relation) readServer(ctx context.Context, q query, b **batch, ended func() error) error {
	reader, done, err := r.source.reader(ctx)
	if err != nil {
		return err
	}
	good := false
	defer func() { done(good) }()
	st, fields, places := r.statement(q, false)
	converters := make([]*column, len(q.columns))
	for i, c := range q.columns {
		converters[i] = &r.columns[c]
	}
	var scratch []byte
	err = reader.ReadData(ctx, st, fields, func(values [][]byte) error {
		for i, c := range converters {
			switch {
			case c.why != "":
				(*b).add(refusedValue("%s", c.why))
			case values[places[i]] == nil:
				(*b).add(value{})
			default:
				(*b).add(c.convert(values[places[i]], &scratch))
			}
		}
		return ended()
	})
	good = err == nil
	return err
}

func (r *relation) readFile(ctx context.Context, q query, b **batch, ended func() error) error {
	rows, err := r.file.Scan(ctx, 0)
	if err != nil {
		return err
	}
	defer rows.Close()
	lazy, _ := rows.(filedb.Lazy)
	var scratch []byte
	for n := int64(1); rows.Next(ctx); n++ {
		for _, place := range q.columns {
			if place == r.place() {
				(*b).add(integerValue(n))
				continue
			}
			c := &r.columns[place]
			v := rows.Value(c.of)
			if lazy != nil && lazy.Failed() != nil {
				return lazy.Failed()
			}
			(*b).add(c.file(v, &scratch))
		}
		if err := ended(); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if of, ok := r.file.(filedb.Changing); ok {
		return of.Changed()
	}
	return nil
}

// ahead is how many batches a read runs ahead of the statement, and aheadBytes what they take, but for the last of them.
const (
	ahead      = 8
	aheadBytes = 16 << 20
)

// stream is a read that runs beside the statement.
type stream struct {
	ctx  context.Context
	out  chan *batch
	stop context.CancelFunc
	done chan struct{}
	err  error
	// waiting are the bytes of the batches in out, and room is told of one that is taken.
	waiting atomic.Int64
	room    chan struct{}
}

// start begins a read, one of running's. tally is told of each batch as it arrives, and may end the read.
func (r *relation) start(ctx context.Context, running *sync.WaitGroup, q query, tally func(*batch) error) *stream {
	ctx, stop := context.WithCancel(ctx)
	s := &stream{ctx: ctx, out: make(chan *batch, ahead), stop: stop, done: make(chan struct{}), room: make(chan struct{}, 1)}
	running.Go(func() {
		defer close(s.done)
		defer close(s.out)
		defer caught(&s.err)
		s.err = r.read(ctx, q, func(b *batch) error {
			if err := tally(b); err != nil {
				return err
			}
			for s.waiting.Load() > aheadBytes {
				select {
				case <-s.room:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			s.waiting.Add(b.size())
			select {
			case s.out <- b:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	})
	return s
}

// next is the batch after the last, nil once there is none. It waits for no server that is still stopping.
func (s *stream) next() (*batch, error) {
	select {
	case b, ok := <-s.out:
		if ok {
			s.waiting.Add(-b.size())
			select {
			case s.room <- struct{}{}:
			default:
			}
			return b, nil
		}
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
	<-s.done
	return nil, rethrown(s.err)
}

// close stops the read, and waits for none of it: a server may take its time.
func (s *stream) close() {
	s.stop()
	go func() {
		for range s.out {
		}
	}()
}

// briefly is a table read too soon for a row to move under the read.
const briefly = 10_000

// moved says which tables a read may have missed a row of, or read one twice, since the server showed it no one moment.
func (d *reading) moved() {
	for _, r := range d.relations {
		if r.file != nil || r.rows >= 0 && r.rows < briefly {
			continue
		}
		r.source.mu.Lock()
		why := cmp.Or(r.moves, r.source.moves)
		r.source.mu.Unlock()
		if strings.HasSuffix(why, engine.MayMiss) {
			d.notice("%s: %s", r.label, why)
		}
	}
}
