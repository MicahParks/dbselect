package sqlite

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

func TestMigration(t *testing.T) {
	db := empty(t, "migrated.db")
	needs(t, db, 35, "drops no column")
	t.Run("compared", func(t *testing.T) { enginetest.MigrateCompared(t, comparing(t), Driver{}, nil) })
	var drop []string
	for _, view := range []string{"over", "v"} {
		drop = append(drop, "DROP VIEW IF EXISTS "+view)
	}
	for _, table := range []string{"t", "u", "p", "other", `"a;""b"`, "\"line\nDROP TABLE nothing;\"", "exact", "plain", "notes"} {
		drop = append(drop, "DROP TABLE IF EXISTS "+table)
	}
	enginetest.MigrationSuite(t, enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: Schema, Drop: drop,
		Pairs: map[string]enginetest.Pair{
			"a view dropped with the column it reads, of a table made again": {
				Old: []string{
					"CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, CHECK (a <> b), UNIQUE (a, b))",
					"CREATE VIEW v AS SELECT a FROM t", "CREATE VIEW over AS SELECT b FROM t",
				},
				New: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, b TEXT)", "CREATE VIEW over AS SELECT b FROM t"},
			},
			"a column of each kind": {
				Old: []string{
					"CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, gone INTEGER DEFAULT 5 NOT NULL, n VARCHAR(40))",
					"INSERT INTO t VALUES (1, '12', 3, 'x')",
				},
				New: []string{
					"CREATE TABLE t (id INTEGER PRIMARY KEY, a INTEGER NOT NULL, n VARCHAR(80) DEFAULT 'it''s', new BOOLEAN DEFAULT TRUE NOT NULL)",
					"INSERT INTO t VALUES (1, 12, 'x', 0)",
				},
				Says: []string{
					"down: The values of the column gone of t are not brought back: the column is made again, after the table's other columns, and every row has its default, 5 there.",
					"up: The column gone of t is dropped, with every value in it.",
					"up: Making the column a of t NOT NULL is refused while a row has NULL there.",
					"up: PRAGMA foreign_keys = OFF;\nBEGIN;",
					"up: SELECT abs(-9223372036854775808) FROM pragma_foreign_key_check('t');",
				},
			},
			"tables that come and go": {
				Old: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT COLLATE NOCASE)", "INSERT INTO t (note) VALUES ('a')", "CREATE TABLE exact (a INTEGER PRIMARY KEY, b TEXT) STRICT, WITHOUT ROWID"},
				New: []string{"CREATE TABLE other (id INTEGER PRIMARY KEY)"},
				Says: []string{
					"down: The rows of the table t are not brought back: the table is made again empty.",
					`down: "note" TEXT COLLATE NOCASE`,
					`down: PRIMARY KEY ("id" AUTOINCREMENT)`,
					"down: The table other is dropped, with every row in it.",
				},
			},
			"a view gives a column up, and one is over it": {
				Old: []string{
					"CREATE TABLE t (id INTEGER, a INTEGER, b TEXT)", "CREATE VIEW v AS SELECT id, a FROM t", "CREATE VIEW over AS SELECT id FROM v",
					"CREATE TRIGGER trg INSTEAD OF INSERT ON v BEGIN INSERT INTO t (id) VALUES (NEW.id); END",
				},
				New: []string{
					"CREATE TABLE t (id INTEGER, a INTEGER, b TEXT)", "CREATE VIEW v AS SELECT id, a, b FROM t", "CREATE VIEW over AS SELECT id FROM v",
					"CREATE TRIGGER trg INSTEAD OF INSERT ON v BEGIN INSERT INTO t (id) VALUES (NEW.id); END",
				},
			},
			"keys, checks, and references": {
				Old: []string{
					"CREATE TABLE p (id INTEGER PRIMARY KEY, code TEXT)",
					"CREATE TABLE t (id INTEGER, p_id INTEGER, a INTEGER, CONSTRAINT t_a CHECK (a > 0), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES p (id))",
					"INSERT INTO p VALUES (1, 'a')", "INSERT INTO t VALUES (1, 1, 2)",
				},
				New: []string{
					"CREATE TABLE p (id INTEGER PRIMARY KEY, code TEXT NOT NULL, CONSTRAINT p_code UNIQUE (code))",
					"CREATE TABLE t (id INTEGER PRIMARY KEY, p_id INTEGER, a INTEGER, code TEXT, CONSTRAINT t_a CHECK (a > 1), " +
						"CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES p (id) ON UPDATE CASCADE ON DELETE SET NULL, CONSTRAINT t_code FOREIGN KEY (code) REFERENCES p (code))",
					"INSERT INTO p VALUES (1, 'a')", "INSERT INTO t VALUES (1, 1, 2, 'a')",
				},
			},
			"indexes the app makes, and does not": {
				Old: []string{"CREATE TABLE t (id INTEGER, a INTEGER, b TEXT)", "CREATE INDEX t_a ON t (a)", "CREATE INDEX t_down ON t (a, id)"},
				New: []string{
					"CREATE TABLE t (id INTEGER, a INTEGER, b TEXT)", "CREATE UNIQUE INDEX t_b ON t (b, a)", "CREATE INDEX t_part ON t (a) WHERE a > 0",
					"CREATE INDEX t_down ON t (a DESC, id)", "CREATE INDEX t_case ON t (b COLLATE NOCASE)",
				},
				ByHand: []string{"up table:t/index:t_part", "up table:t/index:t_case", "back down table:t/index:t_part", "back down table:t/index:t_case"},
				Says:   []string{`up: CREATE INDEX "main"."t_down" ON "t" ("a" DESC, "id");`},
			},
			"triggers": {
				Old: []string{"CREATE TABLE t (id INTEGER, a INTEGER)", "CREATE TRIGGER trg AFTER INSERT ON t BEGIN UPDATE t SET a = 1; -- one\nUPDATE t SET a = 2; END"},
				New: []string{"CREATE TABLE t (id INTEGER, a INTEGER)", "CREATE TRIGGER trg AFTER INSERT ON t BEGIN UPDATE t SET a = 3; END", "CREATE TRIGGER more AFTER DELETE ON t BEGIN SELECT 1; END"},
			},
			"what the app leaves to hand": {
				Old:    []string{"CREATE TABLE t (id INTEGER, a INTEGER)", "CREATE VIRTUAL TABLE notes USING fts5(body)"},
				New:    []string{"CREATE TABLE t (id INTEGER, a INTEGER, b TEXT, twice INTEGER GENERATED ALWAYS AS (a * 2) VIRTUAL)", "CREATE VIRTUAL TABLE notes USING fts5(body)"},
				ByHand: []string{"up table:t/column:twice", "back down table:t/column:twice"},
			},
			"names and text that would end a comment or a statement": {
				Old: []string{`CREATE TABLE "a;""b" (id INTEGER)`},
				New: []string{
					`CREATE TABLE "a;""b" (id INTEGER, "x` + "\n" + `y" TEXT DEFAULT '-- ` + "\n" + `;')`,
					"CREATE TABLE \"line\nDROP TABLE nothing;\" (id INTEGER)",
					"CREATE INDEX part ON \"line\nDROP TABLE nothing;\" (id) WHERE id > 0",
				},
				ByHand: []string{"up table:line\nDROP TABLE nothing;/index:part", "back down table:line\nDROP TABLE nothing;/index:part"},
			},
		},
	})
}

