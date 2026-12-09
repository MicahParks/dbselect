//go:build !windows

package sshtunnel

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/hostcmd"
	"github.com/MicahParks/dbselect/internal/sshtest"
)

// TestSandbox runs inside the Flatpak, with DBSELECT_TEST_FLATPAK set: a ProxyCommand runs on the sandbox's host.
func TestSandbox(t *testing.T) {
	if os.Getenv("DBSELECT_TEST_FLATPAK") == "" {
		t.Skip("DBSELECT_TEST_FLATPAK is unset: run the test inside the Flatpak")
	}
	host := hostcmd.Detect()
	if !host.Sandboxed() {
		t.Fatal("DBSELECT_TEST_FLATPAK is set outside a Flatpak sandbox.")
	}
	dir, err := os.MkdirTemp(host.TempDir(), "sshtunnel-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	exe := filepath.Join(dir, "proxy")
	if err := copyExecutable(exe); err != nil {
		t.Fatal(err)
	}
	onHost := filepath.Join(dir, "on-host")
	script := "#!/bin/sh\n[ -e /.flatpak-info ] && { echo 'ran in the sandbox' >&2; exit 9; }\nexec \"$@\"\n"
	if err := os.WriteFile(onHost, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		run func(t *testing.T)
	}{
		"a login through the host's ProxyCommand, which closing it ends": {
			run: func(t *testing.T) {
				server := sshtest.NewServer(t)
				tgt := target(server, server.WriteKnownHosts(t))
				addr, port, err := net.SplitHostPort(server.Addr)
				if err != nil {
					t.Fatal(err)
				}
				tgt.ProxyCommand = []string{onHost, exe, "nc", addr, port}
				c, err := dialTarget(t.Context(), tgt, nil)
				if err != nil {
					t.Fatalf("Failed to sign in through the host's proxy command: %v", err)
				}
				conn, err := c.DialContext(t.Context(), "tcp", sshtest.NewEchoServer(t))
				if err != nil {
					t.Fatalf("Failed to dial through the login: %v", err)
				}
				if _, err := conn.Write([]byte("ping")); err != nil {
					t.Fatal(err)
				}
				got := make([]byte, 4)
				if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
					t.Errorf("The tunnel carried %q (%v), want ping.", got, err)
				}
				line := strings.Join([]string{exe, "nc", addr, port}, " ") + " "
				if !hostRuns(t, host, line) {
					t.Fatal("The host runs no proxy command for the login.")
				}
				conn.Close()
				c.Close()
				_ = c.ssh.Wait()
				for deadline := time.Now().Add(5 * time.Second); hostRuns(t, host, line); time.Sleep(100 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("The host still runs the proxy command after the login closed.")
					}
				}
			},
		},
		"a failed ProxyCommand reports what it wrote, named as the customer wrote it": {
			run: func(t *testing.T) {
				server := sshtest.NewServer(t)
				tgt := target(server, server.WriteKnownHosts(t))
				tgt.ProxyCommand = []string{onHost, exe, "fail"}
				_, err := dialTarget(t.Context(), tgt, nil)
				if !errors.Is(err, ErrProxyCommand) || !strings.Contains(err.Error(), onHost+": the bastion refused the session") {
					t.Errorf("Error = %v, want ErrProxyCommand with the command's standard error.", err)
				}
			},
		},
		"a ProxyCommand the host does not have": {
			run: func(t *testing.T) {
				server := sshtest.NewServer(t)
				tgt := target(server, server.WriteKnownHosts(t))
				tgt.ProxyCommand = []string{"dbselect-no-such-proxy-command"}
				if _, err := dialTarget(t.Context(), tgt, nil); !errors.Is(err, ErrProxyCommand) || !errors.Is(err, exec.ErrNotFound) {
					t.Errorf("Error = %v, want ErrProxyCommand and exec.ErrNotFound.", err)
				}
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, tc.run)
	}
}

// copyExecutable copies the test binary to path, where the host can run it as a proxy command.
func copyExecutable(path string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o755)
}

// hostRuns reports a process on the host whose command line, its arguments each followed by a space, is line.
func hostRuns(t *testing.T, host hostcmd.Host, line string) bool {
	t.Helper()
	cmd, err := host.Command(t.Context(), "sh", []string{"-c", `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline" 2>/dev/null; echo; done`}, hostcmd.Env{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	return slices.Contains(strings.Split(string(out), "\n"), line)
}
