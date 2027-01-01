package across

import (
	"fmt"
	"io"
	"math"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

const manyRows = 5_000_000

// big makes a view of five million rows, which the server makes as they are read and keeps nowhere, and says nothing of
// their number.
func (p *place) big(t *testing.T) {
	t.Helper()
	digits, view := p.quoted("digits"), p.quoted("big")
	made := []string{"CREATE TABLE " + digits + " (n int NOT NULL)"}
	for n := range 10 {
		made = append(made, fmt.Sprintf("INSERT INTO %s (n) VALUES (%d)", digits, n))
	}
	var id, from []string
	for i := range 7 {
		of := string(rune('a' + i))
		id, from = append(id, fmt.Sprintf("%d * %s.n", int(math.Pow10(i)), of)), append(from, digits+" "+of)
	}
	p.run(t, append(made, "CREATE VIEW "+view+" AS SELECT "+strings.Join(id, " + ")+" AS id, 'some words of a row' AS words FROM "+strings.Join(from, ", ")+" WHERE g.n < 5")...)
}

// connectionsOf has one source alone, by the server's name.
func (s *server) connectionsOf(db engine.DB) *connections {
	return &connections{open: []Source{{ID: s.name, Name: s.name, DB: db, Engine: s.engine}}}
}

// eachServer runs a test on each of the servers that are reached by a network, one after another.
func eachServer(t *testing.T, schema string, test func(t *testing.T, s *server, p *place)) {
	for i := range testServers {
		s := &testServers[i]
		if s.env == "" {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			p := s.place(t, schema)
			p.big(t)
			test(t, s, p)
		})
	}
}

// peak is the most memory that fn held at once, Go's and SQLite's, as far as was seen.
func peak(fn func()) uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	before, most := m.HeapAlloc, uint64(0)
	ended, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			runtime.ReadMemStats(&m)
			if now := m.HeapAlloc + uint64(sqlite.MemoryUsed()); now > before {
				most = max(most, now-before)
			}
			select {
			case <-ended:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	fn()
	close(ended)
	<-done
	return most
}

