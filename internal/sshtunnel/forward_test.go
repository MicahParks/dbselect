package sshtunnel

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/sshtest"
)

func TestForward(t *testing.T) {
	server := sshtest.NewServer(t)
	echoAddr := sshtest.NewEchoServer(t)
	tests := map[string]struct {
		// run uses the forward at local and the holder whose login it rides; it reports what went wrong.
		run func(t *testing.T, h *Tunnel, local string, stop func())
	}{
		"carries two connections at once": {
			run: func(t *testing.T, _ *Tunnel, local string, _ func()) {
				a, b := dialLocal(t, local), dialLocal(t, local)
				roundTrip(t, a, "SELECT 1")
				roundTrip(t, b, "SELECT 2")
			},
		},
		"outlives the holder's close": {
			run: func(t *testing.T, h *Tunnel, local string, _ func()) {
				h.Close()
				roundTrip(t, dialLocal(t, local), "after close")
			},
		},
		"stop closes its connections and its port": {
			run: func(t *testing.T, _ *Tunnel, local string, stop func()) {
				c := dialLocal(t, local)
				roundTrip(t, c, "before stop")
				stop()
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, err := c.Read(make([]byte, 1)); err == nil {
					t.Error("Read a connection the stop should have closed.")
				}
				if c, err := net.DialTimeout("tcp", local, time.Second); err == nil {
					_ = c.Close()
					t.Error("Dialed the forward's port after its stop.")
				}
			},
		},
		"listens on loopback alone": {
			run: func(t *testing.T, _ *Tunnel, local string, _ func()) {
				if !strings.HasPrefix(local, "127.0.0.1:") {
					t.Errorf("Forward listens on %s, want 127.0.0.1.", local)
				}
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tunnels := newTunnels()
			h := acquire(t, tunnels, target(server, server.WriteKnownHosts(t)))
			local, stop, err := h.Forward(t.Context(), echoAddr)
			if err != nil {
				t.Fatalf("Failed to forward: %v", err)
			}
			t.Cleanup(stop)
			tc.run(t, h, local, stop)
		})
	}
}

func TestForwardReleasesItsClaim(t *testing.T) {
	server := sshtest.NewServer(t)
	tunnels := newTunnels()
	h, err := tunnels.acquire(t.Context(), []Target{target(server, server.WriteKnownHosts(t))})
	if err != nil {
		t.Fatalf("Failed to acquire the tunnel: %v", err)
	}
	_, stop, err := h.Forward(t.Context(), sshtest.NewEchoServer(t))
	if err != nil {
		t.Fatalf("Failed to forward: %v", err)
	}
	h.Close()
	if got := len(tunnels.open); got != 1 {
		t.Errorf("%d logins open while the forward runs, want 1.", got)
	}
	stop()
	if got := len(tunnels.open); got != 0 {
		t.Errorf("%d logins open after the forward's stop and the holder's close, want 0.", got)
	}
	if _, _, err := h.Forward(t.Context(), "127.0.0.1:1"); err == nil {
		t.Error("Forwarded through a closed tunnel.")
	}
}

func dialLocal(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("Failed to dial the forward: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func roundTrip(t *testing.T, c net.Conn, want string) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(want)); err != nil {
		t.Fatalf("Failed to write through the forward: %v", err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("Failed to read through the forward: %v", err)
	}
	if string(got) != want {
		t.Errorf("Read %q through the forward, want %q.", got, want)
	}
}
