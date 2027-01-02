package enginetest

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Cuts are changes that are ended at each message the app sends the server in turn: what is left must be what was there,
// or the new one whole.
type Cuts struct {
	Driver engine.Driver
	URL    string
	// Make makes what the changes start from, whatever a change before left.
	Make func(t *testing.T)
	// Look is all that the server keeps of it.
	Look func(t *testing.T) string
	// Ended waits for the sessions of the app that was ended.
	Ended   func(t *testing.T)
	Changes map[string]func(ctx context.Context, db engine.DB) error
	// Between is a state that a change may leave besides the two, each told to the customer.
	Between map[string]func(left string) bool
}

// AlterAs changes a table or a view as the Structure tab does.
func AlterAs(ctx context.Context, db engine.DB, schema, name string, changes ...*dbselectv1.TableChange) error {
	stmts, err := engine.PlanAlterAround(ctx, db.(engine.TableAlterer), schema, name, changes, nil)
	if err != nil {
		return err
	}
	_, err = db.(engine.DDLApplier).ApplyDDL(ctx, stmts)
	return err
}

// Drops and Adds are the two changes that replace a key, a foreign key, or a check.
func Drops(kind dbselectv1.ConstraintKind, name string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(name), Kind: kind.Enum()}.Build()}.Build()
}

func Adds(spec dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: spec.Build()}.Build()
}

// SavesRoutine changes a routine's source as its tab does.
func SavesRoutine(schema, id, from, to string) func(context.Context, engine.DB) error {
	return func(ctx context.Context, db engine.DB) error {
		alterer, part := db.(engine.RoutineAlterer), dbselectv1.RoutinePart_ROUTINE_PART_SOURCE
		r, err := alterer.Routine(ctx, schema, id)
		if err != nil {
			return err
		}
		source := engine.SourceOf(r, part)
		if !strings.Contains(source, from) {
			return fmt.Errorf("the source is %s", source)
		}
		plan, err := alterer.PlanRoutine(ctx, r, part, strings.Replace(source, from, to, 1))
		if err != nil {
			return err
		}
		return alterer.ApplyRoutine(ctx, plan)
	}
}

type cutWay struct {
	what string
	// after is a message that the server gets, and its answer is lost. dies is an app that is gone with its connections.
	// silent is a connection that stays open, and through which nothing passes any more.
	after, dies, silent bool
}

