package elasticsearch

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLateCancel cancels a statement that the server has not got yet.
func TestLateCancel(t *testing.T) {
	for name, raw := range servers(t) {
		// Over TLS the proxy can't tell the statement.
		if !strings.HasPrefix(raw, "http://") {
			continue
		}
		t.Run(name, func(t *testing.T) {
			c := clusterOf(t, raw)
			c.openSearch = strings.HasPrefix(name, "OpenSearch")
			seed(t, c)
			// Two more letters take four times as long.
			sql := strings.Replace(strings.Replace(slowSQL(c.openSearch), " FROM", " AS late_select FROM", 1), "'aaa", "'aaaaa", 1)
			enginetest.LateCancel{URL: raw, SQL: sql, Marker: "late_select", Open: func(t *testing.T, raw string) engine.DB {
				t.Helper()
				return openURL(t, engine.Params{URL: raw})
			}}.Run(t)
		})
	}
}
