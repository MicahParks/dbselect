package sshtunnel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
)

var errClosed = errors.New("the SSH tunnel is closed")

// Tunnels is every SSH login the app holds: one per route to a server, shared by every database dialing through
// it and by every login through it to a server beyond, and closed with its last holder.
type Tunnels struct {
	l *slog.Logger

	mu   sync.Mutex
	open map[string]*shared
}

// keyOf is what makes two routes one login: each hop's address, user, proxy command, sign-in, and known_hosts
// files, in order. Target.Alias is left out: two names for one bastion share it. A passphrase or a password counts
// by its hash, so a route given the wrong one shares no login with one given the right one.
func keyOf(route []Target) string {
	var b strings.Builder
	for _, t := range route {
		fmt.Fprintf(&b, "%q %q %q %q %q", t.Addr, t.User, t.ProxyCommand, t.KnownHostsFiles, t.IdentityFiles)
		switch {
		case t.Key != nil:
			sum := sha256.Sum256([]byte(t.Key.Passphrase))
			fmt.Fprintf(&b, " key %q %x", t.Key.Path, sum)
		case t.Password != nil:
			sum := sha256.Sum256([]byte(t.Password.Secret))
			fmt.Fprintf(&b, " password %x", sum)
		default:
			fmt.Fprintf(&b, " agent %q", t.AgentSocket)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type shared struct {
	key    string
	target Target
	// via is this login's claim on the login to the hop before it; nil for a route's first hop.
	via *Tunnel
	// holders is guarded by Tunnels.mu, so the last release and the next Acquire agree on whether it is open.
	holders int
	// turn is held by the one dialer logging in; the others wait for it, or for their context to end.
	turn chan struct{}

	mu     sync.Mutex
	login  *login
	closed bool
}

func NewTunnels(l *slog.Logger) *Tunnels {
	return &Tunnels{l: l, open: make(map[string]*shared)}
}

// Acquire resolves params and claims the login to the route's last hop, logging in to each hop when none is
// live, so an unreachable host or a refused key fails here.
func (t *Tunnels) Acquire(ctx context.Context, params Params) (*Tunnel, error) {
	route, err := Resolve(params)
	if err != nil {
		return nil, err
	}
	return t.acquire(ctx, route)
}

func (t *Tunnels) acquire(ctx context.Context, route []Target) (*Tunnel, error) {
	var via *Tunnel
	if len(route) > 1 {
		var err error
		if via, err = t.acquire(ctx, route[:len(route)-1]); err != nil {
			return nil, err
		}
	}
	k := keyOf(route)
	t.mu.Lock()
	s := t.open[k]
	if s == nil {
		s = &shared{key: k, target: route[len(route)-1], via: via, turn: make(chan struct{}, 1)}
		t.open[k] = s
		via = nil
	}
	s.holders++
	t.mu.Unlock()
	// A login already open holds its own claim on the hop before it.
	via.Close()

	h := &Tunnel{tunnels: t, shared: s}
	if _, err := t.live(ctx, s); err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

// live is s's login, logging in again when the last one dropped.
func (t *Tunnels) live(ctx context.Context, s *shared) (*login, error) {
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	defer func() { <-s.turn }()

	s.mu.Lock()
	current, closed := s.login, s.closed
	s.mu.Unlock()
	switch {
	case closed:
		return nil, errClosed
	case current != nil && current.alive():
		return current, nil
	}

	var via *login
	if s.via != nil {
		var err error
		if via, err = t.live(ctx, s.via.shared); err != nil {
			return nil, err
		}
	}
	c, err := dialTarget(ctx, s.target, via)
	if err != nil && via != nil && via.dropped(ctx, err) {
		var viaErr error
		if via, viaErr = t.live(ctx, s.via.shared); viaErr != nil {
			return nil, viaErr
		}
		c, err = dialTarget(ctx, s.target, via)
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	closed = s.closed
	if !closed {
		s.login = c
	}
	s.mu.Unlock()
	if closed {
		c.Close()
		return nil, errClosed
	}
	msg := "SSH tunnel opened"
	if current != nil {
		msg = "SSH tunnel reopened"
	}
	t.l.InfoContext(ctx, msg,
		"addr", s.target.Addr,
		"user", s.target.User,
		"holders", t.holders(s),
	)
	return c, nil
}

func (t *Tunnels) holders(s *shared) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return s.holders
}

func (t *Tunnels) release(s *shared) {
	t.mu.Lock()
	s.holders--
	last := s.holders == 0
	if last {
		delete(t.open, s.key)
	}
	t.mu.Unlock()
	if !last {
		return
	}
	s.mu.Lock()
	c := s.login
	s.login, s.closed = nil, true
	s.mu.Unlock()
	defer s.via.Close()
	if c == nil {
		return
	}
	c.Close()
	t.l.InfoContext(context.Background(), "SSH tunnel closed",
		"addr", s.target.Addr,
		"user", s.target.User,
	)
}

// Tunnel is one holder's claim on a shared login.
type Tunnel struct {
	tunnels *Tunnels
	shared  *shared

	once   sync.Once
	closed atomic.Bool
}

// DialContext opens a connection to addr from the SSH server, logging in again first when the login dropped.
func (h *Tunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if h.closed.Load() {
		return nil, errClosed
	}
	c, err := h.tunnels.live(ctx, h.shared)
	if err != nil {
		return nil, err
	}
	conn, err := c.DialContext(ctx, network, addr)
	if err == nil || !c.dropped(ctx, err) {
		return conn, err
	}
	c, retryErr := h.tunnels.live(ctx, h.shared)
	if retryErr != nil {
		return nil, err
	}
	return c.DialContext(ctx, network, addr)
}

// Close gives up the claim; the login closes with its last holder. A nil Tunnel closes.
func (h *Tunnel) Close() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		h.closed.Store(true)
		h.tunnels.release(h.shared)
	})
}
