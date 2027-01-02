package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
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
	// closed is an app that quits: a config saved by its last call opens nothing.
	closed bool
	// retry tries an address that could not be taken once more, every after that it is left.
	retry *time.Timer
	every time.Duration
}

// retryListen is how long an address that could not be taken is left before it is tried again.
const retryListen = 5 * time.Second

// NewMCP serves handler, the MCP server's, behind LoopbackOnly.
func NewMCP(handler http.Handler, l *slog.Logger) *MCP {
	mux := http.NewServeMux()
	mux.Handle(mcpserver.Path, handler)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "dbSelect serves its MCP server here, at "+mcpserver.Path+", and nothing else: the app is its desktop window.", http.StatusNotFound)
	})
	return &MCP{handler: LoopbackOnly(mux), l: l, every: retryListen}
}

// Apply opens, moves, or closes the listener to match cfg. A listener that cannot open is Status's error, never
// the app's: the window works without it.
func (m *MCP) Apply(cfg config.Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := ""
	if cfg.MCPEnabled && !m.closed {
		want = cfg.MCPListenAddr
	}
	if want == m.addr && (want == "" || m.srv != nil) {
		return
	}
	m.stop()
	m.addr, m.url, m.err = want, "", nil
	if want != "" {
		m.open()
	}
}

// open serves at m.addr, and tries again until it can: the port may be held by a dbSelect that is still closing.
// m.mu is held.
func (m *MCP) open() {
	listeners, err := listen(m.addr)
	if err != nil {
		if m.err == nil {
			m.l.WarnContext(context.Background(), "the MCP server cannot listen",
				"address", m.addr,
				"error", err,
			)
		}
		m.err = err
		addr := m.addr
		m.retry = time.AfterFunc(m.every, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.addr == addr && m.srv == nil {
				m.open()
			}
		})
		return
	}
	host, _, _ := net.SplitHostPort(m.addr)
	m.url = "http://" + net.JoinHostPort(host, strconv.Itoa(portOf(listeners[0]))) + mcpserver.Path
	m.err = nil
	m.srv = &http.Server{Handler: m.handler, ReadHeaderTimeout: 10 * time.Second}
	for _, listener := range listeners {
		go func(srv *http.Server) {
			if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				m.l.ErrorContext(context.Background(), "the MCP server stopped",
					"error", err,
				)
			}
		}(m.srv)
	}
	m.l.InfoContext(context.Background(), "MCP server listening",
		"url", m.url,
	)
}

// loopbacks are the addresses a client may take localhost for, in either order.
var loopbacks = []struct{ network, host string }{{"tcp4", "127.0.0.1"}, {"tcp6", "::1"}}

// listen opens addr. localhost is every loopback address the machine has, or none: one left alone could be taken by
// another account's program, and a client that tried it first would hand that program the MCP token.
func listen(addr string) ([]net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(host, "localhost") {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, err
		}
		return []net.Listener{listener}, nil
	}
	var listeners []net.Listener
	var missing error
	for _, loopback := range loopbacks {
		listener, err := net.Listen(loopback.network, net.JoinHostPort(loopback.host, port))
		if err != nil {
			if missing = err; !has(loopback.network, loopback.host) {
				continue
			}
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return nil, err
		}
		listeners = append(listeners, listener)
		port = strconv.Itoa(portOf(listener))
	}
	if len(listeners) == 0 {
		return nil, missing
	}
	return listeners, nil
}

// has reports that the machine has the address at all, as one without IPv6 lacks ::1.
func has(network, host string) bool {
	listener, err := net.Listen(network, net.JoinHostPort(host, "0"))
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}

func portOf(listener net.Listener) int {
	return listener.Addr().(*net.TCPAddr).Port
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
	m.addr, m.url, m.closed = "", "", true
}

// stop ends the listener and the calls it carries: an AI client calls again, on the address the config now names.
// m.mu is held.
func (m *MCP) stop() {
	if m.retry != nil {
		m.retry.Stop()
		m.retry = nil
	}
	if m.srv == nil {
		return
	}
	_ = m.srv.Close()
	m.srv = nil
}
