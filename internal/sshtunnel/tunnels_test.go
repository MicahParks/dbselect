package sshtunnel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/sshtest"
)

func newTunnels() *Tunnels {
	return NewTunnels(slog.New(slog.DiscardHandler))
}

// echo sends a line through h to an echo server and reads it back.
func echo(t *testing.T, h *Tunnel, addr string) error {
	t.Helper()
	conn, err := h.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	want := "SELECT 1"
	if _, err := conn.Write([]byte(want)); err != nil {
		return err
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if string(got) != want {
		t.Errorf("Read %q through the tunnel, want %q.", got, want)
	}
	return nil
}

func acquire(t *testing.T, tunnels *Tunnels, tgt Target) *Tunnel {
	t.Helper()
	h, err := tunnels.acquire(t.Context(), []Target{tgt})
	if err != nil {
		t.Fatalf("Failed to acquire the tunnel: %v", err)
	}
	t.Cleanup(h.Close)
	return h
}

func TestTunnelsShareOneLoginPerTarget(t *testing.T) {
	server := sshtest.NewServer(t)
	echoAddr := sshtest.NewEchoServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	otherAlias := tgt
	otherAlias.Alias = "another-name"
	otherUser := tgt
	otherUser.User = "someone-else"

	tunnels := newTunnels()
	holders := []*Tunnel{
		acquire(t, tunnels, tgt),
		acquire(t, tunnels, tgt),
		acquire(t, tunnels, otherAlias),
	}
	if got := server.Logins(); got != 1 {
		t.Errorf("Logins = %d for one target under two names, want 1.", got)
	}
	acquire(t, tunnels, otherUser)
	if got := server.Logins(); got != 2 {
		t.Errorf("Logins = %d after another user, want 2.", got)
	}
	for i, h := range holders {
		if err := echo(t, h, echoAddr); err != nil {
			t.Errorf("Holder %d failed to dial through the shared login: %v", i, err)
		}
	}
}

func TestTunnelsLogInOnceForConcurrentHolders(t *testing.T) {
	server := sshtest.NewServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tunnels := newTunnels()

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			h, err := tunnels.acquire(t.Context(), []Target{tgt})
			if err != nil {
				t.Errorf("Failed to acquire the tunnel: %v", err)
				return
			}
			t.Cleanup(h.Close)
		})
	}
	wg.Wait()
	if got := server.Logins(); got != 1 {
		t.Errorf("Logins = %d for eight holders acquiring at once, want 1.", got)
	}
}

func TestTunnelClosesWithItsLastHolder(t *testing.T) {
	server := sshtest.NewServer(t)
	echoAddr := sshtest.NewEchoServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tunnels := newTunnels()

	first, err := tunnels.acquire(t.Context(), []Target{tgt})
	if err != nil {
		t.Fatalf("Failed to acquire the tunnel: %v", err)
	}
	second, err := tunnels.acquire(t.Context(), []Target{tgt})
	if err != nil {
		t.Fatalf("Failed to acquire the tunnel: %v", err)
	}
	login := second.shared.login

	first.Close()
	first.Close()
	if err := echo(t, second, echoAddr); err != nil {
		t.Fatalf("The remaining holder failed to dial after the other closed: %v", err)
	}
	if _, err := first.DialContext(t.Context(), "tcp", echoAddr); err == nil {
		t.Error("Dialed through a closed claim.")
	}

	second.Close()
	if login.alive() {
		t.Error("The login is open after its last holder closed.")
	}
	if n := len(tunnels.open); n != 0 {
		t.Errorf("The registry holds %d logins after every holder closed, want 0.", n)
	}

	third := acquire(t, tunnels, tgt)
	if err := echo(t, third, echoAddr); err != nil {
		t.Fatalf("Failed to dial through a login made after the last one closed: %v", err)
	}
	if got := server.Logins(); got != 2 {
		t.Errorf("Logins = %d, want 2: the first closed with its last holder.", got)
	}
}

func TestTunnelLogsInAgainAfterADrop(t *testing.T) {
	server := sshtest.NewServer(t)
	echoAddr := sshtest.NewEchoServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tunnels := newTunnels()
	h := acquire(t, tunnels, tgt)
	dropped := h.shared.login

	server.Drop()
	deadline := time.Now().Add(5 * time.Second)
	for dropped.alive() {
		if time.Now().After(deadline) {
			t.Fatal("The login did not notice its transport ended.")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := echo(t, h, echoAddr); err != nil {
		t.Fatalf("Failed to dial after the login dropped: %v", err)
	}
	if got := server.Logins(); got != 2 {
		t.Errorf("Logins = %d, want 2: one, then one after the drop.", got)
	}
}

func TestTunnelsHoldNothingAfterAFailedLogin(t *testing.T) {
	server := sshtest.NewServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tgt.AgentSocket = sshtest.NewServer(t).AgentSocket
	tunnels := newTunnels()

	if _, err := tunnels.acquire(t.Context(), []Target{tgt}); err == nil {
		t.Fatal("Acquired a tunnel with a key the server does not authorize.")
	}
	if n := len(tunnels.open); n != 0 {
		t.Errorf("The registry holds %d logins after a failed one, want 0.", n)
	}
}

// TestDialTargetStopsWhenItsContextEnds is a server that accepts and never answers, under a context with no
// deadline: only the context's end can stop the handshake.
func TestDialTargetStopsWhenItsContextEnds(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		<-t.Context().Done()
		conn.Close()
	}()
	server := sshtest.NewServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tgt.Addr = listener.Addr().String()

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		_, err := dialTarget(ctx, tgt, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Error = %v, want the context's.", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("The handshake went on after its context ended.")
	}
}

func TestNilTunnelCloses(t *testing.T) {
	var h *Tunnel
	h.Close()
}
