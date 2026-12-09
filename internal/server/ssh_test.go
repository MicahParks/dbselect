package server

import (
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/secret"
)

// withKeyFile is c through a tunnel by two jump hosts that signs in with a key file, its passphrase kept in store.
func withKeyFile(c *dbselectv1.SavedConnection, passphrase string, store dbselectv1.PasswordStore, command ...string) *dbselectv1.SavedConnection {
	c.SetSsh(dbselectv1.SshTunnel_builder{
		Host: proto.String("db-bastion"),
		Jump: []string{"ops@edge:2222", " bastion2 ", ""},
		KeyFile: dbselectv1.SshKeyFile_builder{
			Path:              proto.String(" ~/.ssh/prod_ed25519 "),
			Passphrase:        proto.String(passphrase),
			PassphraseStore:   store.Enum(),
			PassphraseCommand: command,
		}.Build(),
	}.Build())
	return c
}

func TestSSHKeyFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	create := func(c *dbselectv1.SavedConnection) (*dbselectv1.SavedConnection, error) {
		resp, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: c}.Build())
		return resp.GetConnection(), err
	}
	update := func(name string, c *dbselectv1.SavedConnection) error {
		_, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String(name), Connection: c}.Build())
		return err
	}
	const (
		keyring = dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING
		file    = dbselectv1.PasswordStore_PASSWORD_STORE_UNSPECIFIED
		command = dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND
	)

	created, err := create(withKeyFile(savedServer("warehouse", "own1"), "phrase1", keyring))
	if err != nil {
		t.Fatal(err)
	}
	tunnel := created.GetSsh()
	if !slices.Equal(tunnel.GetJump(), []string{"ops@edge:2222", "bastion2"}) {
		t.Errorf("created jump hosts = %q", tunnel.GetJump())
	}
	if k := tunnel.GetKeyFile(); k.GetPath() != "~/.ssh/prod_ed25519" || k.GetPassphraseStore() != keyring || k.HasPassphrase() {
		t.Errorf("created key file = %v", k)
	}
	if got := s.keyringOf(t, secret.SSHPassphrase("warehouse")); got != "phrase1" {
		t.Errorf("the keyring holds %q for the passphrase", got)
	}
	if f := s.file(t); strings.Contains(f, "phrase1") || !strings.Contains(f, `"passphraseStore": "keyring"`) || !strings.Contains(f, `"ops@edge:2222"`) {
		t.Errorf("the config file:\n%s", f)
	}
	if whole := b.whole(t, "warehouse").GetConnection(); whole.GetSsh().GetKeyFile().GetPassphrase() != "phrase1" || whole.GetFields().GetServer().GetPassword() != "own1" {
		t.Errorf("the whole entry = %v", whole)
	}
	list, err := b.configs.ListSavedConnections(t.Context(), &dbselectv1.ListSavedConnectionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list.GetConnections() {
		if c.GetSsh().GetKeyFile().HasPassphrase() {
			t.Errorf("the list carries the passphrase: %v", c)
		}
	}

	t.Run("a rename moves the passphrase", func(t *testing.T) {
		if err := update("warehouse", withKeyFile(savedServer("depot", "own1"), "phrase2", keyring)); err != nil {
			t.Fatal(err)
		}
		if old, moved := s.keyringOf(t, secret.SSHPassphrase("warehouse")), s.keyringOf(t, secret.SSHPassphrase("depot")); old != "" || moved != "phrase2" {
			t.Errorf("the keyring holds %q under the old name and %q under the new", old, moved)
		}
	})
	t.Run("back to the agent drops the passphrase", func(t *testing.T) {
		agent := savedServer("depot", "own1")
		agent.SetSsh(dbselectv1.SshTunnel_builder{Host: proto.String("db-bastion")}.Build())
		if err := update("depot", agent); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, secret.SSHPassphrase("depot")); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
	})
	t.Run("a delete takes the passphrase", func(t *testing.T) {
		if _, err := create(withKeyFile(savedServer("brief", "own"), "phrase3", keyring)); err != nil {
			t.Fatal(err)
		}
		if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("brief")}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, secret.SSHPassphrase("brief")); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
	})
	t.Run("a passphrase command is saved as written", func(t *testing.T) {
		created, err := create(withKeyFile(savedServer("cmd", "own"), "", command, "op", "read", "op://Prod/ssh/passphrase"))
		if err != nil {
			t.Fatal(err)
		}
		if k := created.GetSsh().GetKeyFile(); k.GetPassphraseStore() != command || !slices.Equal(k.GetPassphraseCommand(), []string{"op", "read", "op://Prod/ssh/passphrase"}) {
			t.Errorf("created key file = %v", k)
		}
		_, err = create(withKeyFile(savedServer("empty", "own"), "", command))
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "prints the passphrase") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("the passwords page moves a passphrase too", func(t *testing.T) {
		if _, err := create(withKeyFile(savedServer("plain", "own"), "phrase4", file)); err != nil {
			t.Fatal(err)
		}
		before := b.settings(t).GetFilePasswordCount()
		resp, err := b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetMovedCount() != before || b.settings(t).GetFilePasswordCount() != 0 {
			t.Errorf("moved %d of %d, %d left", resp.GetMovedCount(), before, b.settings(t).GetFilePasswordCount())
		}
		if got := s.keyringOf(t, secret.SSHPassphrase("plain")); got != "phrase4" {
			t.Errorf("the keyring holds %q for the passphrase", got)
		}
	})
	t.Run("connect once runs no passphrase command", func(t *testing.T) {
		once := withKeyFile(savedServer("once", "own"), "", command, "op", "read", "x")
		_, err := b.db.Connect(t.Context(), dbselectv1.ConnectRequest_builder{Fields: once.GetFields(), Ssh: once.GetSsh()}.Build())
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "no passphrase command") {
			t.Errorf("err = %v", err)
		}
	})
}

