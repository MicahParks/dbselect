package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/folder"
	"github.com/MicahParks/dbselect/internal/secret"
)

const seedSQL = `CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, score INTEGER, extra JSON);
INSERT INTO people (name, score, extra) VALUES ('Ada', 9, '{"a": 1}'), ('Grace', 8, NULL), ('Alan', NULL, NULL);
CREATE TABLE pets (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL REFERENCES people (id), name TEXT);
CREATE INDEX pets_owner ON pets (owner_id);
CREATE VIEW scored AS SELECT name FROM people WHERE score IS NOT NULL`

var drivers = engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: sqlite.Driver{}}

// seeded is a SQLite file holding seedSQL's tables.
func seeded(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "notes.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: file})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = engine.Run(t.Context(), db, engine.ExecParams{SQL: seedSQL, MaxRows: 1}, func(event *dbselectv1.ExecuteQueryResponse) error {
		if event.HasFailed() {
			t.Fatalf("seeding: %v", event.GetFailed())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// offered is a config with a connection at each access level, and one whose URL holds a password.
// testToken is the MCP token of every config the tests start the server on.
const testToken = "test-token-test-token-test-token-test"

func offered(t *testing.T) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	cfg.Connections = []config.Connection{
		{Name: "notes", Engine: "sqlite", File: seeded(t), MCP: config.MCPReadOnly},
		{Name: "ledger", Engine: "sqlite", File: seeded(t), MCP: config.MCPReadWrite},
		{Name: "private", Engine: "sqlite", File: seeded(t)},
		{Name: "remote", URL: "postgres://admin:hunter2@db.example.com/prod", MCP: config.MCPReadOnly},
	}
	return cfg
}

type testServer struct {
	*Server
	url   string
	store *config.Store
	// secrets stands in for the machine's keyring: a file of the test's own.
	secrets secret.Store
	// logged is what the server logged.
	logged *lockedBuffer
}

func start(t *testing.T, cfg config.Config) *testServer {
	t.Helper()
	return startWith(t, cfg, drivers)
}

func startWith(t *testing.T, cfg config.Config, drivers engine.Drivers) *testServer {
	t.Helper()
	store := config.New(filepath.Join(t.TempDir(), "config.json"), cfg)
	secrets := secret.File(filepath.Join(t.TempDir(), "keyring.json"))
	return startAsking(t, store, secrets, drivers, approval.New())
}

func startAsking(t *testing.T, store *config.Store, secrets secret.Store, drivers engine.Drivers, approvals *approval.Broker) *testServer {
	t.Helper()
	logged := &lockedBuffer{}
	files := folder.New(store)
	s := New(store, secrets, drivers, chart.New(store, files), files, approvals, nil, slog.New(slog.NewTextHandler(logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(s.conns.closeAll)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return &testServer{Server: s, url: ts.URL, store: store, secrets: secrets, logged: logged}
}

// lockedBuffer is a buffer calls log to at once.
type lockedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// client is an AI client's session with the server.
func (s *testServer) client(t *testing.T) *mcp.ClientSession {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             s.url,
		HTTPClient:           &http.Client{Transport: &tracker{base: http.DefaultTransport, token: testToken}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// call runs a tool and returns its text and whether it reported an error. out, when given, takes its output.
func call(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any, out any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var text strings.Builder
	for _, content := range res.Content {
		if c, ok := content.(*mcp.TextContent); ok {
			text.WriteString(c.Text)
		}
	}
	if out != nil && res.StructuredContent != nil {
		data, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s: output %s: %v", tool, data, err)
		}
	}
	return text.String(), res.IsError
}

func TestTools(t *testing.T) {
	session := start(t, offered(t)).client(t)
	res, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	reads := map[string]bool{
		"list_connections": true, "list_tables": true, "describe_table": true, "query": true, "list_charts": true,
		"list_dashboards": true, "execute": false, "create_chart": false, "update_chart": false,
		"create_dashboard": false, "update_dashboard": false, "list_saved_queries": true, "compare_schemas": true,
		"dump_database": false, "schema_diagram": true, "list_dependencies": true,
	}
	if len(res.Tools) != len(reads) {
		t.Errorf("%d tools", len(res.Tools))
	}
	for _, tool := range res.Tools {
		want, ok := reads[tool.Name]
		if !ok {
			t.Errorf("an unexpected tool %q", tool.Name)
			continue
		}
		a := tool.Annotations
		if a == nil || a.Title == "" || a.ReadOnlyHint != want || tool.Description == "" {
			t.Errorf("%s: annotations = %+v", tool.Name, a)
			continue
		}
		// Only execute can change a database.
		if !want && (a.DestructiveHint == nil || *a.DestructiveHint != (tool.Name == "execute")) {
			t.Errorf("%s: destructive = %v", tool.Name, a.DestructiveHint)
		}
	}
}

func TestListConnections(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	var out listConnectionsOut
	text, failed := call(t, session, "list_connections", nil, &out)
	if failed {
		t.Fatal(text)
	}
	want := []connectionOut{
		{Name: "notes", Engine: "sqlite", Database: "notes.db", Access: "read-only"},
		{Name: "ledger", Engine: "sqlite", Database: "notes.db", Access: "read-write"},
		{Name: "remote", Engine: "postgresql", Access: "read-only"},
	}
	if !slices.Equal(out.Connections, want) || out.Note != "" {
		t.Errorf("connections = %+v", out)
	}
	for _, secret := range []string{"hunter2", "admin", "example.com", "private"} {
		if strings.Contains(text, secret) {
			t.Errorf("the list holds %q: %s", secret, text)
		}
	}

	t.Run("none turned on", func(t *testing.T) {
		cfg := offered(t)
		cfg.Connections = []config.Connection{{Name: "private", Engine: "sqlite", File: seeded(t)}}
		var out listConnectionsOut
		call(t, start(t, cfg).client(t), "list_connections", nil, &out)
		if len(out.Connections) != 0 || !strings.Contains(out.Note, "AI access") {
			t.Errorf("out = %+v", out)
		}
	})
}

func TestConnectionNotOffered(t *testing.T) {
	session := start(t, offered(t)).client(t)
	tests := map[string]struct {
		tool string
		args map[string]any
	}{
		"a query of one turned off":   {tool: "query", args: map[string]any{"connection": "private", "sql": "SELECT 1"}},
		"its tables":                  {tool: "list_tables", args: map[string]any{"connection": "private"}},
		"its table":                   {tool: "describe_table", args: map[string]any{"connection": "private", "schema": "main", "table": "people"}},
		"a write to it":               {tool: "execute", args: map[string]any{"connection": "private", "sql": "DELETE FROM people"}},
		"a name that is not saved":    {tool: "query", args: map[string]any{"connection": "nope", "sql": "SELECT 1"}},
		"a name that differs by case": {tool: "query", args: map[string]any{"connection": "Notes", "sql": "SELECT 1"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, tt.tool, tt.args, nil)
			if !failed || !strings.Contains(text, "list_connections") {
				t.Errorf("failed = %v: %s", failed, text)
			}
		})
	}
}

func TestStructure(t *testing.T) {
	session := start(t, offered(t)).client(t)

	t.Run("tables", func(t *testing.T) {
		var out listTablesOut
		if text, failed := call(t, session, "list_tables", map[string]any{"connection": "notes"}, &out); failed {
			t.Fatal(text)
		}
		if len(out.Schemas) != 1 || out.Schemas[0].Name != "main" {
			t.Fatalf("schemas = %+v", out.Schemas)
		}
		kinds := map[string]string{}
		for _, table := range out.Schemas[0].Tables {
			kinds[table.Name] = table.Kind + " " + strings.Join(table.Columns, ",")
		}
		if kinds["people"] != "table id,name,score,extra" || kinds["scored"] != "view name" || len(kinds) != 3 {
			t.Errorf("tables = %v", kinds)
		}
	})

	t.Run("one schema", func(t *testing.T) {
		var out listTablesOut
		if text, failed := call(t, session, "list_tables", map[string]any{"connection": "notes", "schema": "main"}, &out); failed || len(out.Schemas) != 1 {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if text, failed := call(t, session, "list_tables", map[string]any{"connection": "notes", "schema": "nope"}, nil); !failed || !strings.Contains(text, `no schema named "nope"`) {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})

	t.Run("a table", func(t *testing.T) {
		var out describeTableOut
		if text, failed := call(t, session, "describe_table", map[string]any{"connection": "notes", "schema": "main", "table": "pets"}, &out); failed {
			t.Fatal(text)
		}
		if out.Kind != "table" || !slices.Equal(out.PrimaryKey, []string{"id"}) || len(out.Columns) != 3 || out.Columns[1].Name != "owner_id" || out.Columns[1].Nullable || out.Definition != "" {
			t.Errorf("table = %+v", out)
		}
		if len(out.ForeignKeys) != 1 || out.ForeignKeys[0].ReferencesTable != "people" || !slices.Equal(out.ForeignKeys[0].Columns, []string{"owner_id"}) {
			t.Errorf("foreign keys = %+v", out.ForeignKeys)
		}
		if len(out.Indexes) != 1 || out.Indexes[0].Name != "pets_owner" {
			t.Errorf("indexes = %+v", out.Indexes)
		}
	})

	t.Run("a view", func(t *testing.T) {
		var out describeTableOut
		call(t, session, "describe_table", map[string]any{"connection": "notes", "schema": "main", "table": "scored"}, &out)
		if out.Kind != "view" || !strings.Contains(out.Definition, "score IS NOT NULL") {
			t.Errorf("view = %+v", out)
		}
	})

	t.Run("a table that is not there", func(t *testing.T) {
		text, failed := call(t, session, "describe_table", map[string]any{"connection": "notes", "schema": "main", "table": "nope"}, nil)
		if !failed || !strings.Contains(text, "list_tables") {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})
}

func TestQuery(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	query := func(connection, sql string, out *resultsOut) (string, bool) {
		return call(t, session, "query", map[string]any{"connection": connection, "sql": sql}, out)
	}
	// one is the result of a statement that returns one result set.
	one := func(out resultsOut) result {
		t.Helper()
		if len(out.Results) != 1 {
			t.Fatalf("results = %+v", out.Results)
		}
		return *out.Results[0]
	}

	t.Run("rows", func(t *testing.T) {
		var res resultsOut
		if text, failed := query("notes", "SELECT id, name, score, extra FROM people ORDER BY id", &res); failed {
			t.Fatal(text)
		}
		out := one(res)
		// SQLite types a result by its values, so its JSON arrives as the text it is stored as.
		got, _ := json.Marshal(out.Rows)
		if string(got) != `[[1,"Ada",9,"{\"a\": 1}"],[2,"Grace",8,null],[3,"Alan",null,null]]` {
			t.Errorf("rows = %s", got)
		}
		if out.Statement != 1 || out.Result != 0 || out.RowCount != 3 || out.Truncated || out.Command != "SELECT 3" || len(out.Columns) != 4 || out.Columns[1].Name != "name" {
			t.Errorf("result = %+v", out)
		}
	})

	t.Run("a number a float64 cannot hold", func(t *testing.T) {
		// The SDK decodes the output into float64s to check it against the schema, so the text is what the wire carries.
		text, failed := call(t, session, "query", map[string]any{"connection": "notes", "sql": "SELECT 9007199254740993 AS big, 0.5 AS half"}, nil)
		if failed || !strings.Contains(text, `[["9007199254740993",0.5]]`) {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})

	t.Run("more rows than asked for", func(t *testing.T) {
		var got resultsOut
		call(t, session, "query", map[string]any{"connection": "notes", "sql": "SELECT name FROM people ORDER BY id", "max_rows": 2}, &got)
		out := one(got)
		if len(out.Rows) != 2 || out.RowCount != 3 || !out.Truncated || out.Note != "Showing the first 2 of 3 rows. Raise max_rows, or narrow the query." {
			t.Errorf("result = %+v", out)
		}
	})

	t.Run("no more rows than dbSelect allows", func(t *testing.T) {
		_, err := s.store.Update(func(c *config.Config) error {
			c.MaxQueryRows = 1
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			_, _ = s.store.Update(func(c *config.Config) error {
				c.MaxQueryRows = config.Default().MaxQueryRows
				return nil
			})
		}()
		var got resultsOut
		call(t, session, "query", map[string]any{"connection": "notes", "sql": "SELECT name FROM people", "max_rows": 50}, &got)
		out := one(got)
		if len(out.Rows) != 1 || !out.Truncated || out.RowCount != 1 || !out.RowCountCapped || out.Command != "" {
			t.Errorf("result = %+v", out)
		}
		// The note names the setting, for the model to tell its user, and not max_rows, which is past the limit.
		for _, want := range []string{"first 1 of more than 1 rows. Narrow the query.", `General, "Rows kept from a query" (maxQueryRows in the config file)`} {
			if !strings.Contains(out.Note, want) {
				t.Errorf("note = %q, want %q in it", out.Note, want)
			}
		}
		if strings.Contains(out.Note, "max_rows") {
			t.Errorf("note = %q names max_rows", out.Note)
		}
	})

	refused := map[string]struct {
		connection string
		sql        string
		want       string
	}{
		"a write where access is read-only":          {connection: "notes", sql: "INSERT INTO people (name) VALUES ('no')", want: "readonly"},
		"a write where access is read-write":         {connection: "ledger", sql: "INSERT INTO people (name) VALUES ('no')", want: "readonly"},
		"a table dropped where access is read-write": {connection: "ledger", sql: "DROP TABLE pets", want: "readonly"},
		"two statements":                             {connection: "notes", sql: "SELECT 1; SELECT 2", want: "a call of its own"},
		"two statements where execute would do":      {connection: "ledger", sql: "SELECT 1; DELETE FROM people", want: "or use execute"},
		"SQL the database cannot read":               {connection: "notes", sql: "SELECT * FORM people", want: "syntax error"},
		"a table that is not there":                  {connection: "notes", sql: "SELECT * FROM nope", want: "no such table"},
		"no statement":                               {connection: "notes", sql: "-- nothing", want: "no statement"},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			text, failed := query(tt.connection, tt.sql, nil)
			if !failed || !strings.Contains(text, tt.want) {
				t.Errorf("failed = %v, want %q: %s", failed, tt.want, text)
			}
		})
	}
	for _, connection := range []string{"notes", "ledger"} {
		var out resultsOut
		query(connection, "SELECT count(*) FROM people", &out)
		if got, _ := json.Marshal(one(out).Rows); string(got) != "[[3]]" {
			t.Errorf("%s holds %s people after the refused writes", connection, got)
		}
	}
}

// recorder is SQLite keeping every Open's and every Execute's parameters, and counting the consoles closed.
type recorder struct {
	sqlite.Driver
	mu     sync.Mutex
	opened []engine.Params
	calls  []engine.ExecParams
	closed int
}

func (r *recorder) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	r.mu.Lock()
	r.opened = append(r.opened, p)
	r.mu.Unlock()
	db, err := r.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return recorded{DB: db, r: r}, nil
}

type recorded struct {
	engine.DB
	r *recorder
}

func (recorded) QueriesReadOnly() {}

func (d recorded) Console(ctx context.Context) (engine.Console, error) {
	console, err := d.DB.Console(ctx)
	if err != nil {
		return nil, err
	}
	return recordedConsole{Console: console, r: d.r}, nil
}

type recordedConsole struct {
	engine.Console
	r *recorder
}

func (c recordedConsole) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	c.r.mu.Lock()
	c.r.calls = append(c.r.calls, p)
	c.r.mu.Unlock()
	return c.Console.Execute(ctx, p, send)
}

func (c recordedConsole) Close() {
	c.r.mu.Lock()
	c.r.closed++
	c.r.mu.Unlock()
	c.Console.Close()
}

// vault is a server engine that opens SQLite's file whatever it is asked for, keeping the password each Open
// was given.
type vault struct {
	sqlite.Driver
	file      string
	mu        sync.Mutex
	passwords []string
}

func (v *vault) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	v.mu.Lock()
	v.passwords = append(v.passwords, p.Password)
	v.mu.Unlock()
	return v.Driver.Open(ctx, engine.Params{Engine: dbselectv1.Engine_ENGINE_SQLITE, File: v.file, PoolSize: p.PoolSize})
}

func (v *vault) opened() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.Join(v.passwords, " ")
}

// A saved connection whose password a command prints is opened with what the command prints, run at the dial.
func TestCommandPassword(t *testing.T) {
	driver := &vault{file: seeded(t)}
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPAuth = true, false
	cfg.Connections = []config.Connection{
		{
			Name: "prod", Engine: "postgresql", Host: "db.internal", Database: "app", Username: "reader",
			PasswordCommand: []string{"printf", `%s\n`, "hunter5", "a note"}, MCP: config.MCPReadWrite,
		},
		{
			Name: "locked", Engine: "postgresql", Host: "db.internal", Database: "app", Username: "reader",
			PasswordCommand: []string{"sh", "-c", "echo 'the vault is locked' >&2; exit 1"}, MCP: config.MCPReadWrite,
		},
	}
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_POSTGRESQL: driver})
	session := s.client(t)

	text, failed := call(t, session, "list_tables", map[string]any{"connection": "locked"}, nil)
	if want := `the password of "locked" was not read from its command: the vault is locked`; !failed || !strings.Contains(text, want) {
		t.Fatalf("a command that fails: failed = %v: %s", failed, text)
	}
	if got := driver.opened(); got != "" {
		t.Fatalf("the database was opened without its password: %q", got)
	}
	if text, failed := call(t, session, "list_tables", map[string]any{"connection": "prod"}, nil); failed {
		t.Fatal(text)
	}
	if got := driver.opened(); got != "hunter5" {
		t.Fatalf("opened with %q, want the command's first line", got)
	}
}

// A saved connection whose password the keyring keeps is opened with it, and again once it changes there.
func TestKeyringPassword(t *testing.T) {
	driver := &vault{file: seeded(t)}
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPAuth = true, false
	cfg.Connections = []config.Connection{{
		Name: "prod", Engine: "postgresql", Host: "db.internal", Database: "app", Username: "reader",
		PasswordStore: config.PasswordStoreKeyring, MCP: config.MCPReadWrite,
	}}
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_POSTGRESQL: driver})
	session := s.client(t)
	tables := func() (string, bool) {
		return call(t, session, "list_tables", map[string]any{"connection": "prod"}, nil)
	}

	text, failed := tables()
	if want := `the system keyring has no password for "prod": edit the connection and enter it again`; !failed || !strings.Contains(text, want) {
		t.Fatalf("with no password in the keyring: failed = %v: %s", failed, text)
	}
	if got := driver.opened(); got != "" {
		t.Fatalf("the database was opened without its password: %q", got)
	}

	if err := s.secrets.Set(t.Context(), "prod", "hunter2"); err != nil {
		t.Fatal(err)
	}
	if text, failed := tables(); failed {
		t.Fatalf("with its password in the keyring: %s", text)
	}
	if err := s.secrets.Set(t.Context(), "prod", "hunter3"); err != nil {
		t.Fatal(err)
	}
	if text, failed := tables(); failed {
		t.Fatal(text)
	}
	if got := driver.opened(); got != "hunter2" {
		t.Fatalf("opened with %q, want hunter2 once: an open database is kept", got)
	}
	s.Reopen("prod")
	if text, failed := tables(); failed {
		t.Fatal(text)
	}
	if got := driver.opened(); got != "hunter2 hunter3" {
		t.Fatalf("opened with %q, want hunter2 hunter3", got)
	}
}

