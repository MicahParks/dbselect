package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

func TestPlusStatement(t *testing.T) {
	long := strings.Repeat("é", 1300)
	for name, test := range map[string]struct{ sql, want string }{
		"a statement":                     {"ALTER TABLE t ADD b NUMBER", "ALTER TABLE t ADD b NUMBER;\n"},
		"its own end":                     {"ALTER TABLE t ADD b NUMBER;\n", "ALTER TABLE t ADD b NUMBER;\n"},
		"lines":                           {"COMMENT ON TABLE t IS 'one\n\n -- two'", "COMMENT ON TABLE t IS 'one\n\n -- two'\n;\n"},
		"a program":                       {"CREATE PROCEDURE p IS\n-----\nBEGIN\n  NULL;\nEND;", "CREATE PROCEDURE p IS\n-----\nBEGIN\n  NULL;\nEND;\n/\n"},
		"a semicolon that ends a line":    {"COMMENT ON TABLE t IS 'one;\ntwo'", "BEGIN\nEXECUTE IMMEDIATE\n'COMMENT ON TABLE t IS ''one;' || CHR(10) ||\n'two''';\nEND;\n/\n"},
		"a command, its own end left out": {"CREATE VIEW v AS SELECT 1 AS\n#a FROM dual;", "BEGIN\nEXECUTE IMMEDIATE\n'CREATE VIEW v AS SELECT 1 AS' || CHR(10) ||\n'#a FROM dual';\nEND;\n/\n"},
		"a hyphen":                        {"COMMENT ON TABLE t IS 'one -\ntwo'", "BEGIN\nEXECUTE IMMEDIATE\n'COMMENT ON TABLE t IS ''one -' || CHR(10) ||\n'two''';\nEND;\n/\n"},
		"a carriage return":               {"COMMENT ON TABLE t IS 'one\r\ntwo'", "BEGIN\nEXECUTE IMMEDIATE\n'COMMENT ON TABLE t IS ''one' || CHR(13) || CHR(10) ||\n'two''';\nEND;\n/\n"},
		"space a string's line ends in":   {"COMMENT ON TABLE t IS 'one \ntwo'", "BEGIN\nEXECUTE IMMEDIATE\n'COMMENT ON TABLE t IS ''one ' || CHR(10) ||\n'two''';\nEND;\n/\n"},
		"space a line ends in":            {"CREATE VIEW v AS \nSELECT 1 AS a FROM dual", "CREATE VIEW v AS \nSELECT 1 AS a FROM dual;\n"},
		"a program with a slash": {
			"CREATE PROCEDURE p IS\n/*\n/\n*/\nBEGIN NULL; END;",
			"DECLARE\n  uncompiled EXCEPTION;\n  PRAGMA EXCEPTION_INIT(uncompiled, -24344);\nBEGIN\nEXECUTE IMMEDIATE\n" +
				"'CREATE PROCEDURE p IS' || CHR(10) ||\n'/*' || CHR(10) ||\n'/' || CHR(10) ||\n'*/' || CHR(10) ||\n'BEGIN NULL; END;';\nEXCEPTION WHEN uncompiled THEN NULL;\nEND;\n/\n",
		},
		"a long line": {
			"COMMENT ON TABLE t IS '" + long + "'",
			"BEGIN\nEXECUTE IMMEDIATE\n'COMMENT ON TABLE t IS ''" + strings.Repeat("é", 488) + "' ||\n'" + strings.Repeat("é", 500) + "' ||\n'" + strings.Repeat("é", 312) + "''';\nEND;\n/\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := plusStatement(test.sql); got != test.want {
				t.Errorf("got\n%s\nwant\n%s", got, test.want)
			}
		})
	}
	// A text longer than an expression holds is put together in parts.
	whole := plusStatement("CREATE PROCEDURE p IS\n" + strings.Repeat("#\n", 40000) + "BEGIN NULL; END;")
	if n := strings.Count(whole, "statement := statement || ("); n != 3 {
		t.Errorf("%d parts, want 3", n)
	}
	for line := range strings.Lines(whole) {
		if len(line) > plusLine || strings.HasPrefix(line, "#") {
			t.Fatalf("SQL*Plus misreads %q", line)
		}
	}
}

func TestUnitOf(t *testing.T) {
	for sql, want := range map[string][3]string{
		"CREATE OR REPLACE EDITIONABLE PROCEDURE p IS BEGIN NULL; END;": {"PROCEDURE", "S", "P"},
		`CREATE PACKAGE BODY "a"."B c" AS END;`:                         {"PACKAGE BODY", "a", "B c"},
		"CREATE /* it */ FUNCTION a.f RETURN NUMBER IS":                 {"FUNCTION", "A", "F"},
		"CREATE TYPE t AS OBJECT (a NUMBER)":                            {"TYPE", "S", "T"},
		"CREATE TABLE package (a NUMBER)":                               {},
		"CREATE PROCEDURE IF NOT EXISTS body IS BEGIN NULL; END;":       {"PROCEDURE", "S", "BODY"},
		"DROP PROCEDURE p": {},
	} {
		if kind, owner, name := unitOf(sql, "S"); kind != want[0] || kind != "" && (owner != want[1] || name != want[2]) {
			t.Errorf("%s: got %s %s.%s", sql, kind, owner, name)
		}
	}
}

func TestChecked(t *testing.T) {
	table, program, trigger, drop := "ALTER TABLE t ADD b NUMBER", "CREATE PROCEDURE p IS BEGIN NULL; END;", "CREATE TRIGGER g BEFORE INSERT ON t BEGIN NULL; END;", "DROP TABLE gone"
	for name, test := range map[string]struct {
		sql  []string
		want string
	}{
		"no program":                {[]string{table, drop}, "s s"},
		"before the drops and last": {[]string{table, program, drop}, "s s check s check"},
		"nothing after":             {[]string{table, program}, "s s check"},
		"after a trigger's own":     {append([]string{program, trigger}, append(compiled("S", trigger), drop)...), "s s s check s check"},
		"not ASCII":                 {[]string{"COMMENT ON TABLE t IS 'é'"}, "reads s"},
	} {
		t.Run(name, func(t *testing.T) {
			var stmts []engine.Statement
			for _, sql := range test.sql {
				stmts = append(stmts, engine.DDL(sql))
			}
			var got []string
			for _, st := range checked("S", stmts) {
				switch {
				case st.SQL == readsUTF8:
					got = append(got, "reads")
				case strings.Contains(st.SQL, "broken NUMBER"):
					got = append(got, "check")
				default:
					got = append(got, "s")
				}
			}
			if strings.Join(got, " ") != test.want {
				t.Errorf("got %s, want %s", got, test.want)
			}
		})
	}
}

// TestPieces: a value's line break stands apart where SQL*Plus would take the lines around it for its own, or change them.
func TestPieces(t *testing.T) {
	apart := "'%' ||\nCHR(10) ||\n'%'"
	for value, whole := range map[string]bool{
		"a\nb": true, "a\n -- b": true, "a;\nb": false, "a -\nb": false, "a\n/": false, "a\n.": false, "a\n#b": false, "a\n @b": false, "a \nb": false, "a\t\nb": false,
	} {
		before, after, _ := strings.Cut(value, "\n")
		want := strings.Replace(strings.Replace(apart, "%", before, 1), "%", after, 1)
		if whole {
			want = "'" + value + "'"
		}
		if got := pieces(value); got != want {
			t.Errorf("%q is written %s, want %s", value, got, want)
		}
	}
}
