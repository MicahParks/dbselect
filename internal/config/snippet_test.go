package config

import (
	"path/filepath"
	"reflect"
	"testing"
)

// TestSnippetsInTheFile writes snippets and the switches beside them through a Store and opens the file again.
func TestSnippetsInTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	want := []Snippet{
		{ID: "s1", Letters: "big", Name: "Big orders", Engines: []string{"postgresql"}, SQL: "SELECT ${columns}\nFROM orders\nWHERE total > ${1000} AND a < 1;"},
		{ID: "s2", Letters: "late", SQL: "SELECT ${}"},
	}
	change := func(change func(*Config)) {
		t.Helper()
		if _, err := New(path, Default()).Update(func(c *Config) error {
			change(c)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	change(func(c *Config) {
		c.Snippets = want
		c.SnippetsOff = []string{"upd"}
		c.CompleteSnippets, c.CompleteStar, c.CompleteJoins, c.ConfirmNoWhere = false, false, false, false
	})
	const file = `{
  "completeSnippets": false,
  "completeStar": false,
  "completeJoins": false,
  "confirmNoWhere": false,
  "snippetsOff": [
    "upd"
  ],
  "snippets": [
    {
      "id": "s1",
      "letters": "big",
      "name": "Big orders",
      "engines": [
        "postgresql"
      ],
      "sql": "SELECT ${columns}\nFROM orders\nWHERE total > ${1000} AND a < 1;"
    },
    {
      "id": "s2",
      "letters": "late",
      "sql": "SELECT ${}"
    }
  ]
}
`
	if got := readFile(t, path); got != file {
		t.Fatalf("the file:\n%s", got)
	}
	change(func(c *Config) {
		if !reflect.DeepEqual(c.Snippets, want) || !reflect.DeepEqual(c.SnippetsOff, []string{"upd"}) || c.CompleteSnippets || c.CompleteStar || c.CompleteJoins || c.ConfirmNoWhere {
			t.Errorf("config = %+v", c)
		}
		c.Snippets, c.SnippetsOff = []Snippet{}, []string{}
		c.CompleteSnippets, c.CompleteStar, c.CompleteJoins, c.ConfirmNoWhere = true, true, true, true
	})
	if got := readFile(t, path); got != "{}\n" {
		t.Errorf("the file with every key at its default:\n%s", got)
	}
}
