package mcpserver

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
)

// list_saved_queries names the saved queries of the connections turned on, and every connection's while one is.
// TestFolder reads the folder through the tools: what is for a connection turned on, nothing of a file that was not
// read whole, and nothing changed.
func TestFolder(t *testing.T) {
	cfg := offered(t)
	cfg.SavedFolder = t.TempDir()
	cfg.Connections[0].Kind, cfg.Connections[1].Kind, cfg.Connections[2].Kind = "shared", "shared", "hidden"
	const chart = `"sql": "SELECT 1", "type": "bar", "x": "a", "y": ["b"]}`
	for name, text := range map[string]string{
		"queries/any.sql":        "SELECT 1\n",
		"queries/shared.sql":     "-- dbselect: 1\n-- name: Shared\n-- kind: shared\n\nSELECT 2\n",
		"queries/hidden.sql":     "-- dbselect: 1\n-- kind: hidden\n\nSELECT 'hidden'\n",
		"queries/conflict.sql":   "<<<<<<< HEAD\nSELECT 'conflict'\n",
		"README.sql":             "SELECT 'outside'\n",
		"charts/shared.json":     `{"dbselect": 1, "title": "Shared", "kind": "shared", ` + chart,
		"charts/hidden.json":     `{"dbselect": 1, "title": "Hidden", "kind": "hidden", ` + chart,
		"charts/broken.json":     "{",
		"dashboards/shared.json": `{"dbselect": 1, "title": "Board", "kind": "shared", "tiles": [{"chart": "shared"}, {"chart": "hidden"}]}`,
	} {
		file := filepath.Join(cfg.SavedFolder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	session := start(t, cfg).client(t)
	var queries listSavedQueriesOut
	if text, failed := call(t, session, "list_saved_queries", nil, &queries); failed {
		t.Fatal(text)
	}
	got := map[string]string{}
	for _, q := range queries.Queries {
		got[q.Name] = strings.Join(q.Connections, " ")
	}
	if want := map[string]string{"any": "notes ledger remote", "Shared": "notes ledger"}; !maps.Equal(got, want) {
		t.Errorf("queries = %v", got)
	}
	var charts listChartsOut
	if text, failed := call(t, session, "list_charts", map[string]any{"connection": "ledger"}, &charts); failed {
		t.Fatal(text)
	}
	if len(charts.Charts) != 1 || charts.Charts[0].ID != "charts/shared.json" || charts.Charts[0].Connection != "ledger" || !charts.Charts[0].Saved {
		t.Errorf("charts = %+v", charts.Charts)
	}
	var dashboards listDashboardsOut
	if text, failed := call(t, session, "list_dashboards", nil, &dashboards); failed {
		t.Fatal(text)
	}
	if len(dashboards.Dashboards) != 1 || dashboards.Dashboards[0].Tiles[0].Title != "Shared" || dashboards.Dashboards[0].Tiles[1].Title != "" {
		t.Errorf("dashboards = %+v", dashboards.Dashboards)
	}
	for id, want := range map[string]string{
		"charts/shared.json":    "theirs to change",
		"charts/hidden.json":    "no chart has the id",
		"charts/../README.sql":  "no chart has the id",
		"../../etc/passwd.json": "no chart has the id",
	} {
		args := people("notes")
		args["id"] = id
		if text, failed := call(t, session, "update_chart", args, nil); !failed || !strings.Contains(text, want) {
			t.Errorf("update_chart of %s: failed = %v: %s", id, failed, text)
		}
	}
	// A dashboard a client makes may hold a chart of the folder, and is itself kept in memory.
	var made dashboardOut
	if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "notes", "title": "Mine", "tiles": tiles("charts/shared.json")}, &made); failed || made.Saved {
		t.Errorf("create_dashboard: %+v, %s", made, text)
	}
	if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "notes", "title": "Mine", "tiles": tiles("charts/hidden.json")}, nil); !failed {
		t.Errorf("a dashboard of a hidden chart: %s", text)
	}
}

func TestListSavedQueries(t *testing.T) {
	queries := []config.SavedQuery{
		{ID: "1", Name: "Scores", Connection: "notes", SQL: "SELECT * FROM scores"},
		{ID: "2", Name: "Totals", Connection: "ledger", SQL: "SELECT sum(amount) FROM entries"},
		{ID: "3", Name: "Secret", Connection: "private", SQL: "SELECT 1"},
		{ID: "4", Name: "Now", SQL: "SELECT CURRENT_TIMESTAMP"},
		{ID: "5", Name: "Both", Across: true, SQL: "SELECT * FROM notes.scores JOIN private.accounts USING (id)"},
	}
	withAI := offered(t)
	withAI.SavedQueries = queries
	withoutAI := offered(t)
	for i := range withoutAI.Connections {
		withoutAI.Connections[i].MCP = ""
	}
	withoutAI.SavedQueries = queries
	tests := map[string]struct {
		cfg    config.Config
		args   map[string]any
		want   string
		failed string
	}{
		"every connection turned on": {cfg: withAI, want: "notes/Scores ledger/Totals /Now"},
		"one connection":             {cfg: withAI, args: map[string]any{"connection": "ledger"}, want: "ledger/Totals /Now"},
		"a connection turned off":    {cfg: withAI, args: map[string]any{"connection": "private"}, failed: "list_connections"},
		"none turned on":             {cfg: withoutAI},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			session := start(t, tc.cfg).client(t)
			var out listSavedQueriesOut
			text, failed := call(t, session, "list_saved_queries", tc.args, &out)
			if tc.failed != "" {
				if !failed || !strings.Contains(text, tc.failed) || strings.Contains(text, "Secret") {
					t.Errorf("failed = %v: %s", failed, text)
				}
				return
			}
			if failed {
				t.Fatal(text)
			}
			got := make([]string, len(out.Queries))
			for i, q := range out.Queries {
				got[i] = q.Connection + "/" + q.Name
				if q.SQL == "" {
					t.Errorf("query = %+v", q)
				}
			}
			if strings.Join(got, " ") != tc.want {
				t.Errorf("queries = %q, want %q", strings.Join(got, " "), tc.want)
			}
		})
	}
}
