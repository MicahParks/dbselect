package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// tunneled is an entry of fields through an SSH tunnel that signs in with key.
func tunneled(name string, key *KeyFile) Connection {
	return Connection{Name: name, Engine: "postgresql", Host: "db.internal", Database: "app", Username: "u", Password: "p", SSH: &SSH{Host: "bastion", KeyFile: key}}
}

// passworded is an entry through a tunnel that signs in with password.
func passworded(name string, password *SSHPassword) Connection {
	c := tunneled(name, nil)
	c.SSH.Password = password
	return c
}

func TestStashedSSHPassword(t *testing.T) {
	tests := map[string]struct {
		password *SSHPassword
		want     *SSHPassword
		wantPuts map[string]string
	}{
		"bound for the keyring": {
			password: &SSHPassword{Password: "hunter2", PasswordStore: PasswordStoreKeyring},
			want:     &SSHPassword{PasswordStore: PasswordStoreKeyring},
			wantPuts: map[string]string{secret.SSHPassword("a"): "hunter2"},
		},
		"the file's":  {password: &SSHPassword{Password: "hunter2"}, want: &SSHPassword{Password: "hunter2"}, wantPuts: map[string]string{}},
		"a command's": {password: &SSHPassword{PasswordCommand: unrun}, want: &SSHPassword{PasswordCommand: unrun}, wantPuts: map[string]string{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			conn := passworded("a", tt.password)
			before := *conn.SSH.Password
			entry, puts, err := conn.Stashed()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(entry.SSH.Password, tt.want) || !reflect.DeepEqual(puts, tt.wantPuts) {
				t.Fatalf("Stashed = %+v, %q, want %+v, %q", entry.SSH.Password, puts, tt.want, tt.wantPuts)
			}
			if !reflect.DeepEqual(*conn.SSH.Password, before) {
				t.Errorf("Stashed changed the caller's password: %+v, was %+v", conn.SSH.Password, before)
			}
		})
	}
}

func TestResolvedSSHPassword(t *testing.T) {
	secrets := keyring(t)
	if err := secrets.Set(t.Context(), secret.SSHPassword("k"), "from-keyring"); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		conn    Connection
		want    string
		wantErr string
	}{
		"the keyring's": {conn: passworded("k", &SSHPassword{PasswordStore: PasswordStoreKeyring}), want: "from-keyring"},
		"a command's":   {conn: passworded("c", &SSHPassword{PasswordCommand: printing("printed", "second line")}), want: "printed"},
		"the file's":    {conn: passworded("f", &SSHPassword{Password: "plain"}), want: "plain"},
		"no item": {
			conn:    passworded("gone", &SSHPassword{PasswordStore: PasswordStoreKeyring}),
			wantErr: `the system keyring has no SSH password for "gone"`,
		},
		"a command that fails": {
			conn:    passworded("gone", &SSHPassword{PasswordCommand: unrun}),
			wantErr: `the SSH password of "gone" was not read from its command`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.conn.Resolved(t.Context(), secrets)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.SSH.Password.Password != tt.want || got.Password != "p" {
				t.Fatalf("Resolved = %+v with %+v, want the SSH password %q", got, got.SSH.Password, tt.want)
			}
			if params := got.SSH.Params(); params.Password == nil || params.Password.Secret != tt.want || params.Key != nil {
				t.Errorf("Params = %+v, want the password alone", params)
			}
		})
	}
	kept, err := passworded("k", &SSHPassword{PasswordStore: PasswordStoreKeyring}).Kept(t.Context(), secrets)
	if err != nil || kept.SSH.Password.Password != "from-keyring" {
		t.Fatalf("Kept = %+v, %v, want the keyring's password", kept.SSH.Password, err)
	}
}