func run(t *testing.T, c *connections, sql string, large bool) (*outcome, error) {
	t.Helper()
	console, err := Open(c).Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for {
		out, err := answer(t.Context(), console, engine.ExecParams{SQL: sql, MaxRows: 100, CountAll: true, LargeReads: large})
		if !tooYoung(err) {
			return out, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// tooYoung is Oracle's refusal, for a few seconds, to read a table that was just made in a snapshot.
func tooYoung(err error) bool {
	return err != nil && strings.Contains(err.Error(), "table definition has changed")
}

// TestManyRows reads more rows than a statement may keep, in memory that does not grow with them.
func TestManyRows(t *testing.T) {
	eachServer(t, "dbselect_across_big", func(t *testing.T, s *server, p *place) {
		c := s.connectionsOf(p.db)
		big := s.name + "." + p.schema + ".big"

		out, err := run(t, c, "SELECT count(*) FROM "+big, false)
		if large, ok := err.(*LargeRead); !ok || large.Rows >= 0 || len(large.Reads) != 1 || len(out.rows) != 0 {
			t.Errorf("unasked it answers %v, %v", out.rows, err)
		}

		start := time.Now()
		most := peak(func() { out, err = run(t, c, "SELECT count(*), sum(id), min(id), max(id), max(words) FROM "+big, true) })
		if want := fmt.Sprintf("%d|%d|0|%d|some words of a row", manyRows, manyRows*(manyRows-1)/2, manyRows-1); err != nil || len(out.rows) != 1 || out.rows[0] != want {
			t.Fatalf("got %v, %v, want %s", out.rows, err, want)
		}
		if read := out.reads[0]; read.GetRows() != manyRows || !read.GetEnded() || read.GetTimes() != 1 {
			t.Errorf("the read is said to be %v", read)
		}
		t.Logf("%d rows in %v, %d MB of memory at most", manyRows, time.Since(start).Round(time.Millisecond), most>>20)
		if most > 200<<20 {
			t.Errorf("it took %d MB of memory", most>>20)
		}

		start = time.Now()
		if out, err := run(t, c, "SELECT id FROM "+big+" LIMIT 3", false); err != nil || len(out.rows) != 3 || out.reads[0].GetRows() > manyRows/2 {
			t.Errorf("three rows are %v of %v, %v", out.rows, out.reads, err)
		}
		t.Logf("three rows in %v", time.Since(start).Round(time.Millisecond))
	})
}

// TestMemoryLimit has a statement that would keep more than it may end with a refusal, which says what to do.
func TestMemoryLimit(t *testing.T) {
	s := &testServers[0]
	p := s.place(t, "dbselect_across_limit")
	p.big(t)
	c := s.connectionsOf(p.db)
	big := s.name + "." + p.schema + ".big"
	held, used := heldMemory, sqlMemory
	t.Cleanup(func() { heldMemory, sqlMemory = held, used })
	tests := map[string]struct {
		sql, want  string
		held, used int64
	}{
		"rows looked up in":   {sql: "SELECT count(*) FROM " + big + " a JOIN " + big + " b ON a.id = b.id", want: "the rows kept of postgres.dbselect_across_limit.big and the other tables need more than 64 MB of memory", held: 64 << 20, used: used},
		"rows with no number": {sql: "SELECT count(*) FROM " + big + " a FULL JOIN " + big + " b ON a.id = b.id", want: "need more than 64 MB of memory", held: 64 << 20, used: used},
		"a sort":              {sql: "SELECT id, words FROM " + big + " ORDER BY words, id DESC", want: "the statement needs more than 64 MB of memory to sort or group its rows", held: held, used: 64 << 20},
		"a group":             {sql: "SELECT id, count(*) FROM " + big + " GROUP BY id", want: "the statement needs more than 64 MB of memory to sort or group its rows", held: held, used: 64 << 20},
		"distinct values":     {sql: "SELECT count(DISTINCT id) FROM " + big, want: "the statement needs more than 16 MB of memory to sort or group its rows", held: held, used: 16 << 20},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			heldMemory, sqlMemory = tt.held, tt.used
			var out *outcome
			var err error
			most := peak(func() { out, err = run(t, c, tt.sql, true) })
			if err == nil || !strings.Contains(err.Error(), tt.want) || len(out.rows) != 0 {
				t.Errorf("got %d rows and %v, want %q", len(out.rows), err, tt.want)
			}
			t.Logf("%d MB of memory at most", most>>20)
			if most > 400<<20 {
				t.Errorf("it took %d MB of memory", most>>20)
			}
		})
	}
}

// relay stands between the app and a server, and can go away in the middle of an answer.
type relay struct {
	listener net.Listener
	to       string
	// sent is how many bytes came from the server.
	sent atomic.Int64
	// after is how many it lets pass before it cuts every connection, 0 for all.
	after atomic.Int64
	// reset ends a connection as a crash does, and not as a server that closes it.
	reset bool

	mu    sync.Mutex
	conns map[net.Conn]bool
}

func newRelay(t *testing.T, reset bool) *relay {
	t.Helper()
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &relay{listener: l, conns: map[net.Conn]bool{}, reset: reset}
	t.Cleanup(func() {
		_ = l.Close()
		r.cut()
	})
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			go r.carry(in)
		}
	}()
	return r
}

func (r *relay) by(host string) string {
	r.to = host
	return fmt.Sprintf("localhost:%d", r.listener.Addr().(*net.TCPAddr).Port)
}

