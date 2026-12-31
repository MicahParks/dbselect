package server

import (
	"crypto/aes"
	"crypto/cipher"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/secret"
)

const (
	toolSources = `{"connections":{
		"a":{"provider":"postgresql","driver":"postgres-jdbc","name":"warehouse","configuration":{"host":"db.example.com","port":"5432","database":"app"}},
		"b":{"provider":"mysql","driver":"mysql8","name":"notes","configuration":{"host":"my.example.com","port":"3306","database":"shop","user":"reader","properties":{"useCompression":"true"}}},
		"c":{"provider":"snowflake","driver":"snowflake_jdbc","name":"lakehouse","configuration":{"host":"acme.example.com"}},
		"d":{"provider":"redis","driver":"redis","name":"cache","read-only":true,"configuration":{"configurationType":"URL","url":"redis://:hunter2-redis@cache.example.com:6379/0"}}
	}}`
	toolCredentials = `{"a":{"#connection":{"user":"reader","password":"hunter2-tool"}}}`
)

// toolHome gives the server a home with DBeaver's files in it, and nothing of the machine's own.
func toolHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(name, home)
	}
	for _, name := range []string{"APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "HOST_XDG_CONFIG_HOME"} {
		t.Setenv(name, "")
	}
	data := filepath.Join(home, "DBeaver")
	t.Setenv("DBEAVER_DATA", data)
	project := filepath.Join(data, "workspace6", "General", ".dbeaver")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	// The key is DBeaver's own, in its source.
	block, err := aes.NewCipher([]byte{0xba, 0xbb, 0x4a, 0x9f, 0x77, 0x4a, 0xb8, 0x53, 0xc9, 0x6c, 0x2d, 0x65, 0x3d, 0xfe, 0x54, 0x4a})
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(toolCredentials)%aes.BlockSize
	text := []byte(toolCredentials + strings.Repeat(string(rune(pad)), pad))
	vector := make([]byte, aes.BlockSize)
	cipher.NewCBCEncrypter(block, vector).CryptBlocks(text, text)
	for name, content := range map[string][]byte{"data-sources.json": []byte(toolSources), "credentials-config.json": append(vector, text...)} {
		if err := os.WriteFile(filepath.Join(project, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return project
}

func (b *browser) toolFile(t *testing.T, passwords bool) *dbselectv1.ToolFile {
	t.Helper()
	resp, err := b.configs.FindToolConnections(t.Context(), dbselectv1.FindToolConnectionsRequest_builder{Passwords: proto.Bool(passwords)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if text, err := protojson.Marshal(resp); err != nil || strings.Contains(string(text), "hunter2") {
		t.Fatalf("the list carries a password, or cannot be written: %v", err)
	}
	if len(resp.GetFiles()) != 1 || len(resp.GetPlaces()) != 4 {
		t.Fatalf("%d files in %d places", len(resp.GetFiles()), len(resp.GetPlaces()))
	}
	return resp.GetFiles()[0]
}

func toolIDs(t *testing.T, f *dbselectv1.ToolFile, names ...string) []string {
	t.Helper()
	var ids []string
	for _, name := range names {
		i := slices.IndexFunc(f.GetConnections(), func(c *dbselectv1.ToolConnection) bool { return c.GetConnection().GetName() == name })
		if i < 0 {
			t.Fatalf("%s is not in the file", name)
		}
		ids = append(ids, f.GetConnections()[i].GetId())
	}
	return ids
}

func TestImportToolConnections(t *testing.T) {
	const dbeaver = dbselectv1.ExternalTool_EXTERNAL_TOOL_DBEAVER
	project := toolHome(t)
	tests := map[string]struct {
		passwords bool
		secrets   secret.Store
		wantStore dbselectv1.PasswordStore
		wantFrom  dbselectv1.ExternalTool
		wantCount uint32
	}{
		"without passwords":             {wantFrom: dbeaver, wantStore: dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING},
		"with passwords":                {passwords: true, wantCount: 2, wantStore: dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING},
		"with passwords and no keyring": {passwords: true, secrets: noKeyring{}, wantCount: 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.secrets == nil {
				tt.secrets = secret.File(filepath.Join(t.TempDir(), "keyring.json"))
			}
			s := startOn(t, sqliteConfig(newFile(t)), drivers.All(nil), tt.secrets)
			b := s.browser(t)
			file := b.toolFile(t, tt.passwords)
			if file.GetTool() != dbeaver || file.GetError() != "" || len(file.GetConnections()) != 4 {
				t.Fatalf("file = %v, %q, %d connections", file.GetTool(), file.GetError(), len(file.GetConnections()))
			}
			req := dbselectv1.ImportToolConnectionsRequest_builder{Passwords: proto.Bool(tt.passwords), Selections: []*dbselectv1.ToolSelection{
				dbselectv1.ToolSelection_builder{Path: proto.String(file.GetPath()), Ids: toolIDs(t, file, "warehouse", "notes", "cache")}.Build(),
			}}.Build()
			got, err := b.configs.ImportToolConnections(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			// The config already has a connection called notes.
			if names := savedNames(got.GetConnections()); names != "warehouse notes (DBeaver) cache" {
				t.Errorf("saved %q", names)
			}
			if got.GetPasswordCount() != tt.wantCount || got.GetPasswordStore() != tt.wantStore {
				t.Errorf("%d passwords in %v", got.GetPasswordCount(), got.GetPasswordStore())
			}
			warehouse := b.whole(t, "warehouse").GetConnection()
			want := ""
			if tt.passwords {
				want = "hunter2-tool"
			}
			if warehouse.GetImportedFrom() != tt.wantFrom || warehouse.GetFields().GetServer().GetPassword() != want {
				t.Errorf("warehouse is from %v, and its password is not the one expected", warehouse.GetImportedFrom())
			}
			keyring := tt.wantStore == dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING
			if keyring && s.keyringOf(t, "warehouse") != want {
				t.Error("the keyring does not hold the password expected")
			}
			if inFile := strings.Contains(s.file(t), "hunter2-"); inFile == keyring {
				t.Errorf("the config file holds a password: %v", inFile)
			}
			again := b.toolFile(t, tt.passwords)
			for _, c := range again.GetConnections() {
				if saved := c.GetSavedAs(); c.GetProblem() == "" && saved != c.GetConnection().GetName() && saved != c.GetConnection().GetName()+" (DBeaver)" {
					t.Errorf("%s is said to be saved as %q", c.GetConnection().GetName(), saved)
				}
			}

			// Saving the entry with a password ends the wait for one.
			warehouse.GetFields().GetServer().SetUsername("reader")
			warehouse.GetFields().GetServer().SetPassword("typed")
			if _, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("warehouse"), Connection: warehouse}.Build()); err != nil {
				t.Fatal(err)
			}
			if from := b.whole(t, "warehouse").GetConnection().GetImportedFrom(); from != 0 {
				t.Errorf("still waiting for a password: %v", from)
			}
		})
	}

	b := start(t, sqliteConfig(newFile(t))).browser(t)
	file := b.toolFile(t, false)
	refused := map[string]struct {
		selection *dbselectv1.ToolSelection
		want      connect.Code
	}{
		"another path":        {selection: dbselectv1.ToolSelection_builder{Path: proto.String("/etc/passwd"), Ids: []string{"x"}}.Build(), want: connect.CodeAborted},
		"another id":          {selection: dbselectv1.ToolSelection_builder{Path: proto.String(file.GetPath()), Ids: []string{"x"}}.Build(), want: connect.CodeAborted},
		"an engine it lacks":  {selection: dbselectv1.ToolSelection_builder{Path: proto.String(file.GetPath()), Ids: toolIDs(t, file, "lakehouse")}.Build(), want: connect.CodeInvalidArgument},
		"nothing":             {selection: dbselectv1.ToolSelection_builder{Path: proto.String(file.GetPath())}.Build(), want: connect.CodeInvalidArgument},
		"a file of no tool's": {selection: dbselectv1.ToolSelection_builder{Content: []byte("hello"), Ids: []string{"x"}}.Build(), want: connect.CodeInvalidArgument},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := b.configs.ImportToolConnections(t.Context(), dbselectv1.ImportToolConnectionsRequest_builder{Selections: []*dbselectv1.ToolSelection{tt.selection}}.Build())
			wantCode(t, err, tt.want)
		})
	}

	t.Run("the credentials file is unreadable", func(t *testing.T) {
		if os.Geteuid() <= 0 {
			t.Skip("every file is readable here")
		}
		if err := os.Chmod(filepath.Join(project, "credentials-config.json"), 0); err != nil {
			t.Fatal(err)
		}
		file := b.toolFile(t, false)
		req := dbselectv1.ImportToolConnectionsRequest_builder{Selections: []*dbselectv1.ToolSelection{
			dbselectv1.ToolSelection_builder{Path: proto.String(file.GetPath()), Ids: toolIDs(t, file, "warehouse")}.Build(),
		}}.Build()
		if _, err := b.configs.ImportToolConnections(t.Context(), req); err != nil || file.GetPasswordNote() != "" {
			t.Errorf("with passwords off: %v, %q", err, file.GetPasswordNote())
		}
		if file := b.toolFile(t, true); file.GetPasswordNote() == "" {
			t.Error("with passwords on, nothing says none was read")
		}
	})
}

