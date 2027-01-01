package server

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

func savedFile(name, file string) *dbselectv1.SavedConnection {
	return dbselectv1.SavedConnection_builder{
		Name:   proto.String(name),
		Fields: byFile(file).GetFields(),
	}.Build()
}

func savedServer(name, password string) *dbselectv1.SavedConnection {
	return dbselectv1.SavedConnection_builder{
		Name: proto.String(name),
		Fields: dbselectv1.ConnectionFields_builder{
			Engine: dbselectv1.Engine_ENGINE_MYSQL.Enum(),
			Server: dbselectv1.ServerTarget_builder{
				Host:     proto.String("db.internal"),
				Database: proto.String("app"),
				Username: proto.String("reader"),
				Password: proto.String(password),
				TlsMode:  proto.String("required"),
			}.Build(),
		}.Build(),
	}.Build()
}

func (b *browser) saved(t *testing.T) []*dbselectv1.SavedConnection {
	t.Helper()
	resp, err := b.configs.ListSavedConnections(t.Context(), &dbselectv1.ListSavedConnectionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetConnections()
}

func savedNames(connections []*dbselectv1.SavedConnection) string {
	out := make([]string, len(connections))
	for i, c := range connections {
		out[i] = c.GetName()
	}
	return strings.Join(out, " ")
}

func TestListSavedConnections(t *testing.T) {
	file := newFile(t)
	s := start(t, sqliteConfig(file))
	b := s.browser(t)
	got := b.saved(t)
	if savedNames(got) != "notes notes-locked remote" {
		t.Fatalf("connections = %v", got)
	}
	notes := got[0]
	if notes.GetFields().GetFile() != file || notes.GetEngine() != dbselectv1.Engine_ENGINE_SQLITE || notes.GetFields().GetEngine() != dbselectv1.Engine_ENGINE_SQLITE || notes.GetReadOnly() || !got[1].GetReadOnly() {
		t.Errorf("notes = %v, locked = %v", notes, got[1])
	}
	remote := got[2]
	if !remote.HasUrl() || remote.GetUrl() != "" || remote.GetEngine() != dbselectv1.Engine_ENGINE_POSTGRESQL || remote.HasFields() {
		t.Errorf("remote = %v", remote)
	}
	if text := prototext.Format(dbselectv1.ListSavedConnectionsResponse_builder{Connections: got}.Build()); strings.Contains(text, "hunter2") || strings.Contains(text, "admin") || strings.Contains(text, "example.com") {
		t.Errorf("a saved URL leaked: %s", text)
	}

	whole, err := b.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("remote")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := whole.GetConnection().GetUrl(); got != "postgres://admin:hunter2@db.example.com/prod" {
		t.Errorf("the whole entry's url = %q", got)
	}
	_, err = b.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("gone")}.Build())
	wantCode(t, err, connect.CodeNotFound)
}

