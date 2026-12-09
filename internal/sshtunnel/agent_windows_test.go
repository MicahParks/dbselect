package sshtunnel

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
	"golang.org/x/crypto/ssh/agent"
)

func TestAgentOnAPipe(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("Failed to make a key: %v", err)
	}
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatalf("Failed to add the key: %v", err)
	}
	name := fmt.Sprintf(`\\.\pipe\dbselect-test-%s`, rand.Text())
	listener, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatalf("Failed to listen on %s: %v", name, err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				continue
			}
			go func() {
				defer conn.Close()
				_ = agent.ServeAgent(keyring, conn)
			}()
		}
	}()

	tests := map[string]struct {
		socket string
	}{
		"backslashes":     {socket: name},
		"forward slashes": {socket: strings.ReplaceAll(name, `\`, "/")},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, conn, err := agentKeys(tc.socket)
			if err != nil {
				t.Fatalf("Failed to reach the agent: %v", err)
			}
			if err := conn.Close(); err != nil {
				t.Errorf("Failed to close the agent: %v", err)
			}
		})
	}
}

func TestDefaultAgentIsThePipe(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	if got := agentSocket(""); got != `\\.\pipe\openssh-ssh-agent` {
		t.Errorf("Socket = %q, want OpenSSH's pipe.", got)
	}
}
