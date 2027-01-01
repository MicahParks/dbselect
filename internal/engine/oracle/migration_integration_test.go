package oracle

import (
	"regexp"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestMigration(t *testing.T) { eachServer(t, testMigration) }

var (
	madeUp = regexp.MustCompile(`SYS_C\d+|\b(?:PK|UQ|FK|CK)_\w+`)
	// unsaid is what Oracle writes of a key whose name was made up by another than itself, of a default that is gone, and
	// of a column that takes no NULL for its own sake and not its key's.
	unsaid = regexp.MustCompile(`CONSTRAINT \\?"\?\\?" | DEFAULT NULL| NOT NULL ENABLE`)
)

// alike is a line with no name the server or the app made up.
func alike(line string) string {
	line = unsaid.ReplaceAllString(madeUp.ReplaceAllString(line, "?"), "")
	if line == `"default": "NULL"` {
		return ""
	}
	return line
}

// testMigration takes a user's schema there and back by files, as system, who makes it.
func testMigration(t *testing.T, s server) {
	db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	t.Run("compared", func(t *testing.T) { enginetest.MigrateCompared(t, comparing(db), Driver{}, alike) })
	enginetest.MigrationSuite(t, enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: "DBSELECT_MIG", Alike: alike,
		Drop:  []string{"DROP USER {schema} CASCADE"},
		Setup: []string{"CREATE USER {schema} IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS"},
		Pairs: map[string]enginetest.Pair{
			"a column of each kind": {
				Old: []string{
					"CREATE TABLE {schema}.t (id NUMBER(5) PRIMARY KEY, a VARCHAR2(20), gone NUMBER(5) DEFAULT 5 NOT NULL, n VARCHAR2(40) DEFAULT ON NULL 'old')",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10) PRIMARY KEY, a NUMBER(5) NOT NULL, n VARCHAR2(80) DEFAULT 'it''s & x', new DATE DEFAULT SYSDATE NOT NULL)",
				},
				Says: []string{
					"down: The values of the column GONE of T are not brought back: the column is made again, after the table's other columns, and every row has its default, 5 there.",
					"up: Making the column A of T NUMBER(5) is refused while a row has a value there",
				},
				// The new default says nothing of ON NULL, which the down does not add.
				Loses: []string{"DEFAULT", "nullable"},
			},
			"keys, checks, and references that the server named": {
				Old: []string{
					"CREATE TABLE {schema}.p (id NUMBER(10) PRIMARY KEY, code VARCHAR2(20))",
					"CREATE TABLE {schema}.t (id NUMBER(10), p_id NUMBER(10) REFERENCES {schema}.p (id), a NUMBER(10) CHECK (a > 0), b NUMBER(10), code VARCHAR2(20), UNIQUE (a, b))",
				},
				New: []string{
					"CREATE TABLE {schema}.p (id NUMBER(10) PRIMARY KEY, code VARCHAR2(20) NOT NULL, UNIQUE (code))",
					"CREATE TABLE {schema}.t (id NUMBER(10) PRIMARY KEY, p_id NUMBER(10) REFERENCES {schema}.p (id) ON DELETE SET NULL, a NUMBER(10) CHECK (a > 1), b NUMBER(10) UNIQUE, code VARCHAR2(20) REFERENCES {schema}.p (code))",
				},
				Says: []string{"up: c.search_condition_vc = 'a > 0'", `up: CONSTRAINT "UQ_P_CODE" UNIQUE ("CODE")`},
			},
			"keys, checks, and references with names": {
				Old: []string{
					"CREATE TABLE {schema}.p (id NUMBER(10) CONSTRAINT the_key PRIMARY KEY, code VARCHAR2(20))",
					"CREATE TABLE {schema}.t (id NUMBER(10), p_id NUMBER(10), a NUMBER(10), CONSTRAINT t_a CHECK (a > 0), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10) CONSTRAINT t_pk PRIMARY KEY, p_id NUMBER(10), a NUMBER(10), CONSTRAINT t_a CHECK (a > 1), CONSTRAINT t_b UNIQUE (a))",
				},
			},
			"a view names its columns": {
				Old: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), b NUMBER(10))",
					"CREATE VIEW {schema}.v (one, two) AS SELECT id, a FROM {schema}.t WHERE a > 1 WITH READ ONLY",
					"CREATE VIEW {schema}.a_over AS SELECT one FROM {schema}.v",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), b NUMBER(12))",
					"CREATE VIEW {schema}.v (one, two, three) AS SELECT id, a, b FROM {schema}.t",
					"CREATE VIEW {schema}.a_over AS SELECT one FROM {schema}.v",
					"CREATE VIEW {schema}.other (x) AS SELECT id FROM {schema}.t",
				},
			},
			"indexes the app makes, and does not": {
				Old: []string{"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), b VARCHAR2(20))", "CREATE INDEX {schema}.t_a ON {schema}.t (a)", "CREATE INDEX {schema}.t_down ON {schema}.t (a, id)"},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), b VARCHAR2(20))", "CREATE UNIQUE INDEX {schema}.t_b ON {schema}.t (b, a)",
					"CREATE BITMAP INDEX {schema}.t_part ON {schema}.t (id)", "CREATE INDEX {schema}.t_down ON {schema}.t (a DESC, id)",
				},
				ByHand: []string{"up table:T/index:T_PART", "back down table:T/index:T_PART"},
				Says:   []string{`up: CREATE INDEX "DBSELECT_MIG"."T_DOWN" ON "DBSELECT_MIG"."T" ("A" DESC, "ID")`},
			},
			"sequences, triggers, and routines": {
				Old: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10))", "CREATE SEQUENCE {schema}.s INCREMENT BY 2",
					"CREATE TRIGGER {schema}.trg BEFORE INSERT ON {schema}.t FOR EACH ROW BEGIN :NEW.a := 1; END;",
					"CREATE FUNCTION {schema}.f(a NUMBER) RETURN NUMBER IS BEGIN RETURN a + 1; END;",
					"CREATE PACKAGE {schema}.pkg IS PROCEDURE p; END;", "CREATE PACKAGE BODY {schema}.pkg IS PROCEDURE p IS BEGIN NULL; END; END;",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10))", "CREATE SEQUENCE {schema}.s INCREMENT BY 3", "CREATE SEQUENCE {schema}.s2 START WITH 10",
					"CREATE TRIGGER {schema}.trg BEFORE INSERT ON {schema}.t FOR EACH ROW BEGIN :NEW.a := 2; :NEW.id := LENGTH('it''s'); END;",
					"ALTER TRIGGER {schema}.trg DISABLE",
					"CREATE FUNCTION {schema}.f(a NUMBER) RETURN NUMBER IS BEGIN RETURN a + 2; -- two\nEND;",
					"CREATE PROCEDURE {schema}.q IS n NUMBER; BEGIN n := {schema}.f(1); END;",
				},
			},
			"a table's options": {
				Old: []string{
					"CREATE TABLE {schema}.kept (id NUMBER(10))",
					"CREATE GLOBAL TEMPORARY TABLE {schema}.t (id NUMBER(10)) ON COMMIT PRESERVE ROWS",
					"CREATE TABLE {schema}.u (id NUMBER(10), a NUMBER(5) INVISIBLE)",
				},
				New:   []string{"CREATE TABLE {schema}.other (id NUMBER(10))"},
				Loses: []string{"TEMPORARY", "ON COMMIT", "INVISIBLE", "CREATE TABLE", `"A"`, `"ID"`, `\"ID\"`, `"   )"`, "definition"},
				Says: []string{
					"down: The table T is made without: GLOBAL TEMPORARY ON COMMIT PRESERVE ROWS.",
					`down: The table U is made without its invisible column "A", which is not read.`,
				},
			},
			"what the app leaves to hand": {
				Old:    []string{"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10))"},
				New:    []string{"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), twice NUMBER(10) GENERATED ALWAYS AS (a * 2), b NUMBER(10))"},
				ByHand: []string{"up table:T/column:TWICE", "back down table:T/column:TWICE"},
			},
			"names and text that would end a comment or a statement": {
				Old: []string{`CREATE TABLE {schema}."a;'b" (id NUMBER(10))`},
				New: []string{
					`CREATE TABLE {schema}."a;'b" (id NUMBER(10), "x` + "\n" + `y" VARCHAR2(20) DEFAULT '-- ` + "\n" + `;')`,
					"CREATE TABLE {schema}.\"line\nDROP TABLE nothing;\" (id NUMBER(10))",
					"CREATE BITMAP INDEX {schema}.part ON {schema}.\"line\nDROP TABLE nothing;\" (id)",
				},
				ByHand: []string{"up table:line\nDROP TABLE nothing;/index:PART", "back down table:line\nDROP TABLE nothing;/index:PART"},
			},
		},
	})
}
