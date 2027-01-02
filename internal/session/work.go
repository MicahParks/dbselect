package session

import (
	"context"
	"errors"
	"sync"
	"time"
)

// workClose is how long a connection that closes waits for the work on it to end.
const workClose = 10 * time.Second

// ErrClosed is a request that found its connection open, and came to use it once it had closed.
var ErrClosed = errors.New("this connection was closed")

// work is a request that a connection's Close cancels, and waits for.
type work struct {
	cancel context.CancelFunc
	ended  chan struct{}
}

// Work starts a request that writes for long on the connections: closing one cancels its context, and the database
// stays open until end is called, for what the request takes back.
func Work(ctx context.Context, conns ...*Conn) (_ context.Context, end func(), _ error) {
	ctx, cancel := context.WithCancel(ctx)
	w := &work{cancel: cancel, ended: make(chan struct{})}
	end = sync.OnceFunc(func() {
		cancel()
		close(w.ended)
		for _, c := range conns {
			c.mu.Lock()
			delete(c.works, w)
			c.mu.Unlock()
		}
	})
	for _, c := range conns {
		if !c.begin(w) {
			end()
			return nil, nil, ErrClosed
		}
	}
	return ctx, end, nil
}

func (c *Conn) begin(w *work) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if c.works == nil {
		c.works = map[*work]struct{}{}
	}
	c.works[w] = struct{}{}
	return true
}

// shut refuses whatever would still be opened on the connection, and cancels the work on it. wait returns once that
// has ended, or has had long enough.
func (c *Conn) shut() (wait func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	works := make([]*work, 0, len(c.works))
	for w := range c.works {
		w.cancel()
		works = append(works, w)
	}
	return func() {
		late := time.After(workClose)
		for _, w := range works {
			select {
			case <-w.ended:
			case <-late:
				return
			}
		}
	}
}
