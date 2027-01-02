package enginetest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/undo"
)

// Commits is a server whose answer to a commit the suite holds back.
type Commits struct {
	Driver engine.Driver
	// URL is the server's, whose connections are not encrypted where Sent is set.
	URL string
	// Schema and Name are a table of one key, ID, a number.
	Schema, Name, ID string
	// Begin begins a transaction in a query tab, empty where the first statement does.
	Begin string
	// Create makes a table named by %s in a transaction, empty where a schema change is in none.
	Create string
	// Routine is one whose call the app commits, and which inserts its one argument.
	Routine string
	// Sent reports what a client sends that holds a commit. Without it, that is what it sends next once engine.Commit
	// has looked at its time.
	Sent func(sent []byte) bool
}

// SaysCommit is Sent of a client that sends a commit as text.
var SaysCommit = regexp.MustCompile(`(?i)\bcommit\b`).Match

// heldAnswer is what becomes of a server's answer to a commit.
type heldAnswer int

const (
	// passed comes through, late does once the commit's time is over, lost ends the connection in its place, and silent
	// leaves the client to wait.
	passed heldAnswer = iota
	late
	lost
	silent
)

// CommitHeard checks each way the app commits: one answered past its time limit is not said to have failed, one never
// answered says that it may have been kept, and one whose time was over before is not sent.
func CommitHeard(t *testing.T, c Commits) {
	direct := OpenURL(t, c.Driver, c.URL)
	ctx := t.Context()
	var ids atomic.Int64
	changes := func(id int64) engine.Changes {
		return engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
			dbselectv1.CellChange_builder{Column: new(c.ID), Value: dbselectv1.Cell_builder{Text: new(strconv.FormatInt(id, 10))}.Build()}.Build(),
		}}.Build()}}
	}
	plan := func(t *testing.T, id int64) []engine.Statement {
		t.Helper()
		stmts, err := direct.(engine.Editor).Plan(ctx, c.Schema, c.Name, changes(id))
		if err != nil {
			t.Fatal(err)
		}
		return stmts
	}
	type way struct {
		// open gives the commit of a change, which is made by then, and what drops one that was not sent.
		open func(t *testing.T, db engine.DB, id int64) (commit func(ctx context.Context) error, drop func())
		kept func(t *testing.T, id int64) bool
		// alone is one that a server refuses beside another.
		alone bool
	}
	// A second insert of a row that was kept is refused.
	kept := func(t *testing.T, id int64) bool {
		t.Helper()
		err := direct.(engine.Editor).Apply(ctx, plan(t, id))
		if err != nil && direct.Describe(err) == nil {
			t.Fatal(err)
		}
		return err != nil
	}
	made := func(id int64) string { return fmt.Sprintf("%s_%d", c.Name, id) }
	ways := map[string]way{
		"an edit": {kept: kept, open: func(t *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
			stmts := plan(t, id)
			return func(ctx context.Context) error { return db.(engine.Editor).Apply(ctx, stmts) }, func() {}
		}},
		"a query tab": {kept: kept, open: func(t *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
			console, err := db.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(console.Close)
			for _, sql := range []string{c.Begin, plan(t, id)[0].Display} {
				if sql == "" {
					continue
				}
				if failed := ranOn(t, console, sql); failed != nil {
					t.Fatal(failed)
				}
			}
			return console.(engine.Transactor).Commit, console.Close
		}},
	}
	if _, ok := direct.(engine.UndoableEditor); ok {
		ways["an edit that can be undone"] = way{kept: kept, open: func(t *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
			stmts := plan(t, id)
			return func(ctx context.Context) error {
				_, err := undo.Apply(ctx, db.(engine.UndoableEditor), c.Schema, c.Name, changes(id), stmts, nil)
				return err
			}, func() {}
		}}
		ways["an import"] = way{kept: kept, open: func(t *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
			i, err := db.(engine.Importer).BeginImport(ctx, c.Schema, c.Name, []string{c.ID})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(i.Rollback)
			cell := dbselectv1.Cell_builder{Text: new(strconv.FormatInt(id, 10))}.Build()
			if err := i.Insert(ctx, []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell}}.Build()}); err != nil {
				t.Fatal(err)
			}
			return i.Commit, i.Rollback
		}}
	}
	if _, ok := direct.(engine.CascadeDeleter); ok {
		ways["a delete that cascades"] = way{
			// A row that is gone can be inserted.
			kept: func(t *testing.T, id int64) bool { return !kept(t, id) },
			open: func(t *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
				if err := direct.(engine.Editor).Apply(ctx, plan(t, id)); err != nil {
					t.Fatal(err)
				}
				gone := engine.Changes{Deletes: []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: new(strconv.FormatInt(id, 10))}.Build()}}.Build()}}
				return func(ctx context.Context) error {
					_, _, _, err := db.(engine.CascadeDeleter).ApplyCascade(ctx, c.Schema, c.Name, gone)
					return err
				}, func() {}
			},
		}
	}
	if c.Routine != "" {
		routine := RoutineByID(t, direct, c.Schema, c.Routine)
		ways["a routine's call"] = way{kept: kept, open: func(_ *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
			return func(ctx context.Context) error {
				ran, err := callRoutine(ctx, db, routine, 1, "", map[int]string{0: strconv.FormatInt(id, 10)})
				if refused := ran.Refused; refused != nil && strings.Contains(refused.GetMessage(), engine.ErrCommitUnheard.Error()) {
					return engine.ErrCommitUnheard
				} else if refused != nil {
					return errors.New(refused.GetMessage())
				}
				return err
			}, func() {}
		}}
	}
	if c.Create != "" {
		ways["a schema change"] = way{
			alone: true,
			kept: func(t *testing.T, id int64) bool {
				t.Helper()
				_, err := direct.Relation(ctx, c.Schema, made(id))
				if err != nil && !errors.Is(err, engine.ErrRelationNotFound) {
					t.Fatal(err)
				}
				return err == nil
			},
			open: func(t *testing.T, db engine.DB, id int64) (func(context.Context) error, func()) {
				drop := func() {
					_, _ = direct.(engine.DDLApplier).ApplyDDL(context.WithoutCancel(ctx), []engine.Statement{engine.DDL(fmt.Sprintf(`DROP TABLE "%s"`, made(id)))})
				}
				// A run that was killed leaves its tables.
				drop()
				t.Cleanup(drop)
				return func(ctx context.Context) error {
					_, err := db.(engine.DDLApplier).ApplyDDL(ctx, []engine.Statement{engine.DDL(fmt.Sprintf(c.Create, `"`+made(id)+`"`))})
					return err
				}, func() {}
			},
		}
	}
	for name, w := range ways {
		t.Run(name, func(t *testing.T) {
			for what, held := range map[string]heldAnswer{"answered late": late, "whose connection is lost": lost, "never answered": silent} {
				t.Run(what, func(t *testing.T) {
					if !w.alone {
						t.Parallel()
					}
					h := &holding{sent: c.Sent}
					db := OpenURL(t, c.Driver, h.before(t, c.URL))
					// What a change asks of the table is known once some are made, and the last of its commits is its own.
					before := -1
					for last := 0; last != before; {
						last = before
						commit, _ := w.open(t, db, ids.Add(1))
						h.hold(passed, 0, nil)
						if err := commit(toldCommit{ctx, h}); err != nil {
							t.Fatal(err)
						}
						before = h.hold(passed, 0, nil) - 1
					}
					id := ids.Add(1)
					commit, _ := w.open(t, db, id)
					limited, over := context.WithCancel(ctx)
					defer over()
					h.hold(held, before, over)
					err := commit(toldCommit{limited, h})
					if limited.Err() == nil {
						t.Errorf("no commit was seen, and the answer is %v", err)
					}
					if held == late && err != nil || held != late && !errors.Is(err, engine.ErrCommitUnheard) {
						t.Errorf("the commit: %v", err)
					}
					if !w.kept(t, id) {
						t.Error("what was committed is not there")
					}
				})
			}
			t.Run("whose time is over", func(t *testing.T) {
				t.Parallel()
				id := ids.Add(1)
				over, cancel := context.WithCancel(ctx)
				commit, drop := w.open(t, OpenURL(t, c.Driver, c.URL), id)
				cancel()
				if err := commit(over); !errors.Is(err, context.Canceled) {
					t.Errorf("the commit: %v", err)
				}
				drop()
				if w.kept(t, id) {
					t.Error("the change was kept")
				}
			})
		})
	}
}