func TestReadToolConnections(t *testing.T) {
	toolHome(t)
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	read, err := b.configs.ReadToolConnections(t.Context(), dbselectv1.ReadToolConnectionsRequest_builder{Content: []byte(toolSources), Passwords: proto.Bool(true)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if text, err := protojson.Marshal(read); err != nil || strings.Contains(string(text), "hunter2") {
		t.Fatalf("the list carries a password, or cannot be written: %v", err)
	}
	for _, c := range read.GetFile().GetConnections() {
		if got, want := c.GetHasPassword(), c.GetConnection().GetName() == "cache"; got != want {
			t.Errorf("%s: has a password %v, want %v", c.GetConnection().GetName(), got, want)
		}
	}
	got, err := b.configs.ImportToolConnections(t.Context(), dbselectv1.ImportToolConnectionsRequest_builder{Passwords: proto.Bool(true), Selections: []*dbselectv1.ToolSelection{
		dbselectv1.ToolSelection_builder{Content: []byte(toolSources), Ids: toolIDs(t, read.GetFile(), "cache")}.Build(),
	}}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if savedNames(got.GetConnections()) != "cache" || s.keyringOf(t, "cache") != "hunter2-redis" {
		t.Error("the file's own password was not saved with its connection")
	}
	_, err = b.configs.ReadToolConnections(t.Context(), dbselectv1.ReadToolConnectionsRequest_builder{Content: []byte(`{"password":"hunter2"}`)}.Build())
	if wantCode(t, err, connect.CodeInvalidArgument); strings.Contains(err.Error(), "hunter2") {
		t.Error("the error repeats the file")
	}
}