func TestOutgrownSSHPassword(t *testing.T) {
	inKeyring := &SSHPassword{PasswordStore: PasswordStoreKeyring}
	old := passworded("a", inKeyring)
	tests := map[string]struct {
		old   Connection
		entry Connection
		want  []string
	}{
		"unchanged":         {old: old, entry: old},
		"renamed":           {old: old, entry: passworded("b", inKeyring), want: []string{secret.SSHPassword("a")}},
		"moved to the file": {old: old, entry: passworded("a", &SSHPassword{Password: "p"}), want: []string{secret.SSHPassword("a")}},
		"a key file in its place": {
			old:   old,
			entry: tunneled("a", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}),
			want:  []string{secret.SSHPassword("a")},
		},
		"in place of a key file": {
			old:   tunneled("a", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}),
			entry: old,
			want:  []string{secret.SSHPassphrase("a")},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Outgrown(tt.old, tt.entry); !slices.Equal(got, tt.want) {
				t.Fatalf("Outgrown = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStashedPassphrase(t *testing.T) {
	tests := map[string]struct {
		key      *KeyFile
		wantKey  *KeyFile
		wantPuts map[string]string
	}{
		"bound for the keyring, under a name of its own": {
			key:      &KeyFile{Path: "~/.ssh/prod", Passphrase: "phrase", PassphraseStore: PasswordStoreKeyring},
			wantKey:  &KeyFile{Path: "~/.ssh/prod", PassphraseStore: PasswordStoreKeyring},
			wantPuts: map[string]string{secret.SSHPassphrase("a"): "phrase"},
		},
		"no passphrase is nothing to keep": {
			key:     &KeyFile{Path: "~/.ssh/prod", PassphraseStore: PasswordStoreKeyring},
			wantKey: &KeyFile{Path: "~/.ssh/prod"},
		},
		"bound for the file is the file's": {
			key:     &KeyFile{Path: "~/.ssh/prod", Passphrase: "phrase"},
			wantKey: &KeyFile{Path: "~/.ssh/prod", Passphrase: "phrase"},
		},
		"a command is the file's": {
			key:     &KeyFile{Path: "~/.ssh/prod", PassphraseCommand: unrun},
			wantKey: &KeyFile{Path: "~/.ssh/prod", PassphraseCommand: unrun},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			conn := tunneled("a", tt.key)
			before := *tt.key
			entry, puts, err := conn.Stashed()
			if err != nil {
				t.Fatal(err)
			}
			if len(puts) == 0 {
				puts = nil
			}
			if !reflect.DeepEqual(entry.SSH.KeyFile, tt.wantKey) || !reflect.DeepEqual(puts, tt.wantPuts) {
				t.Fatalf("Stashed = %+v, %q, want %+v, %q", entry.SSH.KeyFile, puts, tt.wantKey, tt.wantPuts)
			}
			if !reflect.DeepEqual(*conn.SSH.KeyFile, before) {
				t.Errorf("Stashed changed the caller's key file: %+v, was %+v", conn.SSH.KeyFile, before)
			}
		})
	}
}

func TestResolvedPassphrase(t *testing.T) {
	secrets := keyring(t)
	if err := secrets.Set(t.Context(), secret.SSHPassphrase("k"), "from-keyring"); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		conn    Connection
		want    string
		wantErr string
	}{
		"in the keyring": {
			conn: tunneled("k", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}),
			want: "from-keyring",
		},
		"printed by a command": {
			conn: tunneled("c", &KeyFile{Path: "/key", PassphraseCommand: printing("printed", "second line")}),
			want: "printed",
		},
		"in the file": {
			conn: tunneled("f", &KeyFile{Path: "/key", Passphrase: "plain"}),
			want: "plain",
		},
		"none": {
			conn: tunneled("n", &KeyFile{Path: "/key"}),
		},
		"the keyring does not have it": {
			conn:    tunneled("gone", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}),
			wantErr: `the system keyring has no SSH key passphrase for "gone": edit the connection and enter it again`,
		},
		"its command is not there": {
			conn:    tunneled("gone", &KeyFile{Path: "/key", PassphraseCommand: unrun}),
			wantErr: `the SSH key passphrase of "gone" was not read from its command`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.conn.Resolved(t.Context(), secrets)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.SSH.KeyFile.Passphrase != tt.want || got.Password != "p" {
				t.Fatalf("Resolved = %+v with %+v, want the passphrase %q", got, got.SSH.KeyFile, tt.want)
			}
			if tt.conn.SSH.KeyFile.Passphrase != "" && tt.conn.SSH.KeyFile.Passphrase != tt.want {
				t.Errorf("Resolved changed the caller's entry: %+v", tt.conn.SSH.KeyFile)
			}
			params := got.Params(Default())
			if params.SSH.Key == nil || params.SSH.Key.Passphrase != tt.want || params.SSH.Key.Path != "/key" {
				t.Errorf("Params' key = %+v, want /key and %q", params.SSH.Key, tt.want)
			}
		})
	}
}

