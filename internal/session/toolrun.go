package session

import (
	"context"
	"errors"
)

var (
	ErrToolRunning = errors.New("this connection already has a dump or a restore running: cancel it, or wait for it to end")
	ErrNoToolRun   = errors.New("no such dump or restore is running")
)

// toolRun is the connection's one dump or restore, from its start to its end.
type toolRun struct {
	id     string
	cancel context.CancelFunc
}

// BeginToolRun claims the connection's one dump or restore for the run id, which CancelToolRun stops by cancel.
// end gives the claim up.
func (c *Conn) BeginToolRun(id string, cancel context.CancelFunc) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if c.run != nil {
		return nil, ErrToolRunning
	}
	run := &toolRun{id: id, cancel: cancel}
	c.run = run
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.run == run {
			c.run = nil
		}
	}, nil
}

// CancelToolRun stops the connection's run id. It reports whether one was running.
func (c *Conn) CancelToolRun(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run == nil || c.run.id != id {
		return false
	}
	c.run.cancel()
	return true
}

// stopToolRun stops the connection's run, whichever it is.
func (c *Conn) stopToolRun() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run != nil {
		c.run.cancel()
	}
}
