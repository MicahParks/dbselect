package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MicahParks/dbselect/internal/config"
)

// ErrOff is a config whose MCP server is turned off.
var ErrOff = errors.New("dbSelect's MCP server is off: turn it on in dbSelect's settings, under AI clients")

// Target is where the app answers MCP, and the token it asks for: empty when it asks for none.
type Target struct {
	URL   string
	Token string
}

// TargetOf is where the app on cfg answers MCP: its listen address, always this machine's.
func TargetOf(cfg config.Config) (Target, error) {
	if !cfg.MCPEnabled {
		return Target{}, ErrOff
	}
	t := Target{URL: "http://" + cfg.MCPListenAddr + Path}
	if cfg.MCPAuth {
		t.Token = cfg.MCPToken
	}
	return t, nil
}

// Bridge is the MCP server an AI client starts as a command: it speaks MCP on that client's stdio, lists the
// tools the app's own server has, and carries each call to the app.
type Bridge struct {
	server *mcp.Server
	target func() (Target, error)
	l      *slog.Logger
}

// NewBridge carries calls to the app at the endpoint target finds, asked at every call: the app may start after
// the bridge, and on another address than it last had.
func NewBridge(ctx context.Context, target func() (Target, error), l *slog.Logger) (*Bridge, error) {
	tools, err := listedTools(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the tools: %w", err)
	}
	b := &Bridge{server: newServer(), target: target, l: l}
	for _, tool := range tools {
		b.server.AddTool(tool, b.call)
	}
	return b, nil
}

// listedTools is every tool as the app's server lists it. None is called: a bridge has no databases.
func listedTools(ctx context.Context) ([]*mcp.Tool, error) {
	serverSide, clientSide := mcp.NewInMemoryTransports()
	served, err := (&Server{}).definition().Connect(ctx, serverSide, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = served.Close() }()
	session, err := bridgeClient(nil).Connect(ctx, clientSide, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = session.Close() }()
	var tools []*mcp.Tool
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func bridgeClient(options *mcp.ClientOptions) *mcp.Client {
	return mcp.NewClient(&mcp.Implementation{Name: "dbselect-bridge", Title: "dbSelect bridge", Version: version()}, options)
}

// Run serves the one client on in and out until it leaves or ctx ends.
func (b *Bridge) Run(ctx context.Context, in io.ReadCloser, out io.WriteCloser) error {
	return b.server.Run(ctx, &mcp.IOTransport{Reader: in, Writer: out})
}

// call carries one tool call to the app and returns its answer as it came. Where the app cannot be asked, the
// answer is a failed result that says what its owner should do, for the client to pass on.
func (b *Bridge) call(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	at, err := b.target()
	if errors.Is(err, ErrOff) {
		return b.unanswered(ctx, "", err.Error()+"."), nil
	}
	// A client keeps the bridge it started, so an update of the app leaves it the old one.
	if later, ok := errors.AsType[*config.LaterError](err); ok {
		return b.unanswered(ctx, "", fmt.Sprintf("dbSelect is now %s, and this AI client still runs the bridge of %s: restart the AI client.", later.Version, later.Build)), nil
	}
	if err != nil {
		return b.unanswered(ctx, "", fmt.Sprintf("dbSelect's address could not be read: %v.", err)), nil
	}
	target := at.URL
	sent := &tracker{base: http.DefaultTransport, token: at.Token, client: introduced(req)}
	token := req.Params.GetProgressToken()
	var options *mcp.ClientOptions
	if token != nil {
		options = &mcp.ClientOptions{ProgressNotificationHandler: func(ctx context.Context, told *mcp.ProgressNotificationClientRequest) {
			_ = req.Session.NotifyProgress(ctx, told.Params)
		}}
	}
	session, err := bridgeClient(options).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             target,
		HTTPClient:           &http.Client{Transport: sent},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return b.failed(ctx, target, sent, err)
	}
	defer func() { _ = session.Close() }()
	params := &mcp.CallToolParams{Name: req.Params.Name}
	if len(req.Params.Arguments) > 0 {
		params.Arguments = req.Params.Arguments
	}
	if token != nil {
		// Most clients' token is a number, which arrives as a float64, and SetProgressToken panics on one.
		params.SetMeta(map[string]any{"progressToken": token})
	}
	result, err := session.CallTool(ctx, params)
	if err != nil {
		return b.failed(ctx, target, sent, err)
	}
	return result, nil
}

// failed tells a call the app did not take from one it took and refused, which passes as the app said it.
func (b *Bridge) failed(ctx context.Context, target string, sent *tracker, err error) (*mcp.CallToolResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	status, transportErr := sent.outcome()
	var said *jsonrpc.Error
	origin := target
	if u, parseErr := url.Parse(target); parseErr == nil {
		origin = u.Scheme + "://" + u.Host
	}
	switch {
	case errors.Is(transportErr, syscall.ECONNREFUSED):
		return b.unanswered(ctx, origin, fmt.Sprintf("dbSelect is not running at %s. Open dbSelect, then try again.", origin)), nil
	case transportErr != nil:
		return b.unanswered(ctx, origin, fmt.Sprintf("dbSelect at %s could not be reached: %v.", origin, transportErr)), nil
	case status >= http.StatusBadRequest:
		return b.unanswered(ctx, origin, fmt.Sprintf("dbSelect at %s refused the call: %v.", origin, err)), nil
	case !errors.As(err, &said):
		return b.unanswered(ctx, origin, fmt.Sprintf("dbSelect at %s closed before it answered. A write that still waited to be approved did not run.", origin)), nil
	}
	return nil, err
}

func (b *Bridge) unanswered(ctx context.Context, origin, text string) *mcp.CallToolResult {
	b.l.WarnContext(ctx, "the app did not take a call",
		"app", origin,
		"told", text,
	)
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// tracker sends the token with each of a call's requests and keeps how the app last answered them, which the
// SDK's error does not tell apart.
type tracker struct {
	base  http.RoundTripper
	token string
	// client is the name of the AI client the call is carried for, for the window to show.
	client string

	mu     sync.Mutex
	status int
	err    error
}

func (c *tracker) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.client != "" {
		req.Header.Set(clientHeader, c.client)
	}
	resp, err := c.base.RoundTrip(req)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status, c.err = 0, err
	if resp != nil {
		c.status = resp.StatusCode
	}
	return resp, err
}

func (c *tracker) outcome() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, c.err
}
