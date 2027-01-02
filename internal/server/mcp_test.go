package server

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/mcpserver"
)

// testToken is the MCP token of every config that turns the MCP server on here.
const testToken = "test-token-test-token-test-token-test"

// withMCP is cfg with the MCP server on, at a port of its own.
func withMCP(cfg config.Config) config.Config {
	cfg.MCPEnabled, cfg.MCPListenAddr, cfg.MCPToken = true, "127.0.0.1:0", testToken
	return cfg
}

// mcpURL is where the MCP listener serves.
func (s *testServer) mcpURL(t *testing.T) string {
	t.Helper()
	url, err := s.mcp.Status()
	if url == "" || err != nil {
		t.Fatalf("the MCP server does not serve: %q, %v", url, err)
	}
	return url
}

// mcpCall posts one MCP request as an AI client does, with the token, and returns the response with its body read.
func mcpCall(t *testing.T, s *testServer, body string, header map[string]string) (*http.Response, string) {
	t.Helper()
	return post(t, s.mcpURL(t), body, map[string]string{"Authorization": "Bearer " + testToken}, header)
}

func post(t *testing.T, url, body string, headers ...map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for _, header := range headers {
		for key, value := range header {
			if key == "Host" {
				req.Host = value
				continue
			}
			req.Header.Set(key, value)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(text)
}

const mcpPing = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

func TestMCPRoute(t *testing.T) {
	s := start(t, withMCP(sqliteConfig(newFile(t))))
	tests := map[string]struct {
		header     map[string]string
		wantStatus int
	}{
		"this machine":           {wantStatus: http.StatusOK},
		"this machine by name":   {header: map[string]string{"Host": "localhost:7432"}, wantStatus: http.StatusOK},
		"a page's own domain":    {header: map[string]string{"Host": "evil.example:7432"}, wantStatus: http.StatusForbidden},
		"a page of another site": {header: map[string]string{"Host": "localhost:7432", "Origin": "https://evil.example"}, wantStatus: http.StatusForbidden},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			resp, body := mcpCall(t, s, mcpPing, tt.header)
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if got := resp.Header.Get("Cache-Control"); tt.wantStatus != http.StatusForbidden && got != "no-store" {
				t.Errorf("Cache-Control = %q", got)
			}
		})
	}

	t.Run("the listener serves the MCP server alone", func(t *testing.T) {
		resp, body := post(t, strings.TrimSuffix(s.mcpURL(t), mcpserver.Path)+"/dbselect.v1.ConfigService/GetMcpToken", "{}", map[string]string{"Content-Type": "application/json"})
		if resp.StatusCode != http.StatusNotFound || strings.Contains(body, testToken) {
			t.Errorf("status = %d: %s", resp.StatusCode, body)
		}
	})
	t.Run("the app serves no MCP", func(t *testing.T) {
		resp, body := post(t, s.url+mcpserver.Path, mcpPing, map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + testToken})
		if strings.Contains(body, "jsonrpc") {
			t.Errorf("status = %d: %s", resp.StatusCode, body)
		}
	})

	t.Run("a tool reaches a saved connection", func(t *testing.T) {
		_, err := s.store.Update(func(c *config.Config) error {
			c.Connections[0].MCP = config.MCPReadOnly
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		resp, body := mcpCall(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"query","arguments":{"connection":"notes","sql":"SELECT 40 + 2 AS answer"}}}`, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `\"answer\"`) || !strings.Contains(body, "[[42]]") {
			t.Errorf("status = %d: %s", resp.StatusCode, body)
		}
	})
}