// withSSHPassword is c through a tunnel that signs in with a password kept in store.
func withSSHPassword(c *dbselectv1.SavedConnection, password string, store dbselectv1.PasswordStore, command ...string) *dbselectv1.SavedConnection {
	c.SetSsh(dbselectv1.SshTunnel_builder{
		Host: proto.String("db-bastion"),
		Password: dbselectv1.SshPassword_builder{
			Password:        proto.String(password),
			PasswordStore:   store.Enum(),
			PasswordCommand: command,
		}.Build(),
	}.Build())
	return c
}

func TestSSHPassword(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	create := func(c *dbselectv1.SavedConnection) (*dbselectv1.SavedConnection, error) {
		resp, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: c}.Build())
		return resp.GetConnection(), err
	}
	update := func(name string, c *dbselectv1.SavedConnection) error {
		_, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String(name), Connection: c}.Build())
		return err
	}
	const (
		keyring = dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING
		file    = dbselectv1.PasswordStore_PASSWORD_STORE_UNSPECIFIED
		command = dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND
	)

	created, err := create(withSSHPassword(savedServer("warehouse", "own1"), "tunnel-pw1", keyring))
	if err != nil {
		t.Fatal(err)
	}
	if p := created.GetSsh().GetPassword(); created.GetSsh().WhichSignIn() != dbselectv1.SshTunnel_Password_case || p.GetPasswordStore() != keyring || p.HasPassword() {
		t.Errorf("created tunnel = %v", created.GetSsh())
	}
	if got := s.keyringOf(t, secret.SSHPassword("warehouse")); got != "tunnel-pw1" {
		t.Errorf("the keyring holds %q for the SSH password", got)
	}
	if f := s.file(t); strings.Contains(f, "tunnel-pw1") || !strings.Contains(f, `"passwordStore": "keyring"`) {
		t.Errorf("the config file:\n%s", f)
	}
	if whole := b.whole(t, "warehouse").GetConnection(); whole.GetSsh().GetPassword().GetPassword() != "tunnel-pw1" || whole.GetFields().GetServer().GetPassword() != "own1" {
		t.Errorf("the whole entry = %v", whole)
	}
	list, err := b.configs.ListSavedConnections(t.Context(), &dbselectv1.ListSavedConnectionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list.GetConnections() {
		if c.GetSsh().GetPassword().HasPassword() {
			t.Errorf("the list carries the SSH password: %v", c)
		}
	}

	t.Run("a key file in its place drops it", func(t *testing.T) {
		if err := update("warehouse", withKeyFile(savedServer("warehouse", "own1"), "phrase", keyring)); err != nil {
			t.Fatal(err)
		}
		if password, phrase := s.keyringOf(t, secret.SSHPassword("warehouse")), s.keyringOf(t, secret.SSHPassphrase("warehouse")); password != "" || phrase != "phrase" {
			t.Errorf("the keyring holds %q for the SSH password and %q for the passphrase", password, phrase)
		}
		if err := update("warehouse", withSSHPassword(savedServer("warehouse", "own1"), "tunnel-pw2", keyring)); err != nil {
			t.Fatal(err)
		}
		if password, phrase := s.keyringOf(t, secret.SSHPassword("warehouse")), s.keyringOf(t, secret.SSHPassphrase("warehouse")); password != "tunnel-pw2" || phrase != "" {
			t.Errorf("the keyring holds %q for the SSH password and %q for the passphrase", password, phrase)
		}
	})
	t.Run("a rename moves it", func(t *testing.T) {
		if err := update("warehouse", withSSHPassword(savedServer("depot", "own1"), "tunnel-pw2", keyring)); err != nil {
			t.Fatal(err)
		}
		if old, moved := s.keyringOf(t, secret.SSHPassword("warehouse")), s.keyringOf(t, secret.SSHPassword("depot")); old != "" || moved != "tunnel-pw2" {
			t.Errorf("the keyring holds %q under the old name and %q under the new", old, moved)
		}
	})
	t.Run("a password command is saved as written", func(t *testing.T) {
		created, err := create(withSSHPassword(savedServer("cmd", "own"), "", command, "op", "read", "op://Prod/ssh/password"))
		if err != nil {
			t.Fatal(err)
		}
		if p := created.GetSsh().GetPassword(); p.GetPasswordStore() != command || !slices.Equal(p.GetPasswordCommand(), []string{"op", "read", "op://Prod/ssh/password"}) {
			t.Errorf("created SSH password = %v", p)
		}
	})
	t.Run("the passwords page moves it too", func(t *testing.T) {
		if _, err := create(withSSHPassword(savedServer("plain", "own"), "tunnel-pw3", file)); err != nil {
			t.Fatal(err)
		}
		before := b.settings(t).GetFilePasswordCount()
		resp, err := b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetMovedCount() != before || b.settings(t).GetFilePasswordCount() != 0 {
			t.Errorf("moved %d of %d, %d left", resp.GetMovedCount(), before, b.settings(t).GetFilePasswordCount())
		}
		if got := s.keyringOf(t, secret.SSHPassword("plain")); got != "tunnel-pw3" {
			t.Errorf("the keyring holds %q for the SSH password", got)
		}
	})
	t.Run("connect once runs no password command", func(t *testing.T) {
		once := withSSHPassword(savedServer("once", "own"), "", command, "op", "read", "x")
		_, err := b.db.Connect(t.Context(), dbselectv1.ConnectRequest_builder{Fields: once.GetFields(), Ssh: once.GetSsh()}.Build())
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "no SSH password command") {
			t.Errorf("err = %v", err)
		}
	})
}