// MCP has no session: each call runs on a console closed when it ends, and a statement and its count stop at the
// row limit.
func TestCallsKeepNoSession(t *testing.T) {
	rec := &recorder{}
	s := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: rec})
	session := s.client(t)
	limit := s.store.Config().MaxQueryRows

	tests := map[string]struct {
		tool string
		args map[string]any
	}{
		"query":        {tool: "query", args: map[string]any{"connection": "notes", "sql": "SELECT 1"}},
		"create_chart": {tool: "create_chart", args: people("notes")},
		"execute":      {tool: "execute", args: map[string]any{"connection": "ledger", "sql": "SELECT 1"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rec.mu.Lock()
			rec.calls, rec.closed = nil, 0
			rec.mu.Unlock()
			if text, failed := call(t, session, tt.tool, tt.args, nil); failed {
				t.Fatal(text)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if len(rec.calls) != 1 || rec.calls[0].CountLimit != limit {
				t.Errorf("calls = %+v, want CountLimit %d", rec.calls, limit)
			}
			if rec.closed != 1 {
				t.Errorf("%d consoles closed, want the call's", rec.closed)
			}
		})
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.opened) != 2 {
		t.Fatalf("%d databases opened, want 2", len(rec.opened))
	}
}

// An engine whose database cannot run a statement read-only offers no query, and draws a chart as the SQL editor
// would run it. AI read-only there, as a hand on the file might set it, is refused at every call.
func TestWithoutReadOnly(t *testing.T) {
	s := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}})
	session := s.client(t)
	tests := map[string]struct {
		tool       string
		args       map[string]any
		wantFailed string
	}{
		"query is refused":                {tool: "query", args: map[string]any{"connection": "ledger", "sql": "SELECT 1"}, wantFailed: "execute reads it too"},
		"execute reads":                   {tool: "execute", args: map[string]any{"connection": "ledger", "sql": "SELECT 1"}},
		"a chart is drawn":                {tool: "create_chart", args: people("ledger")},
		"a chart is still one statement":  {tool: "create_chart", args: with(people("ledger"), "sql", "SELECT 1 AS name, 2 AS score; SELECT 1"), wantFailed: "one statement"},
		"read-only access is refused":     {tool: "list_tables", args: map[string]any{"connection": "notes"}, wantFailed: "its database cannot enforce"},
		"read-only access to query, also": {tool: "query", args: map[string]any{"connection": "notes", "sql": "SELECT 1"}, wantFailed: "its database cannot enforce"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, tt.tool, tt.args, nil)
			if failed != (tt.wantFailed != "") || !strings.Contains(text, tt.wantFailed) {
				t.Errorf("failed = %v: %s", failed, text)
			}
		})
	}
}

