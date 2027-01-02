// Package crash keeps a panic on a goroutine from ending the program. A recover answers only for its own goroutine, and
// the one a request has is its handler's: what a request starts beside it goes through here, so a file or a server that
// makes the app panic ends the request, or the one table it was at, and nothing else.
package crash

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/errgroup"
)

// Panic is a panic caught on a goroutine, as the error of what ran there.
type Panic struct {
	Value any
	// Stack is the goroutine's, whoever panics with it again.
	Stack []byte
}

func (p *Panic) Error() string { return fmt.Sprintf("dbSelect hit an internal error: %v", p.Value) }

// Of is what a recover gave, with the stack it is called on where it is not a Panic yet.
func Of(v any) *Panic {
	if p, ok := v.(*Panic); ok {
		return p
	}
	return &Panic{Value: v, Stack: debug.Stack()}
}

// Caught sets err to the panic it is deferred under, where there is one. What waits for the goroutine asks Rethrown.
func Caught(err *error) {
	if v := recover(); v != nil {
		*err = Of(v)
	}
}

var report atomic.Pointer[func(*Panic)]

// Tell has f told of each panic that Reported catches.
func Tell(f func(*Panic)) { report.Store(&f) }

// Reported is Caught where no one request waits for the goroutine: the panic is reported there, and err is an error like
// any other.
func Reported(err *error) {
	if v := recover(); v != nil {
		p := Of(v)
		*err = p
		if f := report.Load(); f != nil {
			(*f)(p)
		}
	}
}

// Go is a go statement whose panic is reported and ends f alone. What waits for f is told by f's own defers.
func Go(f func()) {
	go func() {
		var err error
		defer Reported(&err)
		f()
	}()
}

// Rethrown is err, or a panic again where it was one: on the request's goroutine its handler's recover reports it.
func Rethrown(err error) error {
	if p := (*Panic)(nil); errors.As(err, &p) {
		panic(p)
	}
	return err
}

// Group is an errgroup.Group whose Wait panics with what one of its functions did.
type Group struct {
	group *errgroup.Group
	first first
}

// WithContext is errgroup.WithContext. A panic cancels its context as an error does.
func WithContext(ctx context.Context) (*Group, context.Context) {
	group, ctx := errgroup.WithContext(ctx)
	return &Group{group: group}, ctx
}

func (g *Group) SetLimit(n int) { g.group.SetLimit(n) }

func (g *Group) Go(f func() error) {
	g.group.Go(func() (err error) {
		defer g.first.keep(&err)
		return f()
	})
}

func (g *Group) Wait() error {
	err := g.group.Wait()
	g.first.rethrow()
	return err
}

// WaitGroup is a sync.WaitGroup whose Wait panics with what one of its functions did.
type WaitGroup struct {
	wg    sync.WaitGroup
	first first
	// Stop, where it is set, is called on a panic, for what waits on more than Wait.
	Stop func()
}

func (w *WaitGroup) Go(f func()) {
	w.wg.Go(func() {
		var err error
		defer func() {
			if err != nil && w.Stop != nil {
				w.Stop()
			}
		}()
		defer w.first.keep(&err)
		f()
	})
}

func (w *WaitGroup) Wait() {
	w.wg.Wait()
	w.first.rethrow()
}

// first is the first panic of several goroutines: an error another returned on its account says less.
type first struct {
	mu sync.Mutex
	of *Panic
}

func (f *first) keep(err *error) {
	v := recover()
	if v == nil {
		return
	}
	p := Of(v)
	*err = p
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.of == nil {
		f.of = p
	}
}

func (f *first) rethrow() {
	f.mu.Lock()
	p := f.of
	f.mu.Unlock()
	if p != nil {
		panic(p)
	}
}
