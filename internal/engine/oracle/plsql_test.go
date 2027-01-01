package oracle

import (
	"fmt"
	"strings"
	"testing"
)

// scopes writes a scope as its kind, its name, its lines, and what it declares, then the scopes inside it.
func scopes(s *scope) string {
	var b strings.Builder
	var write func(s *scope, in string)
	write = func(s *scope, in string) {
		fmt.Fprintf(&b, "%s%s%s %d-%d", in, [...]string{"unit", "routine ", "block", "loop"}[s.kind], s.name, s.from, s.to)
		for _, v := range s.variables {
			fmt.Fprintf(&b, " | %s@%d %s", v.name, v.line, strings.TrimSpace(v.dataType+v.cursor+v.query))
			if v.argument {
				b.WriteString(" arg")
			}
		}
		b.WriteString("\n")
		for _, i := range s.inner {
			write(i, in+"  ")
		}
	}
	write(s, "")
	return strings.TrimSpace(b.String())
}

func TestPLSQL(t *testing.T) {
	for name, tt := range map[string]struct{ source, want string }{
		"procedure": {
			source: `PROCEDURE pay (who IN VARCHAR2, n IN OUT NOCOPY NUMBER DEFAULT f(1, 2), "Odd One" emp.sal%TYPE := 3) AUTHID DEFINER IS
  TYPE rec_t IS RECORD (a NUMBER, b VARCHAR2(20));
  total NUMBER(10, 2) NOT NULL := 0; r rec_t;
  oops EXCEPTION;
  PRAGMA EXCEPTION_INIT(oops, -20001);
  lim CONSTANT PLS_INTEGER := 10;
  CURSOR c (x NUMBER) IS SELECT * FROM emp WHERE id = x;
  e c%ROWTYPE;
  PROCEDURE ahead (z NUMBER);
  PROCEDURE ahead (z NUMBER) IS
    q DATE;
  BEGIN
    q := SYSDATE;
  END ahead;
BEGIN
  IF n > 1 THEN total := CASE WHEN n = 2 THEN 1 ELSE 2 END; END IF;
  <<again>>
  DECLARE
    deep NUMBER;
  BEGIN
    deep := 1;
  END again;
  FOR i IN 1..3 LOOP
    FOR r IN (SELECT id, name FROM emp) LOOP
      NULL; -- END LOOP;
    END LOOP;
  END LOOP;
  FOR k IN REVERSE a .. b LOOP NULL; END LOOP;
  FOR row_ IN c(5) LOOP
    NULL;
  END LOOP;
  OPEN cur FOR SELECT 1 FROM dual;
  SELECT id INTO n FROM emp FOR UPDATE;
  CASE n WHEN 1 THEN NULL; END CASE;
  WHILE n < 3 LOOP n := n + 1; END LOOP;
EXCEPTION
  WHEN OTHERS THEN
    BEGIN
      NULL;
    END;
END pay;`,
			want: `unit 1-41
  routine PAY 1-41 | WHO@1 VARCHAR2 arg | N@1 NUMBER arg | Odd One@1 emp.sal%TYPE arg | TOTAL@3 NUMBER(10, 2) | R@3 rec_t | LIM@6 PLS_INTEGER | E@8 c%ROWTYPE
    routine AHEAD 10-14 | Z@10 NUMBER arg | Q@11 DATE
    block 18-22 | DEEP@19 NUMBER
    loop 23-27 | I@23 PLS_INTEGER
      loop 24-26 | R@24 SELECT id, name FROM emp
    loop 28-28 | K@28 PLS_INTEGER
    loop 29-31 | ROW_@29 c
    block 38-40`,
		},
		"package body": {
			source: `PACKAGE BODY pk AS
  hidden NUMBER := 100;
  FUNCTION bump (by_ IN NUMBER) RETURN NUMBER DETERMINISTIC IS
    was NUMBER := counter;
  BEGIN
    $IF $$debug $THEN log('x'); $END
    RETURN was;
  END;
  FUNCTION bump RETURN NUMBER IS BEGIN RETURN 1; END bump;
BEGIN
  hidden := 1;
END pk;`,
			want: `unit 1-12 | HIDDEN@2 NUMBER
  routine BUMP 3-8 | BY_@3 NUMBER arg | WAS@4 NUMBER
  routine BUMP 9-9`,
		},
		"package": {
			source: "PACKAGE pk IS\n  counter NUMBER := 0;\n  PROCEDURE p (a NUMBER);\n  FUNCTION f RETURN NUMBER;\n  last_one DATE;\nEND;",
			want:   "unit 1-6 | COUNTER@2 NUMBER | LAST_ONE@5 DATE",
		},
		"trigger": {
			source: "TRIGGER t BEFORE INSERT ON emp\n  FOR EACH ROW WHEN (new.id > 1)\nDECLARE\n  x NUMBER;\nBEGIN\n  x := :NEW.end;\nEND;",
			want:   "unit 1-7\n  block 3-7 | X@4 NUMBER",
		},
		"compound trigger": {
			source: "TRIGGER compound FOR UPDATE OF call, n ON emp\nCOMPOUND TRIGGER\n  n NUMBER;\n  BEFORE STATEMENT IS\n  BEGIN\n    n := 0;\n  END BEFORE STATEMENT;\n  AFTER EACH ROW IS\n    m NUMBER;\n  BEGIN\n    n := n + 1;\n  END AFTER EACH ROW;\nEND t;",
			want:   "unit 1-13 | N@3 NUMBER\n  block 4-7\n  block 8-12 | M@9 NUMBER",
		},
		"type body": {
			source: "TYPE BODY point_t AS\n  MEMBER FUNCTION far (n NUMBER) RETURN NUMBER IS\n    d NUMBER;\n  BEGIN\n    RETURN d;\n  END;\n  STATIC PROCEDURE p IS\n  BEGIN\n    NULL;\n  END;\nEND;",
			want:   "unit 1-11\n  routine FAR 2-6 | N@2 NUMBER arg | D@3 NUMBER\n  routine P 7-10",
		},
		"block": {
			source: "BEGIN\n  pay('x');\n  DECLARE a NUMBER; BEGIN NULL; END;\nEND;",
			want:   "unit 1-4\n  block 1-4\n    block 3-3 | A@3 NUMBER",
		},
		"cut off": {
			source: "PROCEDURE p (a NUMBER",
			want:   "unit 1-1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := scopes(parsePLSQL(tt.source).root); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestPLSQLWithin is where a line of a unit stands.
func TestPLSQLWithin(t *testing.T) {
	p := parsePLSQL("PACKAGE BODY pk AS\n  PROCEDURE p IS\n    PROCEDURE q IS\n    BEGIN\n      NULL;\n    END;\n  BEGIN\n    FOR i IN 1 .. 2 LOOP\n      q;\n    END LOOP;\n  END;\nEND;")
	for _, tt := range []struct {
		path string
		line int
		want string
	}{
		{"P.Q", 5, "routine Q"}, {"P", 9, "loop"}, {"P", 7, "routine P"}, {"", 12, "unit"}, {"GONE", 5, "routine Q"},
	} {
		if got, _, _ := strings.Cut(scopes(p.within(tt.path, tt.line)), " |"); !strings.HasPrefix(got, tt.want) {
			t.Errorf("%s:%d is in %s, want %s", tt.path, tt.line, got, tt.want)
		}
	}
}
