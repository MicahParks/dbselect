package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/secret"
)

// unrun is a password command that fails if anything runs it.
var unrun = []string{"dbselect-test-no-such-program"}

// printing is a password command that prints lines, each ended.
func printing(lines ...string) []string {
	return []string{"printf", `%s\n`, strings.Join(lines, "\n")}
}

// keyring stands in for the machine's keyring: a file of the test's own.
func keyring(t *testing.T) secret.Store {
	t.Helper()
	return secret.File(filepath.Join(t.TempDir(), "keyring.json"))
}

func TestStashed(t *testing.T) {
	const url = "postgres://admin:hunter3@db.example.com/prod?sslmode=require&password=hunter4"
	tests := map[string]struct {
		conn      Connection
		wantEntry Connection
		wantPuts  map[string]string
	}{
		"a password leaves its field": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", Password: "hunter2", PasswordStore: PasswordStoreKeyring},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring},
			wantPuts:  map[string]string{"a": "hunter2"},
		},
		"a url is kept whole, and the entry keeps it without its passwords": {
			conn:      Connection{Name: "a", URL: url, PasswordStore: PasswordStoreKeyring},
			wantEntry: Connection{Name: "a", URL: "postgres://admin@db.example.com/prod?sslmode=require", PasswordStore: PasswordStoreKeyring},
			wantPuts:  map[string]string{"a": url},
		},
		"an entry bound for the file is the file's": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", Password: "hunter2"},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u", Password: "hunter2"},
		},
		"no password is nothing to keep": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u"},
		},
		"a url with no password is nothing to keep": {
			conn:      Connection{Name: "a", URL: "postgres://admin@db.example.com/prod", PasswordStore: PasswordStoreKeyring},
			wantEntry: Connection{Name: "a", URL: "postgres://admin@db.example.com/prod"},
		},
		"a file has no password": {
			conn:      Connection{Name: "a", Engine: "sqlite", File: "/data/app.db", PasswordStore: PasswordStoreKeyring},
			wantEntry: Connection{Name: "a", Engine: "sqlite", File: "/data/app.db"},
		},
		"a password command is the file's": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", PasswordCommand: unrun},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u", PasswordCommand: unrun},
		},
		"an AI login's password is kept under a name of its own": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", Password: "hunter2", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "ai", Password: "hunter5", PasswordStore: PasswordStoreKeyring}},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}},
			wantPuts:  map[string]string{"a": "hunter2", secret.AILogin("a"): "hunter5"},
		},
		"an AI login bound for the keyring beside an entry bound for the file": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", Password: "hunter2", MCPLogin: &Login{Username: "ai", Password: "hunter5", PasswordStore: PasswordStoreKeyring}},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u", Password: "hunter2", MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}},
			wantPuts:  map[string]string{secret.AILogin("a"): "hunter5"},
		},
		"an AI login with no password is nothing to keep": {
			conn:      Connection{Name: "a", Host: "h", Username: "u", MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}},
			wantEntry: Connection{Name: "a", Host: "h", Username: "u", MCPLogin: &Login{Username: "ai"}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			entry, puts, err := tt.conn.Stashed()
			if err != nil {
				t.Fatal(err)
			}
			if len(puts) == 0 {
				puts = nil
			}
			if !reflect.DeepEqual(entry, tt.wantEntry) || !reflect.DeepEqual(puts, tt.wantPuts) {
				t.Fatalf("Stashed = %+v, %q, want %+v, %q", entry, puts, tt.wantEntry, tt.wantPuts)
			}
			if entry.PasswordStore != "" && entry.inFile() {
				t.Errorf("the entry still carries its secret: %+v", entry)
			}
		})
	}
}