// gate is SQLite whose Open waits to be let through, counting what it opens and what is closed.
type gate struct {
	sqlite.Driver
	entered chan struct{}
	through chan struct{}
	mu      sync.Mutex
	opens   int
	closes  int
}

func newGate() *gate {
	return &gate{entered: make(chan struct{}, 8), through: make(chan struct{})}
}

func (g *gate) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	g.mu.Lock()
	g.opens++
	g.mu.Unlock()
	g.entered <- struct{}{}
	select {
	case <-g.through:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	db, err := g.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return gated{DB: db, g: g}, nil
}

type gated struct {
	engine.DB
	g *gate
}

func (d gated) Close() {
	d.g.mu.Lock()
	d.g.closes++
	d.g.mu.Unlock()
	d.DB.Close()
}

func TestDial(t *testing.T) {
	type got struct {
		db  engine.DB
		err error
	}
	get := func(ctx context.Context, s *testServer) chan got {
		out := make(chan got, 1)
		go func() {
			db, _, err := s.conns.get(ctx, "notes", toRead)
			out <- got{db, err}
		}()
		return out
	}

	t.Run("a call that gives up does not fail the call waiting with it", func(t *testing.T) {
		g := newGate()
		s := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: g})
		ctx, cancel := context.WithCancel(t.Context())
		first := get(ctx, s)
		<-g.entered
		second := get(t.Context(), s)
		cancel()
		if got := <-first; !errors.Is(got.err, context.Canceled) {
			t.Errorf("the call that gave up: %+v", got)
		}
		close(g.through)
		if got := <-second; got.err != nil || got.db == nil {
			t.Errorf("the call that waited: %+v", got)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.opens != 1 {
			t.Errorf("%d dials, want the one they shared", g.opens)
		}
	})

	t.Run("a database closed while it is opened is not handed out", func(t *testing.T) {
		g := newGate()
		s := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: g})
		waiting := get(t.Context(), s)
		<-g.entered
		s.conns.closeAll()
		close(g.through)
		if got := <-waiting; !errors.Is(got.err, errClosed) || got.db != nil {
			t.Errorf("got %+v, want %v", got, errClosed)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.closes != 1 {
			t.Errorf("the database dialed after its close was closed %d times", g.closes)
		}
	})
}

