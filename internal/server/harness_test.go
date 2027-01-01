package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/folder"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/mcpserver"
	"github.com/MicahParks/dbselect/internal/report"
	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/service"
	"github.com/MicahParks/dbselect/internal/session"
	"github.com/MicahParks/dbselect/internal/update"
)

const (
	indexHTML  = "<!doctype html><title>dbSelect</title>"
	assetJS    = "console.log('app')"
	faviconSVG = "<svg xmlns='http://www.w3.org/2000/svg'/>"
)

var testMCPCommand = []string{"/opt/dbselect/dbselect", "mcp"}

var dist = fstest.MapFS{
	"index.html":           {Data: []byte(indexHTML)},
	"assets/app-abc123.js": {Data: []byte(assetJS)},
	"favicon.svg":          {Data: []byte(faviconSVG)},
}

const seedSQL = `CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, score INTEGER);
INSERT INTO people (name, score) VALUES ('Ada', 9), ('Grace', 8), ('Alan', 7), ('Linus', 3), ('Margaret', 5);
CREATE TABLE nokey (v TEXT);
INSERT INTO nokey VALUES ('x');
CREATE VIEW scores AS SELECT name, score FROM people`

type testServer struct {
	approvals *approval.Broker
	url       string
	sessions  *session.Manager
	store     *config.Store
	// secrets stands in for the machine's keyring: a file of the test's own.
	secrets secret.Store
	mcp     *MCP
	reports *report.Reports
	usage   *report.Usage
	sender  *report.Sender
	updates *update.Checker
	// releaseKey signs the list of versions the update check of this server trusts.
	releaseKey ed25519.PrivateKey
}

// start serves cfg from a store whose file, in a directory of the test's own, is first written by a save.
func start(t *testing.T, cfg config.Config) *testServer {
	t.Helper()
	return startWith(t, cfg, drivers.All(nil))
}

func startWith(t *testing.T, cfg config.Config, drivers engine.Drivers) *testServer {
	t.Helper()
	return startOn(t, cfg, drivers, secret.File(filepath.Join(t.TempDir(), "keyring.json")))
}

// startOn serves cfg with secrets standing in for the machine's keyring.
func startOn(t *testing.T, cfg config.Config, drivers engine.Drivers, secrets secret.Store) *testServer {
	t.Helper()
	return serve(t, cfg, drivers, secrets, "")
}

// serve serves cfg, its reports sent to site, a stand-in's URL, or nowhere when it is empty.
func serve(t *testing.T, cfg config.Config, drivers engine.Drivers, secrets secret.Store, site string) *testServer {
	t.Helper()
	l := slog.New(slog.DiscardHandler)
	store := config.New(filepath.Join(t.TempDir(), "config.json"), cfg)
	licenses, err := license.Open(t.Context(), l, cfg.License)
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.NewManager(session.IdleOf(store))
	t.Cleanup(sessions.CloseAll)
	files := folder.New(store)
	charts := chart.New(store, files)
	reports, err := report.Open(store, nil, l)
	if err != nil {
		t.Fatal(err)
	}
	sender := report.NewSender(reports, site, licenses.Key)
	usage := report.NewUsage(reports, licenses.Status)
	releasePublic, releaseKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	updates := update.NewChecker(update.Options{
		Dir:       filepath.Join(filepath.Dir(store.Path()), "updates"),
		Site:      site,
		Key:       releasePublic,
		Reporting: func() config.Reporting { return store.Config().Reporting },
		Covers:    licenses.Covers,
		Version:   "1.0.0",
		Method:    dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD,
		Now:       time.Now,
	}, l)
	sending, stopSending := context.WithCancel(context.Background())
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		go updates.Run(sending)
		sender.Run(sending)
	}()
	t.Cleanup(func() {
		stopSending()
		<-sent
	})
	approvals := approval.New()
	t.Cleanup(approvals.Close)
	mcp := mcpserver.New(store, secrets, drivers, charts, files, approvals, nil, l)
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		mcp.Run(ctx, time.Hour)
	})
	listener := NewMCP(mcp.Handler(), l)
	store.Watch(listener.Apply)
	listener.Apply(store.Config())
	t.Cleanup(listener.Close)
	app := App(sessions, Services{
		DbSelect:     service.New(store, secrets, drivers, l),
		License:      service.NewLicense(licenses, store, l),
		Config:       service.NewConfig(store, secrets, mcp.Reopen, licenses, charts, drivers, testMCPCommand, listener.Status, l),
		Chart:        service.NewChart(store, charts, mcp, l),
		Dashboard:    service.NewDashboard(store, charts, l),
		SavedQuery:   service.NewSavedQuery(store, files, l),
		Folder:       service.NewFolder(store, files, charts, l),
		Snippet:      service.NewSnippet(store, l),
		DatabaseList: service.NewDatabaseList(store, l),
		Reporting:    service.NewReporting(store, reports, usage, sender, updates, licenses.Key, l),
		Update:       service.NewUpdate(updates),
		Approval:     service.NewApproval(approvals),
		Debug:        service.NewDebug(store, l),
	}, dist, reports.Recover, usage.Intercept)
	// The app behind LoopbackOnly, as a dev build serves it to a browser; the shell's pipe serves it bare.
	ts := httptest.NewServer(LoopbackOnly(app))
	t.Cleanup(ts.Close)
	return &testServer{approvals: approvals, url: ts.URL, sessions: sessions, store: store, secrets: secrets, mcp: listener, reports: reports, usage: usage, sender: sender, updates: updates, releaseKey: releaseKey}
}

// cookieRecorder keeps every Set-Cookie line the server sends, which the jar alone would hide.
type cookieRecorder struct {
	next http.RoundTripper
	mu   sync.Mutex
	set  []string
}

