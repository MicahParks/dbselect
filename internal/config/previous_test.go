package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

// TestPreviousURLs keeps entries by URL: no secret is in the copy, an entry that held none is as it was, and the whole
// copy opens.
func TestPreviousURLs(t *testing.T) {
	tests := map[string]struct {
		engine, url string
		want        string
		asks        bool
	}{
		"a password":                     {url: "postgres://u:hunter@h/d", want: "postgres://u@h/d", asks: true},
		"a password ended by a #":        {url: "postgres://u:12#hunter@h/d", want: "postgres:", asks: true},
		"a password ended by a ?":        {engine: "mysql", url: "mysql://u:12?hunter@h/d", want: "mysql:", asks: true},
		"a password ended by a /":        {url: "mongodb://u:12/hunter@h/d", want: "mongodb:", asks: true},
		"a password with an @ and a #":   {url: "redis://u:a@12#hunter@h", want: "redis:", asks: true},
		"an old key's password":          {url: "mongodb://u@h/d?sslClientCertificateKeyPassword=hunter", want: "mongodb://u@h/d", asks: true},
		"a key and value":                {url: "host=h user=me@server password=hunter", want: "host=h user=me@server", asks: true},
		"a key in another case":          {url: "host=h PASSWORD=hunter", want: "postgres:", asks: true},
		"a JDBC URL":                     {url: "jdbc:postgresql://h/d?user=u&password=hunter", want: "postgres:", asks: true},
		"a JDBC URL with a login":        {engine: "oracle", url: "jdbc:oracle:thin:u/hunter@h:1521/s", want: "postgres:", asks: true},
		"another client's":               {engine: "sqlserver", url: "Server=h;User Id=u;Pwd=hunter;", want: "postgres:", asks: true},
		"a driver's own":                 {engine: "mysql", url: "u:hunter@tcp(h:3306)/d?tls=true", want: "postgres:", asks: true},
		"a space before":                 {engine: "sqlserver", url: " sqlserver://u:hunter@h/d", want: "postgres:", asks: true},
		"a server's, on SQLite":          {engine: "sqlite", url: "mysql://u:hunter@h/d", want: "mysql://u@h/d"},
		"a file with a space":            {engine: "sqlite", url: "/data/my file.db"},
		"a file with an at sign":         {url: "sqlite:/data/a@b.db"},
		"a JDBC URL without a password":  {engine: "mysql", url: "jdbc:mysql://h:3306/d"},
		"a letter written as itself":     {url: "postgres://u@h/é"},
		"a user's at sign":               {url: "postgres://h:5432/d?user=me@server&options=-c a=b"},
		"a password's file":              {url: "host = h passfile=/home/u/.pgpass"},
		"an empty password":              {url: "firebird://u:@h/d"},
		"a scheme in capitals":           {engine: "mongodb", url: "MONGODB://h1:1,h2:2/d"},
		"an at sign in a file's own URL": {url: "firebird://u:hunter@h:3050//data/a@b.fdb", want: "firebird://u@h:3050//data/a@b.fdb", asks: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			entry, err := json.Marshal(map[string]any{"version": "1.2.0", "connections": []Connection{{Name: "c", Engine: tt.engine, URL: tt.url}}})
			if err != nil {
				t.Fatal(err)
			}
			path := writeConfig(t, string(entry))
			store, err := Open(path, "1.3.0")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Stamp(); err != nil {
				t.Fatal(err)
			}
			kept := readFile(t, previousPaths(path)[0])
			if strings.Contains(kept, "hunter") {
				t.Errorf("the copy holds the secret:\n%s", kept)
			}
			before, err := Open(previousPaths(path)[0], "1.2.0")
			if err != nil {
				t.Fatalf("the copy does not open: %v\n%s", err, kept)
			}
			want := Connection{Name: "c", Engine: tt.engine, URL: cmp.Or(tt.want, tt.url)}
			if tt.asks {
				want.PasswordStore = PasswordStoreKeyring
			}
			if got := before.Config().Connections[0]; !reflect.DeepEqual(got, want) {
				t.Errorf("the copy has %+v, want %+v", got, want)
			}
		})
	}
}

