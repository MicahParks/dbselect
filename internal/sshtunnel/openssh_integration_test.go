package sshtunnel_test

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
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

// TestOpenSSHFile opens a SQLite file on ssh-target, behind the jump host, by its own sqlite3, as users whose login
// shells are Alpine's, fish, and tcsh.
func TestOpenSSHFile(t *testing.T) {
	dir := os.Getenv(sshEnv)
	if dir == "" {
		t.Skipf("%s is not set", sshEnv)
	}
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	known, err := os.ReadFile(filepath.Join(dir, "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), known, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")

	const file = `it's $(touch ran) "a" ;touch ran; & %41 \0101 !!.db`
	for _, user := range []string{"dbselect", "dbfish", "dbtcsh"} {
		t.Run(user, func(t *testing.T) {
			tunnels := sshtunnel.NewTunnels(slog.New(slog.DiscardHandler))
			route := sshtunnel.Params{Host: "ssh-target", User: user, Jump: []string{"dbselect@localhost:2231"}, Key: &sshtunnel.Key{Path: filepath.Join(dir, "id_rsa")}}
			tunnel, err := tunnels.Acquire(t.Context(), route)
			if err != nil {
				t.Fatal(err)
			}
			defer tunnel.Close()
			there := func(command, input string) string {
				t.Helper()
				p, err := tunnel.Start(t.Context(), command)
				if err != nil {
					t.Fatal(err)
				}
				defer p.Close()
				_, _ = p.Stdin.Write([]byte(input))
				_ = p.Stdin.Close()
				out, _ := io.ReadAll(p.Stdout)
				said, _ := io.ReadAll(p.Stderr)
				return string(out) + string(said)
			}
			if said := there(`exec /bin/sh -c 'cd; rm -f *.db* ran; IFS= read -r f; exec sqlite3 "./$f" "PRAGMA journal_mode = WAL; CREATE TABLE t (v); INSERT INTO t VALUES (1)"'`, file+"\n"); said != "wal\n" {
				t.Fatalf("the file was not made: %s", said)
			}

			opened, err := sqlite.Driver{Tunnels: tunnels}.Open(t.Context(), engine.Params{File: "~/" + file, SSH: &route})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			count := func() uint64 {
				t.Helper()
				n, err := opened.Count(t.Context(), "main", "t", nil, "")
				if err != nil {
					t.Fatal(err)
				}
				return n
			}
			execute := func(console engine.Console, sql string) string {
				t.Helper()
				failed := ""
				if err := console.Execute(t.Context(), engine.ExecParams{QueryID: sql, SQL: sql, MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
					failed += e.GetFailed().GetError().GetMessage()
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return failed
			}
			console, err := opened.Console(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			if failed := execute(console, "INSERT INTO t VALUES ('é')"); failed != "" || count() != 2 {
				t.Errorf("a write: %q, %d rows", failed, count())
			}

			const forever = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT COUNT(*) FROM n"
			go func() {
				for !opened.Cancel(forever) {
					time.Sleep(50 * time.Millisecond)
				}
			}()
			if failed := execute(console, forever); failed != "the statement was cancelled" {
				t.Errorf("a cancel: %q", failed)
			}
			if left := there("ps -o user,args | grep '^"+user+".*sqlite3 .*mode=rw' | grep -vc grep", ""); left != "1\n" {
				t.Errorf("sqlite3 left running after the cancel, beside the pool's own: %s", left)
			}

			if failed := execute(console, "BEGIN") + execute(console, "INSERT INTO t VALUES ('lost')"); failed != "" {
				t.Fatal(failed)
			}
			// A session's command is the child of its login's sshd.
			there("exec /bin/sh -c 'kill -9 $PPID'", "")
			if failed := execute(console, "INSERT INTO t VALUES ('alone')"); !strings.Contains(failed, "rolled back") {
				t.Errorf("a write after the login dropped: %q", failed)
			}
			if n := count(); n != 2 {
				t.Errorf("%d rows after the login dropped", n)
			}
			if said := there("exec /bin/sh -c 'cd; ls | grep -c ran$; rm -f *.db*'", ""); said != "0\n" {
				t.Errorf("a path ran a command: %s", said)
			}
		})
	}
}
