package mcpserver

import (
	"context"
	"strings"
	"sync"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/oracle"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
	"github.com/MicahParks/dbselect/internal/secret"
)

// signIns keeps what each host was last opened as, by engines that are another's as far as its declaration goes,
// with a SQLite file of core alone behind each.
type signIns struct {
	file string
	mu   sync.Mutex
	seen map[string]engine.Params
}

// as is the engine declared opens: SQL Server's lacks AI read-only and a read-only session, and Oracle's has a
// read-only session and no AI read-only.
func (s *signIns) as(declared engine.Driver) engine.Driver {
	return signIn{Driver: declared, signIns: s}
}

type signIn struct {
	engine.Driver
	*signIns
}

func (s signIn) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	s.mu.Lock()
	s.seen[p.Host] = p
	s.mu.Unlock()
	return enginetest.Bare{Driver: sqlite.Driver{}}.Open(ctx, engine.Params{Engine: dbselectv1.Engine_ENGINE_SQLITE, File: s.file})
}

func (s *signIns) opened(host string) engine.Params {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[host]
}

func TestAILogin(t *testing.T) {
	driver := &signIns{file: seeded(t), seen: map[string]engine.Params{}}
	server := func(name, access string, login *config.Login) config.Connection {
		return config.Connection{Name: name, Engine: "sqlserver", Host: name + ".example.com", Username: "owner", Password: "own", MCP: access, MCPLogin: login}
	}
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	cfg.Connections = []config.Connection{
		server("warehouse", config.MCPReadOnly, &config.Login{Username: "dbselect_ai", PasswordStore: config.PasswordStoreKeyring}),
		server("writable", config.MCPReadWrite, &config.Login{Username: "dbselect_ai", Password: "ai-file"}),
		server("unguarded", config.MCPReadOnly, nil),
		{Name: "ledger", Engine: "oracle", Host: "ledger.example.com", Username: "owner", Password: "own", MCP: config.MCPReadOnly, MCPLogin: &config.Login{Username: "dbselect_ai", Password: "ai-ledger"}},
	}
	s := startWith(t, cfg, engine.Drivers{
		dbselectv1.Engine_ENGINE_SQLSERVER: driver.as(sqlserver.Driver{}),
		dbselectv1.Engine_ENGINE_ORACLE:    driver.as(oracle.Driver{}),
	})
	if err := s.secrets.Set(t.Context(), secret.AILogin("warehouse"), "ai-keyring"); err != nil {
		t.Fatal(err)
	}
	session := s.client(t)

	tests := map[string]struct {
		tool         string
		args         map[string]any
		wantFailed   string
		wantUsername string
		wantPassword string
	}{
		"query reads on the AI login, unguarded": {
			tool:         "query",
			args:         map[string]any{"connection": "warehouse", "sql": "SELECT name FROM people ORDER BY id"},
			wantUsername: "dbselect_ai",
			wantPassword: "ai-keyring",
		},
		"query is still one statement": {
			tool:       "query",
			args:       map[string]any{"connection": "warehouse", "sql": "SELECT 1; SELECT 2"},
			wantFailed: "query runs one statement",
		},
		"a login that may write is no guard": {
			tool:         "query",
			args:         map[string]any{"connection": "writable", "sql": "SELECT 1"},
			wantFailed:   "execute reads it too",
			wantUsername: "dbselect_ai",
			wantPassword: "ai-file",
		},
		"execute signs in by the AI login": {
			tool:         "execute",
			args:         map[string]any{"connection": "writable", "sql": "SELECT 1"},
			wantUsername: "dbselect_ai",
			wantPassword: "ai-file",
		},
		"a read-only session only where it holds AI read-only: Oracle's, which 18c refuses, is not opened": {
			tool:         "query",
			args:         map[string]any{"connection": "ledger", "sql": "SELECT name FROM people ORDER BY id"},
			wantUsername: "dbselect_ai",
			wantPassword: "ai-ledger",
		},
		"read-only access with no AI login is refused": {
			tool:       "list_tables",
			args:       map[string]any{"connection": "unguarded"},
			wantFailed: "give it an AI login that cannot write",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, tt.tool, tt.args, nil)
			if failed != (tt.wantFailed != "") || !strings.Contains(text, tt.wantFailed) {
				t.Fatalf("failed = %v: %s", failed, text)
			}
			if tt.wantUsername == "" {
				return
			}
			p := driver.opened(tt.args["connection"].(string) + ".example.com")
			if p.Username != tt.wantUsername || p.Password != tt.wantPassword || p.ReadOnly {
				t.Errorf("opened as %q by %q, read-only %v: want %q by %q, not read-only", p.Username, p.Password, p.ReadOnly, tt.wantUsername, tt.wantPassword)
			}
		})
	}
}
