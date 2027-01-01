package server

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
)

// loginsOf declares itself SQL Server, which cannot hold a statement to reading, over one SQLite file that the login
// dbselect_ai cannot write.
type loginsOf struct {
	engine.Driver
	file string
}

func (d loginsOf) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	return enginetest.Bare{Driver: sqlite.Driver{}}.Open(ctx, engine.Params{Engine: dbselectv1.Engine_ENGINE_SQLITE, File: d.file, ReadOnly: p.Username == "dbselect_ai"})
}

// TestChartByAI draws charts an AI client wrote in the owner's window, on a database that cannot refuse a write: each
// runs as the AI login, saved or not, and where there is none only while the client may write.
func TestChartByAI(t *testing.T) {
	file := newFile(t)
	login := &config.Login{Username: "dbselect_ai", Password: "ai"}
	entry := func(name, access string, login *config.Login) config.Connection {
		return config.Connection{Name: name, Engine: "sqlserver", Host: name + ".example.com", Username: "owner", Password: "own", MCP: access, MCPLogin: login}
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		entry("reader", config.MCPReadOnly, login),
		entry("turned-off", "", login),
		entry("writer", config.MCPReadWrite, login),
		entry("login-gone", config.MCPReadOnly, nil),
		entry("open", config.MCPReadWrite, nil),
	}
	const writes, reads = "UPDATE people SET score = 0 RETURNING name, score", "SELECT name, score FROM people ORDER BY id"
	chartOn := func(id, connection, sql string) config.Chart {
		return config.Chart{ID: id, Title: id, Connection: connection, SQL: sql, Author: config.AuthorAI, ChartSpec: config.ChartSpec{Type: config.ChartBar, X: "name", Y: []string{"score"}}}
	}
	for _, c := range cfg.Connections {
		cfg.Charts = append(cfg.Charts, chartOn(c.Name+"-writes", c.Name, writes), chartOn(c.Name+"-reads", c.Name, reads))
	}
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_SQLSERVER: loginsOf{Driver: sqlserver.Driver{}, file: file}})
	b := s.browser(t)
	ctx := t.Context()
	opened := map[string]string{}
	for _, c := range cfg.Connections {
		opened[c.Name] = b.connect(t, saved(c.Name)).GetId()
	}
	if got, err := b.execute(ctx, query(opened["open"], seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seed: %v: %v", err, got)
	}
	before := scoresOf(t, b, opened["open"])
	run := func(id, connection string) error {
		_, err := b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String(id), ConnectionId: proto.String(opened[connection])}.Build())
		return err
	}

	for connection, want := range map[string]struct{ writes, reads string }{
		"reader":     {writes: "readonly database"},
		"turned-off": {writes: "readonly database"},
		"writer":     {writes: "readonly database"},
		"login-gone": {writes: "no AI login", reads: "no AI login"},
	} {
		t.Run(connection, func(t *testing.T) {
			if err := run(connection+"-writes", connection); err == nil || !strings.Contains(err.Error(), want.writes) {
				t.Errorf("a chart that writes: %v, want %q", err, want.writes)
			}
			if err := run(connection+"-reads", connection); (err != nil) != (want.reads != "") || err != nil && !strings.Contains(err.Error(), want.reads) {
				t.Errorf("a chart that reads: %v, want %q", err, want.reads)
			}
			if got := scoresOf(t, b, opened["open"]); got != before {
				t.Fatalf("scores = %s, were %s", got, before)
			}
		})
	}

	// Kept under another title, the statement is still the client's. Written over, it is the owner's.
	update := func(id, title, sql string, author dbselectv1.ChartAuthor) {
		t.Helper()
		got, err := b.charts.GetChart(ctx, dbselectv1.GetChartRequest_builder{Id: proto.String(id)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		c := got.GetChart()
		c.SetTitle(title)
		c.SetSql(sql)
		c.SetAuthor(author)
		if _, err := b.charts.UpdateChart(ctx, dbselectv1.UpdateChartRequest_builder{Chart: c}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	update("reader-writes", "Kept", writes, dbselectv1.ChartAuthor_CHART_AUTHOR_PERSON)
	if err := run("reader-writes", "reader"); err == nil || scoresOf(t, b, opened["open"]) != before {
		t.Errorf("a chart kept by its owner ran as the owner: %v", err)
	}
	update("login-gone-reads", "Mine", reads+" LIMIT 1", dbselectv1.ChartAuthor_CHART_AUTHOR_PERSON)
	if err := run("login-gone-reads", "login-gone"); err != nil {
		t.Errorf("a chart its owner wrote over: %v", err)
	}

	// Nothing stands between a client that may write and its owner's login where there is no other.
	if err := run("open-writes", "open"); err != nil || scoresOf(t, b, opened["open"]) == before {
		t.Errorf("a chart of a client that may write: %v", err)
	}
	_, err := b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String("gone"), ConnectionId: proto.String(opened["open"])}.Build())
	wantCode(t, err, connect.CodeNotFound)
}