// ranOn runs sql on a console and returns the refusal.
func ranOn(t *testing.T, console engine.Console, sql string) error {
	t.Helper()
	var refused error
	err := console.Execute(t.Context(), engine.ExecParams{SQL: sql}, func(event *dbselectv1.ExecuteQueryResponse) error {
		if failed := event.GetFailed(); failed != nil {
			refused = errors.New(failed.GetError().GetMessage())
		}
		return nil
	})
	return errors.Join(err, refused)
}

// holding is a proxy before a server that holds back its answer to a commit.
type holding struct {
	sent func([]byte) bool
	// next is set where what is sent next is a commit.
	next atomic.Bool
	mu   sync.Mutex
	way  heldAnswer
	seen func()
	// answered is called, where it is set, once the server has answered what is held.
	answered func()
	// told is how many commits were about to be sent, of which the first passes are not meant.
	told, passes int
}

// toldCommit is the context of a change, which tells the proxy that its commit is about to be sent.
type toldCommit struct {
	context.Context
	h *holding
}

func (c toldCommit) Value(key any) any {
	if fmt.Sprintf("%T", key) == "engine.committing" {
		c.h.tell()
	}
	return c.Context.Value(key)
}

func (h *holding) tell() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.told++
	h.next.Store(h.told > h.passes)
}

// hold has the answer to each commit told after the next passes be way, and seen called as one is sent. It returns how
// many were told since it was last called.
func (h *holding) hold(way heldAnswer, passes int, seen func()) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	told := h.told
	h.way, h.passes, h.seen, h.told = way, passes, seen, 0
	h.next.Store(false)
	return told
}

// committed is what becomes of the answer to a commit that is sent.
func (h *holding) committed() heldAnswer {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.seen != nil {
		h.seen()
	}
	return h.way
}

// before is the URL of the proxy before the server at raw.
func (h *holding) before(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := u.Host
	u.Host = listener.Addr().String()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go h.pass(client, server)
		}
	}()
	return u.String()
}

func (h *holding) pass(client net.Conn, server string) {
	defer client.Close()
	conn, err := net.Dial("tcp", server)
	if err != nil {
		return
	}
	defer conn.Close()
	var held atomic.Int64
	go func() {
		defer conn.Close()
		buf := make([]byte, 64<<10)
		for {
			n, err := client.Read(buf)
			if err != nil {
				return
			}
			if next := h.next.Swap(false); h.sent == nil && next || h.sent != nil && h.sent(buf[:n]) {
				held.Store(int64(h.committed()))
			}
			if _, err := conn.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 64<<10)
	for quiet := false; ; {
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		way := heldAnswer(held.Swap(int64(passed)))
		if way != passed && h.answered != nil {
			h.answered()
		}
		switch way {
		case late:
			time.Sleep(time.Second)
		case lost:
			return
		case silent:
			quiet = true
		}
		if quiet {
			continue
		}
		if _, err := client.Write(buf[:n]); err != nil {
			return
		}
	}
}