func TestResolvedPassphraseForAI(t *testing.T) {
	secrets := keyring(t)
	for name, value := range map[string]string{secret.SSHPassphrase("k"): "phrase", secret.AILogin("k"): "ai-password"} {
		if err := secrets.Set(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	conn := tunneled("k", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring})
	conn.MCPLogin = &Login{Username: "ai", PasswordStore: PasswordStoreKeyring}
	got, err := conn.ForAI().Resolved(t.Context(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != "ai-password" || got.SSH.KeyFile.Passphrase != "phrase" {
		t.Fatalf("ForAI().Resolved = %+v with %+v, want the AI login's password and the entry's passphrase", got, got.SSH.KeyFile)
	}
}

func TestKeptPassphrase(t *testing.T) {
	secrets := keyring(t)
	if err := secrets.Set(t.Context(), secret.SSHPassphrase("k"), "phrase"); err != nil {
		t.Fatal(err)
	}
	kept, err := tunneled("k", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}).Kept(t.Context(), secrets)
	if err != nil || kept.SSH.KeyFile.Passphrase != "phrase" {
		t.Fatalf("Kept = %+v, %v, want the keyring's passphrase", kept.SSH.KeyFile, err)
	}
	command := tunneled("c", &KeyFile{Path: "/key", PassphraseCommand: unrun})
	if kept, err := command.Kept(t.Context(), secrets); err != nil || !reflect.DeepEqual(kept, command) {
		t.Fatalf("Kept = %+v, %v, want the entry as it is: a command is not run", kept, err)
	}
}

func TestOutgrownPassphrase(t *testing.T) {
	inKeyring := &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}
	old := tunneled("a", inKeyring)
	tests := map[string]struct {
		entry Connection
		want  []string
	}{
		"unchanged":            {entry: old},
		"renamed":              {entry: tunneled("b", inKeyring), want: []string{secret.SSHPassphrase("a")}},
		"deleted":              {entry: Connection{}, want: []string{secret.SSHPassphrase("a")}},
		"moved to the file":    {entry: tunneled("a", &KeyFile{Path: "/key", Passphrase: "p"}), want: []string{secret.SSHPassphrase("a")}},
		"its key file dropped": {entry: tunneled("a", nil), want: []string{secret.SSHPassphrase("a")}},
		"its tunnel dropped":   {entry: Connection{Name: "a", Host: "h"}, want: []string{secret.SSHPassphrase("a")}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Outgrown(old, tt.entry); !slices.Equal(got, tt.want) {
				t.Fatalf("Outgrown = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestToKeyringPassphrase(t *testing.T) {
	tests := map[string]struct {
		key  *KeyFile
		want string
	}{
		"in the file":    {key: &KeyFile{Path: "/key", Passphrase: "p"}, want: PasswordStoreKeyring},
		"a command":      {key: &KeyFile{Path: "/key", PassphraseCommand: unrun}},
		"in the keyring": {key: &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}, want: PasswordStoreKeyring},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := tunneled("a", tt.key).ToKeyring()
			if got.SSH.KeyFile.PassphraseStore != tt.want {
				t.Fatalf("ToKeyring's store = %q, want %q", got.SSH.KeyFile.PassphraseStore, tt.want)
			}
		})
	}
	if got := passworded("a", &SSHPassword{Password: "p"}).ToKeyring(); got.SSH.Password.PasswordStore != PasswordStoreKeyring {
		t.Errorf("ToKeyring's SSH password store = %q, want the keyring", got.SSH.Password.PasswordStore)
	}
}

func TestFilePasswordsCountsPassphrases(t *testing.T) {
	cfg := Default()
	cfg.Connections = []Connection{
		tunneled("file", &KeyFile{Path: "/key", Passphrase: "p"}),
		tunneled("keyring", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}),
		tunneled("none", &KeyFile{Path: "/key"}),
		tunneled("agent", nil),
		passworded("ssh-file", &SSHPassword{Password: "p"}),
		passworded("ssh-keyring", &SSHPassword{PasswordStore: PasswordStoreKeyring}),
	}
	if got := cfg.FilePasswords(); got != 8 {
		t.Fatalf("FilePasswords = %d, want 8: six passwords, one passphrase, and one SSH password", got)
	}
}

func TestExportPassphrase(t *testing.T) {
	secrets := keyring(t)
	if err := secrets.Set(t.Context(), secret.SSHPassphrase("keyring"), "from-keyring"); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Set(t.Context(), secret.SSHPassword("password"), "ssh-from-keyring"); err != nil {
		t.Fatal(err)
	}
	cfg := Default()
	cfg.Connections = []Connection{
		tunneled("keyring", &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}),
		tunneled("command", &KeyFile{Path: "/key", PassphraseCommand: []string{"op", "read", "op://Prod/ssh/passphrase"}}),
		passworded("password", &SSHPassword{PasswordStore: PasswordStoreKeyring}),
	}
	cfg.Connections[0].SSH.Jump = []string{"ops@edge:2222", "bastion2"}
	tests := map[string]struct {
		secrets bool
		want    []string
		wantNot []string
	}{
		"with secrets, the keyring's is the file's own": {
			secrets: true,
			want:    []string{`"passphrase": "from-keyring"`, `"op://Prod/ssh/passphrase"`, `"ops@edge:2222"`, `"password": "ssh-from-keyring"`},
			wantNot: []string{"passphraseStore", `"passwordStore"`},
		},
		"without, neither the passphrase nor where it is kept": {
			want:    []string{`"path": "/key"`, `"op://Prod/ssh/passphrase"`, `"ops@edge:2222"`, `"password": {}`},
			wantNot: []string{"passphraseStore", "from-keyring", `"passphrase"`, `"passwordStore"`},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			data, err := cfg.Export(t.Context(), Export{Connections: []string{"keyring", "command", "password"}, Secrets: tt.secrets}, secrets)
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
			if cfg.Connections[0].SSH.KeyFile.Passphrase != "" {
				t.Errorf("the export changed the config's entry: %+v", cfg.Connections[0].SSH.KeyFile)
			}
		})
	}
}

