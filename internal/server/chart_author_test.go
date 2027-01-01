package server

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
)

// unclaimedIn is what an error says of a chart that its customer may call theirs: nothing, "waits", or "as the AI login".
func unclaimedIn(t *testing.T, err error) string {
	t.Helper()
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return ""
	}
	for _, detail := range cerr.Details() {
		msg, err := connectproto.UnmarshalErrorDetail(detail)
		if err != nil {
			t.Fatal(err)
		}
		if unclaimed, ok := msg.(*dbselectv1.ChartUnclaimed); ok {
			if unclaimed.GetAsAiLogin() {
				return "as the AI login"
			}
			return "waits"
		}
	}
	return ""
}

// TestChartOfUnknownAuthor draws charts saved before dbSelect kept who wrote a statement. Where the database holds none
// to reading, each runs as the connection's AI login, and without one waits for its customer, once.
func TestChartOfUnknownAuthor(t *testing.T) {
	file := newFile(t)
	entry := func(name, engineName, access, login string) config.Connection {
		c := config.Connection{Name: name, Engine: engineName, Host: name + ".example.com", Username: "owner", Password: "own", MCP: access}
		if login != "" {
			c.MCPLogin = &config.Login{Username: login, Password: "ai"}
		}
		return c
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		entry("with-login", "sqlserver", config.MCPReadOnly, "dbselect_ai"),
		entry("with-login-off", "sqlserver", "", "dbselect_ai"),
		entry("without", "sqlserver", "", ""),
		entry("without-may-write", "sqlserver", config.MCPReadWrite, ""),
		entry("galera-login", "mysql", config.MCPReadOnly, enginetest.Reader),
		entry("galera-writer", "mysql", config.MCPReadOnly, "dbselect_writer"),
		entry("galera", "mysql", "", ""),
		{Name: "holds", Engine: "sqlite", File: file},
	}
	const writes, reads = "UPDATE people SET score = 0 RETURNING name, score", "SELECT name, score FROM people ORDER BY id"
	for _, c := range cfg.Connections {
		for id, sql := range map[string]string{"writes": writes, "reads": reads} {
			cfg.Charts = append(cfg.Charts, config.Chart{ID: c.Name + "-" + id, Title: c.Name + " " + id, Connection: c.Name, SQL: sql, ChartSpec: config.ChartSpec{Type: config.ChartBar, X: "name", Y: []string{"score"}}})
		}
	}
	s := startWith(t, cfg, engine.Drivers{
		dbselectv1.Engine_ENGINE_SQLSERVER: loginsOf{Driver: sqlserver.Driver{}, file: file},
		dbselectv1.Engine_ENGINE_MYSQL:     enginetest.Unheld{Driver: mysql.Driver{}, Over: enginetest.Bare{Driver: sqlite.Driver{}}, File: file},
		dbselectv1.Engine_ENGINE_SQLITE:    sqlite.Driver{},
	})
	b := s.browser(t)
	ctx := t.Context()
	opened := map[string]string{}
	for _, c := range cfg.Connections {
		opened[c.Name] = b.connect(t, saved(c.Name)).GetId()
	}
	if got, err := b.execute(ctx, query(opened["without"], seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seed: %v: %v", err, got)
	}
	before := scoresOf(t, b, opened["without"])
	// asLogin is whether the last chart to run was drawn as the AI login for want of its author.
	var asLogin bool
	run := func(id, connection string) error {
		drawn, err := b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String(id), ConnectionId: proto.String(opened[connection])}.Build())
		asLogin = drawn.GetAsAiLogin()
		return err
	}
	claim := func(claims ...*dbselectv1.ChartClaim) error {
		_, err := b.charts.ClaimCharts(ctx, dbselectv1.ClaimChartsRequest_builder{Claims: claims}.Build())
		return err
	}
	claimOf := func(id, sql string) *dbselectv1.ChartClaim {
		return dbselectv1.ChartClaim_builder{Id: proto.String(id), Sql: proto.String(sql)}.Build()
	}
	author := func(id string) config.Author {
		t.Helper()
		charts := s.store.Config().Charts
		return charts[slices.IndexFunc(charts, func(c config.Chart) bool { return c.ID == id })].Author
	}

	const waits, asAI = "waits", "as the AI login"
	for connection, want := range map[string]struct {
		// writes and reads are who may run the chart that does, and empty where it ran.
		writes, reads string
	}{
		"with-login":        {writes: asAI},
		"with-login-off":    {writes: asAI},
		"without":           {writes: waits, reads: waits},
		"without-may-write": {writes: waits, reads: waits},
		"galera-login":      {writes: asAI},
		"galera-writer":     {writes: asAI, reads: asAI},
		"galera":            {writes: waits, reads: waits},
	} {
		t.Run(connection, func(t *testing.T) {
			if err := run(connection+"-writes", connection); err == nil || unclaimedIn(t, err) != want.writes {
				t.Errorf("a chart that writes: %v, want it %s", err, want.writes)
			}
			if err := run(connection+"-reads", connection); (err != nil) != (want.reads != "") || unclaimedIn(t, err) != want.reads {
				t.Errorf("a chart that reads: %v, want it %q", err, want.reads)
			} else if err == nil && !asLogin {
				t.Error("a chart that reads was drawn as the AI login, and nothing says so")
			}
			if got := scoresOf(t, b, opened["without"]); got != before {
				t.Fatalf("scores = %s, were %s", got, before)
			}
		})
	}

	// A database that holds a statement to reading says nothing of its author, whose login it is.
	if err := run("holds-writes", "holds"); err == nil || unclaimedIn(t, err) != "" {
		t.Errorf("a chart that writes, held to reading: %v", err)
	}
	if err := run("holds-reads", "holds"); err != nil || asLogin {
		t.Errorf("a chart that reads, held to reading: %v, as the AI login %v", err, asLogin)
	}

	// An edit of how it is drawn keeps what is not known of its statement.
	got, err := b.charts.GetChart(ctx, dbselectv1.GetChartRequest_builder{Id: proto.String("without-reads")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	c := got.GetChart()
	c.SetTitle("Renamed")
	c.SetAuthor(dbselectv1.ChartAuthor_CHART_AUTHOR_PERSON)
	if _, err := b.charts.UpdateChart(ctx, dbselectv1.UpdateChartRequest_builder{Chart: c}.Build()); err != nil {
		t.Fatal(err)
	}
	if err := run("without-reads", "without"); unclaimedIn(t, err) != waits {
		t.Errorf("after an edit of its title: %v", err)
	}

	// A window may hold a statement that another has taken the place of since. Its save is of that one, which is still
	// nobody known's or an AI client's.
	for held, want := range map[dbselectv1.ChartAuthor]config.Author{
		dbselectv1.ChartAuthor_CHART_AUTHOR_UNSPECIFIED: config.AuthorUnknown,
		dbselectv1.ChartAuthor_CHART_AUTHOR_AI_CLIENT:   config.AuthorAI,
		dbselectv1.ChartAuthor_CHART_AUTHOR_PERSON:      config.AuthorPerson,
	} {
		c.SetId("galera-writes")
		c.SetConnection("galera")
		c.SetTitle("Held")
		c.SetSql(writes + " -- as " + held.String())
		c.SetAuthor(held)
		if got, err := b.charts.UpdateChart(ctx, dbselectv1.UpdateChartRequest_builder{Chart: c}.Build()); err != nil || got.GetChart().GetAuthor() != held || author("galera-writes") != want {
			t.Errorf("a statement held as %s was saved as %s, %v", held, got.GetChart().GetAuthor(), err)
		}
	}

	// A claim is of the statement that was seen, and of every one named or none.
	wantCode(t, claim(claimOf("without-writes", reads)), connect.CodeAborted)
	wantCode(t, claim(claimOf("without-reads", reads), claimOf("without-writes", "SELECT 1")), connect.CodeAborted)
	wantCode(t, claim(claimOf("without-reads", reads), claimOf("gone", reads)), connect.CodeNotFound)
	if author("without-reads") != config.AuthorUnknown {
		t.Error("a claim that was refused was kept")
	}
	if err := claim(claimOf("without-reads", reads), claimOf("with-login-writes", writes), claimOf("galera-reads", reads), claimOf("galera-writer-reads", reads)); err != nil {
		t.Fatal(err)
	}
	for id, connection := range map[string]string{"without-reads": "without", "galera-reads": "galera", "galera-writer-reads": "galera-writer"} {
		if err := run(id, connection); err != nil || asLogin || author(id) != config.AuthorPerson {
			t.Errorf("%s, claimed: %v", id, err)
		}
	}
	if err := run("with-login-writes", "with-login"); err != nil || scoresOf(t, b, opened["without"]) == before {
		t.Errorf("a claimed chart did not run as its customer: %v", err)
	}
	if err := run("without-writes", "without"); unclaimedIn(t, err) != waits {
		t.Errorf("a chart beside those claimed: %v", err)
	}
}

// TestChartByAIUnheld draws an AI client's chart on a server that cannot hold it to reading: as the AI login where that
// only reads, and never as a login that may write, whatever the client's access.
func TestChartByAIUnheld(t *testing.T) {
	file := newFile(t)
	entry := func(name, access string, login *config.Login) config.Connection {
		return config.Connection{Name: name, Engine: "mysql", Host: name + ".example.com", Username: "owner", Password: "own", MCP: access, MCPLogin: login}
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		entry("reader", config.MCPReadOnly, &config.Login{Username: enginetest.Reader, Password: "ai"}),
		entry("writer", config.MCPReadOnly, &config.Login{Username: "dbselect_writer", Password: "ai"}),
		entry("none", config.MCPReadOnly, nil),
		entry("open", config.MCPReadWrite, nil),
	}
	const reads = "SELECT name, score FROM people ORDER BY id"
	for _, c := range cfg.Connections {
		for author, id := range map[config.Author]string{config.AuthorAI: "-ai", config.AuthorPerson: "-mine"} {
			cfg.Charts = append(cfg.Charts, config.Chart{ID: c.Name + id, Title: c.Name, Connection: c.Name, SQL: reads, Author: author, ChartSpec: config.ChartSpec{Type: config.ChartBar, X: "name", Y: []string{"score"}}})
		}
	}
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_MYSQL: enginetest.Unheld{Driver: mysql.Driver{}, Over: enginetest.Bare{Driver: sqlite.Driver{}}, File: file}})
	b := s.browser(t)
	ctx := t.Context()
	for _, c := range cfg.Connections {
		id := b.connect(t, saved(c.Name)).GetId()
		if c.Name == "reader" {
			if got, err := b.execute(ctx, query(id, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
				t.Fatalf("seed: %v: %v", err, got)
			}
		}
		if got, err := b.db.CheckAiReadOnly(ctx, dbselectv1.CheckAiReadOnlyRequest_builder{ConnectionId: proto.String(id)}.Build()); err != nil || !got.GetRefused() || got.GetLogin() != "it has INSERT on `shop`.*" {
			t.Errorf("the window's login on %s: %v, %v", c.Name, got, err)
		}
		_, err := b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String(c.Name + "-ai"), ConnectionId: proto.String(id)}.Build())
		if c.Name == "reader" && err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
		if c.Name != "reader" {
			wantCode(t, err, connect.CodeFailedPrecondition)
			if err != nil && (!strings.Contains(err.Error(), "INSERT on `shop`.*") || !strings.Contains(err.Error(), "Read-only login for AI clients…") || unclaimedIn(t, err) != "") {
				t.Errorf("%s: %v", c.Name, err)
			}
		}
		if _, err := b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String(c.Name + "-mine"), ConnectionId: proto.String(id)}.Build()); err != nil {
			t.Errorf("the customer's own on %s: %v", c.Name, err)
		}
	}
}