// TestPreviousNameTaken has what dbSelect can't replace where the copy goes: it must not keep the customer from saving.
func TestPreviousNameTaken(t *testing.T) {
	path := writeConfig(t, `{"version": "1.2.0", "poolSize": 3}`)
	first := previousPaths(path)[0]
	if err := os.MkdirAll(filepath.Join(first, "mine"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(func(c *Config) error { c.PoolSize = 7; return nil }); err != nil {
		t.Fatalf("nothing can be saved: %v", err)
	}
	second := previousPaths(path)[1]
	if got := readFile(t, second); !strings.Contains(got, `"poolSize": 3`) {
		t.Errorf("the copy:\n%s", got)
	}
	if _, err := Open(path, "1.2.0"); err == nil || !strings.Contains(err.Error(), "put "+second+" in the file's place") {
		t.Errorf("the earlier version's refusal = %v, want the copy named", err)
	}
}

// TestEarlierSecretInURL opens what 1.2.0 wrote of a URL whose secret it did not know: the rest of the URL's secrets went
// to the keyring, whole, and this one stayed in the file too.
func TestEarlierSecretInURL(t *testing.T) {
	const whole = "mongodb://u:hunter-1@h/d?sslClientCertificateKeyPassword=hunter-2&w=1"
	path := writeConfig(t, `{"version": "1.2.0", "connections": [
		{"name": "kept", "url": "mongodb://u@h/d?sslClientCertificateKeyPassword=hunter-2&w=1", "passwordStore": "keyring"},
		{"name": "printed", "url": "mongodb://u@h/d?sslClientCertificateKeyPassword=hunter-2&w=1", "passwordCommand": ["pass", "x"]},
		{"name": "file", "url": "`+whole+`"}]}`)
	store, err := Open(path, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	secrets := keyring(t)
	if err := secrets.Set(t.Context(), "kept", whole); err != nil {
		t.Fatal(err)
	}
	conn, _ := store.Config().Connection("kept")
	if got, err := conn.Resolved(t.Context(), secrets); err != nil || got.URL != whole {
		t.Errorf("the connection opens %q, %v", got.URL, err)
	}
	if err := store.Stamp(); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); strings.Count(got, "hunter") != 2 || !strings.Contains(got, whole) {
		t.Errorf("a secret the keyring or a command has is in the file still:\n%s", got)
	}
	if got := readFile(t, previousPaths(path)[0]); strings.Contains(got, "hunter") {
		t.Errorf("the copy holds a secret:\n%s", got)
	}
}

// TestEarlierURLKept opens a URL by the keyring's copy of it where the file's is as an earlier version cut it.
func TestEarlierURLKept(t *testing.T) {
	tests := map[string]struct{ whole, kept, stamped string }{
		"another separator beside a secret": {
			whole:   "mongodb://u:hunter-1@h/d?ssl=true;w=1&tlsCertificateKeyFilePassword=hunter-2",
			kept:    "mongodb://u@h/d",
			stamped: "mongodb://u@h/d",
		},
		"a secret after one, beside another": {
			whole:   "mongodb://u:hunter-1@h/d?w=1;tlsCertificateKeyFilePassword=hunter-2&authMechanismProperties=hunter-3&sslClientCertificateKeyPassword=hunter-4",
			kept:    "mongodb://u@h/d?sslClientCertificateKeyPassword=hunter-4",
			stamped: "mongodb://u@h/d",
		},
		"a secret after one": {
			whole:   "mongodb://u:hunter-1@h/d?w=1;tlsCertificateKeyFilePassword=hunter-2",
			kept:    "mongodb://u@h/d?w=1;tlsCertificateKeyFilePassword=hunter-2",
			stamped: "mongodb://u@h/d?w=1",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, `{"version": "1.2.0", "connections": [{"name": "c", "url": "`+tt.kept+`", "passwordStore": "keyring"}]}`)
			store, err := Open(path, "1.3.0")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Stamp(); err != nil {
				t.Fatal(err)
			}
			conn, _ := store.Config().Connection("c")
			if conn.URL != tt.stamped {
				t.Errorf("the file holds %q", conn.URL)
			}
			secrets := keyring(t)
			if err := secrets.Set(t.Context(), "c", tt.whole); err != nil {
				t.Fatal(err)
			}
			if got, err := conn.Resolved(t.Context(), secrets); err != nil || got.URL != tt.whole {
				t.Errorf("the connection opens %q, %v", got.URL, err)
			}
			if err := secrets.Set(t.Context(), "c", strings.Replace(tt.whole, "@h/", "@other/", 1)); err != nil {
				t.Fatal(err)
			}
			if got, err := conn.Resolved(t.Context(), secrets); err == nil {
				t.Errorf("another server's URL opens %q", got.URL)
			}
		})
	}
}