func TestValidateSSH(t *testing.T) {
	tests := map[string]struct {
		ssh     SSH
		wantErr string
	}{
		"jump hosts and a key file":     {ssh: SSH{Host: "db", Jump: []string{"edge"}, KeyFile: &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring}}},
		"a passphrase command":          {ssh: SSH{Host: "db", KeyFile: &KeyFile{Path: "/key", PassphraseCommand: []string{"op"}}}},
		"an empty jump host":            {ssh: SSH{Host: "db", Jump: []string{"edge", " "}}, wantErr: "ssh.jump holds an empty host"},
		"a key file with no path":       {ssh: SSH{Host: "db", KeyFile: &KeyFile{}}, wantErr: "ssh.keyFile: path is required"},
		"an unknown store":              {ssh: SSH{Host: "db", KeyFile: &KeyFile{Path: "/key", PassphraseStore: "vault"}}, wantErr: `passphraseStore "vault" is not "keyring"`},
		"a command beside a store":      {ssh: SSH{Host: "db", KeyFile: &KeyFile{Path: "/key", PassphraseStore: PasswordStoreKeyring, PassphraseCommand: []string{"op"}}}, wantErr: "passphraseCommand cannot be combined with passphraseStore"},
		"a passphrase beside a command": {ssh: SSH{Host: "db", KeyFile: &KeyFile{Path: "/key", Passphrase: "p", PassphraseCommand: []string{"op"}}}, wantErr: "passphrase cannot be combined with passphraseCommand: the command prints the passphrase"},
		"a passphrase beside the store": {ssh: SSH{Host: "db", KeyFile: &KeyFile{Path: "/key", Passphrase: "p", PassphraseStore: PasswordStoreKeyring}}, wantErr: "passphrase cannot be combined with passphraseStore: the keyring keeps the passphrase"},
		"a route that loops":            {ssh: SSH{Host: "db", Jump: []string{"1", "2", "3", "4", "5", "6", "7", "8"}}, wantErr: "more than 8"},
		"a password in the keyring":     {ssh: SSH{Host: "db", Password: &SSHPassword{PasswordStore: PasswordStoreKeyring}}},
		"a password command":            {ssh: SSH{Host: "db", Password: &SSHPassword{PasswordCommand: []string{"op"}}}},
		"a key file and a password":     {ssh: SSH{Host: "db", KeyFile: &KeyFile{Path: "/key"}, Password: &SSHPassword{Password: "p"}}, wantErr: "ssh.keyFile cannot be combined with ssh.password"},
		"a password beside the store":   {ssh: SSH{Host: "db", Password: &SSHPassword{Password: "p", PasswordStore: PasswordStoreKeyring}}, wantErr: "ssh.password: password cannot be combined with passwordStore"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			conn := Connection{Name: "a", Engine: "postgresql", Host: "db.internal", Database: "app", Username: "u", SSH: &tt.ssh}
			err := conn.validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %s", err, tt.wantErr)
			}
		})
	}
}