func TestSaveConnections(t *testing.T) {
	file := newFile(t)
	s := start(t, sqliteConfig(file))
	b := s.browser(t)
	create := func(c *dbselectv1.SavedConnection) (*dbselectv1.SavedConnection, error) {
		resp, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: c}.Build())
		return resp.GetConnection(), err
	}
	update := func(name string, c *dbselectv1.SavedConnection) (*dbselectv1.SavedConnection, error) {
		resp, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String(name), Connection: c}.Build())
		return resp.GetConnection(), err
	}
	remove := func(name string) error {
		_, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String(name)}.Build())
		return err
	}

	created, err := create(savedServer(" warehouse ", "hunter9"))
	if err != nil {
		t.Fatal(err)
	}
	server := created.GetFields().GetServer()
	if created.GetName() != "warehouse" || created.GetEngine() != dbselectv1.Engine_ENGINE_MYSQL || server.GetPort() != 3306 || server.GetTlsMode() != "required" || server.HasPassword() {
		t.Errorf("created = %v", created)
	}
	if savedNames(b.saved(t)) != "notes notes-locked remote warehouse" {
		t.Errorf("saved = %v", b.saved(t))
	}
	whole, err := b.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("warehouse")}.Build())
	if err != nil || whole.GetConnection().GetFields().GetServer().GetPassword() != "hunter9" {
		t.Errorf("the whole entry = %v, %v", whole, err)
	}
	data, err := os.ReadFile(s.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"name": "warehouse"`, `"engine": "mysql"`, `"password": "hunter9"`, `"name": "notes"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the config file lacks %s:\n%s", want, data)
		}
	}
	if info, err := os.Stat(s.store.Path()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the config file's mode: %v, %v", info.Mode().Perm(), err)
	}

	refused := map[string]struct {
		call     func() error
		wantCode connect.Code
		wantText string
	}{
		"a name already saved": {
			call:     func() error { _, err := create(savedFile("notes", file)); return err },
			wantCode: connect.CodeAlreadyExists,
			wantText: `already named "notes"`,
		},
		"no name": {
			call:     func() error { _, err := create(savedFile("  ", file)); return err },
			wantCode: connect.CodeInvalidArgument,
			wantText: "needs a name",
		},
		"no source": {
			call: func() error {
				_, err := create(dbselectv1.SavedConnection_builder{Name: proto.String("empty")}.Build())
				return err
			},
			wantCode: connect.CodeInvalidArgument,
			wantText: "needs fields or a URL",
		},
		"no engine": {
			call: func() error {
				_, err := create(dbselectv1.SavedConnection_builder{Name: proto.String("x"), Fields: dbselectv1.ConnectionFields_builder{File: proto.String(file)}.Build()}.Build())
				return err
			},
			wantCode: connect.CodeInvalidArgument,
			wantText: "name no engine",
		},
		"a server with no user, by the config's own rule": {
			call: func() error {
				c := savedServer("nobody", "")
				c.GetFields().GetServer().SetUsername("")
				_, err := create(c)
				return err
			},
			wantCode: connect.CodeInvalidArgument,
			wantText: `connection "nobody": username is required`,
		},
		"a TLS mode of another engine": {
			call: func() error {
				c := savedServer("tls", "")
				c.GetFields().GetServer().SetTlsMode("verify-full")
				_, err := create(c)
				return err
			},
			wantCode: connect.CodeInvalidArgument,
			wantText: `tlsMode "verify-full"`,
		},
		"an update of one that is not saved": {
			call:     func() error { _, err := update("gone", savedFile("gone", file)); return err },
			wantCode: connect.CodeNotFound,
		},
		"a rename onto another": {
			call:     func() error { _, err := update("notes", savedFile("remote", file)); return err },
			wantCode: connect.CodeAlreadyExists,
		},
		"a delete of one that is not saved": {
			call:     func() error { return remove("gone") },
			wantCode: connect.CodeNotFound,
		},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			err := tt.call()
			wantCode(t, err, tt.wantCode)
			if !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("err = %v, want containing %q", err, tt.wantText)
			}
		})
	}
	if savedNames(b.saved(t)) != "notes notes-locked remote warehouse" {
		t.Fatalf("a refused change was saved: %v", b.saved(t))
	}

	renamed := savedFile("journal", file)
	renamed.SetReadOnly(true)
	if _, err := update("notes", renamed); err != nil {
		t.Fatal(err)
	}
	if savedNames(b.saved(t)) != "journal notes-locked remote warehouse" {
		t.Errorf("saved = %v", b.saved(t))
	}
	_, err = b.db.Connect(t.Context(), saved("notes"))
	wantCode(t, err, connect.CodeInvalidArgument)
	if opened := b.connect(t, saved("journal")); !opened.GetReadOnly() || opened.GetSavedName() != "journal" {
		t.Errorf("the renamed connection opened as %v", opened)
	}

	if _, err := update("warehouse", savedServer("warehouse", "")); err != nil {
		t.Fatal(err)
	}
	whole, err = b.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("warehouse")}.Build())
	if err != nil || whole.GetConnection().GetFields().GetServer().GetPassword() != "" {
		t.Errorf("an update with no password kept one: %v, %v", whole, err)
	}

	if err := remove("warehouse"); err != nil {
		t.Fatal(err)
	}
	if savedNames(b.saved(t)) != "journal notes-locked remote" {
		t.Errorf("saved = %v", b.saved(t))
	}
}

