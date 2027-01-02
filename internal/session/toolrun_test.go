package session

import (
	"context"
	"errors"
	"testing"
)

func TestToolRun(t *testing.T) {
	tests := map[string]struct {
		// run acts on a connection whose run "a" has begun.
		run       func(t *testing.T, c *Conn)
		cancelled bool
		// next is what a run after this one is refused with.
		next error
	}{
		"a second run is refused while one runs": {
			run: func(t *testing.T, c *Conn) {
				if _, err := c.BeginToolRun("b", func() {}); !errors.Is(err, ErrToolRunning) {
					t.Errorf("BeginToolRun = %v, want ErrToolRunning.", err)
				}
			},
		},
		"its id cancels it": {
			run: func(t *testing.T, c *Conn) {
				if !c.CancelToolRun("a") {
					t.Error("CancelToolRun found no run a.")
				}
			},
			cancelled: true,
		},
		"another id cancels nothing": {
			run: func(t *testing.T, c *Conn) {
				if c.CancelToolRun("b") {
					t.Error("CancelToolRun stopped run a by another id.")
				}
			},
		},
		"the connection's close stops it": {
			run: func(t *testing.T, c *Conn) {
				c.Close()
			},
			cancelled: true,
			next:      ErrClosed,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := &Conn{ID: "conn", DB: &database{}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			end, err := c.BeginToolRun("a", cancel)
			if err != nil {
				t.Fatalf("Failed to begin: %v", err)
			}
			tc.run(t, c)
			if got := ctx.Err() != nil; got != tc.cancelled {
				t.Errorf("Cancelled = %v, want %v.", got, tc.cancelled)
			}
			end()
			if _, err := c.BeginToolRun("c", func() {}); !errors.Is(err, tc.next) {
				t.Errorf("A run after the end = %v, want %v.", err, tc.next)
			}
		})
	}
}
