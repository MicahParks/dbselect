package sqlite

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestFill(t *testing.T) {
	path := enginetest.FillFile()
	if path == "" {
		path = filepath.Join(t.TempDir(), "fill.db")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var drop []string
	for _, name := range []string{
		"log", "types", "b", "a", "grants", "projects", "users", "tenants", "members", "teams", "staff", "profiles", "item_tags", "tags", "items", "orders", "products", "customers",
	} {
		drop = append(drop, "DROP TABLE IF EXISTS fill_"+name)
	}
	enginetest.FillSuite(t, enginetest.Filling{
		DB: open(t, path, false), File: path, Schema: Schema, Drop: append([]string{"PRAGMA foreign_keys = OFF"}, drop...),
		Words: map[string]string{
			"identity": "INTEGER", "int": "INTEGER", "varchar": "VARCHAR", "number": "DECIMAL", "moment": "DATETIME", "wide": "VARCHAR(255)",
		},
		Trigger: []string{"CREATE TRIGGER fill_noted AFTER INSERT ON fill_tags BEGIN INSERT INTO fill_log VALUES (NEW.name); END"},
		Types: []string{
			"id INTEGER PRIMARY KEY", "small INT", "scaled DECIMAL(12,4)", "ratio REAL", "ok BOOLEAN", "note TEXT", "letter CHAR(1)", "code CHAR(2) UNIQUE", "raw BLOB", "anything",
			"on_day DATE", "at_time TIME", "made DATETIME", "doc JSON", "guid UUID UNIQUE", "doubled INT GENERATED ALWAYS AS (small * 2)",
		},
	})
}