// TestOpenWithARefusedSSHUser holds the app to starting on an entry that only its own connect refuses: 1.2.0 took such a
// user, a Windows domain's among them.
func TestOpenWithARefusedSSHUser(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host *\n\tProxyCommand nc -u %r gate %p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := Open(writeConfig(t, `{"version": "1.2.0", "connections": [
		{"name": "one", "host": "h", "database": "d", "username": "u", "ssh": {"host": "gate", "user": "CORP\\jane"}},
		{"name": "two", "host": "h", "database": "d", "username": "u"}]}`), "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(store.Config().Connections); got != 2 {
		t.Errorf("%d connections, want 2", got)
	}
	if _, err := sshtunnel.Resolve(*store.Config().Connections[0].SSH.Params()); !errors.Is(err, sshtunnel.ErrProxyCommand) {
		t.Errorf("err = %v, want the user refused at a connect", err)
	}
}

func TestSSHParams(t *testing.T) {
	tests := map[string]struct {
		ssh  *SSH
		want *sshtunnel.Params
	}{
		"none": {},
		"the agent": {
			ssh:  &SSH{Host: "db", Port: 2222, User: "ops", Jump: []string{"edge"}},
			want: &sshtunnel.Params{Host: "db", Port: 2222, User: "ops", Jump: []string{"edge"}},
		},
		"a key file": {
			ssh:  &SSH{Host: "db", KeyFile: &KeyFile{Path: "/key", Passphrase: "p", PassphraseStore: PasswordStoreKeyring}},
			want: &sshtunnel.Params{Host: "db", Key: &sshtunnel.Key{Path: "/key", Passphrase: "p"}},
		},
		"a password": {
			ssh:  &SSH{Host: "db", Password: &SSHPassword{Password: "p", PasswordStore: PasswordStoreKeyring}},
			want: &sshtunnel.Params{Host: "db", Password: &sshtunnel.Password{Secret: "p"}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tt.ssh.Params(); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Params = %+v, want %+v", got, tt.want)
			}
		})
	}
}
