package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/secret"
)

const chartsOf120 = `{"version": "1.2.0", "connections": [{"name": "shop", "engine": "sqlite", "file": "/data/shop.db"}], "charts": [
	{"id": "a1", "title": "Orders", "connection": "shop", "sql": "SELECT day, n FROM orders", "type": "bar", "x": "day", "y": ["n"], "created": "2026-11-14T12:00:00Z"}
]}`

// TestAuthorOfEarlierCharts opens the config file of a dbSelect that kept no note of who wrote a chart's statement, at any
// time: what is not known stays so through a save, an export, and an import, and no chart of this version is like it.
func TestAuthorOfEarlierCharts(t *testing.T) {
	path := writeConfig(t, chartsOf120)
	store, err := Open(path, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	authors := func(s *Store) string {
		var out []string
		for _, c := range s.Config().Charts {
			out = append(out, map[Author]string{AuthorUnknown: "unknown", AuthorPerson: "person", AuthorAI: "AI"}[c.Author])
		}
		return strings.Join(out, " ")
	}
	if got := authors(store); got != "unknown" {
		t.Fatalf("opened as %s", got)
	}
	if _, err := store.Update(func(cfg *Config) error {
		old := cfg.Charts[0]
		old.ID, old.Author = "b2", AuthorPerson
		ai := old
		ai.ID, ai.Author = "c3", AuthorAI
		cfg.Charts[0].Title = "Renamed"
		cfg.Charts = append(cfg.Charts, old, ai)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), `"byAI"`) != 2 || strings.Count(string(data), `"byAI": false`) != 1 {
		t.Errorf("the file:\n%s", data)
	}
	again, err := Open(path, "1.3.1")
	if err != nil {
		t.Fatal(err)
	}
	if got := authors(again); got != "unknown person AI" {
		t.Errorf("opened again as %s", got)
	}

	keyring := secret.File(filepath.Join(t.TempDir(), "keyring.json"))
	exported, err := again.Config().Export(t.Context(), Export{Connections: []string{"shop"}, Charts: true}, keyring)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := ParseImport(exported, "1.3.1")
	if err != nil {
		t.Fatal(err)
	}
	other := Config{Connections: again.Config().Connections}
	imported.AddCharts(&other)
	if len(other.Charts) != 3 || other.Charts[0].Author != AuthorUnknown || other.Charts[1].Author != AuthorPerson || other.Charts[2].Author != AuthorAI {
		t.Errorf("imported %+v", other.Charts)
	}

	// What was settled here stays so under an import of the same statement from before, and not under another's.
	old, err := ParseImport([]byte(chartsOf120), "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	for sql, want := range map[string]Author{"SELECT day, n FROM orders": AuthorPerson, "SELECT 1": AuthorUnknown} {
		held := Config{Connections: other.Connections, Charts: []Chart{{ID: "a1", Connection: "shop", SQL: sql, Author: AuthorPerson}}}
		old.AddCharts(&held)
		if held.Charts[0].Author != want || held.Charts[0].Title != "Orders" {
			t.Errorf("over %q: %+v", sql, held.Charts[0])
		}
	}
}

func TestAuthorJSON(t *testing.T) {
	for data, want := range map[string]Author{`{}`: AuthorUnknown, `{"byAI": null}`: AuthorUnknown, `{"byAI": false}`: AuthorPerson, `{"byAI": true}`: AuthorAI} {
		var c Chart
		if err := json.Unmarshal([]byte(data), &c); err != nil || c.Author != want {
			t.Errorf("%s: %v, %v", data, c.Author, err)
		}
	}
	var c Chart
	if err := json.Unmarshal([]byte(`{"byAI": "me"}`), &c); err == nil || !strings.Contains(err.Error(), "true or false") {
		t.Errorf("a name for an author: %v", err)
	}
}