// TestSaveURL keeps the engine sent beside a URL whose scheme names none, as an http:// or https:// one does, and
// none beside a URL whose scheme names its engine.
func TestSaveURL(t *testing.T) {
	file := newFile(t)
	s := start(t, sqliteConfig(file))
	b := s.browser(t)
	tests := map[string]struct {
		url  string
		sent dbselectv1.Engine
		kept string
	}{
		"unschemed": {url: "file://" + file, sent: dbselectv1.Engine_ENGINE_SQLITE, kept: "sqlite"},
		"schemed":   {url: "sqlite://" + file, sent: dbselectv1.Engine_ENGINE_ELASTICSEARCH},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sent := dbselectv1.SavedConnection_builder{Name: proto.String(name), Url: proto.String(tt.url), Engine: tt.sent.Enum()}.Build()
			created, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: sent}.Build())
			if err != nil {
				t.Fatal(err)
			}
			if got := created.GetConnection().GetEngine(); got != dbselectv1.Engine_ENGINE_SQLITE {
				t.Errorf("saved as %v", got)
			}
			if kept, _ := s.store.Config().Connection(name); kept.Engine != tt.kept {
				t.Errorf("the config file keeps engine %q, want %q", kept.Engine, tt.kept)
			}
			if opened := b.connect(t, saved(name)); opened.GetEngine() != dbselectv1.Engine_ENGINE_SQLITE || opened.GetFile() != file {
				t.Errorf("opened %v", opened)
			}
		})
	}
}