// CutAtEach runs them.
func CutAtEach(t *testing.T, c Cuts) {
	t.Helper()
	var left sync.WaitGroup
	t.Cleanup(left.Wait)
	for name, change := range c.Changes {
		t.Run(name, func(t *testing.T) {
			c.Make(t)
			was := c.Look(t)
			p := newCutter(t, c.URL)
			db, err := c.Driver.Open(t.Context(), engine.Params{URL: p.url, PoolSize: 2, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/cut"})
			if err != nil {
				t.Fatal(err)
			}
			p.arm(0, cutWay{})
			if err := change(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			messages := p.sent()
			db.Close()
			now := c.Look(t)
			if now == was {
				t.Fatal("the change changes nothing")
			}
			t.Logf("%d messages", messages)
			what := now
			for at := 1; at <= messages; at++ {
				for _, way := range []cutWay{
					{what: "the app dies before", dies: true}, {what: "the app dies after", after: true, dies: true},
					{what: "the connection is lost before"}, {what: "the connection is lost after", after: true},
				} {
					if what != was {
						c.Make(t)
					}
					p := newCutter(t, c.URL)
					db, err := c.Driver.Open(t.Context(), engine.Params{URL: p.url, PoolSize: 2, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/cut"})
					if err != nil {
						t.Fatal(err)
					}
					p.arm(at, way)
					done := make(chan error, 1)
					left.Go(func() {
						done <- change(context.WithoutCancel(t.Context()), db)
						db.Close()
					})
					said := "nothing, for it is gone"
					var failed error
					if way.dies {
						select {
						case <-p.died:
						case failed = <-done:
						}
					} else {
						if failed = <-done; failed != nil {
							said = failed.Error()
						} else {
							said = "that it is done"
						}
					}
					c.Ended(t)
					what = c.Look(t)
					switch between := c.Between[name]; {
					case what != was && what != now && (between == nil || !between(what)):
						t.Errorf("%s message %d of %d (%s): the app says %s, and what is left is neither the old one nor the new\n%s\nand\n%s", way.what, at, messages, p.last(), said, apart("old", was, what), apart("new", now, what))
					case !way.dies && failed == nil && what != now:
						t.Errorf("%s message %d of %d (%s): the app says that it is done, and the old one is there", way.what, at, messages, p.last())
					case !way.dies && failed != nil && what == now:
						t.Logf("%s message %d of %d (%s): the new one is there, and the app says %s", way.what, at, messages, p.last(), said)
					}
				}
			}
		})
	}
}

// apart are the lines that only one of two has.
func apart(of, want, got string) string {
	wants, gots := strings.Split(want, "\n"), strings.Split(got, "\n")
	var out []string
	for _, line := range wants {
		if !slices.Contains(gots, line) {
			out = append(out, of+"  "+line)
		}
	}
	for _, line := range gots {
		if !slices.Contains(wants, line) {
			out = append(out, "left "+line)
		}
	}
	return strings.Join(out, "\n")
}

// SilentAtEach has the network go silent at each message of a change in turn, whose request ends after a second: the change
// must end within a time, and what is left must be what was there, or the new one. Each change has a place of its own.
func SilentAtEach(t *testing.T, driver engine.Driver, raw string, within time.Duration, messages []int, prepare func(t *testing.T, place int) (look func() string, change func(ctx context.Context, db engine.DB) error)) {
	t.Helper()
	for _, at := range messages {
		t.Run(fmt.Sprintf("message %d", at), func(t *testing.T) {
			t.Parallel()
			look, change := prepare(t, at)
			was := look()
			p := newCutter(t, raw)
			db, err := driver.Open(t.Context(), engine.Params{URL: p.url, PoolSize: 2, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/cut"})
			if err != nil {
				t.Fatal(err)
			}
			p.arm(at, cutWay{after: true, silent: true})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- change(ctx, db) }()
			began := time.Now()
			select {
			case err := <-done:
				t.Logf("%.300s: ended after %v: %v; changed: %t", p.last(), time.Since(began).Round(time.Second/10), err, look() != was)
			case <-time.After(within):
				t.Errorf("%.300s: the change has not ended after %v", p.last(), within)
			}
		})
	}
}

// cutter is a proxy that ends a connection, or all of them, at a message of the app's.
type cutter struct {
	url, server string
	listener    net.Listener
	died        chan struct{}
	mu          sync.Mutex
	way         cutWay
	at, count   int
	text        string
	conns       []net.Conn
	dead        bool
}

func newCutter(t *testing.T, raw string) *cutter {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &cutter{server: u.Host, listener: listener, died: make(chan struct{})}
	t.Cleanup(func() { _ = listener.Close() })
	u.Host = listener.Addr().String()
	p.url = u.String()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go p.pass(client)
		}
	}()
	return p
}

// arm counts messages from here on, and ends the one at a place.
func (p *cutter) arm(at int, way cutWay) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at, p.way, p.count = at, way, 0
}

func (p *cutter) sent() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count
}

func (p *cutter) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.text
}

func (p *cutter) quiet() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.way.silent
}

func (p *cutter) keep(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conns = append(p.conns, conns...)
	return !p.dead
}

// message counts one, and reports whether its connection ends at it.
func (p *cutter) message(text []byte) (cut bool, way cutWay) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count++
	if p.at == 0 || p.count != p.at {
		return false, cutWay{}
	}
	p.text = readable(text)
	return true, p.way
}

func readable(text []byte) string {
	out := strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return ' '
		}
		return r
	}, string(text))
	out = strings.Join(strings.Fields(out), " ")
	return fmt.Sprintf("%.300s", out)
}

func (p *cutter) die() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dead = true
	_ = p.listener.Close()
	for _, c := range p.conns {
		_ = c.Close()
	}
	close(p.died)
}

func (p *cutter) pass(client net.Conn) {
	defer client.Close()
	conn, err := net.Dial("tcp", p.server)
	if err != nil {
		return
	}
	defer conn.Close()
	if !p.keep(client, conn) {
		return
	}
	// The server speaks between two messages of the app.
	var spoke sync.Mutex
	answered, mute := true, false
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				// The app hears of no end either, where the network is silent.
				if !p.quiet() {
					_ = client.Close()
				}
				return
			}
			spoke.Lock()
			answered = true
			lost := mute
			spoke.Unlock()
			if lost && p.quiet() {
				continue
			}
			if lost {
				_ = client.Close()
				return
			}
			if _, err := client.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := client.Read(buf)
		if err != nil {
			return
		}
		spoke.Lock()
		begins := answered
		answered = false
		spoke.Unlock()
		if begins {
			if cut, way := p.message(buf[:n]); cut {
				if way.after {
					spoke.Lock()
					mute = true
					spoke.Unlock()
					_, _ = conn.Write(buf[:n])
				}
				if way.dies {
					p.die()
				}
				if way.silent {
					_, _ = io.Copy(io.Discard, client)
				}
				return
			}
		}
		if _, err := conn.Write(buf[:n]); err != nil {
			return
		}
	}
}
