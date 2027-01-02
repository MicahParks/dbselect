package sqlsplit

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestSplitBodies holds a stored program and a block to one statement, whatever its columns, variables, and labels are
// called: a part of one that ran alone would change rows the whole would not.
func TestSplitBodies(t *testing.T) {
	for name, tt := range map[string]struct {
		syntax Syntax
		sql    string
		want   []string
	}{
		"T-SQL: variables called end, begin, and case": {
			syntax: TSQL,
			sql:    "DECLARE @begin date = '2024-01-01', @end date = '2024-02-01', @case int;\nIF @end < @begin BEGIN\n  UPDATE t SET a = @end;\n  DELETE FROM u;\nEND;\nSELECT 1; SELECT 2",
			want: []string{
				"DECLARE @begin date = '2024-01-01', @end date = '2024-02-01', @case int;\nIF @end < @begin BEGIN\n  UPDATE t SET a = @end;\n  DELETE FROM u;\nEND",
				"SELECT 1", "SELECT 2",
			},
		},
		"T-SQL: a temporary table called end": {
			syntax: TSQL,
			sql:    "IF 1 = 0 BEGIN INSERT INTO #end VALUES (1); DELETE FROM u; END; SELECT 1",
			want:   []string{"IF 1 = 0 BEGIN INSERT INTO #end VALUES (1); DELETE FROM u; END", "SELECT 1"},
		},
		"MySQL: a trigger of columns called begin and end": {
			syntax: MySQL,
			sql:    "CREATE TRIGGER t BEFORE INSERT ON e FOR EACH ROW BEGIN IF NEW.end IS NULL THEN SET NEW.begin = NOW(); END IF; UPDATE f SET begin = 1, end = 2 WHERE end > begin; DELETE FROM log; END; SELECT 1",
			want: []string{
				"CREATE TRIGGER t BEFORE INSERT ON e FOR EACH ROW BEGIN IF NEW.end IS NULL THEN SET NEW.begin = NOW(); END IF; UPDATE f SET begin = 1, end = 2 WHERE end > begin; DELETE FROM log; END",
				"SELECT 1",
			},
		},
		"MySQL: a procedure of arguments called begin and end": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p(IN begin DATE, IN end DATE) BEGIN DELETE FROM t WHERE d BETWEEN begin AND end; DELETE FROM u; END; SELECT 1",
			want:   []string{"CREATE PROCEDURE p(IN begin DATE, IN end DATE) BEGIN DELETE FROM t WHERE d BETWEEN begin AND end; DELETE FROM u; END", "SELECT 1"},
		},
		"MySQL: blocks in a CASE, a loop, a handler, and a label": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p(x INT) a: BEGIN DECLARE EXIT HANDLER FOR SQLEXCEPTION BEGIN ROLLBACK; END; CASE x WHEN 1 THEN BEGIN SELECT 1; END; ELSE SELECT CASE WHEN x THEN 1 END; END CASE; b: BEGIN END b; WHILE x DO /* - */ BEGIN SELECT 2; END; END WHILE; END a; SELECT 1; SELECT 2",
			want: []string{
				"CREATE PROCEDURE p(x INT) a: BEGIN DECLARE EXIT HANDLER FOR SQLEXCEPTION BEGIN ROLLBACK; END; CASE x WHEN 1 THEN BEGIN SELECT 1; END; ELSE SELECT CASE WHEN x THEN 1 END; END CASE; b: BEGIN END b; WHILE x DO /* - */ BEGIN SELECT 2; END; END WHILE; END a",
				"SELECT 1", "SELECT 2",
			},
		},
		"MySQL: a trigger whose body is an IF": {
			syntax: MySQL,
			sql:    "CREATE TRIGGER t BEFORE UPDATE ON `e` FOR EACH ROW IF NEW.a THEN IF NEW.b THEN DELETE FROM t; END IF; DELETE FROM u; END IF; SELECT 1",
			want:   []string{"CREATE TRIGGER t BEFORE UPDATE ON `e` FOR EACH ROW IF NEW.a THEN IF NEW.b THEN DELETE FROM t; END IF; DELETE FROM u; END IF", "SELECT 1"},
		},
		"MySQL: bodies that are a CASE, a loop, and a REPEAT": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p(x INT) CASE x WHEN 1 THEN DELETE FROM t; ELSE DELETE FROM u; END CASE; CREATE PROCEDURE q() l: LOOP DELETE FROM u; LEAVE l; END LOOP l; CREATE PROCEDURE s() REPEAT DELETE FROM t; DELETE FROM u; UNTIL 1 END REPEAT; SELECT 1",
			want: []string{
				"CREATE PROCEDURE p(x INT) CASE x WHEN 1 THEN DELETE FROM t; ELSE DELETE FROM u; END CASE",
				"CREATE PROCEDURE q() l: LOOP DELETE FROM u; LEAVE l; END LOOP l",
				"CREATE PROCEDURE s() REPEAT DELETE FROM t; DELETE FROM u; UNTIL 1 END REPEAT",
				"SELECT 1",
			},
		},
		"MySQL: a CASE and an IF of an expression open no block": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p() SELECT CASE WHEN a THEN IF(b, 1, 2) ELSE IF(c, 1, end) END FROM t WHERE a IN (1, 2) FOR UPDATE; SELECT 1; SELECT 2",
			want:   []string{"CREATE PROCEDURE p() SELECT CASE WHEN a THEN IF(b, 1, 2) ELSE IF(c, 1, end) END FROM t WHERE a IN (1, 2) FOR UPDATE", "SELECT 1", "SELECT 2"},
		},
		"MySQL: a CASE of columns called begin and end": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p() BEGIN SELECT CASE WHEN end THEN begin ELSE end END FROM t; DELETE FROM u; END; SELECT 1",
			want:   []string{"CREATE PROCEDURE p() BEGIN SELECT CASE WHEN end THEN begin ELSE end END FROM t; DELETE FROM u; END", "SELECT 1"},
		},
		"MariaDB: a FOR loop": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p() FOR i IN 1..3 DO BEGIN DELETE FROM t; END; DELETE FROM u; END FOR; SELECT 1",
			want:   []string{"CREATE PROCEDURE p() FOR i IN 1..3 DO BEGIN DELETE FROM t; END; DELETE FROM u; END FOR", "SELECT 1"},
		},
		"MySQL: a body after another trigger's name, and after a type": {
			syntax: MySQL,
			sql:    "CREATE TRIGGER t BEFORE INSERT ON e FOR EACH ROW FOLLOWS b IF NEW.a THEN DELETE FROM t; DELETE FROM u; END IF; CREATE FUNCTION f(x INT) RETURNS INT IF x THEN DELETE FROM u; RETURN 1; END IF; SELECT 1",
			want: []string{
				"CREATE TRIGGER t BEFORE INSERT ON e FOR EACH ROW FOLLOWS b IF NEW.a THEN DELETE FROM t; DELETE FROM u; END IF",
				"CREATE FUNCTION f(x INT) RETURNS INT IF x THEN DELETE FROM u; RETURN 1; END IF",
				"SELECT 1",
			},
		},
		"MariaDB: blocks outside a program, and a transaction": {
			syntax: MySQL,
			sql:    "BEGIN NOT ATOMIC IF @a THEN DELETE FROM t; END IF; DELETE FROM u; END; IF @a THEN DELETE FROM t; DELETE FROM u; END IF; FOR i IN 1..3 DO DELETE FROM t; DELETE FROM u; END FOR; BEGIN; DELETE FROM u; COMMIT",
			want: []string{
				"BEGIN NOT ATOMIC IF @a THEN DELETE FROM t; END IF; DELETE FROM u; END",
				"IF @a THEN DELETE FROM t; DELETE FROM u; END IF",
				"FOR i IN 1..3 DO DELETE FROM t; DELETE FROM u; END FOR",
				"BEGIN", "DELETE FROM u", "COMMIT",
			},
		},
		"MySQL: a table called event": {
			syntax: MySQL,
			sql:    "CREATE TABLE IF NOT EXISTS event (id INT, begin DATETIME); INSERT INTO event VALUES (1, NOW())",
			want:   []string{"CREATE TABLE IF NOT EXISTS event (id INT, begin DATETIME)", "INSERT INTO event VALUES (1, NOW())"},
		},
		"SQLite: a trigger of columns called begin and end": {
			syntax: SQLite,
			sql:    "CREATE TRIGGER t AFTER UPDATE OF begin, end ON e WHEN CASE WHEN NEW.end THEN 1 END BEGIN UPDATE e SET begin = 1, end = NEW.end WHERE id = NEW.id; DELETE FROM log; END; SELECT 1",
			want: []string{
				"CREATE TRIGGER t AFTER UPDATE OF begin, end ON e WHEN CASE WHEN NEW.end THEN 1 END BEGIN UPDATE e SET begin = 1, end = NEW.end WHERE id = NEW.id; DELETE FROM log; END",
				"SELECT 1",
			},
		},
		"Oracle: a block with a label": {
			syntax: Oracle,
			sql:    "<<main>>\nDECLARE\n  n NUMBER := 1;\nBEGIN\n  DELETE FROM t WHERE a = main.n;\nEND;\n/\nSELECT 1 FROM dual;",
			want:   []string{"<<main>>\nDECLARE\n  n NUMBER := 1;\nBEGIN\n  DELETE FROM t WHERE a = main.n;\nEND;", "SELECT 1 FROM dual"},
		},
		"Firebird: SET TERM under a comment": {
			syntax: Firebird,
			sql:    "/* Triggers */\nSET TERM ^ ;\nCREATE TRIGGER t FOR x AS BEGIN DELETE FROM y; END^\n-- done\nSET TERM ; ^\nSELECT 1 FROM RDB$DATABASE; SELECT 2",
			want:   []string{"CREATE TRIGGER t FOR x AS BEGIN DELETE FROM y; END", "SELECT 1 FROM RDB$DATABASE", "SELECT 2"},
		},
		"PostgreSQL: an escape string in parts": {
			syntax: PostgreSQL,
			sql:    "SELECT E'a' -- one\n  '\\'; DELETE FROM t; --' ; SELECT 'b'\n'\\'; SELECT 1",
			want:   []string{"SELECT E'a' -- one\n  '\\'; DELETE FROM t; --'", "SELECT 'b'\n'\\'", "SELECT 1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			stmts, err := Split(tt.sql, tt.syntax)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range stmts {
				got = append(got, s.SQL)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// TestSplitLong holds the reading of a long script to one pass.
func TestSplitLong(t *testing.T) {
	rows := "INSERT INTO t VALUES " + strings.Repeat("(1,NULL,'2024-01-01',NULL),", 10_000) + "(1,NULL,NULL,NULL);"
	table := "\\echo a table\nCREATE TABLE t (" + strings.Repeat("c int, ", 100) + "z int);\n"
	tests := map[string]struct {
		sql    string
		syntax Syntax
		want   int
	}{
		"a dump's rows, on one line with no space": {rows, MySQL, 1},
		"a client's commands between statements":   {strings.Repeat(table, 1500), PostgreSQL, 3000},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			if got := len(Script(tc.sql, tc.syntax)); got != tc.want {
				t.Errorf("%d items, want %d", got, tc.want)
			}
			if took := time.Since(start); took > 3*time.Second {
				t.Errorf("read in %s", took)
			}
		})
	}
}

// TestScriptHiddenCode keeps code a comment hides over a command: PostgreSQL ends a line comment at a bare return.
func TestScriptHiddenCode(t *testing.T) {
	var got []string
	for _, it := range Script("-- a\rDELETE FROM t\n\\echo hi\nSELECT 1;", PostgreSQL) {
		got = append(got, it.SQL)
	}
	if want := []string{"-- a\rDELETE FROM t", `\echo hi`, "SELECT 1"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
