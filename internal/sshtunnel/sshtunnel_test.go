package sshtunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/MicahParks/dbselect/internal/sshtest"
)

// target builds tunnel parameters pointing at a test SSH server.
func target(server *sshtest.Server, knownHosts string) Target {
	return Target{
		Alias:           "test-bastion",
		Addr:            server.Addr,
		User:            "tester",
		AgentSocket:     server.AgentSocket,
		KnownHostsFiles: []string{knownHosts},
	}
}

func TestDialTargetCarriesTraffic(t *testing.T) {
	server := sshtest.NewServer(t)

	client, err := dialTarget(t.Context(), target(server, server.WriteKnownHosts(t)), nil)
	if err != nil {
		t.Fatalf("Failed to open the tunnel: %v", err)
	}
	defer client.Close()

	conn, err := client.DialContext(t.Context(), "tcp", sshtest.NewEchoServer(t))
	if err != nil {
		t.Fatalf("Failed to dial through the tunnel: %v", err)
	}
	defer conn.Close()

	want := "SELECT 1"
	if _, err := conn.Write([]byte(want)); err != nil {
		t.Fatalf("Failed to write through the tunnel: %v", err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("Failed to read through the tunnel: %v", err)
	}
	if string(got) != want {
		t.Errorf("Read %q through the tunnel, want %q.", got, want)
	}
}

// TestTunneledConnSupportsDeadlines covers the reason connections are bridged
// through a pipe: an SSH channel rejects SetDeadline, and pgx cancels
// in-flight queries by setting one.
func TestTunneledConnSupportsDeadlines(t *testing.T) {
	server := sshtest.NewServer(t)

	client, err := dialTarget(t.Context(), target(server, server.WriteKnownHosts(t)), nil)
	if err != nil {
		t.Fatalf("Failed to open the tunnel: %v", err)
	}
	defer client.Close()

	// A listener that accepts and then says nothing, so the read below can
	// only end by way of the deadline.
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

	conn, err := client.DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("Failed to dial through the tunnel: %v", err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatalf("SetDeadline was rejected by the tunneled connection: %v", err)
	}
	start := time.Now()
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read error = %v, want a deadline exceeded error.", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Read took %v to hit a 100ms deadline.", elapsed)
	}
}

func TestDialTargetRejectsUnknownHostKey(t *testing.T) {
	server := sshtest.NewServer(t)
	// known_hosts records a different server's key for a different address.
	knownHosts := sshtest.WriteKnownHosts(t, "127.0.0.1:1", sshtest.NewSigner(t).PublicKey())

	_, err := dialTarget(t.Context(), target(server, knownHosts), nil)
	var hostKeyErr *HostKeyError
	if !errors.As(err, &hostKeyErr) {
		t.Fatalf("Error = %v, want a HostKeyError.", err)
	}
	if hostKeyErr.Mismatch {
		t.Error("Mismatch = true, want false for a host that is not recorded at all.")
	}
	if want := ssh.FingerprintSHA256(server.HostKey); hostKeyErr.Fingerprint != want {
		t.Errorf("Fingerprint = %q, want %q.", hostKeyErr.Fingerprint, want)
	}
	if !strings.Contains(err.Error(), "ssh-keyscan") {
		t.Errorf("Error = %q, want it to say how to record the key.", err)
	}
}

func TestDialTargetReportsChangedHostKey(t *testing.T) {
	server := sshtest.NewServer(t)
	// The address is recorded, but with a different key of the same type.
	knownHosts := sshtest.WriteKnownHosts(t, server.Addr, sshtest.NewSigner(t).PublicKey())

	_, err := dialTarget(t.Context(), target(server, knownHosts), nil)
	var hostKeyErr *HostKeyError
	if !errors.As(err, &hostKeyErr) {
		t.Fatalf("Error = %v, want a HostKeyError.", err)
	}
	if !hostKeyErr.Mismatch {
		t.Error("Mismatch = false, want true for a recorded host presenting a different key.")
	}
	if !strings.Contains(err.Error(), "has changed") {
		t.Errorf("Error = %q, want it to report a changed key.", err)
	}
}

func TestDialTargetWithoutAnAgent(t *testing.T) {
	server := sshtest.NewServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tgt.AgentSocket = ""

	if _, err := dialTarget(t.Context(), tgt, nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Error = %v, want ErrNoKey.", err)
	}
}

func TestDialTargetRejectsUnauthorizedKey(t *testing.T) {
	server := sshtest.NewServer(t)
	// An agent holding a key the server does not accept.
	tgt := target(server, server.WriteKnownHosts(t))
	tgt.AgentSocket = sshtest.NewServer(t).AgentSocket

	if _, err := dialTarget(t.Context(), tgt, nil); err == nil {
		t.Fatal("Opened a tunnel with a key the server does not authorize.")
	}
}

func TestLoginCloseIsIdempotent(t *testing.T) {
	server := sshtest.NewServer(t)
	client, err := dialTarget(t.Context(), target(server, server.WriteKnownHosts(t)), nil)
	if err != nil {
		t.Fatalf("Failed to open the tunnel: %v", err)
	}
	client.Close()
	client.Close()

	if _, err := client.DialContext(context.Background(), "tcp", "127.0.0.1:1"); err == nil {
		t.Fatal("Dialed through a closed tunnel.")
	}
}