func (r *cookieRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.next.RoundTrip(req)
	if err == nil {
		r.mu.Lock()
		r.set = append(r.set, resp.Header.Values("Set-Cookie")...)
		r.mu.Unlock()
	}
	return resp, err
}

func (r *cookieRecorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := r.set
	r.set = nil
	return set
}

// browser is one cookie jar calling the server as the SPA does, reads as GETs.
type browser struct {
	db         dbselectv1connect.DbSelectServiceClient
	licenses   dbselectv1connect.LicenseServiceClient
	configs    dbselectv1connect.ConfigServiceClient
	charts     dbselectv1connect.ChartServiceClient
	dashboards dbselectv1connect.DashboardServiceClient
	queries    dbselectv1connect.SavedQueryServiceClient
	lists      dbselectv1connect.DatabaseListServiceClient
	folders    dbselectv1connect.FolderServiceClient
	snippets   dbselectv1connect.SnippetServiceClient
	reporting  dbselectv1connect.ReportingServiceClient
	update     dbselectv1connect.UpdateServiceClient
	approvals  dbselectv1connect.ApprovalServiceClient
	debug      dbselectv1connect.DebugServiceClient
	cookies    *cookieRecorder
}

func (s *testServer) browser(t *testing.T) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &cookieRecorder{next: http.DefaultTransport}
	client := connect.NewClient(connecthttp.NewTransport(&http.Client{Jar: jar, Transport: recorder}, s.url, connecthttp.WithHTTPGet()))
	return &browser{
		db:         dbselectv1connect.NewDbSelectServiceClient(client),
		licenses:   dbselectv1connect.NewLicenseServiceClient(client),
		configs:    dbselectv1connect.NewConfigServiceClient(client),
		charts:     dbselectv1connect.NewChartServiceClient(client),
		dashboards: dbselectv1connect.NewDashboardServiceClient(client),
		queries:    dbselectv1connect.NewSavedQueryServiceClient(client),
		lists:      dbselectv1connect.NewDatabaseListServiceClient(client),
		folders:    dbselectv1connect.NewFolderServiceClient(client),
		snippets:   dbselectv1connect.NewSnippetServiceClient(client),
		reporting:  dbselectv1connect.NewReportingServiceClient(client),
		update:     dbselectv1connect.NewUpdateServiceClient(client),
		approvals:  dbselectv1connect.NewApprovalServiceClient(client),
		debug:      dbselectv1connect.NewDebugServiceClient(client),
		cookies:    recorder,
	}
}

func (b *browser) connect(t *testing.T, req *dbselectv1.ConnectRequest) *dbselectv1.Connection {
	t.Helper()
	resp, err := b.db.Connect(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetConnection()
}

func (b *browser) execute(ctx context.Context, req *dbselectv1.ExecuteQueryRequest) (events, error) {
	stream, err := b.db.ExecuteQuery(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var out events
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, event)
	}
}

func newFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "notes.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func sqliteConfig(file string) config.Config {
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		{Name: "notes", Engine: "sqlite", File: file},
		{Name: "notes-locked", Engine: "sqlite", File: file, ReadOnly: true},
		{Name: "remote", URL: "postgres://admin:hunter2@db.example.com/prod"},
	}
	return cfg
}

func saved(name string) *dbselectv1.ConnectRequest {
	return dbselectv1.ConnectRequest_builder{SavedName: proto.String(name)}.Build()
}

func byFile(file string) *dbselectv1.ConnectRequest {
	return dbselectv1.ConnectRequest_builder{Fields: dbselectv1.ConnectionFields_builder{
		Engine: dbselectv1.Engine_ENGINE_SQLITE.Enum(),
		File:   proto.String(file),
	}.Build()}.Build()
}

// seeded serves a SQLite file holding seedSQL's tables and connects a browser to it.
func seeded(t *testing.T) (*testServer, *browser, string) {
	t.Helper()
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	id := b.connect(t, saved("notes")).GetId()
	got, err := b.execute(t.Context(), query(id, seedSQL))
	if err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	return s, b, id
}

func query(connectionID, sql string) *dbselectv1.ExecuteQueryRequest {
	return dbselectv1.ExecuteQueryRequest_builder{ConnectionId: proto.String(connectionID), ConsoleId: proto.String("tab"), Sql: proto.String(sql)}.Build()
}

func wantCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if got := connect.CodeOf(err); err == nil || got != want {
		t.Fatalf("err = %v, want code %v", err, want)
	}
}

// queryError is the database's own error a refused request carries for the client to render.
func queryError(t *testing.T, err error) *dbselectv1.QueryError {
	t.Helper()
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, not a connect error", err)
	}
	for _, detail := range cerr.Details() {
		msg, err := connectproto.UnmarshalErrorDetail(detail)
		if err != nil {
			t.Fatal(err)
		}
		if qe, ok := msg.(*dbselectv1.QueryError); ok {
			return qe
		}
	}
	t.Fatalf("%v carries no QueryError", err)
	return nil
}

type events []*dbselectv1.ExecuteQueryResponse

func (e events) kinds() string {
	kinds := make([]string, len(e))
	for i, ev := range e {
		switch {
		case ev.HasStarted():
			kinds[i] = "started"
		case ev.HasColumns():
			kinds[i] = "columns"
		case ev.HasRows():
			kinds[i] = "rows"
		case ev.HasDone():
			kinds[i] = "done"
		case ev.HasFailed():
			kinds[i] = "failed"
		case ev.HasFinished():
			kinds[i] = "finished"
		}
	}
	return strings.Join(kinds, " ")
}