func TestMcpAccessOfASavedConnection(t *testing.T) {
	file := newFile(t)
	s := start(t, sqliteConfig(file))
	b := s.browser(t)
	save := func(name string, access dbselectv1.McpAccess, readOnly bool) (*dbselectv1.SavedConnection, error) {
		c := savedFile("notes", file)
		c.SetMcpAccess(access)
		c.SetReadOnly(readOnly)
		resp, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String(name), Connection: c}.Build())
		return resp.GetConnection(), err
	}
	inFile := func() string {
		t.Helper()
		data, err := os.ReadFile(s.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got := b.saved(t)[0].GetMcpAccess(); got != dbselectv1.McpAccess_MCP_ACCESS_UNSPECIFIED {
		t.Fatalf("access = %v before any was set", got)
	}

	tests := []struct {
		access   dbselectv1.McpAccess
		readOnly bool
		wantFile string
	}{
		{access: dbselectv1.McpAccess_MCP_ACCESS_READ_ONLY, wantFile: `"mcp": "readOnly"`},
		{access: dbselectv1.McpAccess_MCP_ACCESS_READ_WRITE, wantFile: `"mcp": "readWrite"`},
		{access: dbselectv1.McpAccess_MCP_ACCESS_APPROVE_WRITES, wantFile: `"mcp": "approveWrites"`},
		{access: dbselectv1.McpAccess_MCP_ACCESS_READ_ONLY, readOnly: true, wantFile: `"mcp": "readOnly"`},
		{access: dbselectv1.McpAccess_MCP_ACCESS_UNSPECIFIED},
	}
	for _, tt := range tests {
		got, err := save("notes", tt.access, tt.readOnly)
		if err != nil || got.GetMcpAccess() != tt.access || b.saved(t)[0].GetMcpAccess() != tt.access {
			t.Errorf("%v: saved %v, %v", tt.access, got, err)
		}
		if file := inFile(); strings.Contains(file, `"mcp"`) != (tt.wantFile != "") || !strings.Contains(file, tt.wantFile) {
			t.Errorf("%v: the config file:\n%s", tt.access, file)
		}
	}

	for _, access := range []dbselectv1.McpAccess{dbselectv1.McpAccess_MCP_ACCESS_READ_WRITE, dbselectv1.McpAccess_MCP_ACCESS_APPROVE_WRITES} {
		_, err := save("notes", access, true)
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "readOnly") {
			t.Errorf("%v: err = %v", access, err)
		}
	}
}

// AI read-only is refused on an engine whose database cannot enforce it, from every way a connection is saved, and
// so is a read-only session.
func TestMcpAccessWithoutReadOnly(t *testing.T) {
	file := newFile(t)
	s := startWith(t, sqliteConfig(file), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}})
	b := s.browser(t)
	with := func(name string, access dbselectv1.McpAccess) *dbselectv1.SavedConnection {
		c := savedFile(name, file)
		c.SetMcpAccess(access)
		return c
	}
	readOnly, readWrite := dbselectv1.McpAccess_MCP_ACCESS_READ_ONLY, dbselectv1.McpAccess_MCP_ACCESS_READ_WRITE
	_, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: with("fresh", readOnly)}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: with("notes", readOnly)}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{
		Json:        proto.String(`{"connections": [{"name": "fresh", "engine": "sqlite", "file": "` + file + `", "mcp": "readOnly"}]}`),
		Connections: []string{"fresh"},
	}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	locked := with("notes", readWrite)
	locked.SetReadOnly(true)
	_, err = b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: locked}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if _, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: with("notes", readWrite)}.Build()); err != nil {
		t.Errorf("read and write: %v", err)
	}
	if got := savedNames(b.saved(t)); got != "notes notes-locked remote" {
		t.Errorf("saved = %s", got)
	}
}

