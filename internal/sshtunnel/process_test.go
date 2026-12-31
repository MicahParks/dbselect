package sshtunnel

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/sshtest"
)

func processes(t *testing.T, most int, login ...string) (*sshtest.Server, *Tunnel) {
	t.Helper()
	server := sshtest.NewServer(t)
	server.Run(most, []string{"PATH=/usr/bin:/bin"}, login...)
	host, port := server.Use(t)
	tunnel, err := NewTunnels(slog.New(slog.DiscardHandler)).Acquire(t.Context(), Params{Host: host, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tunnel.Close)
	return server, tunnel
}

func ends(t *testing.T, p *Process) {
	t.Helper()
	select {
	case <-p.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("the process did not end")
	}
}

func TestProcess(t *testing.T) {
	server, tunnel := processes(t, 100, "/bin/sh")

	t.Run("its three streams are its own", func(t *testing.T) {
		p, err := tunnel.Start(t.Context(), "read -r line; echo \"out $line\"; echo \"err $line\" >&2; cat >/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		if _, err := io.WriteString(p.Stdin, "in\n"); err != nil {
			t.Fatal(err)
		}
		if err := p.Stdin.Close(); err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(p.Stdout)
		said, _ := io.ReadAll(p.Stderr)
		if string(out) != "out in\n" || string(said) != "err in\n" {
			t.Errorf("out = %q, err = %q", out, said)
		}
		ends(t, p)
	})

	t.Run("a signal reaches it", func(t *testing.T) {
		p, err := tunnel.Start(t.Context(), "exec sleep 60")
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		p.Signal("INT")
		ends(t, p)
	})

	t.Run("a command beside it", func(t *testing.T) {
		if err := tunnel.beside(t, "exit 0"); err != nil {
			t.Error(err)
		}
		if err := tunnel.beside(t, "exit 3"); err == nil {
			t.Error("a command that failed was told as run")
		}
	})

	t.Run("more than the server opens", func(t *testing.T) {
		_, tunnel := processes(t, 3, "/bin/sh")
		for range 3 {
			p, err := tunnel.Start(t.Context(), "cat")
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
		}
		if _, err := tunnel.Start(t.Context(), "cat"); err == nil || !strings.Contains(err.Error(), "MaxSessions") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a login that drops ends it, and the next logs in again", func(t *testing.T) {
		p, err := tunnel.Start(t.Context(), "cat")
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		logins := server.Logins()
		server.Drop()
		ends(t, p)
		again, err := tunnel.Start(t.Context(), "cat")
		if err != nil {
			t.Fatal(err)
		}
		again.Close()
		if got := server.Logins(); got != logins+1 {
			t.Errorf("logins = %d, want %d", got, logins+1)
		}
	})

	t.Run("a start given up", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if p, err := tunnel.Start(ctx, "cat"); err == nil {
			p.Close()
			t.Error("it started")
		}
	})
}

func (h *Tunnel) beside(t *testing.T, command string) error {
	t.Helper()
	p, err := h.Start(t.Context(), "cat")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	return p.Beside(t.Context(), command)
}

func TestProcessRefused(t *testing.T) {
	server := sshtest.NewServer(t)
	host, port := server.Use(t)
	tunnel, err := NewTunnels(slog.New(slog.DiscardHandler)).Acquire(t.Context(), Params{Host: host, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tunnel.Start(t.Context(), "cat"); err == nil || !strings.Contains(err.Error(), "opened no session") {
		t.Errorf("err = %v", err)
	}
	tunnel.Close()
	if _, err := tunnel.Start(t.Context(), "cat"); err == nil {
		t.Error("a closed tunnel started a process")
	}
}
