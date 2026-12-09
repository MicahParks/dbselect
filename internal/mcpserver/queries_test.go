package mcpserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
)

// list_saved_queries names the saved queries of the connections turned on, and every connection's while one is.
func TestListSavedQueries(t *testing.T) {
	queries := []config.SavedQuery{
		{ID: "1", Name: "Scores", Connection: "notes", SQL: "SELECT * FROM scores"},
		{ID: "2", Name: "Totals", Connection: "ledger", SQL: "SELECT sum(amount) FROM entries"},
		{ID: "3", Name: "Secret", Connection: "private", SQL: "SELECT 1"},
		{ID: "4", Name: "Now", SQL: "SELECT CURRENT_TIMESTAMP"},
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