// TestOfflineHolds is a snapshot whose definitions are more than what they stand for: none of it is run.
func TestOfflineHolds(t *testing.T) {
	for name, table := range map[string]snapshot.Relation{
		"a table filled by a query": {Name: "t", Kind: "table", Definition: "CREATE TABLE t AS SELECT 1 AS a"},
		"another file":              {Name: "t", Kind: "table", Definition: "ATTACH 'other.db' AS other"},
		"an index of another kind": {Name: "t", Kind: "table", Definition: "CREATE TABLE t (a INTEGER)", Indexes: []snapshot.Index{
			{Name: "i", Columns: []string{"a"}, Definition: "CREATE TABLE i AS SELECT 1"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			schema := engine.ReadSnapshot(&snapshot.File{Engine: "sqlite", Schema: Schema, Tables: []snapshot.Relation{table}})
			db, err := Driver{}.Offline(t.Context(), 0, "3.45.1", &engine.Blueprint{Now: schema})
			if err == nil {
				db.Close()
				t.Fatal("it was made")
			}
			if !strings.Contains(err.Error(), "is not a CREATE") && !strings.Contains(err.Error(), "cannot be read") {
				t.Fatal(err)
			}
		})
	}
	db, err := Driver{}.Offline(t.Context(), 0, "3.31.0", &engine.Blueprint{Now: &engine.SchemaSnapshot{Schema: Schema}})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.(*offline).db.Exec("ATTACH ':memory:' AS other"); err == nil {
		t.Fatal("it opened another database")
	}
}

func TestUnended(t *testing.T) {
	for name, test := range map[string]struct{ sql, want string }{
		"a division":          {"CREATE VIEW v AS SELECT a\n/\n2", "CREATE VIEW v AS SELECT a\n\n/ 2"},
		"with comments after": {"CREATE VIEW v AS SELECT a\n / -- by\n/* two */ 2", "CREATE VIEW v AS SELECT a\n  -- by\n/* two */ / 2"},
		"a name":              {"CREATE VIEW v AS SELECT a AS\nGo\nFROM t", "CREATE VIEW v AS SELECT a AS\n\nGo FROM t"},
		"within a line":       {"CREATE VIEW v AS SELECT a /\n2 AS go\nFROM t", "CREATE VIEW v AS SELECT a /\n2 AS go\nFROM t"},
		"text":                {"CREATE VIEW v AS SELECT '\n/\ngo\n' /*\n/\n*/ AS a", "CREATE VIEW v AS SELECT '\n/\ngo\n' /*\n/\n*/ AS a"},
		"a trigger":           {"CREATE TRIGGER g AFTER INSERT ON t BEGIN SELECT 1\n/\n2; END", "CREATE TRIGGER g AFTER INSERT ON t BEGIN SELECT 1\n/\n2; END"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := unended(test.sql); got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}
