package oracle

import (
	"regexp"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestMigration(t *testing.T) { eachServer(t, testMigration) }

var (
	madeUp = regexp.MustCompile(`SYS_C\d+|ISEQ\$\$_\d+|\b(?:PK|UQ|FK|CK)_\w+`)
	// unsaid is what Oracle writes of a key whose name was made up by another than itself, of a default that is gone, and
	// of a column that takes no NULL for its own sake and not its key's.
	unsaid = regexp.MustCompile(`CONSTRAINT \\?"\?\\?" | DEFAULT NULL| NOT NULL ENABLE`)
	// apart is how 21c and later write a key whose index was made before it, as one that changed has: the index and the key
	// each in a statement of its own. The index is among the table's indexes too.
	apart      = strings.NewReplacer(`"   ) "`, `"   )"`, `"  "`, "")
	apartIndex = regexp.MustCompile(`^"  CREATE (UNIQUE )?INDEX .*"$`)
	apartKey   = regexp.MustCompile(`^"ALTER TABLE \S+ ADD `)
	apartUsing = regexp.MustCompile(`USING INDEX \\"[^ ]+\\"  ENABLE`)
)

// alike is a line with no name the server or the app made up, and no comma after it: a constraint made again is the last.
func alike(line string) string {
	line = unsaid.ReplaceAllString(madeUp.ReplaceAllString(line, "?"), "")
	if whole, ok := strings.CutSuffix(line, `, "`); ok {
		line = whole + `"`
	}
	line = apartUsing.ReplaceAllString(apartKey.ReplaceAllString(apart.Replace(line), `"\t `), "USING INDEX  ENABLE")
	if line == `"default": "NULL"` || apartIndex.MatchString(line) {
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
					"CREATE TABLE {schema}.t (id NUMBER(5) PRIMARY KEY, a VARCHAR2(20), gone NUMBER(5) DEFAULT 5 NOT NULL, n VARCHAR2(40) DEFAULT ON NULL 'old', m VARCHAR2(40) DEFAULT 'old')",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10) PRIMARY KEY, a NUMBER(5) NOT NULL, n VARCHAR2(80) DEFAULT 'old' NOT NULL, m VARCHAR2(80) DEFAULT 'it''s & x', new DATE DEFAULT SYSDATE NOT NULL)",
				},
				Says: []string{
					"down: The values of the column GONE of T are not brought back: the column is made again, after the table's other columns, and every row has its default, 5 there.",
					"up: Making the column A of T NUMBER(5) is refused while a row has a value there",
				},
				ByHand: []string{"up table:T/column:N/beyond", "back up table:T/column:N/beyond"},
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
			"keys that change": {
				Old: []string{
					"CREATE TABLE {schema}.p (id NUMBER(10) PRIMARY KEY, a NUMBER(10) NOT NULL, b NUMBER(10), CONSTRAINT p_u UNIQUE (a), CONSTRAINT p_late UNIQUE (b, id) DEFERRABLE)",
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), CONSTRAINT t_p FOREIGN KEY (id) REFERENCES {schema}.p (id), CONSTRAINT t_u FOREIGN KEY (a) REFERENCES {schema}.p (a), CHECK (a > 1))",
				},
				New: []string{
					"CREATE TABLE {schema}.p (id NUMBER(10), a NUMBER(10), b NUMBER(10), PRIMARY KEY (id, a), CONSTRAINT p_u UNIQUE (a) DEFERRABLE, CONSTRAINT p_late UNIQUE (b, a) DISABLE)",
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10), CONSTRAINT t_p FOREIGN KEY (id, a) REFERENCES {schema}.p (id, a), CONSTRAINT t_u FOREIGN KEY (a) REFERENCES {schema}.p (a) ON DELETE CASCADE, CHECK (a > 2))",
				},
				Says: []string{"up: The rows of P do not fit the primary key (ID, A)"},
			},
			"a key that goes with an index of another name": {
				Old: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10))", "CREATE UNIQUE INDEX {schema}.t_own ON {schema}.t (a)",
					"ALTER TABLE {schema}.t ADD CONSTRAINT t_a UNIQUE (a) USING INDEX {schema}.t_own",
				},
				New: []string{"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10))"},
				// The key comes back with an index of its own name.
				Loses: []string{`T_OWN`, `T_A`, `USING INDEX`, `"  )  ENABLE"`},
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
				Says:   []string{`up: CREATE INDEX "DBSELECT_MIG"."T_DOWN_NEW" ON "DBSELECT_MIG"."T" ("A" DESC, "ID")`},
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
				New:    []string{"CREATE TABLE {schema}.other (id NUMBER(10))"},
				ByHand: []string{"down table:T/options", "back up table:T/options"},
			},
			"an index that can't be divided as its table is": {
				Old: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10)) PARTITION BY HASH (id) (PARTITION one, PARTITION two)",
					"CREATE UNIQUE INDEX {schema}.i ON {schema}.t (id) LOCAL",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10), a NUMBER(10)) PARTITION BY HASH (id) (PARTITION one, PARTITION two)",
					"CREATE UNIQUE INDEX {schema}.i ON {schema}.t (a)",
				},
				Says:  []string{"up: The index I is made again without its partitions"},
				Loses: []string{`"LOCAL"`, `"settings": [`},
			},
			"invisible columns": {
				Old: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10) PRIMARY KEY, a NUMBER(5) INVISIBLE, b NUMBER(5), c VARCHAR2(20) INVISIBLE DEFAULT 'x' NOT NULL)",
					"CREATE TABLE {schema}.turned (a NUMBER(5), b NUMBER(5) INVISIBLE)",
					"CREATE TABLE {schema}.gone (id NUMBER(10), a VARCHAR2(20) INVISIBLE DEFAULT 'x' NOT NULL, n NUMBER(10) INVISIBLE GENERATED BY DEFAULT AS IDENTITY)",
					"COMMENT ON COLUMN {schema}.gone.a IS 'unseen'",
					"CREATE VIEW {schema}.v (id, a INVISIBLE, b) AS SELECT id, a, b FROM {schema}.t",
					"CREATE VIEW {schema}.w (one, two INVISIBLE, three) AS SELECT id, b + 1, b FROM {schema}.t",
					"CREATE VIEW {schema}.x (one, two, three) AS SELECT id, b + 1, b FROM {schema}.t",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id NUMBER(10) PRIMARY KEY, a NUMBER(5), b NUMBER(5) INVISIBLE, c VARCHAR2(40) INVISIBLE DEFAULT 'x' NOT NULL, d NUMBER(5) INVISIBLE DEFAULT 4 NOT NULL)",
					"CREATE TABLE {schema}.turned (a NUMBER(5) INVISIBLE, b NUMBER(5))",
					"CREATE VIEW {schema}.v (id, a INVISIBLE, b) AS SELECT id, a, b + 1 FROM {schema}.t",
					"CREATE VIEW {schema}.w (one, two, three INVISIBLE) AS SELECT id, b + 1, b FROM {schema}.t",
					"CREATE VIEW {schema}.x (one INVISIBLE, two, three) AS SELECT id, b + 1, b FROM {schema}.t",
					"CREATE VIEW {schema}.y (one, two INVISIBLE, three) AS SELECT id, b + 1, b FROM {schema}.t",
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
