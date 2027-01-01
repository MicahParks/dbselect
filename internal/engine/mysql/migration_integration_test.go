package mysql

import (
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMigration takes databases of each server there and back by files, as root, who makes them.
func TestMigration(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			t.Run("compared", func(t *testing.T) { enginetest.MigrateCompared(t, comparing(db), Driver{}, nil) })
			pairs := map[string]enginetest.Pair{
				"a column of each kind": {
					Old: []string{
						"CREATE TABLE {schema}.t (id int PRIMARY KEY, a varchar(20), gone int NOT NULL DEFAULT 5, n varchar(40) COMMENT 'it''s; -- n')",
						"INSERT INTO {schema}.t VALUES (1, '12', 3, 'x')",
					},
					New: []string{
						"CREATE TABLE {schema}.t (id bigint PRIMARY KEY, a int NOT NULL, n varchar(80) NOT NULL DEFAULT 'it''s \\\\', new int NOT NULL)",
						"INSERT INTO {schema}.t VALUES (1, 12, 'x', 2)",
					},
					Says: []string{
						"down: The values of the column gone of t are not brought back: the column is made again, after the table's other columns, and every row has its default, 5 there.",
						"back down: The values of the column new of t are not brought back: the column is made again, after the table's other columns, and every row has its type's empty value there.",
						"up: Making the column a of t NOT NULL is refused while a row has NULL there.",
					},
				},
				"a timestamp that takes NULL": {
					Old: []string{"CREATE TABLE {schema}.t (id int, became datetime, added timestamp NULL)"},
					New: []string{"CREATE TABLE {schema}.t (id int, became timestamp NULL)", "CREATE TABLE {schema}.made (at timestamp NULL)"},
				},
				"a new column that takes no NULL": {
					Old: []string{"CREATE TABLE {schema}.t (id int, day date NOT NULL, n int NOT NULL)"},
					New: []string{"CREATE TABLE {schema}.t (id int)"},
					Says: []string{
						"down: Adding the column day to t is refused while the table has a row: the column takes no NULL and has no default.",
						"down: The values of the column n of t are not brought back: the column is made again, after the table's other columns, and every row has its type's empty value there.",
					},
				},
				"what a column is beyond its type": {
					Old: []string{
						"CREATE TABLE {schema}.t (id int, a varchar(20) CHARACTER SET latin1 COLLATE latin1_bin DEFAULT 'x', at timestamp NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP COMMENT 'when', gone timestamp NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP)",
						"CREATE TABLE {schema}.kept (id int, a varchar(20)) ENGINE=MyISAM ROW_FORMAT=DYNAMIC DEFAULT CHARSET=latin1 COLLATE=latin1_bin COMMENT='it''s'",
					},
					New: []string{
						"CREATE TABLE {schema}.t (id int, a int, at timestamp NULL DEFAULT NULL)",
					},
					Loses: []string{"`gone` timestamp"},
					Says:  []string{"down: The column gone of t is made without what it had beyond its type and its default: ON UPDATE"},
				},
				"a view's head and tail": {
					Old: []string{
						"CREATE TABLE {schema}.t (id int, a int)",
						"CREATE ALGORITHM=MERGE SQL SECURITY INVOKER VIEW {schema}.v AS SELECT id, a FROM {schema}.t WHERE a > 1 WITH LOCAL CHECK OPTION",
						"CREATE VIEW {schema}.a_over AS SELECT id FROM {schema}.v",
					},
					New: []string{
						"CREATE TABLE {schema}.t (id int, a bigint)",
						"CREATE VIEW {schema}.v AS SELECT id FROM {schema}.t WHERE a > 2",
						"CREATE VIEW {schema}.a_over AS SELECT id FROM {schema}.v",
					},
					Says: []string{"up: The login that runs this file becomes the definer, with its sql_mode, of: the view v."},
				},
				"keys, checks, and references": {
					Old: []string{
						"CREATE TABLE {schema}.p (id int PRIMARY KEY, code varchar(20))",
						"CREATE TABLE {schema}.t (id int, p_id int, a int, CONSTRAINT t_a CHECK (a > 0), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))",
					},
					New: []string{
						"CREATE TABLE {schema}.p (id int PRIMARY KEY, code varchar(20) NOT NULL, CONSTRAINT p_code UNIQUE (code))",
						"CREATE TABLE {schema}.t (id int PRIMARY KEY, p_id int, a int, code varchar(20), CONSTRAINT t_a CHECK (a > 1), " +
							"CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id) ON UPDATE CASCADE ON DELETE SET NULL, CONSTRAINT t_code FOREIGN KEY (code) REFERENCES {schema}.p (code))",
					},
				},
				"indexes the app makes, and does not": {
					Old: []string{"CREATE TABLE {schema}.t (id int, a int, b varchar(200))", "CREATE INDEX t_a ON {schema}.t (a)", "CREATE INDEX t_down ON {schema}.t (a, id)"},
					New: []string{
						"CREATE TABLE {schema}.t (id int, a int, b varchar(200))", "CREATE UNIQUE INDEX t_b ON {schema}.t (b, a)",
						"CREATE INDEX t_part ON {schema}.t (b(10))", "CREATE INDEX t_down ON {schema}.t (a DESC, id)",
					},
					ByHand: []string{"up table:t/index:t_part", "back down table:t/index:t_part"},
				},
				"triggers and routines with a body": {
					Old: []string{
						"CREATE TABLE {schema}.t (id int, a int)",
						"CREATE TRIGGER {schema}.trg BEFORE INSERT ON {schema}.t FOR EACH ROW BEGIN SET NEW.a = 1; SET NEW.id = 2; -- $$ the end;\nEND",
						"CREATE FUNCTION {schema}.f(a int) RETURNS int DETERMINISTIC RETURN a + 1",
						"CREATE PROCEDURE {schema}.p(a int) BEGIN SELECT {schema}.f(a); END",
					},
					New: []string{
						"CREATE TABLE {schema}.t (id int, a int)",
						"CREATE TRIGGER {schema}.trg BEFORE INSERT ON {schema}.t FOR EACH ROW SET NEW.a = length('it''s\\n')",
						"CREATE FUNCTION {schema}.f(a int) RETURNS int DETERMINISTIC RETURN a + 2",
						"CREATE PROCEDURE {schema}.p(a int) BEGIN SELECT {schema}.f(a); SELECT 'it''s', \"q\", 'a\\\\b', _latin1'x'; END",
						"CREATE PROCEDURE {schema}.q(a int) BEGIN CALL {schema}.p(a); END",
					},
					Says: []string{"down: DELIMITER $1$\n", "up: DELIMITER $$\n"},
				},
				"what the app leaves to hand": {
					Old: []string{"CREATE TABLE {schema}.t (id int, a int)"},
					New: []string{"CREATE TABLE {schema}.t (id int, a int, twice int GENERATED ALWAYS AS (a * 2) STORED, b int)"},
					ByHand: []string{
						"up table:t/column:twice", "back down table:t/column:twice",
					},
				},
				"names and text that would end a comment or a statement": {
					Old: []string{"CREATE TABLE {schema}.`a;\"``b` (id int)"},
					New: []string{
						"CREATE TABLE {schema}.`a;\"``b` (id int, `x\ny` varchar(20) DEFAULT '-- \\n;')",
						"CREATE TABLE {schema}.`line\nDROP TABLE nothing;` (id varchar(200))",
						"CREATE INDEX part ON {schema}.`line\nDROP TABLE nothing;` (id(5))",
					},
					ByHand: []string{"up table:line\nDROP TABLE nothing;/index:part", "back down table:line\nDROP TABLE nothing;/index:part"},
				},
			}
			if db.Info().Engine == dbselectv1.Engine_ENGINE_MARIADB {
				pairs["sequences"] = enginetest.Pair{
					Old: []string{"CREATE SEQUENCE {schema}.s INCREMENT 2"},
					New: []string{"CREATE SEQUENCE {schema}.s INCREMENT 3 CACHE 5", "CREATE SEQUENCE {schema}.s2 START 10"},
				}
			}
			enginetest.MigrationSuite(t, enginetest.Migrating{
				DB: db, Driver: Driver{}, Schema: "dbselect_mig",
				Drop: []string{"DROP DATABASE IF EXISTS {schema}"}, Setup: []string{"CREATE DATABASE {schema}"}, Pairs: pairs,
			})
		})
	}
}
