package mcpserver

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/oracle"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
	"github.com/MicahParks/dbselect/internal/engine/trino"
)

// TestAILoginOnServers gives a real server's connection an AI login that cannot write, with Read-only access and
// with Read and write: query reads as the login, and the database refuses its write through query and execute
// alike, which the connection's own login, the owner, would make. SQL Server's and Oracle's logins are made by the
// engine's script, run as an admin; Trino's is trino-access's, its access control's read-only user. Oracle's
// releases differ in the read-only session the MCP server may open beside the login: 18c has none.
func TestAILoginOnServers(t *testing.T) {
	scripted := config.Login{Username: "dbselect_ai_mcp", Password: enginetest.LoginPassword}
	oracleCase := func(env, database, refused string) aiLoginCase {
		return aiLoginCase{
			env:       env,
			engine:    dbselectv1.Engine_ENGINE_ORACLE,
			driver:    oracle.Driver{},
			database:  database,
			admin:     config.Login{Username: "system", Password: "dbselect-sys"},
			login:     scripted,
			dropLogin: []string{"DROP USER dbselect_ai_mcp CASCADE"},
			// A view with errors takes no grant, and the script goes on past it.
			setup:    []string{"CREATE TABLE ai_login_test (id NUMBER)", "INSERT INTO ai_login_test VALUES (1)", "COMMIT", "CREATE FORCE VIEW ai_login_broken AS SELECT id FROM ai_login_none"},
			teardown: []string{"DROP TABLE ai_login_test PURGE", "DROP VIEW ai_login_broken"},
			who:      "SELECT USER AS who, COUNT(*) AS n FROM dbselect.ai_login_test",
			write:    "INSERT INTO dbselect.ai_login_test VALUES (2)",
			refused:  refused,
		}
	}
	tests := map[string]aiLoginCase{
		"SQL Server": {
			env:      "DBSELECT_TEST_SQLSERVER_URL",
			engine:   dbselectv1.Engine_ENGINE_SQLSERVER,
			driver:   sqlserver.Driver{},
			database: "dbselect",
			tlsMode:  "mandatory-unverified",
			admin:    config.Login{Username: "sa", Password: "Dbselect-sa-1"},
			login:    scripted,
			dropLogin: []string{
				"USE dbselect; DROP USER IF EXISTS dbselect_ai_mcp",
				"IF SUSER_ID('dbselect_ai_mcp') IS NOT NULL DROP LOGIN dbselect_ai_mcp",
			},
			setup:    []string{"CREATE TABLE dbo.ai_login_test (id INT)", "INSERT INTO dbo.ai_login_test VALUES (1)"},
			teardown: []string{"DROP TABLE IF EXISTS dbo.ai_login_test"},
			who:      "SELECT SUSER_SNAME() AS who, COUNT(*) AS n FROM dbo.ai_login_test",
			write:    "INSERT INTO dbo.ai_login_test VALUES (2)",
			refused:  "The INSERT permission was denied",
		},
		"Oracle 26ai": oracleCase("DBSELECT_TEST_ORACLE_URL", "FREEPDB1", "missing INSERT privilege"),
		"Oracle 21c":  oracleCase("DBSELECT_TEST_ORACLE21_URL", "XEPDB1", "insufficient privileges"),
		"Oracle 18c":  oracleCase("DBSELECT_TEST_ORACLE18_URL", "XEPDB1", "insufficient privileges"),
		"Trino": {
			env:      "DBSELECT_TEST_TRINO_ACCESS_URL",
			engine:   dbselectv1.Engine_ENGINE_TRINO,
			driver:   trino.Driver{},
			database: "memory.default",
			tlsMode:  "verify",
			login:    config.Login{Username: "dbselect_ai", Password: "dbselect-ai"},
			setup:    []string{"CREATE TABLE memory.default.ai_login_test (id integer)", "INSERT INTO memory.default.ai_login_test VALUES (1)"},
			teardown: []string{"DROP TABLE IF EXISTS memory.default.ai_login_test"},
			who:      "SELECT current_user AS who, n FROM (SELECT count(*) AS n FROM memory.default.ai_login_test)",
			write:    "INSERT INTO memory.default.ai_login_test VALUES (2)",
			refused:  "Access Denied: Cannot insert into table memory.default.ai_login_test",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(tt.env)
			if raw == "" {
				t.Skipf("%s is not set", tt.env)
			}
			testAILoginOn(t, raw, tt)
		})
	}
}

type aiLoginCase struct {
	env      string
	engine   dbselectv1.Engine
	driver   engine.Driver
	database string
	tlsMode  string
	// admin runs the engine's login script, which makes login; with none, the server has login already.
	admin     config.Login
	login     config.Login
	dropLogin []string
	// setup makes ai_login_test with one row, as the owner; teardown drops it.
	setup, teardown []string
	// who is a query of the session's user and ai_login_test's rows.
	who     string
	write   string
	refused string
}

