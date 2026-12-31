package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/mcpserver"
)

// MCP is the one TCP listener a release build opens: the MCP server at mcpserver.Path and nothing else. It follows
// the config as it is saved, open while the server is on, at its address.
type MCP struct {
	handler http.Handler
	l       *slog.Logger

	mu   sync.Mutex
	addr string
	srv  *http.Server
	url  string
	err  error
}

// NewMCP serves handler, the MCP server's, behind LoopbackOnly.
func NewMCP(handler http.Handler, l *slog.Logger) *MCP {
	mux := http.NewServeMux()
	mux.Handle(mcpserver.Path, handler)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "dbSelect serves its MCP server here, at "+mcpserver.Path+", and nothing else: the app is its desktop window.", http.StatusNotFound)
	})
	return &MCP{handler: LoopbackOnly(mux), l: l}
}

// Apply opens, moves, or closes the listener to match cfg. A listener that cannot open is Status's error, never
// the app's: the window works without it.
func (m *MCP) Apply(cfg config.Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := ""
	if cfg.MCPEnabled {
		want = cfg.MCPListenAddr
	}
	if want == m.addr && (want == "" || m.srv != nil) {
		return
	}
	m.stop()
	m.addr, m.url, m.err = want, "", nil
	if want == "" {
		return
	}
	listener, err := net.Listen("tcp", want)
	if err != nil {
		m.err = err
		m.l.WarnContext(context.Background(), "the MCP server cannot listen",
			"address", want,
			"error", err,
		)
		return
	}
	host, _, _ := net.SplitHostPort(want)
	m.url = "http://" + net.JoinHostPort(host, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)) + mcpserver.Path
	m.srv = &http.Server{Handler: m.handler, ReadHeaderTimeout: 10 * time.Second}
	srv := m.srv
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			m.l.ErrorContext(context.Background(), "the MCP server stopped",
				"error", err,
			)
		}
	}()
	m.l.InfoContext(context.Background(), "MCP server listening",
		"url", m.url,
	)
}

// Status is the MCP server's address while it serves, and why it does not while it is on and cannot.
func (m *MCP) Status() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.url, m.err
}

// closeGrace is how long a quitting app lets an answer already given reach its client.
const closeGrace = time.Second

// Close stops the listener, and every call on it that has not answered within closeGrace.
func (m *MCP) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), closeGrace)
		defer cancel()
		_ = m.srv.Shutdown(ctx)
	}
	m.stop()
	m.addr, m.url = "", ""
}

// stop ends the listener and the calls it carries: an AI client calls again, on the address the config now names.
func (m *MCP) stop() {
	if m.srv == nil {
		return
	}
	_ = m.srv.Close()
	m.srv = nil
}