// The MCP listener follows the settings as they are saved, and the token the settings show is the one it asks for.
func TestMCPListener(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	if got := b.settings(t); got.GetMcpUrl() != "" || got.GetMcpError() != "" {
		t.Fatalf("off, the MCP server is %q, %q", got.GetMcpUrl(), got.GetMcpError())
	}
	update := func(change func(*dbselectv1.Settings)) *dbselectv1.UpdateSettingsResponse {
		t.Helper()
		next := proto.CloneOf(b.settings(t).GetSettings())
		change(next)
		resp, err := b.configs.UpdateSettings(t.Context(), dbselectv1.UpdateSettingsRequest_builder{Settings: next}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	token := func() string {
		t.Helper()
		resp, err := b.configs.GetMcpToken(t.Context(), &dbselectv1.GetMcpTokenRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetToken()
	}
	if token() != "" {
		t.Fatal("a token before the server was ever on")
	}
	ping := func(url, token string) int {
		t.Helper()
		resp, _ := post(t, url, mcpPing, map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Authorization": "Bearer " + token})
		return resp.StatusCode
	}

	on := update(func(next *dbselectv1.Settings) {
		next.SetMcpEnabled(true)
		next.SetMcpListenAddr("127.0.0.1:0")
	})
	first := token()
	if on.GetMcpUrl() == "" || on.GetMcpError() != "" || len(first) < 32 || b.settings(t).GetMcpUrl() != on.GetMcpUrl() {
		t.Fatalf("turned on: %v, token %q", on, first)
	}
	if got := ping(on.GetMcpUrl(), first); got != http.StatusOK {
		t.Fatalf("the token the settings show: status %d", got)
	}

	regenerated, err := b.configs.RegenerateMcpToken(t.Context(), &dbselectv1.RegenerateMcpTokenRequest{})
	if err != nil || regenerated.GetToken() == first || regenerated.GetToken() != token() {
		t.Fatalf("regenerated %v, %v", regenerated, err)
	}
	if ping(on.GetMcpUrl(), first) != http.StatusUnauthorized || ping(on.GetMcpUrl(), regenerated.GetToken()) != http.StatusOK {
		t.Error("the listener does not follow the regenerated token")
	}
	if update(func(next *dbselectv1.Settings) { next.SetMcpAuth(false) }); ping(on.GetMcpUrl(), "") != http.StatusOK {
		t.Error("auth off still asks for a token")
	}

	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taken.Close() })
	moved := update(func(next *dbselectv1.Settings) { next.SetMcpListenAddr(taken.Addr().String()) })
	if moved.GetMcpUrl() != "" || !strings.Contains(moved.GetMcpError(), "address already in use") {
		t.Errorf("a port another program holds: %v", moved)
	}
	if _, err := http.Post(on.GetMcpUrl(), "application/json", strings.NewReader(mcpPing)); err == nil {
		t.Error("the old address still serves")
	}

	off := update(func(next *dbselectv1.Settings) {
		next.SetMcpEnabled(false)
		next.SetMcpListenAddr("127.0.0.1:0")
	})
	if off.GetMcpUrl() != "" || off.GetMcpError() != "" || token() != regenerated.GetToken() {
		t.Errorf("turned off: %v", off)
	}
}

// freePort is a port nothing has on either loopback address.
func freePort(t *testing.T) string {
	t.Helper()
	listeners, err := listen("localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range listeners {
		defer l.Close()
	}
	return strconv.Itoa(portOf(listeners[0]))
}

func TestMCPListensOnEveryLoopback(t *testing.T) {
	if !has("tcp6", "::1") {
		t.Skip("this machine has no ::1")
	}
	port := freePort(t)
	m := NewMCP(http.NotFoundHandler(), slog.New(slog.DiscardHandler))
	defer m.Close()
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPListenAddr = true, "localhost:"+port
	m.Apply(cfg)
	if url, err := m.Status(); url != "http://localhost:"+port+mcpserver.Path || err != nil {
		t.Fatalf("Status = %q, %v", url, err)
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		if taken, err := net.Listen("tcp", net.JoinHostPort(host, port)); err == nil {
			_ = taken.Close()
			t.Errorf("another program can take %s's port %s, where a client sends the token", host, port)
		}
	}
	m.Close()
	m.Apply(cfg)
	if url, err := m.Status(); url != "" || err != nil {
		t.Errorf("Status = %q, %v, once the app quits", url, err)
	}
}

func TestMCPTakesAPortOnceItIsFree(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			if host == "::1" && !has("tcp6", host) {
				t.Skip("this machine has no ::1")
			}
			port := freePort(t)
			other, err := net.Listen("tcp", net.JoinHostPort(host, port))
			if err != nil {
				t.Fatal(err)
			}
			m := NewMCP(http.NotFoundHandler(), slog.New(slog.DiscardHandler))
			m.every = 10 * time.Millisecond
			defer m.Close()
			cfg := config.Default()
			cfg.MCPEnabled, cfg.MCPListenAddr = true, "localhost:"+port
			m.Apply(cfg)
			if url, err := m.Status(); url != "" || err == nil {
				t.Fatalf("Status = %q, %v, with the port another program's", url, err)
			}
			_ = other.Close()
			for range 500 {
				if url, _ := m.Status(); url != "" {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			_, err = m.Status()
			t.Errorf("the port was not taken once it was free: %v", err)
		})
	}
}
