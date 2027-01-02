package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/secret"
)

// inKeyring is c bound for the keyring.
func inKeyring(c *dbselectv1.SavedConnection) *dbselectv1.SavedConnection {
	c.SetPasswordStore(dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING)
	return c
}

func savedURL(name, url string) *dbselectv1.SavedConnection {
	return dbselectv1.SavedConnection_builder{Name: proto.String(name), Url: proto.String(url)}.Build()
}

// keyringOf is what the keyring holds under name, empty when it holds nothing.
func (s *testServer) keyringOf(t *testing.T, name string) string {
	t.Helper()
	value, err := s.secrets.Get(t.Context(), name)
	if err != nil && !errors.Is(err, secret.ErrNotFound) {
		t.Fatal(err)
	}
	return value
}

func (s *testServer) file(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(s.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (b *browser) whole(t *testing.T, name string) *dbselectv1.GetSavedConnectionResponse {
	t.Helper()
	resp, err := b.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String(name)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// meeting is a keyring whose first read of twin waits for another save to come and go, where one can.
type meeting struct {
	secret.Store
	once      sync.Once
	here, met chan struct{}
}

func (m *meeting) Get(ctx context.Context, name string) (string, error) {
	value, err := m.Store.Get(ctx, name)
	if name == "twin" {
		m.once.Do(func() {
			close(m.here)
			select {
			case <-m.met:
			case <-time.After(300 * time.Millisecond):
			}
		})
	}
	return value, err
}

// Of two saves of one name at once, the keyring keeps the password of the one that was saved.
func TestTwoSavesAtOnce(t *testing.T) {
	keyring := &meeting{Store: secret.File(filepath.Join(t.TempDir(), "keyring.json")), here: make(chan struct{}), met: make(chan struct{})}
	s := startOn(t, sqliteConfig(newFile(t)), drivers.All(nil), keyring)
	b := s.browser(t)
	create := func(password string) error {
		_, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: inKeyring(savedServer("twin", password))}.Build())
		return err
	}
	first := make(chan error, 1)
	go func() { first <- create("first") }()
	<-keyring.here
	second := create("second")
	close(keyring.met)
	want := "first"
	if err := <-first; (err == nil) == (second == nil) {
		t.Fatalf("the saves ended %v and %v, and one should have been refused", err, second)
	} else if err != nil {
		want = "second"
	}
	if got := s.keyringOf(t, "twin"); got != want {
		t.Errorf("the keyring holds %q, and the %s was saved", got, want)
	}
}

func TestKeyringConnections(t *testing.T) {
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
	if got := b.settings(t); !got.GetKeyringAvailable() || got.GetKeyringError() != "" || got.GetFilePasswordCount() != 1 {
		t.Fatalf("settings = keyring %v %q, %d passwords in the file", got.GetKeyringAvailable(), got.GetKeyringError(), got.GetFilePasswordCount())
	}

	created, err := create(inKeyring(savedServer("warehouse", "hunter9")))
	if err != nil {
		t.Fatal(err)
	}
	if created.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING || created.GetFields().GetServer().HasPassword() {
		t.Errorf("created = %v", created)
	}
	if got := s.keyringOf(t, "warehouse"); got != "hunter9" {
		t.Errorf("the keyring holds %q", got)
	}
	if file := s.file(t); strings.Contains(file, "hunter9") || !strings.Contains(file, `"passwordStore": "keyring"`) {
		t.Errorf("the config file:\n%s", file)
	}
	if whole := b.whole(t, "warehouse"); whole.GetConnection().GetFields().GetServer().GetPassword() != "hunter9" || whole.GetSecretError() != "" {
		t.Errorf("the whole entry = %v", whole)
	}
	if got := b.settings(t).GetFilePasswordCount(); got != 1 {
		t.Errorf("%d passwords in the file, want the one it began with", got)
	}

	t.Run("a url is kept whole", func(t *testing.T) {
		const url = "postgres://app:hunter7@db.internal/app?sslmode=require"
		if _, err := create(inKeyring(savedURL("by-url", url))); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, "by-url"); got != url {
			t.Errorf("the keyring holds %q", got)
		}
		if file := s.file(t); strings.Contains(file, "hunter7") || !strings.Contains(file, `"url": "postgres://app@db.internal/app?sslmode=require"`) {
			t.Errorf("the config file:\n%s", file)
		}
		if whole := b.whole(t, "by-url"); whole.GetConnection().GetUrl() != url {
			t.Errorf("the whole entry = %v", whole)
		}
	})
	t.Run("nothing to keep is saved to the file", func(t *testing.T) {
		created, err := create(inKeyring(savedServer("open", "")))
		if err != nil {
			t.Fatal(err)
		}
		if created.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_UNSPECIFIED || s.keyringOf(t, "open") != "" {
			t.Errorf("created = %v, the keyring holds %q", created, s.keyringOf(t, "open"))
		}
	})
	t.Run("a save the rules refuse leaves the keyring as it was", func(t *testing.T) {
		bad := inKeyring(savedServer("refused", "hunter1"))
		bad.GetFields().GetServer().SetTlsMode("no-such-mode")
		_, err := create(bad)
		wantCode(t, err, connect.CodeInvalidArgument)
		if got := s.keyringOf(t, "refused"); got != "" {
			t.Errorf("the keyring holds %q for a connection that was not saved", got)
		}
		bad.SetName("warehouse")
		wantCode(t, update("warehouse", bad), connect.CodeInvalidArgument)
		if got := s.keyringOf(t, "warehouse"); got != "hunter9" {
			t.Errorf("the keyring holds %q after an update that was refused, want hunter9", got)
		}
		_, err = create(inKeyring(savedServer("warehouse", "other")))
		wantCode(t, err, connect.CodeAlreadyExists)
		if got := s.keyringOf(t, "warehouse"); got != "hunter9" {
			t.Errorf("the keyring holds %q after a name that was taken, want hunter9", got)
		}
	})
	t.Run("a rename moves the secret", func(t *testing.T) {
		if err := update("warehouse", inKeyring(savedServer("depot", "hunter10"))); err != nil {
			t.Fatal(err)
		}
		if old, moved := s.keyringOf(t, "warehouse"), s.keyringOf(t, "depot"); old != "" || moved != "hunter10" {
			t.Errorf("the keyring holds %q under the old name and %q under the new", old, moved)
		}
	})
	t.Run("back to the file", func(t *testing.T) {
		if err := update("depot", savedServer("depot", "hunter11")); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, "depot"); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
		if file := s.file(t); !strings.Contains(file, `"password": "hunter11"`) {
			t.Errorf("the config file:\n%s", file)
		}
	})
	t.Run("a secret the keyring lost", func(t *testing.T) {
		if err := s.secrets.Delete(t.Context(), "by-url"); err != nil {
			t.Fatal(err)
		}
		whole := b.whole(t, "by-url")
		if want := `the system keyring has no password for "by-url"`; !strings.Contains(whole.GetSecretError(), want) {
			t.Errorf("secret_error = %q, want %s", whole.GetSecretError(), want)
		}
		if got := whole.GetConnection(); got.GetUrl() != "postgres://app@db.internal/app?sslmode=require" || got.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING {
			t.Errorf("the entry = %v", got)
		}
		_, err := b.db.Connect(t.Context(), saved("by-url"))
		wantCode(t, err, connect.CodeFailedPrecondition)
		if !strings.Contains(err.Error(), "edit the connection and enter it again") {
			t.Errorf("err = %v", err)
		}
		_, err = b.configs.ExportConfig(t.Context(), dbselectv1.ExportConfigRequest_builder{Connections: []string{"by-url"}, Secrets: proto.Bool(true)}.Build())
		wantCode(t, err, connect.CodeFailedPrecondition)
	})
	t.Run("a delete takes the secret", func(t *testing.T) {
		if _, err := create(inKeyring(savedServer("brief", "hunter12"))); err != nil {
			t.Fatal(err)
		}
		if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("brief")}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, "brief"); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
	})
	t.Run("an export carries the keyring's secret as its own", func(t *testing.T) {
		if _, err := create(inKeyring(savedServer("carried", "hunter13"))); err != nil {
			t.Fatal(err)
		}
		resp, err := b.configs.ExportConfig(t.Context(), dbselectv1.ExportConfigRequest_builder{Connections: []string{"carried"}, Secrets: proto.Bool(true)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.GetJson(); !strings.Contains(got, `"password": "hunter13"`) || strings.Contains(got, "passwordStore") {
			t.Errorf("the export:\n%s", got)
		}
	})
}

func TestMovePasswordsToKeyring(t *testing.T) {
	cfg := sqliteConfig(newFile(t))
	cfg.Connections = append(cfg.Connections,
		config.Connection{Name: "fields", Engine: "mysql", Host: "db.internal", Port: 3306, Database: "app", Username: "reader", Password: "hunter2"},
		config.Connection{Name: "open", Engine: "mysql", Host: "db.internal", Port: 3306, Database: "app", Username: "reader"},
		config.Connection{Name: "kept", Engine: "mysql", Host: "db.internal", Port: 3306, Database: "app", Username: "reader", PasswordStore: config.PasswordStoreKeyring},
	)
	s := start(t, cfg)
	b := s.browser(t)
	move := func() uint32 {
		t.Helper()
		resp, err := b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetMovedCount()
	}
	if got := b.settings(t).GetFilePasswordCount(); got != 2 {
		t.Fatalf("%d passwords in the file, want 2", got)
	}
	if got := move(); got != 2 {
		t.Fatalf("moved %d, want 2", got)
	}
	if fields, remote := s.keyringOf(t, "fields"), s.keyringOf(t, "remote"); fields != "hunter2" || remote != "postgres://admin:hunter2@db.example.com/prod" {
		t.Errorf("the keyring holds %q and %q", fields, remote)
	}
	if file := s.file(t); strings.Contains(file, "hunter2") || strings.Count(file, `"passwordStore": "keyring"`) != 3 {
		t.Errorf("the config file:\n%s", file)
	}
	if got := b.settings(t).GetFilePasswordCount(); got != 0 {
		t.Errorf("%d passwords left in the file", got)
	}
	if got := b.whole(t, "remote").GetConnection().GetUrl(); got != "postgres://admin:hunter2@db.example.com/prod" {
		t.Errorf("the moved url reads back as %q", got)
	}
	if got := move(); got != 0 {
		t.Errorf("a second move moved %d", got)
	}
}

// noKeyring is a machine without one.
type noKeyring struct{}

var errNoKeyring = errors.Join(secret.ErrUnavailable, errors.New("no session bus"))

func (noKeyring) Available(context.Context) error             { return errNoKeyring }
func (noKeyring) Get(context.Context, string) (string, error) { return "", errNoKeyring }
func (noKeyring) Set(context.Context, string, string) error   { return errNoKeyring }
func (noKeyring) Delete(context.Context, string) error        { return errNoKeyring }
func (noKeyring) Settle(context.Context)                      {}

// forgetful is a keyring whose program ends before it has written what it was given.
type forgetful struct{ secret.Store }

func (f forgetful) Settle(ctx context.Context) {
	for _, name := range []string{"remote", "fields"} {
		_ = f.Delete(ctx, name)
	}
}

// TestKeyringThatForgets keeps each password in the file until the keyring has it for good.
func TestKeyringThatForgets(t *testing.T) {
	cfg := sqliteConfig(newFile(t))
	fields := config.Connection{Name: "fields", Engine: "mysql", Host: "db.internal", Port: 3306, Database: "app", Username: "reader", Password: "hunter3"}
	cfg.Connections = append(cfg.Connections, fields)
	s := startOn(t, cfg, drivers.All(nil), forgetful{secret.File(filepath.Join(t.TempDir(), "keyring.json"))})
	b := s.browser(t)
	if _, err := s.store.Update(func(*config.Config) error { return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("fields"), Connection: inKeyring(savedServer("fields", "hunter3"))}.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	if file := s.file(t); !strings.Contains(file, `"password": "hunter3"`) || !strings.Contains(file, "hunter2") || strings.Contains(file, "passwordStore") {
		t.Errorf("the config file:\n%s", file)
	}
}

func TestNoKeyring(t *testing.T) {
	cfg := sqliteConfig(newFile(t))
	cfg.Connections = append(cfg.Connections, config.Connection{Name: "kept", Engine: "mysql", Host: "db.internal", Port: 3306, Database: "app", Username: "reader", PasswordStore: config.PasswordStoreKeyring})
	s := startOn(t, cfg, drivers.All(nil), noKeyring{})
	b := s.browser(t)
	if got := b.settings(t); got.GetKeyringAvailable() || !strings.Contains(got.GetKeyringError(), "this machine has no keyring dbSelect can reach") {
		t.Errorf("settings = keyring %v, %q", got.GetKeyringAvailable(), got.GetKeyringError())
	}
	_, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: inKeyring(savedServer("warehouse", "hunter9"))}.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	if want := `the password of "warehouse" was not saved to the system keyring: this machine has no keyring dbSelect can reach`; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %s", err, want)
	}
	if _, saved := s.store.Config().Connection("warehouse"); saved {
		t.Error("the connection was saved without its password")
	}
	if _, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: savedServer("warehouse", "hunter9")}.Build()); err != nil {
		t.Fatalf("to the file: %v", err)
	}
	if whole := b.whole(t, "kept"); !strings.Contains(whole.GetSecretError(), `the password of "kept" was not read from the system keyring`) {
		t.Errorf("secret_error = %q", whole.GetSecretError())
	}
	// With no keyring, an imported password stays where the file had it.
	imported := `{"connections":[{"name":"imported","engine":"mysql","host":"db.internal","database":"app","username":"reader","password":"hunter3"}]}`
	if _, err := b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(imported), Connections: []string{"imported"}}.Build()); err != nil {
		t.Fatal(err)
	}
	if file := s.file(t); !strings.Contains(file, `"password": "hunter3"`) {
		t.Errorf("the config file:\n%s", file)
	}
	_, err = b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
	wantCode(t, err, connect.CodeFailedPrecondition)
	if file := s.file(t); !strings.Contains(file, `"password": "hunter3"`) || !strings.Contains(file, `"password": "hunter9"`) {
		t.Errorf("a move that failed changed the config file:\n%s", file)
	}
}
