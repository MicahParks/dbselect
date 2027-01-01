package sqlite

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// flood is a server that answers as sqlite3 does up to what it is told to say, and then goes on with one line until it
// is closed.
type flood struct {
	out, err *endless
	gone     chan struct{}
}

type endless struct {
	said string
	// more is what it repeats, and nothing where it waits.
	more string
	gone chan struct{}
	sent *atomic.Int64
}

func (e *endless) Read(p []byte) (int, error) {
	if e.said != "" {
		n := copy(p, e.said)
		e.said = e.said[n:]
		return n, nil
	}
	if e.more == "" {
		<-e.gone
	}
	select {
	case <-e.gone:
		return 0, io.EOF
	default:
	}
	n := 0
	for n+len(e.more) <= len(p) {
		n += copy(p[n:], e.more)
	}
	e.sent.Add(int64(n))
	return n, nil
}

func (f *flood) Write(p []byte) (int, error)         { return len(p), nil }
func (f *flood) Out() io.Reader                      { return f.out }
func (f *flood) Err() io.Reader                      { return f.err }
func (f *flood) Exited() <-chan struct{}             { return f.gone }
func (f *flood) Signal(context.Context, string, int) {}
func (f *flood) End()                                {}
func (f *flood) Close() {
	select {
	case <-f.gone:
	default:
		close(f.gone)
	}
}

// TestShellFlood reads servers that never end a line, each given up on before it fills memory.
func TestShellFlood(t *testing.T) {
	for name, tt := range map[string]struct {
		// out and err are what each output says after it, TOKEN the session's own.
		out, err         string
		outMore, errMore string
		// open is a flood that comes after sqlite3 has started.
		open bool
		read func(s *shell) error
		most int64
		want string
	}{
		"before the command's answer": {outMore: "x", most: 1 << 20, want: "ran no command for this user"},
		"before the first mark":       {open: true, outMore: "x", most: 4 << 20, want: "wrote more at once", read: nil},
		"in what it refuses":          {open: true, errMore: "x", most: 4 << 20, want: "wrote more at once", read: func(s *shell) error { _, err := s.said(); return err }},
		"in lines of what it refuses": {open: true, errMore: "x\n", most: 4 << 20, want: "wrote more at once", read: func(s *shell) error { _, err := s.said(); return err }},
		"in a mark":                   {open: true, out: "#", outMore: "x", most: 4 << 20, want: "wrote more at once", read: func(s *shell) error { _, err := s.row(nil); return err }},
		"in a row's columns":          {open: true, outMore: "1,", most: 4 << 20, want: "wrote more at once", read: func(s *shell) error { _, err := s.row(nil); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var sent atomic.Int64
			gone := make(chan struct{})
			p := &flood{out: &endless{said: tt.out, more: tt.outMore, gone: gone, sent: &sent}, err: &endless{said: tt.err, more: tt.errMore, gone: gone, sent: &sent}, gone: gone}
			var err error
			if tt.read == nil {
				start := func(context.Context, string) (process, error) { return p, nil }
				if tt.open {
					start = func(context.Context, string) (process, error) { return &answering{flood: p}, nil }
				}
				_, err = openShell(ctx, start, "/far.db", false)
			} else {
				err = tt.read(shellOn(p))
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if tt.open && !errors.Is(err, engine.ErrConnectionLost) {
				t.Errorf("err = %v, want the connection lost", err)
			}
			if n := sent.Load(); n > tt.most {
				t.Errorf("read %d bytes of a line without end", n)
			}
			select {
			case <-gone:
			default:
				t.Error("the server was not left")
			}
		})
	}
}

// answering is a flood that says first that sqlite3 runs.
type answering struct{ *flood }

func (a *answering) Write(p []byte) (int, error) {
	if token, _, ok := strings.Cut(string(p), " rw "); ok {
		a.out.said = token + " ok 1 safe writable 3.50.0\n"
	}
	return len(p), nil
}
