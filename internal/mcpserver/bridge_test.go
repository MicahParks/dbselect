package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/secret"
)

// at is a target that is always the app at url, asking for the tests' token.
func at(url string) func() (Target, error) {
	return func() (Target, error) { return Target{URL: url, Token: testToken}, nil }
}

// bridged is an AI client's session with a bridge it started, over pipes as over stdio.
func bridged(t *testing.T, target func() (Target, error)) *mcp.ClientSession {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), bridgeTo(t, target), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// bridgeTo starts a bridge and is its client's end of the pipes.
func bridgeTo(t *testing.T, target func() (Target, error)) mcp.Transport {
	t.Helper()
	bridge, err := NewBridge(t.Context(), target, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	bridgeReads, clientWrites := io.Pipe()
	clientReads, bridgeWrites := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- bridge.Run(t.Context(), bridgeReads, bridgeWrites) }()
	t.Cleanup(func() {
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("the bridge left its client with %v", err)
		}
	})
	return &mcp.IOTransport{Reader: clientReads, Writer: clientWrites}
}

func listed(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	res, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		data, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		tools = append(tools, string(data))
	}
	slices.Sort(tools)
	return tools
}

func TestBridgeIsTheAppsServer(t *testing.T) {
	s := start(t, offered(t))
	direct := s.client(t)
	// The app is not asked for the list: a client lists the tools when it starts, which may be before the app.
	closed := bridged(t, at("http://127.0.0.1:1"))
	if got, want := listed(t, closed), listed(t, direct); !slices.Equal(got, want) {
		t.Errorf("the bridge lists\n%s\nand the app\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	got, want := closed.InitializeResult(), direct.InitializeResult()
	gotInfo, _ := json.Marshal(got.ServerInfo)
	wantInfo, _ := json.Marshal(want.ServerInfo)
	if got.Instructions != want.Instructions || string(gotInfo) != string(wantInfo) {
		t.Errorf("the bridge is %s %q, the app %s %q", gotInfo, got.Instructions, wantInfo, want.Instructions)
	}
}

func TestBridgeCarriesACall(t *testing.T) {
	s := start(t, offered(t))
	direct, through := s.client(t), bridged(t, at(s.url))
	tests := map[string]struct {
		tool       string
		args       map[string]any
		wantFailed bool
	}{
		"no arguments":             {tool: "list_connections"},
		"arguments":                {tool: "query", args: map[string]any{"connection": "notes", "sql": "SELECT name FROM people ORDER BY name"}},
		"a call the app refuses":   {tool: "query", args: map[string]any{"connection": "private", "sql": "SELECT 1"}, wantFailed: true},
		"a write through readOnly": {tool: "execute", args: map[string]any{"connection": "notes", "sql": "DELETE FROM people"}, wantFailed: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var want, got any
			wantText, wantFailed := call(t, direct, tt.tool, tt.args, &want)
			gotText, gotFailed := call(t, through, tt.tool, tt.args, &got)
			if wantFailed != tt.wantFailed {
				t.Fatalf("the app answered failed = %v: %s", wantFailed, wantText)
			}
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(got)
			if gotText != wantText || gotFailed != wantFailed || string(gotJSON) != string(wantJSON) {
				t.Errorf("through the bridge: failed = %v, %q, %s\nfrom the app: failed = %v, %q, %s", gotFailed, gotText, gotJSON, wantFailed, wantText, wantJSON)
			}
		})
	}

	var chart chartOut
	if text, failed := call(t, through, "create_chart", people("ledger"), &chart); failed {
		t.Fatalf("create_chart: %s", text)
	}
	if !strings.Contains(chart.Where, "ready in dbSelect") {
		t.Errorf("where = %q", chart.Where)
	}
}

func TestBridgeBeforeTheApp(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	session := bridged(t, at("http://"+address+Path))
	text, failed := call(t, session, "list_connections", nil, nil)
	if want := "dbSelect is not running at http://" + address + ". Open dbSelect, then try again."; !failed || text != want {
		t.Fatalf("with no app: failed = %v, %q, want %q", failed, text, want)
	}

	store := config.New(filepath.Join(t.TempDir(), "config.json"), offered(t))
	app := New(store, secret.File(filepath.Join(t.TempDir(), "keyring.json")), drivers, nil, nil, approval.New(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(app.conns.closeAll)
	listener, err = net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: app.Handler()}}
	server.Start()
	t.Cleanup(server.Close)
	var out struct {
		Connections []connectionOut `json:"connections"`
	}
	if text, failed := call(t, session, "list_connections", nil, &out); failed || len(out.Connections) != 3 {
		t.Errorf("once the app runs: failed = %v, %q, %+v", failed, text, out.Connections)
	}
}

// hangsUp is the address of a server that closes every connection it accepts.
func hangsUp(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return "http://" + listener.Addr().String()
}

func TestBridgeTellsWhatItCouldNotReach(t *testing.T) {
	notFound := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(notFound.Close)
	silent := hangsUp(t)
	tests := map[string]struct {
		target func() (Target, error)
		want   string
	}{
		"an address that cannot be read": {
			target: func() (Target, error) { return Target{}, errors.New("invalid config file") },
			want:   "dbSelect's address could not be read: invalid config file.",
		},
		"a config file that a later version uses": {
			target: func() (Target, error) {
				return Target{}, &config.LaterError{Version: "1.4.0", Build: "1.3.0", Path: "config.json"}
			},
			want: "dbSelect is now 1.4.0, and this AI client still runs the bridge of 1.3.0: restart the AI client.",
		},
		"the MCP server turned off": {
			target: func() (Target, error) { return Target{}, ErrOff },
			want:   "dbSelect's MCP server is off: turn it on in dbSelect's settings, under AI clients.",
		},
		"a token the app does not hold": {
			target: func() (Target, error) {
				return Target{URL: start(t, offered(t)).url, Token: strings.Repeat("y", 40)}, nil
			},
			want: "dbSelect at http://127.0.0.1:",
		},
		"a server that hangs up": {
			target: at(silent + Path),
			want:   "dbSelect at " + silent + " could not be reached: ",
		},
		"a server that is not dbSelect": {
			target: at(notFound.URL + Path),
			want:   "dbSelect at " + notFound.URL + " refused the call: ",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, bridged(t, tt.target), "list_connections", nil, nil)
			if !failed || !strings.HasPrefix(text, tt.want) {
				t.Errorf("failed = %v, %q, want %q", failed, text, tt.want)
			}
		})
	}
}