func TestResolved(t *testing.T) {
	const url = "postgres://admin:hunter3@db.example.com/prod"
	secrets := keyring(t)
	for name, value := range map[string]string{"fields": "hunter2", "url": url, "moved": "postgres://admin:hunter3@elsewhere/prod"} {
		if err := secrets.Set(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	tests := map[string]struct {
		conn    Connection
		want    Connection
		wantErr string
		wantIs  error
	}{
		"a password": {
			conn: Connection{Name: "fields", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring},
			want: Connection{Name: "fields", Host: "h", Username: "u", Password: "hunter2", PasswordStore: PasswordStoreKeyring},
		},
		"a url": {
			conn: Connection{Name: "url", URL: "postgres://admin@db.example.com/prod", PasswordStore: PasswordStoreKeyring},
			want: Connection{Name: "url", URL: url, PasswordStore: PasswordStoreKeyring},
		},
		"an entry whose secret is in the file": {
			conn: Connection{Name: "gone", Host: "h", Username: "u", Password: "plain"},
			want: Connection{Name: "gone", Host: "h", Username: "u", Password: "plain"},
		},
		"a secret the keyring does not have": {
			conn:    Connection{Name: "gone", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring},
			wantErr: `the system keyring has no password for "gone": edit the connection and enter it again`,
			wantIs:  secret.ErrNotFound,
		},
		"a url that is another connection's": {
			conn:    Connection{Name: "moved", URL: "postgres://admin@db.example.com/prod", PasswordStore: PasswordStoreKeyring},
			wantErr: `the password of "moved" was not read from the system keyring: the URL it holds is not this connection's`,
		},
		"a password a command prints, its first line": {
			conn: Connection{Name: "cmd", Host: "h", Username: "u", PasswordCommand: printing("hunter5", "a note")},
			want: Connection{Name: "cmd", Host: "h", Username: "u", Password: "hunter5", PasswordCommand: printing("hunter5", "a note")},
		},
		"a url a command prints": {
			conn: Connection{Name: "cmd", URL: "postgres://admin@db.example.com/prod", PasswordCommand: printing(url)},
			want: Connection{Name: "cmd", URL: url, PasswordCommand: printing(url)},
		},
		"a command that prints another connection's url": {
			conn:    Connection{Name: "cmd", URL: "postgres://admin@db.example.com/prod", PasswordCommand: printing("postgres://admin:hunter3@elsewhere/prod")},
			wantErr: `the password of "cmd" was not read from its command: the URL it printed is not this connection's`,
		},
		"a command that fails says what it wrote to standard error": {
			conn:    Connection{Name: "cmd", Host: "h", Username: "u", PasswordCommand: []string{"sh", "-c", `echo '"db" is not an item' >&2; exit 1`}},
			wantErr: `the password of "cmd" was not read from its command: "db" is not an item`,
		},
		"a command that is not there": {
			conn:    Connection{Name: "cmd", Host: "h", Username: "u", PasswordCommand: unrun},
			wantErr: `the password of "cmd" was not read from its command: the program "dbselect-test-no-such-program" was not found`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.conn.Resolved(t.Context(), secrets)
			if tt.wantErr != "" {
				if _, unread := errors.AsType[*SecretError](err); !unread || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %s", err, tt.wantErr)
				}
				if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
					t.Fatalf("err = %v, want it to be %v", err, tt.wantIs)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Resolved = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestKeptRunsNoCommand(t *testing.T) {
	conn := Connection{Name: "cmd", Host: "h", Username: "u", PasswordCommand: unrun}
	got, err := conn.Kept(t.Context(), keyring(t))
	if err != nil || !reflect.DeepEqual(got, conn) {
		t.Fatalf("Kept = %+v, %v, want the entry as it is", got, err)
	}
}

func TestSecretErrorSaving(t *testing.T) {
	err := &SecretError{Name: "prod", Saving: true, Err: secret.ErrNoAnswer}
	want := `the password of "prod" was not saved to the system keyring: the keyring did not answer in time. It may be waiting to be unlocked: unlock it, then try again`
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
}

func TestExportKeyring(t *testing.T) {
	secrets := keyring(t)
	const url = "postgres://admin:hunter3@db.example.com/prod"
	cfg := Default()
	cfg.Connections = []Connection{
		{Name: "fields", Engine: "postgresql", Host: "db.internal", Port: 5432, Database: "app", Username: "reader", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "dbselect_ai", PasswordStore: PasswordStoreKeyring}},
		{Name: "url", URL: "postgres://admin@db.example.com/prod", PasswordStore: PasswordStoreKeyring},
	}
	both := []string{"fields", "url"}
	if _, err := cfg.Export(t.Context(), Export{Connections: both, Secrets: true}, secrets); !errors.Is(err, secret.ErrNotFound) {
		t.Fatalf("with no secret in the keyring: err = %v", err)
	}
	for name, value := range map[string]string{"fields": "hunter2", "url": url, secret.AILogin("fields"): "hunter6"} {
		if err := secrets.Set(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	tests := map[string]struct {
		secrets bool
		want    []string
		wantNot []string
	}{
		"with secrets, the keyring's are the file's own": {
			secrets: true,
			want:    []string{`"password": "hunter2"`, `"url": "` + url + `"`, `"password": "hunter6"`},
			wantNot: []string{"passwordStore"},
		},
		"without, neither a secret nor where it is kept": {
			want:    []string{`"username": "reader"`, `"url": "postgres://admin@db.example.com/prod"`, `"username": "dbselect_ai"`},
			wantNot: []string{"passwordStore", "hunter"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			data, err := cfg.Export(t.Context(), Export{Connections: both, Secrets: tt.secrets}, secrets)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tt.want {
				if !strings.Contains(string(data), want) {
					t.Errorf("export lacks %s:\n%s", want, data)
				}
			}
			for _, not := range tt.wantNot {
				if strings.Contains(string(data), not) {
					t.Errorf("export holds %s:\n%s", not, data)
				}
			}
			if _, err := ParseImport(data, ""); err != nil {
				t.Errorf("the export does not import: %v", err)
			}
		})
	}
}

func TestExportCommand(t *testing.T) {
	cfg := Default()
	cfg.Connections = []Connection{
		{Name: "fields", Engine: "postgresql", Host: "db.internal", Port: 5432, Database: "app", Username: "reader", PasswordCommand: unrun},
		{Name: "url", URL: "postgres://admin@db.example.com/prod", PasswordCommand: []string{"op", "read", "op://Prod/my db/url"}},
	}
	for name, secrets := range map[string]bool{"with secrets": true, "without": false} {
		t.Run(name, func(t *testing.T) {
			data, err := cfg.Export(t.Context(), Export{Connections: []string{"fields", "url"}, Secrets: secrets}, keyring(t))
			if err != nil {
				t.Fatalf("the export ran a command, or failed: %v", err)
			}
			imported, err := ParseImport(data, "")
			if err != nil {
				t.Fatalf("the export does not import: %v\n%s", err, data)
			}
			if !reflect.DeepEqual(imported.Connections, cfg.Connections) {
				t.Fatalf("connections = %+v, want the commands as written:\n%s", imported.Connections, data)
			}
		})
	}
}

func TestFilePasswords(t *testing.T) {
	cfg := Default()
	cfg.Connections = []Connection{
		{Name: "password", Host: "h", Username: "u", Password: "p"},
		{Name: "url", URL: "postgres://u:p@x/y"},
		{Name: "none", URL: "postgres://u@x/y"},
		{Name: "keyring", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring},
		{Name: "command", Host: "h", Username: "u", PasswordCommand: unrun},
		{Name: "file", Engine: "sqlite", File: "/data/app.db"},
		{Name: "ai", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "ai", Password: "p"}},
		{Name: "ai-keyring", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}},
	}
	if got := cfg.FilePasswords(); got != 3 {
		t.Fatalf("FilePasswords = %d, want 3", got)
	}
}

func TestForAI(t *testing.T) {
	secrets := keyring(t)
	for name, value := range map[string]string{"k": "own", secret.AILogin("k"): "ai-password"} {
		if err := secrets.Set(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	krb := &Kerberos{Credentials: KerberosTicketCache}
	tests := map[string]struct {
		conn         Connection
		wantUsername string
		wantPassword string
		wantErr      string
	}{
		"no AI login signs in as the entry": {
			conn:         Connection{Name: "k", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring},
			wantUsername: "u",
			wantPassword: "own",
		},
		"an AI login in the file": {
			conn:         Connection{Name: "f", Host: "h", Username: "u", Password: "own", MCPLogin: &Login{Username: "ai", Password: "p"}},
			wantUsername: "ai",
			wantPassword: "p",
		},
		"an AI login in the keyring, under a name of its own": {
			conn:         Connection{Name: "k", Host: "h", Username: "u", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}},
			wantUsername: "ai",
			wantPassword: "ai-password",
		},
		"an AI login a command prints": {
			conn:         Connection{Name: "c", Host: "h", Username: "u", PasswordCommand: unrun, MCPLogin: &Login{Username: "ai", PasswordCommand: printing("printed")}},
			wantUsername: "ai",
			wantPassword: "printed",
		},
		"an AI login in place of Kerberos": {
			conn:         Connection{Name: "kr", Host: "h", Kerberos: krb, MCPLogin: &Login{Username: "ai", Password: "p"}},
			wantUsername: "ai",
			wantPassword: "p",
		},
		"an AI login the keyring does not have": {
			conn:    Connection{Name: "gone", Host: "h", Username: "u", MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}},
			wantErr: `the system keyring has no password for the AI login of "gone"`,
		},
		"an AI login's command that is not there": {
			conn:    Connection{Name: "gone", Host: "h", Username: "u", MCPLogin: &Login{Username: "ai", PasswordCommand: unrun}},
			wantErr: `the password of the AI login of "gone" was not read from its command`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.conn.ForAI().Resolved(t.Context(), secrets)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Username != tt.wantUsername || got.Password != tt.wantPassword || got.Kerberos != nil && tt.conn.MCPLogin != nil || got.MCPLogin != nil {
				t.Fatalf("ForAI().Resolved = %+v, want %q and %q", got, tt.wantUsername, tt.wantPassword)
			}
		})
	}
}

func TestKeptAILogin(t *testing.T) {
	secrets := keyring(t)
	if err := secrets.Set(t.Context(), secret.AILogin("k"), "ai-password"); err != nil {
		t.Fatal(err)
	}
	conn := Connection{Name: "k", Host: "h", Username: "u", Password: "own", MCPLogin: &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}}
	kept, err := conn.Kept(t.Context(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Password != "own" || kept.MCPLogin.Password != "ai-password" || conn.MCPLogin.Password != "" {
		t.Fatalf("Kept = %+v with %+v, and the entry's login %+v", kept, kept.MCPLogin, conn.MCPLogin)
	}
	conn.Name = "gone"
	if _, err := conn.Kept(t.Context(), secrets); err == nil || !strings.Contains(err.Error(), `the AI login of "gone"`) {
		t.Fatalf("Kept of a login the keyring lacks: err = %v", err)
	}
}

func TestOutgrown(t *testing.T) {
	keyringLogin := &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}
	both := Connection{Name: "a", PasswordStore: PasswordStoreKeyring, MCPLogin: keyringLogin}
	tests := map[string]struct {
		old, entry Connection
		want       []string
	}{
		"unchanged":            {old: both, entry: both},
		"renamed":              {old: both, entry: Connection{Name: "b", PasswordStore: PasswordStoreKeyring, MCPLogin: keyringLogin}, want: []string{"a", secret.AILogin("a")}},
		"deleted":              {old: both, entry: Connection{}, want: []string{"a", secret.AILogin("a")}},
		"its AI login dropped": {old: both, entry: Connection{Name: "a", PasswordStore: PasswordStoreKeyring}, want: []string{secret.AILogin("a")}},
		"its AI login moved to the file": {
			old:   both,
			entry: Connection{Name: "a", PasswordStore: PasswordStoreKeyring, MCPLogin: &Login{Username: "ai", Password: "p"}},
			want:  []string{secret.AILogin("a")},
		},
		"its own moved to the file": {old: both, entry: Connection{Name: "a", Password: "p", MCPLogin: keyringLogin}, want: []string{"a"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Outgrown(tt.old, tt.entry); !slices.Equal(got, tt.want) {
				t.Fatalf("Outgrown = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNotSaved(t *testing.T) {
	tests := map[string]struct{ name, want string }{
		"its own":            {"prod", `the password of "prod" was not saved`},
		"its AI login's":     {secret.AILogin("prod"), `the password of the AI login of "prod" was not saved`},
		"its SSH key's":      {secret.SSHPassphrase("prod"), `the SSH key passphrase of "prod" was not saved`},
		"its SSH password's": {secret.SSHPassword("prod"), `the SSH password of "prod" was not saved`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := NotSaved(tc.name, secret.ErrNoAnswer).Error(); !strings.HasPrefix(got, tc.want) {
				t.Errorf("%q, want %q", got, tc.want)
			}
		})
	}
}

// TestExportWithoutSecretsHidesNone refuses to export without secrets a URL that may hold one it can't take out.
func TestExportWithoutSecretsHidesNone(t *testing.T) {
	tests := map[string]struct {
		url     string
		refused bool
	}{
		"a JDBC URL":                     {url: "jdbc:postgresql://h/d?user=u&password=hunter", refused: true},
		"a password ended by a #":        {url: "postgres://u:12#hunter@h/d", refused: true},
		"another client's":               {url: "Server=h;User Id=u;Pwd=hunter", refused: true},
		"the system's password":          {url: "oracle://h/s?AUTH+TYPE=OS&OS+PASS=hunter"},
		"a login with an at sign":        {url: "host=h user=me@server password=hunter"},
		"a JDBC URL that holds none":     {url: "jdbc:postgresql://h/d?user=u"},
		"a parameter with an at sign in": {url: "postgres://h:5432/d?user=me@server"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := Default()
			cfg.Connections = []Connection{{Name: "c", URL: tt.url}}
			data, err := cfg.Export(t.Context(), Export{Connections: []string{"c"}}, keyring(t))
			if (err != nil) != tt.refused {
				t.Errorf("exported with %v", err)
			}
			if strings.Contains(string(data), "hunter") {
				t.Errorf("the export holds the secret:\n%s", data)
			}
		})
	}
}
