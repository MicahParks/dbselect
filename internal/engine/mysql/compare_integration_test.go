package mysql

import (
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompare compares two databases of one server, as root, who makes them.
func TestCompare(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			enginetest.CompareSuite(t, comparing(db))
			t.Run("clauses", func(t *testing.T) { enginetest.ClausesSuite(t, comparing(db), clausesIn(db)) })
			t.Run("kept snapshot", func(t *testing.T) {
				enginetest.KeptSnapshot(t, db, "dbselect_kept", []string{"DROP DATABASE IF EXISTS {schema}"})
			})
		})
	}
}

// comparing is a compare of two databases of one server.
func comparing(db engine.DB) enginetest.Comparing {
	mariadb := db.Info().Engine == dbselectv1.Engine_ENGINE_MARIADB
	setup := []string{
		"CREATE DATABASE {schema}",
		"CREATE TABLE {schema}.cmp_parent (id int PRIMARY KEY, code varchar(20) NOT NULL)",
	}
	// MariaDB makes no index on an expression: one of another method the editor cannot make either.
	expression := "CREATE INDEX cmp_t_expr_idx ON {schema}.cmp_t ((lower(note)))"
	source := []string{"ALTER SEQUENCE {schema}.cmp_seq INCREMENT BY 5", "CREATE SEQUENCE {schema}.cmp_new_seq"}
	target := []string{"CREATE SEQUENCE {schema}.cmp_old_seq"}
	leftOut, made := []string{"triggers: cmp_trg on cmp_t", "views: cmp_new_v, cmp_v"}, []string(nil)
	if mariadb {
		leftOut = append(leftOut, "indexes of a method of the database's own: cmp_t_expr_idx on cmp_t", "sequences: cmp_new_seq, cmp_seq")
		setup = append(setup, "CREATE SEQUENCE {schema}.cmp_seq")
		expression = "CREATE FULLTEXT INDEX cmp_t_expr_idx ON {schema}.cmp_t (note)"
	} else {
		leftOut = append(leftOut, "indexes on expressions: cmp_t_expr_idx on cmp_t")
		source, target = nil, nil
	}
	return enginetest.Comparing{
		Source:       db,
		Target:       db,
		SourceSchema: "dbselect_cmp_a",
		TargetSchema: "dbselect_cmp_b",
		Comments:     true,
		Sequences:    mariadb,
		DBML:         leftOut,
		Made:         made,
		Types: []string{`CREATE TABLE {schema}.cmp_types (id bigint unsigned NOT NULL AUTO_INCREMENT, part tinyint NOT NULL, ok tinyint(1) DEFAULT 1,
					` + "`Unit Price`" + ` decimal(10,2) DEFAULT -1.50, note varchar(40) DEFAULT 'it''s \\\\ "one"', body text, state enum('new','it''s "done"','1') NOT NULL DEFAULT 'new',
					tags set('a','b'), data json, made timestamp NULL DEFAULT CURRENT_TIMESTAMP, at datetime(3), year_of year, bits bit(3), raw varbinary(16), blobby longblob,
					ratio double, small float, fixed char(3), day date DEFAULT '2026-01-31', parent_id int, amount int DEFAULT (1 + 2), wide mediumint unsigned,
					PRIMARY KEY (id, part), CONSTRAINT cmp_types_pair UNIQUE (part, fixed), UNIQUE INDEX cmp_types_day (day),
					CONSTRAINT cmp_types_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
					CONSTRAINT cmp_types_kind CHECK (fixed IN ('a', 'b') OR (part > 0 AND ratio IS NOT NULL)))`},
		Drop:  []string{"DROP DATABASE IF EXISTS {schema}"},
		Setup: setup,
		SourceOnly: append([]string{
			`CREATE TABLE {schema}.cmp_t (id int PRIMARY KEY, parent_id int, qty bigint DEFAULT 0, note varchar(40) DEFAULT 'n' COMMENT 'the note',
						kind varchar(10) NOT NULL, added varchar(20),
						CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON DELETE CASCADE,
						CONSTRAINT cmp_t_qty_check CHECK (qty >= 0)) COMMENT = 'compared'`,
			"CREATE INDEX cmp_t_note_index ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_qty_idx ON {schema}.cmp_t (qty)",
			expression,
			"CREATE TRIGGER {schema}.cmp_trg BEFORE INSERT ON {schema}.cmp_t FOR EACH ROW SET NEW.qty = COALESCE(NEW.qty, 1)",
			"CREATE VIEW {schema}.cmp_v AS SELECT id, note FROM {schema}.cmp_t WHERE note IS NOT NULL",
			`CREATE TABLE {schema}.cmp_new (id int AUTO_INCREMENT PRIMARY KEY, label varchar(30) NOT NULL DEFAULT 'x', parent_id int,
						CONSTRAINT cmp_new_label_key UNIQUE (label), CONSTRAINT cmp_new_label_check CHECK (char_length(label) > 0 AND label <> 'none'),
						CONSTRAINT cmp_new_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id),
						INDEX cmp_new_parent_idx (parent_id)) COMMENT = 'new'`,
			"CREATE VIEW {schema}.cmp_new_v AS SELECT id, label FROM {schema}.cmp_new",
		}, source...),
		TargetOnly: append([]string{
			`CREATE TABLE {schema}.cmp_t (id int PRIMARY KEY, parent_id int, qty int DEFAULT 0, note varchar(40), kind varchar(10), gone int,
						CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id),
						CONSTRAINT cmp_t_qty_check CHECK (qty > 0))`,
			"CREATE INDEX cmp_t_note_idx ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_gone_idx ON {schema}.cmp_t (gone)",
			"CREATE TRIGGER {schema}.cmp_trg BEFORE INSERT ON {schema}.cmp_t FOR EACH ROW SET NEW.qty = COALESCE(NEW.qty, 0)",
			"CREATE VIEW {schema}.cmp_v AS SELECT id, note FROM {schema}.cmp_t",
			"CREATE TABLE {schema}.cmp_old (id int)",
			"CREATE VIEW {schema}.cmp_old_v AS SELECT id FROM {schema}.cmp_old",
		}, target...),
	}
}