func TestTargetOf(t *testing.T) {
	tests := map[string]struct {
		change  func(c *config.Config)
		want    Target
		wantErr error
	}{
		"the default":             {want: Target{URL: "http://localhost:7432/mcp", Token: testToken}},
		"the IPv4 loopback":       {change: func(c *config.Config) { c.MCPListenAddr = "127.0.0.1:9000" }, want: Target{URL: "http://127.0.0.1:9000/mcp", Token: testToken}},
		"the IPv6 loopback":       {change: func(c *config.Config) { c.MCPListenAddr = "[::1]:9000" }, want: Target{URL: "http://[::1]:9000/mcp", Token: testToken}},
		"auth off sends no token": {change: func(c *config.Config) { c.MCPAuth = false }, want: Target{URL: "http://localhost:7432/mcp"}},
		"the server off":          {change: func(c *config.Config) { c.MCPEnabled = false }, wantErr: ErrOff},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := config.Default()
			cfg.MCPEnabled, cfg.MCPToken = true, testToken
			if tt.change != nil {
				tt.change(&cfg)
			}
			target, err := TargetOf(cfg)
			if target != tt.want || !errors.Is(err, tt.wantErr) {
				t.Errorf("TargetOf = %+v, %v", target, err)
			}
		})
	}
}