// broken is a driver whose database panics at whatever it is asked.
type broken struct{ sqlite.Driver }

func (broken) Open(context.Context, engine.Params) (engine.DB, error) {
	return brokenDB{}, nil
}

type brokenDB struct{ engine.DB }

func (brokenDB) Close() {}

func (brokenDB) Info() engine.Info { return engine.Info{} }

// The SDK runs a call on a goroutine of its own, where a panic ends the process.
func TestAPanicIsAnError(t *testing.T) {
	session := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: broken{}}).client(t)
	_, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "query", Arguments: map[string]any{"connection": "notes", "sql": "SELECT 1"}})
	if err == nil || !strings.Contains(err.Error(), "internal error") {
		t.Errorf("err = %v", err)
	}
	var out struct {
		Connections []connectionOut `json:"connections"`
	}
	if text, failed := call(t, session, "list_connections", nil, &out); failed || len(out.Connections) == 0 {
		t.Errorf("a call afterwards: failed = %v: %s", failed, text)
	}
}

func TestExecute(t *testing.T) {
	session := start(t, offered(t)).client(t)

	t.Run("where access is read-only", func(t *testing.T) {
		text, failed := call(t, session, "execute", map[string]any{"connection": "notes", "sql": "DELETE FROM people"}, nil)
		if !failed || !strings.Contains(text, "read-only for AI clients") {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})

	t.Run("statements in order", func(t *testing.T) {
		var out resultsOut
		text, failed := call(t, session, "execute", map[string]any{"connection": "ledger", "sql": "INSERT INTO people (name, score) VALUES ('Linus', 3), ('Margaret', 5); SELECT count(*) FROM people"}, &out)
		if failed || len(out.Results) != 2 {
			t.Fatalf("failed = %v: %s", failed, text)
		}
		if first := out.Results[0]; first.Command != "INSERT 2" || first.RowsAffected != 2 {
			t.Errorf("insert = %+v", first)
		}
		if got, _ := json.Marshal(out.Results[1].Rows); string(got) != "[[5]]" {
			t.Errorf("count = %s", got)
		}
	})

	t.Run("more rows than execute returns", func(t *testing.T) {
		var out resultsOut
		text, failed := call(t, session, "execute", map[string]any{"connection": "ledger", "sql": "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 150) SELECT i FROM n"}, &out)
		if failed || len(out.Results) != 1 {
			t.Fatalf("failed = %v: %s", failed, text)
		}
		// execute takes no max_rows, so the note sends the client to query, which does.
		got := out.Results[0]
		want := "Showing the first 100 of 150 rows. execute returns at most 100 rows of a result set: read the rest with query, which takes max_rows, or narrow the statement."
		if len(got.Rows) != 100 || got.RowCount != 150 || !got.Truncated || got.Note != want {
			t.Errorf("%d rows of %d, truncated = %v, note = %q", len(got.Rows), got.RowCount, got.Truncated, got.Note)
		}
	})

	t.Run("a transaction a call left open does not take the next call's write", func(t *testing.T) {
		cfg := offered(t)
		ledger, _ := cfg.Connection("ledger")
		session := start(t, cfg).client(t)
		for _, tool := range []string{"query", "execute"} {
			if text, failed := call(t, session, tool, map[string]any{"connection": "ledger", "sql": "BEGIN"}, nil); failed {
				t.Fatalf("%s: %s", tool, text)
			}
		}
		if text, failed := call(t, session, "execute", map[string]any{"connection": "ledger", "sql": "INSERT INTO people (name) VALUES ('Linus')"}, nil); failed {
			t.Fatal(text)
		}
		db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: ledger.File})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if n, err := db.Count(t.Context(), sqlite.Schema, "people", nil, "name = 'Linus'"); err != nil || n != 1 {
			t.Errorf("rows another connection sees = %d: %v", n, err)
		}
	})

	t.Run("a statement past the timeout comes after those that finished", func(t *testing.T) {
		s := startWith(t, offered(t), newBegan().drivers())
		_, err := s.store.Update(func(c *config.Config) error {
			c.QueryTimeout = config.Duration(300 * time.Millisecond)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		const forever = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n"
		var out resultsOut
		text, failed := call(t, s.client(t), "execute", map[string]any{"connection": "ledger", "sql": "INSERT INTO people (name) VALUES ('Linus'); " + forever + "; DELETE FROM people"}, &out)
		if !failed || len(out.Results) != 2 {
			t.Fatalf("failed = %v: %s", failed, text)
		}
		if first := out.Results[0]; first.Command != "INSERT 1" || first.Error != "" {
			t.Errorf("the statement that finished = %+v", first)
		}
		// The error names the setting, for the model to tell its user.
		for _, want := range []string{"request timeout of 300ms", `General, "Request timeout" (queryTimeout in the config file)`} {
			if !strings.Contains(out.Results[1].Error, want) {
				t.Errorf("error = %q, want %q in it", out.Results[1].Error, want)
			}
		}
	})

	t.Run("a statement that fails stops the rest", func(t *testing.T) {
		var out resultsOut
		text, failed := call(t, session, "execute", map[string]any{"connection": "ledger", "sql": "DELETE FROM people WHERE name = 'Linus'; DELETE FROM nope; DELETE FROM people"}, &out)
		if !failed || len(out.Results) != 2 {
			t.Fatalf("failed = %v: %s", failed, text)
		}
		if out.Results[0].RowsAffected != 1 || out.Results[0].Error != "" || !strings.Contains(out.Results[1].Error, "no such table") {
			t.Errorf("statements = %+v %+v", out.Results[0], out.Results[1])
		}
		var after resultsOut
		call(t, session, "query", map[string]any{"connection": "ledger", "sql": "SELECT count(*) FROM people"}, &after)
		if got, _ := json.Marshal(after.Results[0].Rows); string(got) != "[[4]]" {
			t.Errorf("people = %s", got)
		}
	})
}

// A saved connection's access is read at each call: turning it off, or down, applies to the next one.
func TestAccessFollowsTheConfig(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	set := func(name, access string) {
		t.Helper()
		_, err := s.store.Update(func(c *config.Config) error {
			for i := range c.Connections {
				if c.Connections[i].Name == name {
					c.Connections[i].MCP = access
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	write := map[string]any{"connection": "ledger", "sql": "INSERT INTO people (name) VALUES ('Linus')"}
	if text, failed := call(t, session, "execute", write, nil); failed {
		t.Fatal(text)
	}

	set("ledger", config.MCPReadOnly)
	if text, failed := call(t, session, "execute", write, nil); !failed || !strings.Contains(text, "read-only for AI clients") {
		t.Errorf("after read-only: failed = %v: %s", failed, text)
	}
	if text, failed := call(t, session, "query", map[string]any{"connection": "ledger", "sql": "SELECT 1"}, nil); failed {
		t.Errorf("a read after read-only: %s", text)
	}
	if !s.conns.open[key{name: "ledger"}].db.Info().ReadOnly {
		t.Error("the database was not opened again read-only")
	}

	set("ledger", "")
	if text, failed := call(t, session, "query", map[string]any{"connection": "ledger", "sql": "SELECT 1"}, nil); !failed {
		t.Errorf("after off: %s", text)
	}
	s.conns.sweep(time.Hour)
	if len(s.conns.open) != 0 {
		t.Errorf("%d databases open after access was turned off", len(s.conns.open))
	}
}

func TestIdleConnectionsClose(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	for _, connection := range []string{"notes", "ledger"} {
		if text, failed := call(t, session, "query", map[string]any{"connection": connection, "sql": "SELECT 1"}, nil); failed {
			t.Fatal(text)
		}
	}
	s.conns.sweep(time.Hour)
	if len(s.conns.open) != 2 {
		t.Fatalf("%d databases open, want 2", len(s.conns.open))
	}
	s.conns.sweep(0)
	if len(s.conns.open) != 0 {
		t.Errorf("%d databases open after the sweep", len(s.conns.open))
	}
	if text, failed := call(t, session, "query", map[string]any{"connection": "notes", "sql": "SELECT 1"}, nil); failed {
		t.Errorf("a query after the sweep: %s", text)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.Run(ctx, time.Hour)
	if len(s.conns.open) != 0 {
		t.Errorf("%d databases open after the server stopped", len(s.conns.open))
	}
}

func TestCollectorKeepsAResultSmall(t *testing.T) {
	columns := dbselectv1.ExecuteQueryResponse_builder{Columns: dbselectv1.ResultColumns_builder{Columns: []*dbselectv1.ResultColumn{
		dbselectv1.ResultColumn_builder{Name: new("n"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER.Enum()}.Build(),
		dbselectv1.ResultColumn_builder{Name: new("body"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT.Enum()}.Build(),
		dbselectv1.ResultColumn_builder{Name: new("extra"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON.Enum()}.Build(),
	}}.Build()}.Build()
	row := func(cells ...string) *dbselectv1.Row {
		out := make([]*dbselectv1.Cell, len(cells))
		for i, text := range cells {
			out[i] = dbselectv1.Cell_builder{Text: new(text)}.Build()
		}
		return dbselectv1.Row_builder{Cells: out}.Build()
	}
	feed := func(rows ...*dbselectv1.Row) *result {
		var c collector
		for _, event := range []*dbselectv1.ExecuteQueryResponse{
			dbselectv1.ExecuteQueryResponse_builder{Started: &dbselectv1.StatementStarted{}}.Build(),
			columns,
			dbselectv1.ExecuteQueryResponse_builder{Rows: dbselectv1.RowBatch_builder{Rows: rows}.Build()}.Build(),
			dbselectv1.ExecuteQueryResponse_builder{Done: dbselectv1.StatementDone_builder{RowCount: new(uint64(len(rows)))}.Build()}.Build(),
		} {
			if err := c.send(event); err != nil {
				t.Fatal(err)
			}
		}
		return c.results[0]
	}

	t.Run("a long value is cut", func(t *testing.T) {
		got := feed(row("1", strings.Repeat("é", maxCellChars+10)))
		text := got.Rows[0][1].(string)
		if !strings.HasPrefix(text, strings.Repeat("é", maxCellChars)+"…") || !strings.HasSuffix(text, "[10 more characters]") {
			t.Errorf("value = %q", text[len(text)-40:])
		}
	})

	t.Run("a wide result is cut", func(t *testing.T) {
		rows := make([]*dbselectv1.Row, 200)
		for i := range rows {
			rows[i] = row("1", strings.Repeat("x", maxCellChars))
		}
		got := feed(rows...)
		if len(got.Rows) >= len(rows) || len(got.Rows) < maxResultChars/maxCellChars || !got.Truncated || got.RowCount != 200 || !strings.Contains(got.Note, "of 200 rows") {
			t.Errorf("%d rows, truncated = %v, note = %q", len(got.Rows), got.Truncated, got.Note)
		}
	})

	t.Run("JSON stays JSON", func(t *testing.T) {
		got, err := json.Marshal(feed(row("1", "{}", `{"a": [1, 2]}`), row("2", "{}", "not json"), row("3", "{}", `{"n": [9007199254740993]}`)).Rows)
		if err != nil || string(got) != `[[1,"{}",{"a":[1,2]}],[2,"{}","not json"],[3,"{}","{\"n\": [9007199254740993]}"]]` {
			t.Errorf("rows = %s, %v", got, err)
		}
	})

	numbers := map[string]struct {
		text string
		want string
	}{
		"an integer":                      {text: "42", want: "42"},
		"a negative":                      {text: "-1.50", want: "-1.50"},
		"an exponent":                     {text: "1e+20", want: "1e+20"},
		"a tenth":                         {text: "0.1", want: "0.1"},
		"negative zero":                   {text: "-0", want: "-0"},
		"the largest exact integer":       {text: "9007199254740992", want: "9007199254740992"},
		"an integer past a float64":       {text: "9007199254740993", want: `"9007199254740993"`},
		"a decimal past a float64":        {text: "12345678901234567890.123456789", want: `"12345678901234567890.123456789"`},
		"a fraction a float64 rounds":     {text: "0.1000000000000000055511151231257827", want: `"0.1000000000000000055511151231257827"`},
		"a value too small for a float64": {text: "1e-400", want: `"1e-400"`},
		"a value too large for a float64": {text: "1e400", want: `"1e400"`},
		"not a number":                    {text: "NaN", want: `"NaN"`},
		"infinity":                        {text: "Infinity", want: `"Infinity"`},
		"a leading zero":                  {text: "007", want: `"007"`},
		"a word JSON knows":               {text: "true", want: `"true"`},
		"nothing":                         {text: "", want: `""`},
	}
	for name, tt := range numbers {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(feed(row(tt.text, "")).Rows[0][0])
			if err != nil || string(got) != tt.want {
				t.Errorf("value = %s, %v, want %s", got, err, tt.want)
			}
		})
	}
}

// people is a bar chart of seedSQL's people, as a tool takes it.
func people(connection string) map[string]any {
	return map[string]any{
		"connection": connection,
		"title":      "Scores",
		"sql":        "SELECT name, score FROM people WHERE score IS NOT NULL ORDER BY id",
		"type":       "bar",
		"x":          "name",
		"y":          []string{"score"},
	}
}

func with(args map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	out[key] = value
	return out
}

func TestCreateChart(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	var made chartOut
	if text, failed := call(t, session, "create_chart", people("notes"), &made); failed {
		t.Fatal(text)
	}
	if len(made.ID) != 16 || made.Saved || made.Type != "bar" || made.Connection != "notes" || made.RowCount != 2 {
		t.Errorf("chart = %+v", made)
	}
	if !strings.Contains(made.Where, `"Scores" is ready in dbSelect`) || !strings.Contains(made.Where, "Charts") {
		t.Errorf("where = %q", made.Where)
	}
	if rows, _ := json.Marshal(made.Rows); string(rows) != `[["Ada",9],["Grace",8]]` {
		t.Errorf("rows = %s", rows)
	}
	kept, ok := s.charts.Get(made.ID)
	if !ok || kept.Saved || kept.SQL != people("notes")["sql"] || kept.X != "name" || !slices.Equal(kept.Y, []string{"score"}) {
		t.Errorf("the chart kept = %+v, %v", kept, ok)
	}
	if _, err := os.Stat(s.store.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a tool wrote the config file: %v", err)
	}

	refused := map[string]struct {
		args map[string]any
		want string
	}{
		"a connection turned off":       {args: people("private"), want: "list_connections"},
		"a type that is not one":        {args: with(people("notes"), "type", "sunburst"), want: `type "sunburst" is not one of`},
		"a bubble's size that is text":  {args: with(with(with(people("notes"), "type", "bubble"), "x", "score"), "size", "name"), want: `column "name" is text, not a number`},
		"a tooltip column it lacks":     {args: with(people("notes"), "tooltip", []string{"team"}), want: `no column "team"`},
		"a currency that is not one":    {args: with(people("notes"), "columns", []map[string]any{{"column": "score", "format": map[string]any{"style": "currency", "currency": "dollars"}}}), want: `format currency "dollars" is not an ISO 4217 code`},
		"a column the result lacks":     {args: with(people("notes"), "x", "nmae"), want: `no column "nmae": its columns are name, score`},
		"a y that is not a number":      {args: with(people("notes"), "y", []string{"name"}), want: `column "name" is text, not a number`},
		"a scatter's x that is text":    {args: with(people("notes"), "type", "scatter"), want: `column "name" is text, not a number`},
		"a series the result lacks":     {args: with(people("notes"), "series", "team"), want: `no column "team"`},
		"two statements":                {args: with(people("notes"), "sql", "SELECT 1; SELECT 2"), want: "one statement"},
		"a statement that writes":       {args: with(people("ledger"), "sql", "DELETE FROM people RETURNING name, score"), want: "readonly"},
		"a statement with no result":    {args: with(people("notes"), "sql", "PRAGMA no_such_pragma"), want: "nothing to draw"},
		"SQL the database cannot read":  {args: with(people("notes"), "sql", "SELECT name FORM people"), want: "syntax error"},
		"a pie of two columns":          {args: with(with(people("notes"), "type", "pie"), "y", []string{"score", "id"}), want: "a pie takes one y column"},
		"a title of nothing but spaces": {args: with(people("notes"), "title", "  "), want: "title is required"},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, "create_chart", tt.args, nil)
			if !failed || !strings.Contains(text, tt.want) {
				t.Errorf("failed = %v, want %q: %s", failed, tt.want, text)
			}
		})
	}
	if got := len(s.charts.List()); got != 1 {
		t.Errorf("%d charts after the refused ones", got)
	}
	var count resultsOut
	call(t, session, "query", map[string]any{"connection": "ledger", "sql": "SELECT count(*) FROM people"}, &count)
	if rows, _ := json.Marshal(count.Results[0].Rows); string(rows) != "[[3]]" {
		t.Errorf("ledger holds %s people after a chart that writes was refused", rows)
	}

	t.Run("every way of drawing it", func(t *testing.T) {
		args := with(people("notes"), "sql", "SELECT name, score, id FROM people")
		args["type"], args["y"], args["tooltip"] = "line", []string{"score", "id"}, []string{"name"}
		args["columns"] = []map[string]any{{"column": "id", "type": "bar", "right_axis": true, "format": map[string]any{"style": "unit", "unit": "megabyte-per-second", "decimals": 1}}}
		args["left_axis"] = map[string]any{"title": "Score", "min": 0}
		args["right_axis"] = map[string]any{"log": true}
		args["references"] = []map[string]any{{"label": "Pass", "value": 5}, {"value": 1, "to": 2, "right_axis": true}}
		args["legend"], args["line_shape"] = "right", "smooth"
		var drawn chartOut
		if text, failed := call(t, session, "create_chart", args, &drawn); failed {
			t.Fatal(text)
		}
		kept, _ := s.charts.Get(drawn.ID)
		col := kept.Columns[0]
		if col.Type != "bar" || !col.RightAxis || col.Format.Unit != "megabyte-per-second" || *col.Format.Decimals != 1 ||
			*kept.LeftAxis.Min != 0 || !kept.RightAxis.Log || *kept.References[1].To != 2 || kept.Legend != "right" || kept.LineShape != "smooth" {
			t.Errorf("the chart kept = %+v", kept.ChartSpec)
		}
	})

	t.Run("a number the engine could not type is drawn", func(t *testing.T) {
		// SQLite types a result by its first row, and Alan's score is NULL.
		args := with(people("notes"), "sql", "SELECT name, score FROM people ORDER BY score IS NOT NULL, id")
		if text, failed := call(t, session, "create_chart", args, nil); failed {
			t.Error(text)
		}
	})
}

func TestUpdateChart(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	var made chartOut
	if text, failed := call(t, session, "create_chart", people("notes"), &made); failed {
		t.Fatal(text)
	}
	lines := with(with(people("notes"), "id", made.ID), "type", "line")

	var changed chartOut
	if text, failed := call(t, session, "update_chart", with(lines, "title", "Scores as a line"), &changed); failed {
		t.Fatal(text)
	}
	if changed.ID != made.ID || changed.Type != "line" || changed.Title != "Scores as a line" || !strings.Contains(changed.Where, `"Scores as a line"`) {
		t.Errorf("changed = %+v", changed)
	}
	if kept, _ := s.charts.Get(made.ID); kept.Type != "line" || kept.Saved || len(s.charts.List()) != 1 {
		t.Errorf("the chart kept = %+v", kept)
	}

	t.Run("a chart the rules refuse is left as it was", func(t *testing.T) {
		text, failed := call(t, session, "update_chart", with(lines, "x", "nope"), nil)
		if !failed || !strings.Contains(text, `no column "nope"`) {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if kept, _ := s.charts.Get(made.ID); kept.X != "name" {
			t.Errorf("the chart kept = %+v", kept)
		}
	})

	t.Run("a chart that is not there", func(t *testing.T) {
		text, failed := call(t, session, "update_chart", with(lines, "id", "nope"), nil)
		if !failed || !strings.Contains(text, "list_charts") {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})

	// Its owner saved it from a screen: the MCP server never writes the config file.
	t.Run("a chart its owner saved", func(t *testing.T) {
		kept, _ := s.charts.Get(made.ID)
		if _, err := s.charts.Update(kept.Chart, true, nil, ""); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(s.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		text, failed := call(t, session, "update_chart", with(lines, "title", "Mine now"), nil)
		if !failed || !strings.Contains(text, "theirs to change") {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if after, _ := os.ReadFile(s.store.Path()); string(after) != string(before) {
			t.Errorf("a tool changed the config file:\n%s", after)
		}
	})

	t.Run("a chart of a connection since turned off", func(t *testing.T) {
		var other chartOut
		if text, failed := call(t, session, "create_chart", people("ledger"), &other); failed {
			t.Fatal(text)
		}
		_, err := s.store.Update(func(c *config.Config) error {
			c.Connections[1].MCP = ""
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		text, failed := call(t, session, "update_chart", with(people("notes"), "id", other.ID), nil)
		if !failed || !strings.Contains(text, "list_charts") {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})
}

func TestListCharts(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	for _, connection := range []string{"notes", "ledger"} {
		if text, failed := call(t, session, "create_chart", people(connection), nil); failed {
			t.Fatal(text)
		}
	}
	// One its owner saved on a connection turned on, and one on a connection that is not.
	for _, connection := range []string{"notes", "private"} {
		c := config.Chart{Title: "Saved on " + connection, Connection: connection, SQL: "SELECT 1 AS a, 2 AS b", Type: config.ChartBar, X: "a", Y: []string{"b"}}
		if _, err := s.charts.Create(c, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	list := func(args map[string]any) string {
		t.Helper()
		var out listChartsOut
		if text, failed := call(t, session, "list_charts", args, &out); failed {
			t.Fatal(text)
		}
		titles := make([]string, len(out.Charts))
		for i, c := range out.Charts {
			titles[i] = c.Connection + "/" + c.Title
			if c.Saved {
				titles[i] += "*"
			}
			if c.Where != "" || len(c.Rows) != 0 {
				t.Errorf("chart = %+v", c)
			}
		}
		return strings.Join(titles, " ")
	}
	if got := list(nil); got != "ledger/Scores notes/Scores notes/Saved on notes*" {
		t.Errorf("charts = %s", got)
	}
	if got := list(map[string]any{"connection": "ledger"}); got != "ledger/Scores" {
		t.Errorf("ledger's charts = %s", got)
	}
	if text, failed := call(t, session, "list_charts", map[string]any{"connection": "private"}, nil); !failed || !strings.Contains(text, "list_connections") || strings.Contains(text, "Saved on private") {
		t.Errorf("failed = %v: %s", failed, text)
	}
}

func TestAuth(t *testing.T) {
	cfg := offered(t)
	s := start(t, cfg)
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	post := func(t *testing.T, authorization string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.url, strings.NewReader(initialize))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	set := func(t *testing.T, change func(c *config.Config)) {
		t.Helper()
		if _, err := s.store.Update(func(c *config.Config) error {
			change(c)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name          string
		change        func(c *config.Config)
		authorization string
		want          int
	}{
		{name: "the token", authorization: "Bearer " + testToken, want: http.StatusOK},
		{name: "no token", want: http.StatusUnauthorized},
		{name: "another token", authorization: "Bearer " + strings.Repeat("x", len(testToken)), want: http.StatusUnauthorized},
		{name: "the token, not as a bearer", authorization: testToken, want: http.StatusUnauthorized},
		{name: "auth turned off asks for none", change: func(c *config.Config) { c.MCPAuth = false }, want: http.StatusOK},
		{name: "auth on again", change: func(c *config.Config) { c.MCPAuth = true }, want: http.StatusUnauthorized},
		{name: "a regenerated token refuses the old", change: func(c *config.Config) { c.MCPToken = config.NewMCPToken() }, authorization: "Bearer " + testToken, want: http.StatusUnauthorized},
		{name: "the server turned off", change: func(c *config.Config) { c.MCPEnabled = false }, authorization: "Bearer " + testToken, want: http.StatusServiceUnavailable},
	}
	for _, step := range steps {
		if step.change != nil {
			set(t, step.change)
		}
		resp := post(t, step.authorization)
		if resp.StatusCode != step.want {
			t.Fatalf("%s: status %d, want %d", step.name, resp.StatusCode, step.want)
		}
		if step.want == http.StatusUnauthorized && !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: WWW-Authenticate = %q", step.name, resp.Header.Get("WWW-Authenticate"))
		}
	}
}