func clausesIn(db engine.DB) enginetest.Clauses {
	// MariaDB enforces every check.
	check, made := " NOT ENFORCED", []string{"table:made", "view:made_v", "table:alike/column:added", "view:alike_v/query"}
	if db.Info().Engine == dbselectv1.Engine_ENGINE_MARIADB {
		check = ""
	} else {
		made = append(made, "table:alike/check:alike_n")
	}
	return enginetest.Clauses{
		Source: []string{
			`CREATE TABLE {schema}.made (id int AUTO_INCREMENT PRIMARY KEY, c varchar(20) CHARACTER SET latin1 COLLATE latin1_bin DEFAULT 'a', hid int INVISIBLE,
				at timestamp NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, n int, j json, CONSTRAINT made_n CHECK (n > 0)` + check + `, KEY made_c (c(5)))
				ROW_FORMAT=DYNAMIC DEFAULT CHARSET=latin1 COLLATE=latin1_bin`,
			"CREATE ALGORITHM=MERGE SQL SECURITY INVOKER VIEW {schema}.made_v (a, b) AS SELECT id, c FROM {schema}.made WHERE id > 1 WITH LOCAL CHECK OPTION",
			`CREATE TABLE {schema}.alike (id int AUTO_INCREMENT PRIMARY KEY, c varchar(20) CHARACTER SET latin1 COLLATE latin1_bin, n int INVISIBLE, added varchar(5) CHARACTER SET latin1 COLLATE latin1_bin,
				at timestamp NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, CONSTRAINT alike_n CHECK (n > 0)` + check + `, KEY alike_c (c(5))) ENGINE=MyISAM`,
			"CREATE ALGORITHM=MERGE SQL SECURITY INVOKER VIEW {schema}.alike_v (a, b) AS SELECT id, c FROM {schema}.alike WHERE id > 1 WITH LOCAL CHECK OPTION",
		},
		Target: []string{
			`CREATE TABLE {schema}.alike (id int AUTO_INCREMENT PRIMARY KEY, c varchar(20), n int,
				at timestamp NULL DEFAULT CURRENT_TIMESTAMP, CONSTRAINT alike_n CHECK (n > 0), KEY alike_c (c))`,
			"CREATE VIEW {schema}.alike_v (b, a) AS SELECT id, c FROM {schema}.alike WHERE id > 1",
		},
		Made: made,
		Hand: []string{"table:made/index:made_c", "table:alike/index:alike_c", "table:alike/column:c/collation", "table:alike/column:n/beyond", "table:alike/column:at/beyond", "table:alike/options"},
	}
}
