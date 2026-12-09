package mysql

import (
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompare compares two databases of one server, as root, who makes them.
func TestCompare(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			mariadb := server.want == dbselectv1.Engine_ENGINE_MARIADB
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			setup := []string{
				"CREATE DATABASE {schema}",
				"CREATE TABLE {schema}.cmp_parent (id int PRIMARY KEY, code varchar(20) NOT NULL)",
			}
			// MariaDB makes no index on an expression: one of another method the editor cannot make either.
			expression := "CREATE INDEX cmp_t_expr_idx ON {schema}.cmp_t ((lower(note)))"
			source := []string{"ALTER SEQUENCE {schema}.cmp_seq INCREMENT BY 5", "CREATE SEQUENCE {schema}.cmp_new_seq"}
			target := []string{"CREATE SEQUENCE {schema}.cmp_old_seq"}
			if mariadb {
				setup = append(setup, "CREATE SEQUENCE {schema}.cmp_seq")
				expression = "CREATE FULLTEXT INDEX cmp_t_expr_idx ON {schema}.cmp_t (note)"
			} else {
				source, target = nil, nil
			}
			enginetest.CompareSuite(t, enginetest.Comparing{
				Source:       db,
				Target:       db,
				SourceSchema: "dbselect_cmp_a",
				TargetSchema: "dbselect_cmp_b",
				Comments:     true,
				Sequences:    mariadb,
				Drop:         []string{"DROP DATABASE IF EXISTS {schema}"},
				Setup:        setup,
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
						CONSTRAINT cmp_new_label_key UNIQUE (label), CONSTRAINT cmp_new_label_check CHECK (char_length(label) > 0),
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
			})
		})
	}
}