func (r *relay) carry(in net.Conn) {
	out, err := net.Dial("tcp", r.to)
	if err != nil {
		_ = in.Close()
		return
	}
	r.mu.Lock()
	r.conns[in], r.conns[out] = true, true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.conns, in)
		delete(r.conns, out)
		r.mu.Unlock()
		_, _ = in.Close(), out.Close()
	}()
	go func() {
		_, _ = io.Copy(out, in)
		_ = out.Close()
	}()
	part := make([]byte, 16<<10)
	for {
		n, err := out.Read(part)
		if n > 0 {
			if _, err := in.Write(part[:n]); err != nil {
				return
			}
			if sent, after := r.sent.Add(int64(n)), r.after.Load(); after > 0 && sent > after {
				r.cut()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (r *relay) cut() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.conns {
		if of, ok := c.(*net.TCPConn); ok && r.reset {
			_ = of.SetLinger(0)
		}
		_ = c.Close()
	}
}

// TestServerGone has a server go away in the middle of its rows: the statement ends with an error that names the
// connection and the table, whatever rows it had given.
func TestServerGone(t *testing.T) {
	eachServer(t, "dbselect_across_gone", func(t *testing.T, s *server, p *place) {
		for name, reset := range map[string]bool{"closed": false, "reset": true} {
			t.Run(name, func(t *testing.T) {
				r := newRelay(t, reset)
				c := s.connectionsOf(s.open(t, r.by))
				c.add(t, "here", lite(t, "CREATE TABLE ids (id INTEGER PRIMARY KEY)", "INSERT INTO ids VALUES (1), (4000000)"))
				big := s.name + "." + p.schema + ".big"
				if out, err := run(t, c, "SELECT id FROM "+big+" LIMIT 1", true); err != nil || len(out.rows) != 1 {
					t.Fatalf("before it goes: %v, %v", out.rows, err)
				}
				for _, sql := range []string{
					"SELECT count(*), sum(id) FROM " + big,
					"SELECT i.id, b.words FROM " + big + " b CROSS JOIN here.ids i ON i.id = b.id",
				} {
					r.after.Store(r.sent.Load() + 4<<20)
					start := time.Now()
					out, err := run(t, c, sql, true)
					r.after.Store(0)
					if err == nil || !strings.Contains(strings.ToLower(err.Error()), s.name+"."+strings.ToLower(p.schema)+".big: ") {
						t.Errorf("%s: answered %v, %v", sql, out.rows, err)
					}
					t.Logf("%v after %v", err, time.Since(start).Round(time.Millisecond))
					// The connections that were open are found dead one at a time.
					for start := time.Now(); ; {
						out, err := run(t, c, "SELECT count(*) FROM "+s.name+"."+p.schema+".digits", true)
						if err == nil && out.rows[0] == "10" {
							break
						}
						if time.Since(start) > 10*time.Second {
							t.Fatalf("once it is back: %v, %v", out.rows, err)
						}
					}
				}
			})
		}
	})
}

// working counts the server's sessions that run a statement of the test's view.
var working = map[dbselectv1.Engine]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: "SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%dbselect_across_stop%big%' AND pid <> pg_backend_pid()",
	dbselectv1.Engine_ENGINE_MYSQL:      "SELECT count(*) FROM information_schema.processlist WHERE info LIKE '%dbselect_across_stop%big%' AND id <> connection_id()",
	dbselectv1.Engine_ENGINE_MARIADB:    "SELECT count(*) FROM information_schema.processlist WHERE info LIKE '%dbselect_across_stop%big%' AND id <> connection_id()",
	dbselectv1.Engine_ENGINE_SQLSERVER:  "SELECT count(*) FROM sys.dm_exec_requests r CROSS APPLY sys.dm_exec_sql_text(r.sql_handle) t WHERE t.text LIKE '%dbselect[_]across[_]stop%big%' AND r.session_id <> @@SPID",
	dbselectv1.Engine_ENGINE_ORACLE:     "SELECT count(*) FROM v$session s JOIN v$sqlarea q ON q.sql_id = s.sql_id WHERE s.status = 'ACTIVE' AND q.sql_text LIKE '%DBSELECT_ACROSS_STOP%BIG%' AND s.sid <> SYS_CONTEXT('USERENV', 'SID')",
}

// TestCancelled stops a statement, and with it what every server does for it.
func TestCancelled(t *testing.T) {
	eachServer(t, "dbselect_across_stop", func(t *testing.T, s *server, p *place) {
		busy := func() string {
			console, err := p.db.Console(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			out, err := answer(t.Context(), console, engine.ExecParams{SQL: working[s.engine], MaxRows: 1})
			if err != nil {
				t.Fatal(err)
			}
			return out.rows[0]
		}
		r := newRelay(t, false)
		d := Open(s.connectionsOf(s.open(t, r.by)))
		big := s.name + "." + p.schema + ".big"
		for name, sql := range map[string]string{
			"streaming":   "SELECT count(*), sum(id) FROM " + big,
			"into memory": "SELECT count(*) FROM " + big + " a FULL JOIN " + big + " b ON a.id + b.id < 0",
		} {
			t.Run(name, func(t *testing.T) {
				console, err := d.Console(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				var out *outcome
				var done chan struct{}
				begin := func() {
					done = make(chan struct{})
					go func() {
						defer close(done)
						out, err = answer(t.Context(), console, engine.ExecParams{QueryID: "stop me", SQL: sql, MaxRows: 10, CountAll: true, LargeReads: true})
					}()
				}
				from := r.sent.Load()
				begin()
				for r.sent.Load() < from+2<<20 {
					select {
					case <-done:
						if !tooYoung(err) {
							t.Fatalf("it ended: %v, %v", out, err)
						}
						begin()
					case <-time.After(5 * time.Millisecond):
					}
				}
				// Between two parts of its rows a server may have nothing to do.
				for begun := time.Now(); busy() == "0"; {
					if time.Since(begun) > 5*time.Second {
						t.Fatal("the server is not seen to run it")
					}
				}
				start := time.Now()
				if !d.Cancel("stop me") {
					t.Fatal("it does not run")
				}
				<-done
				if err == nil || !strings.Contains(err.Error(), "cancelled") || len(out.rows) > 0 {
					t.Errorf("stopped, it answers %v, %v", out.rows, err)
				}
				answered := time.Since(start)
				for busy() != "0" {
					if time.Since(start) > 20*time.Second {
						t.Fatal("the server runs it on")
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Logf("stopped in %v, and at the server in %v", answered.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
			})
		}
	})
}
