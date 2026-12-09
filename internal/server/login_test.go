package server

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/secret"
)

// withLogin is c with an AI login of username, its password kept in store, and AI access.
func withLogin(c *dbselectv1.SavedConnection, access dbselectv1.McpAccess, username, password string, store dbselectv1.PasswordStore) *dbselectv1.SavedConnection {
	c.SetMcpAccess(access)
	c.SetMcpLogin(dbselectv1.McpLogin_builder{Username: proto.String(username), Password: proto.String(password), PasswordStore: store.Enum()}.Build())
	return c
}

func onSQLServer(c *dbselectv1.SavedConnection) *dbselectv1.SavedConnection {
	c.GetFields().SetEngine(dbselectv1.Engine_ENGINE_SQLSERVER)
	c.GetFields().GetServer().SetTlsMode("")
	return c
}

func TestAILogin(t *testing.T) {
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
		readOnly = dbselectv1.McpAccess_MCP_ACCESS_READ_ONLY
		keyring  = dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING
		file     = dbselectv1.PasswordStore_PASSWORD_STORE_UNSPECIFIED
	)

	created, err := create(withLogin(savedServer("warehouse", "own1"), readOnly, "dbselect_ai", "ai1", keyring))
	if err != nil {
		t.Fatal(err)
	}
	if l := created.GetMcpLogin(); l.GetUsername() != "dbselect_ai" || l.GetPasswordStore() != keyring || l.HasPassword() {
		t.Errorf("created login = %v", l)
	}
	if got := s.keyringOf(t, secret.AILogin("warehouse")); got != "ai1" {
		t.Errorf("the keyring holds %q for the AI login", got)
	}
	if f := s.file(t); strings.Contains(f, "ai1") || !strings.Contains(f, `"username": "dbselect_ai"`) {
		t.Errorf("the config file:\n%s", f)
	}
	if whole := b.whole(t, "warehouse"); whole.GetConnection().GetMcpLogin().GetPassword() != "ai1" || whole.GetConnection().GetFields().GetServer().GetPassword() != "own1" {
		t.Errorf("the whole entry = %v", whole)
	}
	list, err := b.configs.ListSavedConnections(t.Context(), &dbselectv1.ListSavedConnectionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list.GetConnections() {
		if c.GetMcpLogin().HasPassword() {
			t.Errorf("the list carries the AI login's password: %v", c)
		}
	}

	t.Run("a rename moves the AI login's secret", func(t *testing.T) {
		if err := update("warehouse", withLogin(savedServer("depot", "own1"), readOnly, "dbselect_ai", "ai2", keyring)); err != nil {
			t.Fatal(err)
		}
		if old, moved := s.keyringOf(t, secret.AILogin("warehouse")), s.keyringOf(t, secret.AILogin("depot")); old != "" || moved != "ai2" {
			t.Errorf("the keyring holds %q under the old name and %q under the new", old, moved)
		}
	})
	t.Run("dropping the AI login drops its secret", func(t *testing.T) {
		if err := update("depot", savedServer("depot", "own1")); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, secret.AILogin("depot")); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
	})
	t.Run("a delete takes the AI login's secret", func(t *testing.T) {
		if _, err := create(withLogin(savedServer("brief", "own"), readOnly, "dbselect_ai", "ai3", keyring)); err != nil {
			t.Fatal(err)
		}
		if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("brief")}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, secret.AILogin("brief")); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
	})
	t.Run("read-only access on an engine without the guard takes an AI login", func(t *testing.T) {
		unguarded := onSQLServer(savedServer("mssql", "own"))
		unguarded.SetMcpAccess(readOnly)
		_, err := create(unguarded)
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "give it an AI login that cannot write") {
			t.Errorf("err = %v", err)
		}
		if _, err := create(withLogin(onSQLServer(savedServer("mssql", "own")), readOnly, "dbselect_ai", "ai4", file)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the passwords page moves an AI login's password too", func(t *testing.T) {
		before := b.settings(t).GetFilePasswordCount()
		resp, err := b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetMovedCount() != before || b.settings(t).GetFilePasswordCount() != 0 {
			t.Errorf("moved %d of %d, %d left", resp.GetMovedCount(), before, b.settings(t).GetFilePasswordCount())
		}
		if got := s.keyringOf(t, secret.AILogin("mssql")); got != "ai4" {
			t.Errorf("the keyring holds %q for the AI login", got)
		}
	})
	t.Run("an AI login takes fields", func(t *testing.T) {
		_, err := create(withLogin(savedURL("by-url", "postgres://app@db.internal/app"), readOnly, "dbselect_ai", "ai5", file))
		wantCode(t, err, connect.CodeInvalidArgument)
	})
}
