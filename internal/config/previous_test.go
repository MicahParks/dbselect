package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// earlierFile holds a secret in each place a config file keeps one, each secret beginning "hunter", and keys in the
// cases a hand may write.
const earlierFile = `{
  "version": "1.2.0",
  "mcpEnabled": true,
  "mcpToken": "hunter-token-0123456789-0123456789",
  "poolSize": 3,
  "connections": [
    {"name": "fields", "host": "h", "database": "d", "username": "u", "password": "hunter-1", "mcp": "readOnly",
     "mcpLogin": {"username": "ai", "password": "hunter-2"}},
    {"name": "by hand", "Host": "h", "Database": "d", "Username": "u", "Password": "hunter-3"},
    {"name": "url", "url": "postgres://u:hunter-4@h/d?sslmode=disable"},
    {"name": "parameter", "url": "postgres://u@h/d?password=hunter-5"},
    {"name": "unreadable", "url": "mysql://u:hunter-6%zz@h/d"},
    {"name": "key", "host": "h", "database": "d", "username": "u", "passwordStore": "keyring",
     "ssh": {"host": "127.0.0.1", "user": "s", "keyFile": {"path": "/k", "passphrase": "hunter-7"}}},
    {"name": "ssh password", "host": "h", "database": "d", "username": "u", "passwordCommand": ["pass", "x"],
     "ssh": {"host": "127.0.0.1", "user": "s", "password": {"password": "hunter-8"}}},
    {"name": "token", "engine": "trino", "host": "h", "jwt": true, "password": "hunter-9", "tlsMode": "require"},
    {"name": "none", "engine": "sqlite", "file": "/data/x<&>.db"}
  ],
  "savedQueries": [{"id": "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "name": "password", "connection": "url", "sql": "SELECT 'password' < 1"}]
}`

func TestPreviousIsKept(t *testing.T) {
	path := writeConfig(t, earlierFile)
	previous := filepath.Join(filepath.Dir(path), "config.previous.json")
	store, err := Open(path, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(previous); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading the file alone kept a copy: %v", err)
	}
	if err := store.Stamp(); err != nil {
		t.Fatal(err)
	}
	kept := readFile(t, previous)
	if strings.Contains(kept, "hunter") {
		t.Fatalf("the copy holds a secret:\n%s", kept)
	}
	if info, err := os.Stat(previous); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the copy's mode: %v, %v", info.Mode(), err)
	}

	before, err := Open(previous, "1.2.0")
	if err != nil {
		t.Fatalf("the earlier version does not open the copy: %v\n%s", err, kept)
	}
	got, want := before.Config(), store.Config()
	if got.Version != "1.2.0" || got.PoolSize != 3 || !got.MCPEnabled || len(got.SavedQueries) != 1 || got.SavedQueries[0] != want.SavedQueries[0] {
		t.Errorf("the copy's config = %+v", got)
	}
	if len(got.Connections) != len(want.Connections) {
		t.Fatalf("the copy has %d connections of %d", len(got.Connections), len(want.Connections))
	}
	for i, c := range got.Connections {
		was := want.Connections[i]
		if c.Name != was.Name || c.Host != was.Host || c.File != was.File || c.EngineOf() != was.EngineOf() {
			t.Errorf("the copy has %+v for %+v", c, was)
		}
		if was.inFile() != (c.PasswordStore == PasswordStoreKeyring) && was.PasswordStore == "" {
			t.Errorf("%s: the copy does not say that its password is asked for: %+v", c.Name, c)
		}
	}

	_, err = Open(path, "1.2.0")
	if err == nil || !strings.Contains(err.Error(), "put "+previous+" in the file's place") {
		t.Errorf("the earlier version's refusal = %v, want the copy named", err)
	}
	if _, err = Open(path, "1.1.0"); err == nil || strings.Contains(err.Error(), previous) {
		t.Errorf("a version that cannot open the copy either is told = %v", err)
	}

	if _, err := store.Update(func(c *Config) error { c.PoolSize = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	if again := readFile(t, previous); again != kept {
		t.Errorf("a save of this version's replaced the copy:\n%s", again)
	}
}

func TestPreviousIsKeptBesideALinksFile(t *testing.T) {
	path := writeConfig(t, `{"version": "1.2.0", "poolSize": 3}`)
	link := filepath.Join(t.TempDir(), "config.json")
	if err := os.Symlink(path, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	store, err := Open(link, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Stamp(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(filepath.Dir(path), "config.previous.json")); !strings.Contains(got, `"poolSize": 3`) {
		t.Errorf("the copy:\n%s", got)
	}
}
