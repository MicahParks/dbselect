// Package mcpserver is the app's MCP server: the tools an AI client calls to read the saved connections their
// owner turned on for it. It is the only importer of the MCP SDK.
package mcpserver

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/folder"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/secret"
)

// Path is where the server answers on the app's listener.
const Path = "/mcp"

const instructions = `dbSelect is a SQL client. These tools reach the databases its owner turned on for AI access, under the names the owner saved them with.

list_connections names them, with each one's engine and access level. list_tables and describe_table show a database's structure; schema_diagram writes a schema's tables and foreign keys as a Mermaid or PlantUML ER diagram, or as DBML. query runs one read-only statement and returns its rows. execute runs statements that write, on a connection whose access is read-write, or read-write-with-approval, where dbSelect shows each request to its owner and the call waits for the answer. create_chart draws a statement's result as a chart inside dbSelect, where its owner sees it, and says where to find it; create_dashboard gathers charts on one screen.

SQL is written in the connection's own dialect.`

type Server struct {
	store    *config.Store
	charts   *chart.Store
	folder   *folder.Folder
	reporter Reporter
	l        *slog.Logger
	conns    *conns
	handler  http.Handler
	// approvals takes a write to the person at the window, on a connection whose writes are approved there.
	approvals *approval.Broker
	inflight  inflight
}

// Reporter is told what crash reports and usage analytics take from the MCP server: a call that panicked, a tool
// called, and a database opened with its engine and its SSH tunnel.
type Reporter interface {
	Recovered(v any, method string)
	Count(feature reportv1.Feature)
	Engine(name string)
}

type noReporter struct{}

func (noReporter) Recovered(any, string)  {}
func (noReporter) Count(reportv1.Feature) {}
func (noReporter) Engine(string)          {}

// New serves the saved connections of store whose mcp key is set, reading from secrets the passwords the keyring
// keeps, and tells reporter, when there is one, what crash reports and usage analytics count. approvals takes the
// writes a person must approve to the window. The handler follows the config the store started with for what a
// running listener cannot change, and the config now for the rest.
func New(store *config.Store, secrets secret.Store, drivers engine.Drivers, charts *chart.Store, files *folder.Folder, approvals *approval.Broker, reporter Reporter, l *slog.Logger) *Server {
	if reporter == nil {
		reporter = noReporter{}
	}
	s := &Server{
		store:    store,
		charts:   charts,
		folder:   files,
		reporter: reporter,
		l:        l,
		conns:    &conns{store: store, secrets: secrets, drivers: drivers, reporter: reporter, l: l, open: make(map[key]*opened)},

		approvals: approvals,
	}
	server := s.definition()
	server.AddReceivingMiddleware(s.recovered, s.counted)
	served := func(*http.Request) *mcp.Server { return server }
	streamable := mcp.NewStreamableHTTPHandler(served, &mcp.StreamableHTTPOptions{
		// No tool keeps anything for a client between calls: connections are the server's, by saved name.
		Stateless:                    true,
		JSONResponse:                 true,
		PropagateRequestCancellation: true,
	})
	waiting := mcp.NewStreamableHTTPHandler(served, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		PropagateRequestCancellation: true,
		StreamKeepAlive:              progressEvery,
	})
	s.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := store.Config()
		if !cfg.MCPEnabled {
			http.Error(w, "dbSelect's MCP server is off: turn it on in dbSelect's settings, under AI clients.", http.StatusServiceUnavailable)
			return
		}
		if cfg.MCPAuth && !bearer(r, cfg.MCPToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="dbSelect"`)
			http.Error(w, "dbSelect's MCP server needs its token, sent as Authorization: Bearer <token>. Copy it from dbSelect's settings, under AI clients.", http.StatusUnauthorized)
			return
		}
		messages := peek(r)
		defer s.inflight.begin(r, messages)()
		if waits(cfg, messages) {
			waiting.ServeHTTP(noStore{w}, r)
			return
		}
		streamable.ServeHTTP(noStore{w}, r)
	})
	return s
}

// bearer reports a request that carries token as its bearer token. No token is ever matched.
func bearer(r *http.Request, token string) bool {
	sent, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && token != "" && subtle.ConstantTimeCompare([]byte(sent), []byte(token)) == 1
}

// newServer is a server under the app's name and instructions, with no tool yet.
func newServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "dbselect", Title: "dbSelect", Version: version()}, &mcp.ServerOptions{
		Instructions: instructions,
		Capabilities: &mcp.ServerCapabilities{},
	})
}

// definition is the server as an AI client meets it: the name, the instructions, and every tool.
func (s *Server) definition() *mcp.Server {
	server := newServer()
	s.addTools(server)
	s.addChartTools(server)
	s.addDashboardTools(server)
	s.addQueryTools(server)
	s.addCompareTools(server)
	s.addDependencyTools(server)
	s.addDumpTools(server)
	s.addDiagramTools(server)
	return server
}

// recovered answers a panic in a call as an error. The SDK runs a call on a goroutine of its own, where a panic
// would end the app and every browser session with it.
func (s *Server) recovered(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (result mcp.Result, err error) {
		defer func() {
			if r := recover(); r != nil {
				p := crash.Of(r)
				s.l.ErrorContext(ctx, "MCP call panicked",
					"method", method,
					"panic", fmt.Sprint(p.Value),
					"stack", string(p.Stack),
				)
				s.reporter.Recovered(p, method)
				result, err = nil, errors.New("internal error")
			}
		}()
		return next(ctx, method, req)
	}
}

// counted counts each tool call that is answered, a failed result among them.
func (s *Server) counted(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		if err == nil && method == methodCallTool {
			s.reporter.Count(reportv1.Feature_FEATURE_MCP_TOOL_CALLS)
		}
		return result, err
	}
}

// noStore keeps every answer out of a cache, as the app's RPCs are: the SDK says no-cache, which lets one be
// kept.
type noStore struct {
	http.ResponseWriter
}

func (w noStore) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (w noStore) Write(data []byte) (int, error) {
	w.Header().Set("Cache-Control", "no-store")
	return w.ResponseWriter.Write(data)
}

func (w noStore) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

// Reopen closes the database an AI client has open on the saved connection called name, so the next call opens
// it with the secret the keyring now keeps.
func (s *Server) Reopen(name string) {
	s.conns.reopen(name)
}

// Run closes the connections an AI client left idle, as a browser session's are, until ctx ends; then all of them.
func (s *Server) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.conns.closeAll()
			return
		case <-ticker.C:
			s.conns.sweep(s.store.Config().SessionIdleTimeout.Std())
		}
	}
}

// version is the app's, which the linker gives a build of the justfile's.
func version() string {
	return cmp.Or(license.Version(), "dev")
}
