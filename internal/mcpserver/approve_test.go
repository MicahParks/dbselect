package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/secret"
)

// asking is offered with one more connection, whose writes a person approves.
func asking(t *testing.T) config.Config {
	t.Helper()
	cfg := offered(t)
	cfg.Connections = append(cfg.Connections, config.Connection{Name: "guarded", Engine: "sqlite", File: seeded(t), MCP: config.MCPApproveWrites})
	return cfg
}

// person watches the window's list of requests.
type person struct {
	approvals *approval.Broker
	close     func()

	mu    sync.Mutex
	shown []approval.Approval
	seen  map[string]bool
}

// person opens the app's window.
func (s *testServer) person(t *testing.T) *person {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	p := &person{approvals: s.approvals, close: cancel, seen: make(map[string]bool)}
	open := make(chan struct{})
	var once sync.Once
	go func() {
		_ = s.approvals.Watch(ctx, func(all []approval.Approval) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.shown = all
			once.Do(func() { close(open) })
			return nil
		})
	}()
	<-open
	return p
}

func (p *person) record() []approval.Approval {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.shown
}

// waits is a request that waits, and that waits has not returned before.
func (p *person) waits(t *testing.T) approval.Approval {
	t.Helper()
	for range 500 {
		for _, a := range p.record() {
			if a.State == dbselectv1.ApprovalState_APPROVAL_STATE_WAITING && !p.seen[a.ID] {
				p.seen[a.ID] = true
				return a
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no request reached the window")
	return approval.Approval{}
}

// became is the request called id once it is state.
func (p *person) became(t *testing.T, id string, state dbselectv1.ApprovalState) approval.Approval {
	t.Helper()
	var last approval.Approval
	for range 500 {
		for _, a := range p.record() {
			if a.ID == id {
				last = a
			}
		}
		if last.State == state {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the request is %v, want %v", last.State, state)
	return last
}

func (p *person) approve(t *testing.T, a approval.Approval) {
	t.Helper()
	if err := p.approvals.Approve(a.ID, a.Text); err != nil {
		t.Fatal(err)
	}
}

// answer is what a call came back with.
type answer struct {
	text   string
	failed bool
	out    resultsOut
}

// begin runs a tool while the test goes on.
func begin(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) <-chan answer {
	t.Helper()
	answers := make(chan answer, 1)
	go func() {
		var a answer
		defer func() { answers <- a }()
		a.text, a.failed = call(t, session, tool, args, &a.out)
	}()
	return answers
}

func write(sql string) map[string]any {
	return map[string]any{"connection": "guarded", "sql": sql}
}

// names are the people of a connection's file, as another program reads them.
func (s *testServer) names(t *testing.T, connection string) string {
	t.Helper()
	entry, _ := s.store.Config().Connection(connection)
	db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: entry.File, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	results, err := s.run(t.Context(), db, engine.ExecParams{SQL: "SELECT name FROM people ORDER BY name"}, "")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(results[0].Rows)
	return string(got)
}

const seededNames = `[["Ada"],["Alan"],["Grace"]]`

func TestApproveAWrite(t *testing.T) {
	s := start(t, asking(t))
	p, session := s.person(t), s.client(t)
	const sql = "INSERT INTO people (name, score) VALUES ('Linus', 3), ('Margaret', 5);\n\nDELETE FROM people WHERE name = 'Alan';\nSELECT count(*) FROM people -- and no more"
	answers := begin(t, session, "execute", write(sql))
	asked := p.waits(t)
	if asked.Text != sql || asked.Connection != "guarded" || asked.Engine != dbselectv1.Engine_ENGINE_SQLITE || asked.Client != "test" || !strings.HasSuffix(asked.Database, ".db") {
		t.Errorf("the window shows %+v", asked)
	}
	if got := s.names(t, "guarded"); got != seededNames {
		t.Errorf("while the request waits the table holds %s", got)
	}
	// Reads go on while a write waits.
	if text, failed := call(t, session, "query", write("SELECT 1"), nil); failed {
		t.Errorf("a read while a write waits: %s", text)
	}
	p.approve(t, asked)
	a := <-answers
	if a.failed || len(a.out.Results) != 3 || a.out.Results[0].RowsAffected != 2 {
		t.Fatalf("failed = %v: %s", a.failed, a.text)
	}
	if got := s.names(t, "guarded"); got != `[["Ada"],["Grace"],["Linus"],["Margaret"]]` {
		t.Errorf("the table holds %s", got)
	}
	ran := p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_DONE)
	want := []approval.Outcome{{Statement: 1, Command: "INSERT 2", RowsAffected: 2}, {Statement: 2, Command: "DELETE 1", RowsAffected: 1}, {Statement: 3, Command: "SELECT 1"}}
	if len(ran.Outcomes) != len(want) {
		t.Fatalf("outcomes = %+v", ran.Outcomes)
	}
	for i := range want {
		if got := ran.Outcomes[i]; got.Statement != want[i].Statement || got.Command != want[i].Command || i < 2 && got.RowsAffected != want[i].RowsAffected {
			t.Errorf("outcome %d = %+v, want %+v", i, got, want[i])
		}
	}

	// The same text again is another request.
	again := begin(t, session, "execute", write(sql))
	second := p.waits(t)
	if second.ID == asked.ID {
		t.Error("the second request took the first's approval")
	}
	if err := p.approvals.Refuse(second.ID, ""); err != nil {
		t.Fatal(err)
	}
	if a := <-again; !a.failed || !strings.Contains(a.text, `Nothing ran on "guarded": the person at dbSelect refused`) || strings.Contains(a.text, "They said") {
		t.Errorf("failed = %v: %s", a.failed, a.text)
	}
}

func TestNotApproved(t *testing.T) {
	const sql = "DELETE FROM people"
	const change = "secret-change"
	set := func(t *testing.T, s *testServer, change func(c *config.Connection)) {
		t.Helper()
		_, err := s.store.Update(func(c *config.Config) error {
			change(&c.Connections[len(c.Connections)-1])
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	tests := map[string]struct {
		expiry time.Duration
		answer func(t *testing.T, s *testServer, p *person, a approval.Approval)
		state  dbselectv1.ApprovalState
		want   string
	}{
		"refused, with a reason": {
			answer: func(t *testing.T, _ *testServer, p *person, a approval.Approval) {
				if err := p.approvals.Refuse(a.ID, "add a WHERE clause"); err != nil {
					t.Error(err)
				}
			},
			state: dbselectv1.ApprovalState_APPROVAL_STATE_REFUSED,
			want:  "refused this request, and the same request would only ask them again. They said: add a WHERE clause",
		},
		"expired": {
			expiry: 300 * time.Millisecond,
			answer: func(*testing.T, *testServer, *person, approval.Approval) {},
			state:  dbselectv1.ApprovalState_APPROVAL_STATE_EXPIRED,
			want:   "nobody approved or refused the request in dbSelect's window within 300ms, so it expired",
		},
		"dbSelect quits": {
			answer: func(_ *testing.T, _ *testServer, p *person, _ approval.Approval) { p.approvals.Close() },
			state:  dbselectv1.ApprovalState_APPROVAL_STATE_CLOSED,
			want:   "dbSelect quit while the request waited",
		},
		"another text than the one shown": {
			answer: func(t *testing.T, _ *testServer, p *person, a approval.Approval) {
				if err := p.approvals.Approve(a.ID, "SELECT 1"); err == nil {
					t.Error("an approval of another text was taken")
				}
				p.approvals.Close()
			},
			state: dbselectv1.ApprovalState_APPROVAL_STATE_CLOSED,
			want:  "Nothing ran",
		},
		"AI access turned off as it waits": {
			answer: func(t *testing.T, s *testServer, p *person, a approval.Approval) {
				set(t, s, func(c *config.Connection) { c.MCP = "" })
				if err := p.approvals.Approve(a.ID, a.Text); err == nil {
					t.Error("an approval was taken after access was turned off")
				}
			},
			state: dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED,
			want:  "its settings in dbSelect changed after the request was shown",
		},
		"the connection leads elsewhere as it waits": {
			answer: func(t *testing.T, s *testServer, p *person, a approval.Approval) {
				other := seeded(t)
				set(t, s, func(c *config.Connection) { c.File = other })
				if err := p.approvals.Approve(a.ID, a.Text); err == nil {
					t.Error("an approval was taken for another database")
				}
			},
			state: dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED,
			want:  "its settings in dbSelect changed after the request was shown",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := asking(t)
			approvals := approval.New()
			if tt.expiry != 0 {
				approvals = approval.NewExpiring(tt.expiry)
			}
			store := config.New(filepath.Join(t.TempDir(), "config.json"), cfg)
			s := startAsking(t, store, secret.File(filepath.Join(t.TempDir(), "keyring.json")), drivers, approvals)
			p := s.person(t)
			answers := begin(t, s.client(t), "execute", write(sql+" /* "+change+" */"))
			asked := p.waits(t)
			tt.answer(t, s, p, asked)
			a := <-answers
			if !a.failed || !strings.HasPrefix(a.text, `Nothing ran on "guarded": `) || !strings.Contains(a.text, tt.want) {
				t.Errorf("failed = %v: %s", a.failed, a.text)
			}
			p.became(t, asked.ID, tt.state)
			s.store = config.New("", cfg)
			if got := s.names(t, "guarded"); got != seededNames {
				t.Errorf("the table holds %s", got)
			}
			if log := s.logged.String(); !strings.Contains(log, "tool=execute") || strings.Contains(log, change) || strings.Contains(log, "WHERE clause") {
				t.Errorf("the log holds what was asked or decided, or nothing:\n%s", log)
			}
		})
	}

	t.Run("with no window open", func(t *testing.T) {
		store := config.New(filepath.Join(t.TempDir(), "config.json"), asking(t))
		s := startAsking(t, store, secret.File(filepath.Join(t.TempDir(), "keyring.json")), drivers, approval.NewExpiring(500*time.Millisecond))
		text, failed := call(t, s.client(t), "execute", write(sql), nil)
		if !failed || !strings.Contains(text, "dbSelect had no window open to approve it in") || s.names(t, "guarded") != seededNames {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})
}

// A request made before a window is open waits for one.
func TestAWindowOpensLater(t *testing.T) {
	s := start(t, asking(t))
	answers := begin(t, s.client(t), "execute", write("DELETE FROM people WHERE name = 'Ada'"))
	time.Sleep(200 * time.Millisecond)
	p := s.person(t)
	p.approve(t, p.waits(t))
	if a := <-answers; a.failed {
		t.Error(a.text)
	}
}

// A person approves one of two that wait, and the other goes on waiting.
func TestTwoWritesAtOnce(t *testing.T) {
	s := start(t, asking(t))
	p := s.person(t)
	first := begin(t, s.client(t), "execute", write("DELETE FROM people WHERE name = 'Ada'"))
	one := p.waits(t)
	second := begin(t, s.client(t), "execute", write("DELETE FROM people WHERE name = 'Alan'"))
	two := p.waits(t)
	p.approve(t, two)
	if a := <-second; a.failed {
		t.Fatal(a.text)
	}
	if got := s.names(t, "guarded"); got != `[["Ada"],["Grace"]]` {
		t.Errorf("the table holds %s", got)
	}
	p.became(t, one.ID, dbselectv1.ApprovalState_APPROVAL_STATE_WAITING)
	p.approve(t, one)
	if a := <-first; a.failed {
		t.Fatal(a.text)
	}
	if got := s.names(t, "guarded"); got != `[["Grace"]]` {
		t.Errorf("the table holds %s", got)
	}
}

// Only what the database refuses read-only, or what comes through execute, is put to the person: query never asks.
func TestQueryNeverWritesWhereAPersonApproves(t *testing.T) {
	s := start(t, asking(t))
	p, session := s.person(t), s.client(t)
	tests := map[string]string{
		"a write":            "DELETE FROM people",
		"a write in a CTE":   "WITH gone AS (SELECT 1) DELETE FROM people",
		"a write after":      "SELECT 1; DELETE FROM people",
		"a pragma's write":   "PRAGMA user_version = 7",
		"leaving read-only":  "PRAGMA query_only = 0; DELETE FROM people",
		"a write returning":  "DELETE FROM people RETURNING name",
		"another file's DDL": "ATTACH ':memory:' AS m; CREATE TABLE main.x (y int)",
	}
	for name, sql := range tests {
		t.Run(name, func(t *testing.T) {
			if text, failed := call(t, session, "query", write(sql), nil); !failed {
				t.Errorf("it ran: %s", text)
			}
		})
	}
	if text, failed := call(t, session, "query", write("SELECT name FROM people"), nil); failed || !strings.Contains(text, "Grace") {
		t.Errorf("a read: failed = %v: %s", failed, text)
	}
	if got := p.record(); len(got) != 0 {
		t.Errorf("query asked for %+v", got)
	}
	if got := s.names(t, "guarded"); got != seededNames {
		t.Errorf("the table holds %s", got)
	}
}

// partly is SQLite as an engine that lets some write through a read-only statement declares itself.
type partly struct{ sqlite.Driver }

func (d partly) Traits() []engine.Traits {
	traits := d.Driver.Traits()
	for i := range traits {
		traits[i].Support = slices.Clone(traits[i].Support)
		for j, s := range traits[i].Support {
			if s.Capability == dbselectv1.Capability_CAPABILITY_AI_READ_ONLY {
				traits[i].Support[j] = engine.Partial(s.Capability, "a sequence still moves")
			}
		}
	}
	return traits
}

// Where the database does not refuse every write in a statement run read-only, none is known to read, and every one
// waits.
func TestApproveWithoutReadOnly(t *testing.T) {
	for name, driver := range map[string]engine.Driver{"none": enginetest.Bare{Driver: sqlite.Driver{}}, "in part": partly{}} {
		t.Run(name, func(t *testing.T) { testApproveWithoutReadOnly(t, driver) })
	}
}

func testApproveWithoutReadOnly(t *testing.T, driver engine.Driver) {
	s := startWith(t, asking(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: driver})
	p, session := s.person(t), s.client(t)
	refused := map[string]struct {
		tool string
		args map[string]any
	}{
		"query":        {tool: "query", args: write("DELETE FROM people")},
		"a read":       {tool: "query", args: write("SELECT 1")},
		"create_chart": {tool: "create_chart", args: with(people("guarded"), "sql", "DELETE FROM people RETURNING name, score")},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			if text, failed := call(t, session, tt.tool, tt.args, nil); !failed || !strings.Contains(text, "execute") {
				t.Errorf("failed = %v: %s", failed, text)
			}
		})
	}
	if text, failed := call(t, session, "list_tables", map[string]any{"connection": "guarded"}, nil); failed {
		t.Errorf("list_tables: %s", text)
	}
	if got := p.record(); len(got) != 0 {
		t.Errorf("the window was asked for %+v", got)
	}
	answers := begin(t, session, "execute", write("SELECT name FROM people"))
	p.approve(t, p.waits(t))
	if a := <-answers; a.failed || !strings.Contains(a.text, "Grace") {
		t.Errorf("failed = %v: %s", a.failed, a.text)
	}
	if got := s.names(t, "guarded"); got != seededNames {
		t.Errorf("the table holds %s", got)
	}
}

// A client that stops waiting takes its request with it, however its protocol says so.
func TestTheClientStopsWaiting(t *testing.T) {
	const params = `"params":{"name":"execute","arguments":{"connection":"guarded","sql":"DELETE FROM people"}}`
	s := start(t, asking(t))
	p := s.person(t)
	post := func(ctx context.Context, agent, protocol, body string) <-chan string {
		answers := make(chan string, 1)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("User-Agent", agent)
		req.Header.Set("Mcp-Protocol-Version", protocol)
		go func() {
			var text []byte
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				text, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			answers <- string(text)
		}()
		return answers
	}

	t.Run("the SDK's client", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		session := s.client(t)
		done := make(chan error, 1)
		go func() {
			_, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "execute", Arguments: write("DELETE FROM people")})
			done <- err
		}()
		asked := p.waits(t)
		cancel()
		if err := <-done; err == nil {
			t.Error("the call was answered")
		}
		p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN)
	})
	t.Run("a dropped request of an older protocol", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		answers := post(ctx, "old/1.0", "2025-06-18", `{"jsonrpc":"2.0","id":7,"method":"tools/call",`+params+`}`)
		asked := p.waits(t)
		if asked.Client != "old/1.0" {
			t.Errorf("client = %q", asked.Client)
		}
		cancel()
		<-answers
		p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN)
	})
	t.Run("a cancel sent beside the call", func(t *testing.T) {
		answers := post(t.Context(), "old/1.0", "2025-06-18", `{"jsonrpc":"2.0","id":8,"method":"tools/call",`+params+`}`)
		asked := p.waits(t)
		// Another client's cancel, and one of another call, leave it waiting.
		<-post(t.Context(), "other/1.0", "2025-06-18", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":8}}`)
		<-post(t.Context(), "old/1.0", "2025-06-18", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":80}}`)
		p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_WAITING)
		<-post(t.Context(), "old/1.0", "2025-06-18", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":8}}`)
		p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN)
		<-answers
	})
	if got := s.names(t, "guarded"); got != seededNames {
		t.Errorf("the table holds %s", got)
	}
}

