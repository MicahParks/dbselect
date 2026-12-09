package sshtunnel_test

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
	"github.com/MicahParks/dbselect/internal/sshtest"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const sshEnv = "DBSELECT_TEST_SSH"

// TestOpenSSH opens PostgreSQL 19 through OpenSSH's sshd behind an OpenSSH jump host, the compose ssh-target behind
// ssh-bastion, neither of which this machine reaches but through the other: by the form's jump host signed in by
// each key file and by a password, by an alias's ProxyJump, and by an alias's ProxyCommand, the host's ssh -W, both
// signed in by an agent. The alias is the test's own ssh_config, which ssh reads too, in a home of its own.
func TestOpenSSH(t *testing.T) {
	dir := os.Getenv(sshEnv)
	if dir == "" {
		t.Skipf("%s is not set", sshEnv)
	}
	client, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatalf("OpenSSH's client is not installed: %v", err)
	}
	pem, err := os.ReadFile(filepath.Join(dir, "id_rsa"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParseRawPrivateKey(pem)
	if err != nil {
		t.Fatal(err)
	}
	agentSocket := sshtest.ServeAgent(t, key)

	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".ssh", "config")
	lines := fmt.Sprintf(`Host bastion
  HostName localhost
  Port 2231
  IdentityFile %[1]s
Host behind-proxyjump
  HostName ssh-target
  ProxyJump bastion
Host behind-proxycommand
  HostName ssh-target
  ProxyCommand %[2]s -F %[3]s -W %%h:%%p bastion
Host *
  User dbselect
  UserKnownHostsFile %[4]s
  IdentityAgent %[5]s
  BatchMode yes
`, filepath.Join(dir, "id_rsa"), client, config, filepath.Join(dir, "known_hosts"), agentSocket)
	if err := os.WriteFile(config, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")

	jump := []string{"dbselect@localhost:2231"}
	tests := map[string]sshtunnel.Params{
		"the form's jump host, an RSA key in PEM": {
			Host: "ssh-target", User: "dbselect", Jump: jump,
			Key: &sshtunnel.Key{Path: filepath.Join(dir, "id_rsa")},
		},
		"the form's jump host, an encrypted RSA key in PEM": {
			Host: "ssh-target", User: "dbselect", Jump: jump,
			Key: &sshtunnel.Key{Path: filepath.Join(dir, "id_rsa_encrypted"), Passphrase: "dbselect"},
		},
		"the form's jump host, an encrypted OpenSSH key": {
			Host: "ssh-target", User: "dbselect", Jump: jump,
			Key: &sshtunnel.Key{Path: filepath.Join(dir, "id_ed25519"), Passphrase: "dbselect"},
		},
		"the form's jump host, a password at both": {
			Host: "ssh-target", User: "dbpassword", Jump: []string{"dbpassword@localhost:2231"},
			Password: &sshtunnel.Password{Secret: "dbselect"},
		},
		"an alias's ProxyJump, the agent":                  {Host: "behind-proxyjump"},
		"an alias's ProxyCommand, ssh -W %h:%p, the agent": {Host: "behind-proxycommand"},
	}
	for name, route := range tests {
		t.Run(name, func(t *testing.T) {
			tunnels := sshtunnel.NewTunnels(slog.New(slog.DiscardHandler))
			opened, err := postgres.Driver{Tunnels: tunnels}.Open(t.Context(), engine.Params{
				Engine:         dbselectv1.Engine_ENGINE_POSTGRESQL,
				Host:           "postgres",
				Port:           5432,
				Database:       "dbselect",
				Username:       "dbselect",
				Password:       "dbselect",
				TLSMode:        "disable",
				PoolSize:       1,
				ConnectTimeout: 30 * time.Second,
				SSH:            &route,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			schemas, err := opened.Catalog(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(schemas, func(s *dbselectv1.Schema) bool { return s.GetName() == "public" }) {
				t.Errorf("the catalog holds no public schema: %v", schemas)
			}
		})
	}
}