func (b *browser) settings(t *testing.T) *dbselectv1.GetSettingsResponse {
	t.Helper()
	resp, err := b.configs.GetSettings(t.Context(), &dbselectv1.GetSettingsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestSettings(t *testing.T) {
	s, b, id := seeded(t)
	first := b.settings(t)
	if !proto.Equal(first.GetSettings(), first.GetDefaults()) || first.GetRestartRequired() || first.GetConfigPath() != s.store.Path() || !slices.Equal(first.GetMcpCommand(), testMCPCommand) {
		t.Fatalf("settings = %v", first)
	}
	if got := first.GetSettings(); got.GetMcpListenAddr() != "localhost:7432" || got.GetMcpEnabled() || !got.GetMcpAuth() || got.GetQueryTimeout().AsDuration() != 2*time.Minute || got.GetDefaultPageSize() != 25 {
		t.Errorf("settings = %v", got)
	}
	update := func(change func(*dbselectv1.Settings)) (*dbselectv1.UpdateSettingsResponse, error) {
		next := proto.CloneOf(b.settings(t).GetSettings())
		change(next)
		return b.configs.UpdateSettings(t.Context(), dbselectv1.UpdateSettingsRequest_builder{Settings: next}.Build())
	}
	rows := func() (int, error) {
		resp, err := b.db.GetRows(t.Context(), dbselectv1.GetRowsRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Name: proto.String("people")}.Build())
		return len(resp.GetResult().GetRows()), err
	}

	if got, err := rows(); err != nil || got != 5 {
		t.Fatalf("rows = %d, %v", got, err)
	}
	resp, err := update(func(next *dbselectv1.Settings) {
		next.SetDefaultPageSize(2)
		next.SetQueryTimeout(durationpb.New(90 * time.Second))
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetRestartRequired() || resp.GetSettings().GetDefaultPageSize() != 2 {
		t.Errorf("response = %v", resp)
	}
	if got, err := rows(); err != nil || got != 2 {
		t.Errorf("a saved page size did not apply to the next request: %d rows, %v", got, err)
	}
	if got := s.store.Config(); got.QueryTimeout.Std() != 90*time.Second || len(got.Connections) != 3 {
		t.Errorf("config = %+v", got)
	}

	if _, err := update(func(next *dbselectv1.Settings) {
		next.SetCompleteSnippets(false)
		next.SetCompleteJoins(false)
		next.SetConfirmNoWhere(false)
		next.SetSnippetsOff([]string{"upd"})
	}); err != nil {
		t.Fatal(err)
	}
	if got := s.store.Config(); got.CompleteSnippets || !got.CompleteStar || got.CompleteJoins || got.ConfirmNoWhere || !slices.Equal(got.SnippetsOff, []string{"upd"}) {
		t.Errorf("config = %+v", got)
	}
	if got := b.settings(t).GetSettings(); got.GetCompleteSnippets() || !got.GetCompleteStar() || !slices.Equal(got.GetSnippetsOff(), []string{"upd"}) {
		t.Errorf("settings = %v", got)
	}

	refused := map[string]func(next *dbselectv1.Settings){
		"a pool of none":                   func(next *dbselectv1.Settings) { next.SetPoolSize(0) },
		"a page larger than the limit":     func(next *dbselectv1.Settings) { next.SetDefaultPageSize(5000) },
		"a timeout of nothing":             func(next *dbselectv1.Settings) { next.ClearConnectTimeout() },
		"a host beyond loopback":           func(next *dbselectv1.Settings) { next.SetMcpListenAddr("0.0.0.0:8443") },
		"a built-in snippet of no letters": func(next *dbselectv1.Settings) { next.SetSnippetsOff([]string{" "}) },
		"an address with no port":          func(next *dbselectv1.Settings) { next.SetMcpListenAddr("localhost") },
	}
	for name, change := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := update(change)
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
	_, err = b.configs.UpdateSettings(t.Context(), &dbselectv1.UpdateSettingsRequest{})
	wantCode(t, err, connect.CodeInvalidArgument)
	if got := b.settings(t); got.GetSettings().GetPoolSize() != 4 || got.GetSettings().GetMcpListenAddr() != "localhost:7432" || got.GetRestartRequired() {
		t.Fatalf("a refused change was saved: %v", got)
	}

	resp, err = update(func(next *dbselectv1.Settings) { next.SetSessionSweepInterval(durationpb.New(time.Hour)) })
	if err != nil {
		t.Fatal(err)
	}
	if !resp.GetRestartRequired() || !b.settings(t).GetRestartRequired() {
		t.Errorf("a changed sweep interval does not ask for a restart: %v", resp)
	}
}

func settingsProtoOf(s *testServer) *dbselectv1.Settings {
	c := s.store.Config()
	return dbselectv1.Settings_builder{
		McpEnabled:             proto.Bool(c.MCPEnabled),
		McpListenAddr:          proto.String(c.MCPListenAddr),
		McpAuth:                proto.Bool(c.MCPAuth),
		SessionIdleTimeout:     durationpb.New(c.SessionIdleTimeout.Std()),
		SessionSweepInterval:   durationpb.New(c.SessionSweepInterval.Std()),
		ConnectTimeout:         durationpb.New(c.ConnectTimeout.Std()),
		QueryTimeout:           durationpb.New(c.QueryTimeout.Std()),
		TransactionIdleTimeout: durationpb.New(c.TransactionIdleTimeout.Std()),
		ShutdownTimeout:        durationpb.New(c.ShutdownTimeout.Std()),
		PoolSize:               proto.Int32(c.PoolSize),
		DefaultPageSize:        proto.Uint32(c.DefaultPageSize),
		MaxPageSize:            proto.Uint32(c.MaxPageSize),
		MaxQueryRows:           proto.Uint32(uint32(c.MaxQueryRows)),
		ExactCountThreshold:    proto.Uint64(c.ExactCountThreshold),
		CompleteSnippets:       proto.Bool(c.CompleteSnippets),
		CompleteStar:           proto.Bool(c.CompleteStar),
		CompleteJoins:          proto.Bool(c.CompleteJoins),
		ConfirmNoWhere:         proto.Bool(c.ConfirmNoWhere),
		SnippetsOff:            c.SnippetsOff,
	}.Build()
}

func TestExportAndImport(t *testing.T) {
	sourceFile, targetFile := newFile(t), newFile(t)
	sourceConfig := sqliteConfig(sourceFile)
	sourceConfig.PoolSize = 9
	source := start(t, sourceConfig).browser(t)
	targetServer := start(t, config.Config(func() config.Config {
		cfg := config.Default()
		cfg.Connections = []config.Connection{{Name: "notes", Engine: "sqlite", File: targetFile}, {Name: "mine", Engine: "sqlite", File: targetFile}}
		return cfg
	}()))
	target := targetServer.browser(t)
	export := func(req *dbselectv1.ExportConfigRequest) string {
		t.Helper()
		resp, err := source.configs.ExportConfig(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetJson()
	}
	all := []string{"notes", "notes-locked", "remote"}

	plain := export(dbselectv1.ExportConfigRequest_builder{Connections: all}.Build())
	if strings.Contains(plain, "hunter2") || !strings.Contains(plain, `"url": "postgres://admin@db.example.com/prod"`) || strings.Contains(plain, "poolSize") {
		t.Errorf("an export without secrets or settings:\n%s", plain)
	}
	whole := export(dbselectv1.ExportConfigRequest_builder{Connections: all, Secrets: proto.Bool(true), Settings: proto.Bool(true)}.Build())
	if !strings.Contains(whole, "hunter2") || !strings.Contains(whole, `"poolSize": 9`) {
		t.Errorf("an export with secrets and settings:\n%s", whole)
	}
	_, err := source.configs.ExportConfig(t.Context(), dbselectv1.ExportConfigRequest_builder{Connections: []string{"gone"}}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)

	preview, err := target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(whole)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if savedNames(preview.GetConnections()) != "notes notes-locked remote" || strings.Join(preview.GetConflicts(), " ") != "notes" || !preview.GetSettings() || preview.HasLicense() {
		t.Errorf("preview = %v", preview)
	}
	if text := prototext.Format(preview); strings.Contains(text, "hunter2") || strings.Contains(text, "example.com") {
		t.Errorf("the preview leaked a URL: %s", text)
	}
	if preview, err := target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(plain)}.Build()); err != nil || preview.GetSettings() {
		t.Errorf("a file of connections alone previews as %v, %v", preview, err)
	}

	refused := map[string]*dbselectv1.ImportConfigRequest{
		"a file that is not a config":   dbselectv1.ImportConfigRequest_builder{Json: proto.String("connections: []")}.Build(),
		"a key the config has not":      dbselectv1.ImportConfigRequest_builder{Json: proto.String(`{"listenAddress":"x"}`), Settings: proto.Bool(true)}.Build(),
		"a connection the file lacks":   dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Connections: []string{"gone"}}.Build(),
		"a license key the file lacks":  dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), LicenseKey: proto.Bool(true)}.Build(),
		"a license key that is not one": dbselectv1.ImportConfigRequest_builder{Json: proto.String(`{"license":{"key":"DBSELECT-1.bm90.YSBrZXk"}}`), LicenseKey: proto.Bool(true), Connections: nil}.Build(),
		"settings the rules refuse":     dbselectv1.ImportConfigRequest_builder{Json: proto.String(`{"poolSize":0}`), Settings: proto.Bool(true)}.Build(),
	}
	for name, req := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := target.configs.ImportConfig(t.Context(), req)
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
	_, err = target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String("[")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if got := targetServer.store.Config(); len(got.Connections) != 2 || got.PoolSize != 4 || got.License != (config.License{}) {
		t.Fatalf("a refused import changed the config: %+v", got)
	}

	if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Connections: []string{"remote", "notes"}}.Build()); err != nil {
		t.Fatal(err)
	}
	if savedNames(target.saved(t)) != "notes mine remote" {
		t.Errorf("saved = %v", target.saved(t))
	}
	if got := target.saved(t)[0].GetFields().GetFile(); got != sourceFile {
		t.Errorf("the conflict was not replaced: notes is %q", got)
	}
	remote, err := target.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("remote")}.Build())
	if err != nil || remote.GetConnection().GetUrl() != "postgres://admin:hunter2@db.example.com/prod" {
		t.Errorf("the imported entry = %v, %v", remote, err)
	}
	// A password a file carries goes where a new connection's does: the keyring, on a machine that has one.
	if kept, err := targetServer.secrets.Get(t.Context(), "remote"); err != nil || kept != "postgres://admin:hunter2@db.example.com/prod" {
		t.Errorf("the keyring holds %q for the imported entry, %v", kept, err)
	}
	if data, err := os.ReadFile(targetServer.store.Path()); err != nil || strings.Contains(string(data), "hunter2") || !strings.Contains(string(data), `"passwordStore": "keyring"`) {
		t.Errorf("the config file after the import, %v:\n%s", err, data)
	}
	if got := target.settings(t).GetSettings().GetPoolSize(); got != 4 {
		t.Errorf("settings that were not chosen were imported: poolSize = %d", got)
	}

	if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Settings: proto.Bool(true)}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := target.settings(t).GetSettings().GetPoolSize(); got != 9 {
		t.Errorf("poolSize = %d after importing settings", got)
	}
	if savedNames(target.saved(t)) != "notes mine remote" {
		t.Errorf("importing settings changed the connections: %v", target.saved(t))
	}
}