// A client that leaves while its approved write runs ends it in the database, and the record says that the client was
// told nothing of what had run.
func TestTheClientLeavesAWriteThatRuns(t *testing.T) {
	s := start(t, asking(t))
	p := s.person(t)
	ctx, cancel := context.WithCancel(t.Context())
	session := s.client(t)
	done := make(chan error, 1)
	go func() {
		_, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "execute", Arguments: write("DELETE FROM people WHERE name = 'Ada'; WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n; DELETE FROM people")})
		done <- err
	}()
	asked := p.waits(t)
	p.approve(t, asked)
	for range 1000 {
		if s.names(t, "guarded") != seededNames {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err == nil {
		t.Error("the call was answered")
	}
	ended := p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_FAILED)
	if !ended.ClientLeft || len(ended.Outcomes) == 0 || ended.Outcomes[0].RowsAffected != 1 {
		t.Errorf("client left = %v, outcomes = %+v, failure = %q", ended.ClientLeft, ended.Outcomes, ended.Failure)
	}
	if got := s.names(t, "guarded"); got != `[["Alan"],["Grace"]]` {
		t.Errorf("the table holds %s", got)
	}
}

// A person who stops an approved write that runs ends it in the database.
func TestStopAnApprovedWrite(t *testing.T) {
	s := start(t, asking(t))
	p := s.person(t)
	answers := begin(t, s.client(t), "execute", write("DELETE FROM people WHERE name = 'Ada'; WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n; DELETE FROM people"))
	asked := p.waits(t)
	p.approve(t, asked)
	p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING)
	for range 1000 {
		if s.names(t, "guarded") != seededNames {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The first statement is committed, and its answer on the way.
	time.Sleep(200 * time.Millisecond)
	if err := p.approvals.Stop(asked.ID); err != nil {
		t.Fatal(err)
	}
	a := <-answers
	if !a.failed || !strings.Contains(a.text, "stopped this as it ran") {
		t.Errorf("failed = %v: %s", a.failed, a.text)
	}
	ended := p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_FAILED)
	if ended.ClientLeft || len(ended.Outcomes) != 2 || ended.Outcomes[0].RowsAffected != 1 || !strings.Contains(ended.Outcomes[1].Error, "stopped") {
		t.Errorf("outcomes = %+v, failure = %q", ended.Outcomes, ended.Failure)
	}
	if got := s.names(t, "guarded"); got != `[["Alan"],["Grace"]]` {
		t.Errorf("the table holds %s", got)
	}
}

