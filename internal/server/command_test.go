package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// byCommand is c with its password printed by argv.
func byCommand(c *dbselectv1.SavedConnection, argv ...string) *dbselectv1.SavedConnection {
	c.SetPasswordStore(dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND)
	c.SetPasswordCommand(argv)
	return c
}

func TestCommandConnections(t *testing.T) {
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
	// The command leaves a file where it ran, and fails: only a connect may run it.
	ran := filepath.Join(t.TempDir(), "ran")
	argv := []string{"sh", "-c", `touch "$0"; echo 'the vault is locked' >&2; exit 1`, ran}
	hasRun := func() bool {
		_, err := os.Stat(ran)
		return err == nil
	}

	created, err := create(byCommand(savedServer("warehouse", ""), argv...))
	if err != nil {
		t.Fatal(err)
	}
	if created.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND || !slices.Equal(created.GetPasswordCommand(), argv) {
		t.Errorf("created = %v", created)
	}
	if file := s.file(t); !strings.Contains(file, `"passwordCommand": [`) || strings.Contains(file, "passwordStore") {
		t.Errorf("the config file:\n%s", file)
	}
	if got := s.keyringOf(t, "warehouse"); got != "" {
		t.Errorf("the keyring holds %q", got)
	}
	listed := b.saved(t)
	if at := slices.IndexFunc(listed, func(c *dbselectv1.SavedConnection) bool { return c.GetName() == "warehouse" }); at < 0 || !slices.Equal(listed[at].GetPasswordCommand(), argv) {
		t.Errorf("listed = %v", listed)
	}
	if whole := b.whole(t, "warehouse"); !slices.Equal(whole.GetConnection().GetPasswordCommand(), argv) || whole.GetSecretError() != "" || whole.GetConnection().GetFields().GetServer().GetPassword() != "" {
		t.Errorf("the whole entry = %v", whole)
	}
	for name, secrets := range map[string]bool{"with secrets": true, "without secrets": false} {
		resp, err := b.configs.ExportConfig(t.Context(), dbselectv1.ExportConfigRequest_builder{Connections: []string{"warehouse"}, Secrets: proto.Bool(secrets)}.Build())
		if err != nil {
			t.Fatalf("an export %s: %v", name, err)
		}
		if got := resp.GetJson(); !strings.Contains(got, `"passwordCommand": [`) {
			t.Errorf("an export %s lacks the command:\n%s", name, got)
		}
	}
	if hasRun() {
		t.Fatal("the command ran before any connect")
	}

	t.Run("a connect runs it, and says what it wrote when it fails", func(t *testing.T) {
		_, err := b.db.Connect(t.Context(), saved("warehouse"))
		wantCode(t, err, connect.CodeFailedPrecondition)
		if want := `the password of "warehouse" was not read from its command: the vault is locked`; !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %s", err, want)
		}
		if !hasRun() {
			t.Error("the command did not run")
		}
	})
	t.Run("a command and a password are refused", func(t *testing.T) {
		_, err := create(byCommand(savedServer("both", "hunter1"), argv...))
		wantCode(t, err, connect.CodeInvalidArgument)
		if want := "password cannot be combined with passwordCommand"; !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %s", err, want)
		}
	})
	t.Run("the store without a command is refused", func(t *testing.T) {
		_, err := create(byCommand(savedServer("empty", "")))
		wantCode(t, err, connect.CodeInvalidArgument)
		if want := "the command is empty"; !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %s", err, want)
		}
	})
	t.Run("a command without its store is refused", func(t *testing.T) {
		stray := savedServer("stray", "hunter1")
		stray.SetPasswordCommand(argv)
		_, err := create(stray)
		wantCode(t, err, connect.CodeInvalidArgument)
	})
	t.Run("a url's command is saved beside the url without a password", func(t *testing.T) {
		if _, err := create(byCommand(savedURL("by-url", "postgres://app@db.internal/app"), "pass", "show", "db-url")); err != nil {
			t.Fatal(err)
		}
		_, err := create(byCommand(savedURL("by-url-2", "postgres://app:hunter7@db.internal/app"), "pass", "show", "db-url"))
		wantCode(t, err, connect.CodeInvalidArgument)
		if want := "url cannot hold a password with passwordCommand: the command prints the whole URL"; !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %s", err, want)
		}
	})
	t.Run("from the keyring to a command, and back", func(t *testing.T) {
		if _, err := create(inKeyring(savedServer("moving", "hunter9"))); err != nil {
			t.Fatal(err)
		}
		if err := update("moving", byCommand(savedServer("moving", ""), argv...)); err != nil {
			t.Fatal(err)
		}
		if got := s.keyringOf(t, "moving"); got != "" {
			t.Errorf("the keyring still holds %q", got)
		}
		if err := update("moving", inKeyring(savedServer("moving", "hunter10"))); err != nil {
			t.Fatal(err)
		}
		if got, entry := s.keyringOf(t, "moving"), b.whole(t, "moving").GetConnection(); got != "hunter10" || len(entry.GetPasswordCommand()) != 0 {
			t.Errorf("the keyring holds %q, the entry = %v", got, entry)
		}
	})
	t.Run("an import shows the command and saves it as the file has it", func(t *testing.T) {
		const file = `{"connections":[{"name":"imported","engine":"mysql","host":"db.internal","database":"app","username":"reader","passwordCommand":["op","read","op://Prod/my db/password"]}]}`
		preview, err := b.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(file)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"op", "read", "op://Prod/my db/password"}
		if got := preview.GetConnections()[0]; got.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND || !slices.Equal(got.GetPasswordCommand(), want) {
			t.Errorf("the preview = %v", got)
		}
		if _, err := b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(file), Connections: []string{"imported"}}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := b.whole(t, "imported").GetConnection(); got.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND || !slices.Equal(got.GetPasswordCommand(), want) {
			t.Errorf("imported = %v", got)
		}
		if got := s.keyringOf(t, "imported"); got != "" {
			t.Errorf("the keyring holds %q", got)
		}
	})
	t.Run("moving the file's passwords leaves a command alone", func(t *testing.T) {
		before := b.settings(t).GetFilePasswordCount()
		resp, err := b.configs.MovePasswordsToKeyring(t.Context(), &dbselectv1.MovePasswordsToKeyringRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetMovedCount() != before {
			t.Errorf("moved %d of the file's %d passwords", resp.GetMovedCount(), before)
		}
		if got := b.whole(t, "warehouse").GetConnection(); got.GetPasswordStore() != dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND {
			t.Errorf("warehouse = %v", got)
		}
	})
}