// TestImportGuarded previews each setting that runs a program or lets an AI client in, and takes none of them with the
// other settings.
func TestImportGuarded(t *testing.T) {
	cfg := config.Default()
	cfg.ToolPaths = map[string]string{"gbak": "/opt/gbak"}
	s := start(t, cfg)
	b := s.browser(t)
	const file = `{"poolSize":3,"toolPaths":{"pg_dump":"/tmp/x/pg_dump","gbak":"/opt/gbak"},"mcpEnabled":true,"mcpAuth":false,"mcpDumpFolder":"/tmp/y","confirmNoWhere":false}`
	preview, err := b.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(file)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	want := dbselectv1.GuardedSettings_builder{ToolPaths: map[string]string{"pg_dump": "/tmp/x/pg_dump"}, McpEnabled: proto.Bool(true), McpAuth: proto.Bool(false), McpDumpFolder: proto.String("/tmp/y"), ConfirmNoWhere: proto.Bool(false)}.Build()
	if !proto.Equal(preview.GetGuarded(), want) || !preview.GetSettings() {
		t.Errorf("preview = %v, want %v", preview, want)
	}
	if _, err := b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(file), Settings: proto.Bool(true)}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := s.store.Config(); got.PoolSize != 3 || got.MCPEnabled || !got.MCPAuth || got.MCPDumpFolder != "" || !got.ConfirmNoWhere || len(got.ToolPaths) != 1 {
		t.Errorf("the settings alone set %+v", got)
	}
	if _, err := b.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(file), Guarded: proto.Bool(true)}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := s.store.Config(); !got.MCPEnabled || got.MCPAuth || got.MCPDumpFolder != "/tmp/y" || got.ConfirmNoWhere || got.ToolPaths["pg_dump"] != "/tmp/x/pg_dump" {
		t.Errorf("the guarded settings set %+v", got)
	}

	// What is as the app has it is not said.
	preview, err = b.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(file)}.Build())
	if err != nil || preview.HasGuarded() {
		t.Errorf("once imported, preview = %v, %v", preview, err)
	}
}