// A client that asks to hear of progress hears that its call waits, directly and through the bridge, and the window
// shows the client's own name either way.
func TestAWaitingCallTellsItsProgress(t *testing.T) {
	s := start(t, asking(t))
	p := s.person(t)
	directly := func(*testing.T) mcp.Transport {
		return &mcp.StreamableClientTransport{Endpoint: s.url, HTTPClient: &http.Client{Transport: &tracker{base: http.DefaultTransport, token: testToken}}, DisableStandaloneSSE: true}
	}
	bridged := func(t *testing.T) mcp.Transport { return bridgeTo(t, at(s.url)) }
	for name, tt := range map[string]struct {
		transport func(t *testing.T) mcp.Transport
		token     any
	}{
		"directly, a word":             {transport: directly, token: "p1"},
		"directly, a number":           {transport: directly, token: 7},
		"through the bridge, a word":   {transport: bridged, token: "p1"},
		"through the bridge, a number": {transport: bridged, token: 7},
	} {
		t.Run(name, func(t *testing.T) {
			heard := make(chan string, 16)
			client := mcp.NewClient(&mcp.Implementation{Name: "robot", Title: "Robot\u202e 9", Version: "1"}, &mcp.ClientOptions{
				ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
					heard <- req.Params.Message
				},
			})
			session, err := client.Connect(t.Context(), tt.transport(t), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close() }()
			params := &mcp.CallToolParams{Name: "execute", Arguments: write("DELETE FROM people WHERE name = 'Nobody'")}
			params.SetProgressToken(tt.token)
			done := make(chan *mcp.CallToolResult, 1)
			go func() {
				res, err := session.CallTool(t.Context(), params)
				if err != nil {
					t.Error(err)
				}
				done <- res
			}()
			asked := p.waits(t)
			if asked.Client != "Robot 9" {
				t.Errorf("client = %q", asked.Client)
			}
			select {
			case message := <-heard:
				if !strings.Contains(message, "Waiting for your user to approve or refuse this in dbSelect's window") {
					t.Errorf("message = %q", message)
				}
			case <-time.After(5 * time.Second):
				t.Error("the client heard nothing")
			}
			p.approve(t, asked)
			if res := <-done; res == nil || res.IsError {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

// No tool answers a request, and none restores a file.
func TestNoToolApproves(t *testing.T) {
	res, err := start(t, asking(t)).client(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if slices.ContainsFunc([]string{"approv", "refus", "restore", "decide"}, func(word string) bool { return strings.Contains(tool.Name, word) }) {
			t.Errorf("%s is a tool", tool.Name)
		}
	}
}

// moving is SQLite whose sessions report a login that may change beneath an entry that does not, as a command's or a
// service file's does.
type moving struct {
	sqlite.Driver
	user *atomic.Value
}

func (m moving) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := m.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return movingDB{db, m.user}, nil
}

type movingDB struct {
	engine.DB
	user *atomic.Value
}

func (d movingDB) Info() engine.Info {
	info := d.DB.Info()
	info.Username, _ = d.user.Load().(string)
	return info
}

func TestApprovedOnTheSessionShown(t *testing.T) {
	var user atomic.Value
	user.Store("app")
	s := startWith(t, asking(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: moving{user: &user}})
	p := s.person(t)
	answers := begin(t, s.client(t), "execute", write("DELETE FROM people"))
	asked := p.waits(t)
	if asked.Username != "app" {
		t.Errorf("the window shows the user %q", asked.Username)
	}
	user.Store("admin")
	p.approve(t, asked)
	if a := <-answers; !a.failed || !strings.Contains(a.text, `Nothing ran on "guarded"`) {
		t.Errorf("failed = %v: %s", a.failed, a.text)
	}
	p.became(t, asked.ID, dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED)
	if got := s.names(t, "guarded"); got != seededNames {
		t.Errorf("the table holds %s", got)
	}
}

// Reads and approved writes never share a database: the one reads are run on is held read-only for as long as it is
// open.
func TestReadsHaveASessionThatCannotWrite(t *testing.T) {
	s := start(t, asking(t))
	p, session := s.person(t), s.client(t)
	if text, failed := call(t, session, "query", write("SELECT 1"), nil); failed {
		t.Fatal(text)
	}
	answers := begin(t, session, "execute", write("SELECT 1"))
	p.approve(t, p.waits(t))
	if a := <-answers; a.failed {
		t.Fatal(a.text)
	}
	s.conns.mu.Lock()
	defer s.conns.mu.Unlock()
	for u, want := range map[use]bool{toRead: true, toWrite: false} {
		if o := s.conns.open[key{name: "guarded", use: u}]; o == nil || o.db.Info().ReadOnly != want {
			t.Errorf("the database of use %v: read-only is not %v", u, want)
		}
	}
}
