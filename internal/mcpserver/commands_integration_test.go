package mcpserver

import (
	"os"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
)

// TestClientCommands: a command of psql's in an AI client's call runs nothing, though the SQL editor would run it, and
// a variable is not one.
func TestClientCommands(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_DATABASE_URL is not set")
	}
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	cfg.Connections = []config.Connection{{Name: "pg", URL: raw, MCP: config.MCPReadWrite}}
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_POSTGRESQL: postgres.Driver{}})
	session := s.client(t)
	const refused = "psql meta-commands are not supported"
	for sql, want := range map[string]string{
		`\dt`:                        refused,
		`\d pg_class`:                refused,
		`\echo hi`:                   refused,
		`\! ls`:                      refused,
		`\i more.sql`:                refused,
		"\\set x 5\nSELECT :x":       refused,
		"SELECT :'x'":                "syntax error",
		"\\x\nSELECT 1":              refused,
		"SELECT * FROM pg_class \\g": "syntax error",
	} {
		for _, tool := range []string{"query", "execute"} {
			text, failed := call(t, session, tool, map[string]any{"connection": "pg", "sql": sql}, nil)
			if !strings.Contains(text, want) || strings.Contains(text, `"rows":[[`) {
				t.Errorf("%s %q: failed = %t: %s", tool, sql, failed, text)
			}
		}
	}
}