func testAILoginOn(t *testing.T, raw string, tt aiLoginCase) {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := u.User.Password()
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	ownerEntry := config.Connection{
		Name:     "owner",
		Engine:   engine.Name(tt.engine),
		Host:     u.Hostname(),
		Port:     uint32(port),
		Database: tt.database,
		TLSMode:  tt.tlsMode,
		Username: u.User.Username(),
		Password: password,
		MCP:      config.MCPReadWrite,
	}
	owner := openEntry(t, tt.driver, ownerEntry, cfg)
	enginetest.Try(t, owner, tt.teardown...)
	enginetest.Exec(t, owner, tt.setup...)
	t.Cleanup(func() { enginetest.Exec(t, owner, tt.teardown...) })

	if tt.admin.Username != "" {
		adminEntry := ownerEntry
		adminEntry.Username, adminEntry.Password = tt.admin.Username, tt.admin.Password
		admin := openEntry(t, tt.driver, adminEntry, cfg)
		enginetest.Try(t, admin, tt.dropLogin...)
		script, err := owner.(engine.LoginScripter).ReadOnlyLoginScript(t.Context(), engine.Login{Username: tt.login.Username, Password: tt.login.Password})
		if err != nil {
			t.Fatal(err)
		}
		console, err := admin.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		enginetest.Run(t, console, script)
		console.Close()
		if t.Failed() {
			t.Fatalf("the script was refused:\n%s", script)
		}
		t.Cleanup(func() { enginetest.Exec(t, admin, tt.dropLogin...) })
	}

	reader, writer := ownerEntry, ownerEntry
	reader.Name, reader.MCP, reader.MCPLogin = "reader", config.MCPReadOnly, &tt.login
	writer.Name, writer.MCP, writer.MCPLogin = "writer", config.MCPReadWrite, &tt.login
	cfg.Connections = []config.Connection{ownerEntry, reader, writer}
	s := startWith(t, cfg, engine.Drivers{tt.engine: tt.driver})
	session := s.client(t)

	// The window draws a chart an AI client made as the AI login.
	drawn, err := s.AILogin(t.Context(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	refusal := ""
	err = engine.Run(t.Context(), drawn, engine.ChartParams(drawn, tt.write, 10), func(event *dbselectv1.ExecuteQueryResponse) error {
		refusal += event.GetFailed().GetError().GetMessage()
		return nil
	})
	if err != nil || !strings.Contains(refusal, tt.refused) {
		t.Errorf("a chart that writes: refused with %q, %v: want %q", refusal, err, tt.refused)
	}

	var read resultsOut
	text, failed := call(t, session, "query", map[string]any{"connection": "reader", "sql": tt.who}, &read)
	if failed || len(read.Results) != 1 || len(read.Results[0].Rows) != 1 {
		t.Fatalf("query as the AI login: failed = %v: %s", failed, text)
	}
	if row := read.Results[0].Rows[0]; !strings.EqualFold(fmt.Sprint(row[0]), tt.login.Username) || fmt.Sprint(row[1]) != "1" {
		t.Errorf("query read %v: want the AI login %s and one row", row, tt.login.Username)
	}
	writes := map[string]struct{ tool, connection string }{
		"query on Read-only":        {tool: "query", connection: "reader"},
		"execute on Read and write": {tool: "execute", connection: "writer"},
	}
	for name, w := range writes {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, w.tool, map[string]any{"connection": w.connection, "sql": tt.write}, nil)
			if !failed || !strings.Contains(text, tt.refused) {
				t.Errorf("the AI login's write: failed = %v: %s: want the database's refusal, %q", failed, text, tt.refused)
			}
		})
	}
	var counted resultsOut
	text, failed = call(t, session, "execute", map[string]any{"connection": "owner", "sql": tt.who}, &counted)
	if failed || len(counted.Results) != 1 || len(counted.Results[0].Rows) != 1 || fmt.Sprint(counted.Results[0].Rows[0][1]) != "1" {
		t.Errorf("the owner counts the rows: failed = %v: %s: want the one row there was", failed, text)
	}
}

// openEntry opens a saved connection's database as the window would, closed when the test ends.
func openEntry(t *testing.T, driver engine.Driver, entry config.Connection, cfg config.Config) engine.DB {
	t.Helper()
	p := entry.Params(cfg)
	p.PoolSize, p.ConnectTimeout, p.ApplicationName = 2, 10*time.Second, "dbselect/test"
	db, err := driver.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}
