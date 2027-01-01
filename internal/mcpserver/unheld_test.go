package mcpserver

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// TestUnheld reads through each tool on a server that cannot hold a statement to reading: only a login that can do
// nothing but read reads there, and any other is told why, and of execute where the client has it.
func TestUnheld(t *testing.T) {
	entry := func(name, access string, login *config.Login) config.Connection {
		return config.Connection{Name: name, Engine: "mysql", Host: name + ".example.com", Username: "owner", Password: "own", MCP: access, MCPLogin: login}
	}
	reader := &config.Login{Username: enginetest.Reader, Password: "ai"}
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	cfg.Connections = []config.Connection{
		entry("read-only", config.MCPReadOnly, nil),
		entry("read-only-reader", config.MCPReadOnly, reader),
		entry("asks", config.MCPApproveWrites, nil),
		entry("asks-reader", config.MCPApproveWrites, reader),
		entry("read-write", config.MCPReadWrite, nil),
	}
	s := startWith(t, cfg, engine.Drivers{
		dbselectv1.Engine_ENGINE_MYSQL: enginetest.Unheld{Driver: mysql.Driver{}, Over: enginetest.Bare{Driver: sqlite.Driver{}}, File: seeded(t)},
	})
	session := s.client(t)
	// Made by a client whose login could read alone, before it was another.
	made := map[string]string{}
	for _, name := range []string{"read-only-reader", "asks-reader"} {
		var out chartOut
		if text, failed := call(t, session, "create_chart", people(name), &out); failed {
			t.Fatalf("%s: %s", name, text)
		}
		made[name] = out.ID
	}
	for name, execute := range map[string]string{
		"read-only":        "",
		"read-only-reader": "ran",
		"asks":             "execute reads it too, once dbSelect's owner approves the statement",
		"asks-reader":      "ran",
		"read-write":       "execute reads it too",
	} {
		args := people(name)
		tools := map[string]map[string]any{
			"query":        {"connection": name, "sql": args["sql"]},
			"create_chart": args,
		}
		if id := made[name]; id != "" {
			tools["update_chart"] = with(args, "id", id)
		}
		for tool, args := range tools {
			t.Run(name+" "+tool, func(t *testing.T) {
				text, failed := call(t, session, tool, args, nil)
				if execute == "ran" {
					if failed {
						t.Errorf("as a login that only reads: %s", text)
					}
					return
				}
				if !failed || !strings.Contains(text, "INSERT on `shop`.*") || !strings.Contains(text, "Read-only login for AI clients…") {
					t.Errorf("failed = %t: %s", failed, text)
				}
				if tool == "query" && (!strings.Contains(text, execute) || execute == "" && strings.Contains(text, "execute")) {
					t.Errorf("of execute: %s", text)
				}
			})
		}
	}
}

// TestChartAuthor leaves a client no way to call a chart's statement anyone's but its own.
func TestChartAuthor(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	var out chartOut
	if text, failed := call(t, session, "create_chart", people("notes"), &out); failed {
		t.Fatal(text)
	}
	author := func() config.Author {
		c, _ := s.charts.Get(out.ID)
		return c.Author
	}
	if author() != config.AuthorAI {
		t.Errorf("made by %v", author())
	}
	for _, key := range []string{"byAI", "by_ai", "author", "author_unknown"} {
		for tool, args := range map[string]map[string]any{"create_chart": people("notes"), "update_chart": with(people("notes"), "id", out.ID)} {
			for _, value := range []any{false, nil, "person"} {
				_, _ = session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: with(args, key, value)})
			}
		}
	}
	for _, c := range s.charts.List() {
		if c.Author != config.AuthorAI {
			t.Errorf("a client left %+v", c)
		}
	}
}
