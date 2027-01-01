package sqlite

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// empty opens a new file.
func empty(t *testing.T, name string) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return open(t, path, false)
}

// TestCompare compares two files, the source and the target, each schema main.
func TestCompare(t *testing.T) {
	c := comparing(t)
	needs(t, c.Source.(*DB), 35, "drops no column")
	enginetest.CompareSuite(t, c)
	t.Run("kept snapshot", func(t *testing.T) { enginetest.KeptSnapshot(t, empty(t, "kept.db"), Schema, nil) })
}

func comparing(t *testing.T) enginetest.Comparing {
	t.Helper()
	return enginetest.Comparing{
		Source:       empty(t, "source.db"),
		Target:       empty(t, "target.db"),
		SourceSchema: Schema,
		TargetSchema: Schema,
		Setup:        []string{"CREATE TABLE cmp_parent (id INTEGER PRIMARY KEY, code TEXT NOT NULL)"},
		DBML:         []string{"indexes on expressions: cmp_t_expr_idx on cmp_t", "triggers: cmp_trg on cmp_t", "views: cmp_new_v, cmp_v"},
		Types: []string{
			`CREATE TABLE cmp_types (id INTEGER NOT NULL, part int, "Unit Price" DECIMAL(10,2) DEFAULT -1.50, note TEXT DEFAULT 'it''s \ one', any_value, code VARCHAR(20),
				made TEXT DEFAULT CURRENT_TIMESTAMP, day TEXT DEFAULT (date('now')), ok BOOLEAN DEFAULT 1, parent_id INTEGER,
				CONSTRAINT cmp_types_pk PRIMARY KEY (id, part), CONSTRAINT cmp_types_pair UNIQUE (part, code),
				CONSTRAINT cmp_types_parent_fk FOREIGN KEY (parent_id) REFERENCES cmp_parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
				CONSTRAINT cmp_types_kind CHECK (code IN ('a', 'b') OR (part > 0 AND day IS NOT NULL)))`,
			"CREATE UNIQUE INDEX cmp_types_day ON cmp_types (day)",
		},
		SourceOnly: []string{
			`CREATE TABLE cmp_t (id INTEGER PRIMARY KEY, parent_id INTEGER, qty BIGINT DEFAULT 0, note TEXT DEFAULT 'n', kind TEXT NOT NULL, added TEXT,
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES cmp_parent (id) ON DELETE CASCADE,
				CONSTRAINT cmp_t_qty_check CHECK (qty >= 0))`,
			"CREATE INDEX cmp_t_note_index ON cmp_t (note)",
			"CREATE INDEX cmp_t_qty_idx ON cmp_t (qty)",
			"CREATE INDEX cmp_t_expr_idx ON cmp_t (lower(note))",
			"CREATE TRIGGER cmp_trg AFTER UPDATE ON cmp_t BEGIN UPDATE cmp_t SET kind = 'u' WHERE id = NEW.id AND kind = ''; END",
			"CREATE VIEW cmp_v AS SELECT id, note FROM cmp_t WHERE note IS NOT NULL",
			`CREATE TABLE cmp_new (id INTEGER PRIMARY KEY, label TEXT NOT NULL DEFAULT 'x', parent_id INTEGER REFERENCES cmp_parent (id),
				CONSTRAINT cmp_new_label_key UNIQUE (label), CONSTRAINT cmp_new_label_check CHECK (length(label) > 0))`,
			"CREATE INDEX cmp_new_parent_idx ON cmp_new (parent_id)",
			"CREATE VIEW cmp_new_v AS SELECT id, label FROM cmp_new",
		},
		TargetOnly: []string{
			`CREATE TABLE cmp_t (id INTEGER PRIMARY KEY, parent_id INTEGER, qty INTEGER DEFAULT 0, note TEXT, kind TEXT, gone INTEGER,
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES cmp_parent (id),
				CONSTRAINT cmp_t_qty_check CHECK (qty > 0))`,
			"CREATE INDEX cmp_t_note_idx ON cmp_t (note)",
			"CREATE INDEX cmp_t_gone_idx ON cmp_t (gone)",
			"CREATE TRIGGER cmp_trg AFTER INSERT ON cmp_t BEGIN UPDATE cmp_t SET kind = 'i' WHERE id = NEW.id AND kind IS NULL; END",
			// The view names the column the source lacks, so its query changes before the column is dropped.
			"CREATE VIEW cmp_v AS SELECT id, note, gone FROM cmp_t",
			"CREATE TABLE cmp_old (id INTEGER)",
			"CREATE VIEW cmp_old_v AS SELECT id FROM cmp_old",
		},
	}
}
