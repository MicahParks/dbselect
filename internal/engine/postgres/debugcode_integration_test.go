package postgres

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const debugCodeSQL = `
CREATE TABLE dbgtest.nums (n int);
INSERT INTO dbgtest.nums VALUES (1), (2), (3);
CREATE PROCEDURE dbgtest.nested() LANGUAGE plpgsql AS $$ BEGIN PERFORM 1; END $$;
-- Every kind of statement, each line of which runs.
CREATE FUNCTION dbgtest.every(x int) RETURNS SETOF int LANGUAGE plpgsql AS $$
<<outer_block>>
DECLARE
  n int := 0; i int; r record; c refcursor; arr int[] := '{1,2}';
BEGIN
  BEGIN
    NULL;
    n := CASE WHEN x > 0 THEN 1 ELSE 2 END; /* a comment; with BEGIN */
  END;
  arr[1] := 5;
  IF n = 1 AND (CASE WHEN true THEN true END) THEN
    n := 2;
  ELSIF n = 3 THEN
    n := 4;
  ELSE
    n := 5;
  END IF;
  CASE n
    WHEN 2, 3 THEN
      n := 3;
    ELSE
      n := 4;
  END CASE;
  CASE
    WHEN n = 3 THEN PERFORM 1;
  END CASE;
  <<again>>
  LOOP
    n := n + 1;
    EXIT again WHEN n > 4;
    CONTINUE again;
  END LOOP again;
  WHILE n < 6 LOOP
    n := n + 1;
  END LOOP;
  FOR i IN REVERSE 2..1 LOOP
    RETURN NEXT i;
  END LOOP;
  FOR r IN SELECT * FROM dbgtest.nums LOOP
    n := n + r.n;
  END LOOP;
  FOR r IN EXECUTE 'SELECT 1 AS n' LOOP
    n := n + r.n;
  END LOOP;
  FOREACH i IN ARRAY arr LOOP
    n := n + i;
  END LOOP;
  BEGIN
    n := n / 0;
  EXCEPTION
    WHEN division_by_zero THEN
      n := 9;
    WHEN OTHERS THEN
      NULL;
  END;
  OPEN c FOR SELECT 1;
  FETCH c INTO i;
  MOVE NEXT FROM c;
  CLOSE c;
  GET DIAGNOSTICS i = ROW_COUNT;
  ASSERT n = 9, 'nine; BEGIN';
  EXECUTE format('SELECT %s', 1) INTO i;
  SELECT 1 INTO i;
  RAISE NOTICE 'n is %', n;
  CALL dbgtest.nested();
  CREATE TEMP TABLE IF NOT EXISTS dbgtest_every (a int);
  DROP TABLE dbgtest_every;
  RETURN QUERY SELECT 1;
  RETURN;
END $$;

CREATE FUNCTION dbgtest.noise(k int) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  s text := repeat('z', 500 + k);
BEGIN
  FOR i IN 1..3 LOOP
    s := s || md5(i::text);
  END LOOP;
  RETURN s;
END $$;
CREATE FUNCTION dbgtest.twice(a int) RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  RETURN dbgtest.leaf(a);
END $$;
CREATE FUNCTION dbgtest.chain(a int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  m int := 0;
  q text;
BEGIN
  m := dbgtest.twice(a) + dbgtest.twice(a + 1);
  FOR k IN 1..5 LOOP
    q := dbgtest.noise(k);
  END LOOP;
  m := m + dbgtest.leaf(0);
  RETURN m;
END $$;
CREATE FUNCTION dbgtest.starts(a int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  m int := dbgtest.leaf(a);
BEGIN
  RETURN m;
END $$;
CREATE FUNCTION dbgtest.fact(n int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  below int;
BEGIN
  IF n <= 1 THEN
    RETURN 1;
  END IF;
  below := dbgtest.fact(n - 1);
  RETURN n * below;
END $$;

-- A domain whose check runs PL/pgSQL, as a routine returns and as it is entered.
CREATE FUNCTION dbgtest.positive(v int) RETURNS boolean LANGUAGE plpgsql AS $$
DECLARE
  ok boolean;
BEGIN
  ok := v > 0;
  RETURN ok;
END $$;
CREATE DOMAIN dbgtest.pos AS int CHECK (dbgtest.positive(VALUE));
CREATE FUNCTION dbgtest.domained(a int) RETURNS dbgtest.pos LANGUAGE plpgsql AS $$
DECLARE
  inner_value dbgtest.pos := 3;
BEGIN
  inner_value := a;
  RETURN a;
END $$;
CREATE FUNCTION dbgtest.calls_domained(a int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int;
BEGIN
  n := dbgtest.domained(a);
  RETURN n;
END $$;
-- Routines without a statement.
CREATE FUNCTION dbgtest.nothing() RETURNS int LANGUAGE plpgsql AS $$ BEGIN END $$;
CREATE FUNCTION dbgtest.nothing_void() RETURNS void LANGUAGE plpgsql AS $$ BEGIN NULL; END $$;
CREATE FUNCTION dbgtest.adds_nothing(a int) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
  RETURN dbgtest.positive(a) AND dbgtest.nothing() > 0;
END $$;
CREATE FUNCTION dbgtest.calls_nothing() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 1;
BEGIN
  n := n + 1;
  PERFORM dbgtest.nothing_void();
  n := dbgtest.nothing();
  RETURN n;
END $$;
CREATE FUNCTION dbgtest.quiet() RETURNS int LANGUAGE plpgsql SET client_min_messages = error AS $$
DECLARE
  n int := 1;
BEGIN
  RAISE NOTICE 'nobody hears this';
  n := dbgtest.leaf(n);
  RETURN n;
END $$;
CREATE FUNCTION dbgtest.fails(a int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int;
BEGIN
  n := a / 0;
  RETURN n;
END $$;
CREATE FUNCTION dbgtest.calls_fails() RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  RETURN dbgtest.fails(1);
END $$;
CREATE FUNCTION dbgtest.values_of(a int, b text, "odd.name" text DEFAULT 'o') RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 1;
  must int NOT NULL := 5;
  fixed CONSTANT int := 7;
  big text := repeat('é', 3000);
  word text := 'NULL';
  js jsonb := '{"a": 1}';
  mood dbgtest.pos := 2;
  arr text[] := '{a,b}';
  r record;
BEGIN
  n := 2;
  DECLARE
    n text := 'inner';
  BEGIN
    n := n || '!';
    b := n;
  END;
  RETURN n;
END $$;
CREATE FUNCTION dbgtest.coloned() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  "a:b" int := 1;
BEGIN
  "a:b" := 2;
  RETURN "a:b";
END $$;
`

func debugCodeDB(t *testing.T, url string) *PostgreSQL {
	t.Helper()
	db := debugDB(t, url)
	if _, err := db.pool.Exec(t.Context(), debugCodeSQL); err != nil {
		t.Fatal(err)
	}
	// A server that ends and starts again loses its sessions, this one of the pool's with them.
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer conn.Release()
		if err := conn.Ping(context.Background()); err != nil {
			t.Errorf("the debugging ended the server itself: %v", err)
		}
	})
	return db
}

func (d *PostgreSQL) debugSource(t *testing.T, id string) *dbselectv1.DebugSource {
	t.Helper()
	source, err := d.DebugSource(t.Context(), dbselectv1.DebugUnit_builder{Kind: dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(), Schema: proto.String("dbgtest"), Id: proto.String(id)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return source
}

// TestDebugLines holds the reader to PostgreSQL: a breakpoint on each line it gives stops there, every other line
// gives none, and no step ends where the reader did not expect it.
func TestDebugLines(t *testing.T) { eachDebugServer(t, testDebugLines) }

func testDebugLines(t *testing.T, url string) {
	db := debugCodeDB(t, url)
	source := db.debugSource(t, "every(integer)")
	text := strings.Split(source.GetSource(), "\n")
	var skipped []uint32
	places := make([]string, 0, len(source.GetLines()))
	for _, line := range source.GetLines() {
		if n := strings.TrimSpace(text[line-1]); n == "n := 4;" || n == "n := 5;" {
			skipped = append(skipped, line)
			continue
		}
		places = append(places, fmt.Sprintf("every(integer):%d", line))
	}
	if len(skipped) != 3 {
		t.Fatalf("lines %v are of branches that do not run", skipped)
	}
	g := callDebug(t, db, "every(integer)", "1")
	for i, became := range g.breakAt(places...) {
		if !strings.HasPrefix(became, "set ") {
			t.Errorf("%s is %s", places[i], became)
		}
	}
	met := map[string]bool{}
	for {
		at := g.resume(goOn)
		place, ok := strings.CutPrefix(at, "breakpoint every:")
		if !ok {
			if !strings.HasPrefix(at, "returned") {
				t.Errorf("the run ended as %s", at)
			}
			break
		}
		met["every(integer):"+place] = true
	}
	for _, p := range places {
		if !met[p] {
			var line int
			_, _ = fmt.Sscanf(p, "every(integer):%d", &line)
			t.Errorf("nothing stopped on line %d: %s", line, text[line-1])
		}
	}

	u, err := db.plUnit(t.Context(), "dbgtest", "every(integer)")
	if err != nil {
		t.Fatal(err)
	}
	g = callDebug(t, db, "every(integer)", "1")
	at := g.resume(into)
	stepped := map[uint32]bool{}
	for {
		var line uint32
		if _, err := fmt.Sscanf(at[strings.LastIndex(at, " ")+1:], "every:%d", &line); err != nil {
			break
		}
		stepped[line] = true
		next, ends := u.body.after(int(line) - u.offset)
		at = g.resume(over)
		var to uint32
		if _, err := fmt.Sscanf(at[strings.LastIndex(at, " ")+1:], "every:%d", &to); err != nil {
			if !ends {
				t.Errorf("line %d ended the routine, which the reader did not expect: %s", line, at)
			}
			break
		}
		if !slices.Contains(next, int(to)-u.offset) {
			t.Errorf("line %d went on to %d, and the reader expected %v, each %d lower", line, to, next, u.offset)
		}
	}
	if len(stepped) != len(places) {
		t.Errorf("stepping went over %d lines of %d", len(stepped), len(places))
	}
}

// TestDebugCallers reads callers' variables where the run stopped in them, and never elsewhere, across calls that
// free and fill the memory the debugger would have kept them in.
func TestDebugCallers(t *testing.T) { eachDebugServer(t, testDebugCallers) }

func testDebugCallers(t *testing.T, url string) {
	db := debugCodeDB(t, url)
	g := callDebug(t, db, "chain(integer)", "1")
	g.breakAt("leaf(integer):8")
	g.want(goOn, "breakpoint leaf:8 < twice:6 < chain:9")
	for frame := uint32(1); frame < 3; frame++ {
		if got := g.variables(frame); !strings.Contains(got, "has not stopped in this call") {
			t.Errorf("frame %d, which the run never stopped in, shows %s", frame, got)
		}
	}
	// twice has nothing after its call, so the step goes to the second call of it, whose callee has a breakpoint.
	g.want(out, "breakpoint leaf:8 < twice:6 < chain:9")
	if got := g.variables(1); !strings.Contains(got, "has not stopped") {
		t.Errorf("a second call of twice shows %s", got)
	}
	g.want(out, "step chain:10")
	g.want(over, "step chain:11")
	g.want(over, "step chain:11")
	g.breakAt()
	g.want(into, "step noise:8 < chain:11")
	if got := g.variables(1); !strings.HasPrefix(got, "a@0=1 m@3=7 q@4=zzz") {
		t.Errorf("a caller that was stepped from shows %s", got)
	}
	g.want(out, "step chain:11")
	g.breakAt("chain(integer):13", "leaf(integer):8")
	g.want(goOn, "breakpoint chain:13")
	g.want(over, "breakpoint leaf:8 < chain:13")
	if got := g.variables(1); !strings.HasPrefix(got, "a@0=1 m@3=7 q@4=zzz") {
		t.Errorf("a caller that was stepped over shows %s", got)
	}
	g.want(over, "step leaf:9 < chain:13")
	g.want(over, "step chain:14")
	g.want(goOn, "returned wrote=false ")

	g = callDebug(t, db, "starts(integer)", "1")
	g.breakAt("leaf(integer):8")
	g.want(goOn, "breakpoint leaf:8 < starts:7")
	g.want(out, "step starts:8")
	g.want(goOn, "returned wrote=false ")

	g = callDebug(t, db, "fact(integer)", "4")
	g.breakAt("fact(integer):9")
	g.want(goOn, "breakpoint fact:9 < fact:11 < fact:11 < fact:11")
	g.want(out, "step fact:12 < fact:11 < fact:11")
	g.want(out, "step fact:12 < fact:11")
	g.want(over, "step fact:12")
	g.want(over, "returned wrote=false ")
	if want := []string{"=24"}; !slices.Equal(g.outputs, want) {
		t.Errorf("outputs = %q, want %q", g.outputs, want)
	}
	g = callDebug(t, db, "fact(integer)", "3")
	g.want(into, "start fact:8")
	g.want(over, "step fact:11")
	g.want(over, "step fact:12")
	g.want(goOn, "returned wrote=false ")
}

// TestDebugTraps goes where the debugger ends PostgreSQL itself, and finds the server alive (debugCodeDB).
func TestDebugTraps(t *testing.T) { eachDebugServer(t, testDebugTraps) }

func testDebugTraps(t *testing.T, url string) {
	db := debugCodeDB(t, url)
	g := callDebug(t, db, "calls_domained(integer)", "5")
	g.want(into, "start calls_domained:8")
	for range 40 {
		at := g.resume(into)
		if strings.HasPrefix(at, "returned") {
			break
		}
		if strings.HasPrefix(at, "error") || strings.HasPrefix(at, "lost") {
			t.Fatal(at)
		}
		for frame := uint32(0); int(frame) <= strings.Count(at, "<"); frame++ {
			g.variables(frame)
		}
	}
	g = callDebug(t, db, "calls_domained(integer)", "5")
	g.breakAt("positive(integer):8")
	for range 20 {
		at := g.resume(goOn)
		if strings.HasPrefix(at, "returned") {
			break
		}
		if !strings.HasPrefix(at, "breakpoint positive:8") {
			t.Fatal(at)
		}
		g.variables(1)
	}

	// A value set runs the check too, which a breakpoint in it does not stop.
	g = callDebug(t, db, "calls_domained(integer)", "5")
	g.breakAt("positive(integer):8", "domained(integer):9")
	for at := ""; !strings.HasPrefix(at, "breakpoint domained:9"); {
		if at = g.resume(goOn); strings.HasPrefix(at, "returned") || strings.HasPrefix(at, "error") {
			t.Fatal(at)
		}
	}
	for value, want := range map[string]string{"7": "inner_value@3=7", "-7": "error " + engine.ErrDebugValue.Error() + ": it is not a dbgtest.pos"} {
		if got := g.setTo("inner_value@3", value); got != want {
			t.Errorf("set to %s: %s, want %s", value, got, want)
		}
	}
	if got := g.variables(0); got != "a@0=5 inner_value@3=7" {
		t.Errorf("variables = %s", got)
	}
	g.want(goOn, "breakpoint positive:8 < domained:0 < calls_domained:8")

	g = callDebug(t, db, "calls_nothing()")
	g.want(into, "start calls_nothing:8")
	g.want(into, "step calls_nothing:9")
	g.want(into, "step calls_nothing:10")
	if got := g.breakAt("nothing():5"); !strings.HasPrefix(got[0], "refused") {
		t.Errorf("a breakpoint in a routine with no statement is %s", got[0])
	}
	if got := g.resume(into); !strings.Contains(got, engine.ErrDebugStep.Error()) {
		t.Errorf("a step into a routine with no statement: %s", got)
	}
	if got := g.resume(over); !strings.HasPrefix(got, "failed ERROR: control reached end of function without RETURN") {
		t.Errorf("a step over a routine that returns nothing: %s", got)
	}

	// A step into from a RETURN goes on into what the caller's line calls next.
	g = callDebug(t, db, "adds_nothing(integer)", "5")
	g.breakAt("positive(integer):8")
	g.want(goOn, "breakpoint positive:8 < adds_nothing:6")
	for range 3 {
		got := g.resume(into)
		if strings.Contains(got, engine.ErrDebugStep.Error()) {
			break
		}
		if !strings.HasPrefix(got, "step positive") {
			t.Fatalf("a step into from a RETURN, before a routine with no statement: %s", got)
		}
	}
	g.want(over, "failed ERROR: control reached end of function without RETURN (SQLSTATE 2F005) in nothing:0 < adds_nothing:6")

	checked, err := db.CheckDebug(t.Context(), dbselectv1.DebugCall_builder{Routine: dbselectv1.DebugRoutineCall_builder{Schema: proto.String("dbgtest"), Id: proto.String("nothing()")}.Build()}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(checked.GetProblems(), (*dbselectv1.DebugProblem).GetBlocks) {
		t.Error("CheckDebug lets a routine without a statement start")
	}
}

func TestDebugCode(t *testing.T) { eachDebugServer(t, testDebugCode) }

func testDebugCode(t *testing.T, url string) {
	db := debugCodeDB(t, url)
	g := callDebug(t, db, "quiet()")
	g.want(into, "start quiet:9")
	g.want(into, "step quiet:10 < the calls before it:0")
	// It turned notices off, which say the stack, and this database has a check the server's own list would end at.
	g.want(into, "step leaf:8 < the calls before it:0")
	if got := g.resume(out); !strings.Contains(got, engine.ErrDebugStep.Error()) {
		t.Errorf("a step out to a caller that is not shown: %s", got)
	}
	g.want(over, "step leaf:9 < the calls before it:0")
	g.want(over, "step quiet:11 < the calls before it:0")
	g.want(goOn, "returned wrote=false ")

	g = callDebug(t, db, "calls_fails()")
	g.breakAt("fails(integer):8")
	g.want(goOn, "breakpoint fails:8 < calls_fails:6")
	g.want(over, "failed ERROR: division by zero (SQLSTATE 22012) in fails:8 < calls_fails:6")

	g = callDebug(t, db, "coloned()")
	g.want(into, "start coloned:8")
	if got := g.variables(0); !strings.Contains(got, "has a colon in its name") {
		t.Errorf("a variable with a colon: %s", got)
	}
	g.want(over, "step coloned:9")
	g.want(goOn, "returned wrote=false ")
}

func TestDebugValues(t *testing.T) { eachDebugServer(t, testDebugValues) }

func testDebugValues(t *testing.T, url string) {
	db := debugCodeDB(t, url)
	g := callDebug(t, db, "values_of(integer, text, text)", "1", `it's \ a "b"`)
	g.breakAt("values_of(integer, text, text):16")
	g.want(goOn, "breakpoint values_of:16")
	got := g.variables(0)
	for _, want := range []string{"a@0=1", `b@0=it's \ a "b"`, "odd.name@0=o", "must@4=5", "fixed@5=7", "word@7=NULL", `js@8={"a": 1}`, "mood@9=2", "arr@10={a,b}", "r@11=unshown"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	big, err := g.run.Variable(t.Context(), 0, "big@6")
	if err != nil {
		t.Fatal(err)
	}
	if big.GetCut() || big.GetValue().GetText() != strings.Repeat("é", 3000) {
		t.Errorf("a long value read alone is %d characters, cut %t", len([]rune(big.GetValue().GetText())), big.GetCut())
	}
	page, err := g.run.Variables(t.Context(), 0, "", 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Variables) != 3 || !page.More || page.Variables[0].GetPath() != "odd.name@0" {
		t.Errorf("a page of 3 past 2 is %v, more %t", page.Variables, page.More)
	}

	text := func(s string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(s)}.Build() }
	null := dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	for _, tt := range []struct {
		path string
		to   *dbselectv1.Cell
		// want is the value after, or why there is none.
		want string
	}{
		{"a@0", text("42"), "42"},
		{"b@0", text(`O'Brien \n $1 '; DROP TABLE x --`), `O'Brien \n $1 '; DROP TABLE x --`},
		{"b@0", null, "NULL"},
		{"b@0", text("a"), "a"},
		{"b@0", text("now()"), "now()"},
		{"b@0", text("a.b"), "a.b"},
		{"js@8", text(`{"q": "it's"}`), `{"q": "it's"}`},
		{"arr@10", text(`{x,"y z"}`), `{x,"y z"}`},
		{"mood@9", text("4"), "4"},
		{"mood@9", text("-4"), engine.ErrDebugValue.Error()},
		{"a@0", text("a"), engine.ErrDebugValue.Error()},
		{"a@0", text("b.c"), engine.ErrDebugValue.Error()},
		{"a@0", text("(SELECT 1)"), engine.ErrDebugValue.Error()},
		{"a@0", text("1 + 1"), engine.ErrDebugValue.Error()},
		{"must@4", null, engine.ErrDebugValue.Error()},
		{"fixed@5", text("8"), "constant"},
		{"odd.name@0", text("8"), "dot"},
		{"r@11", text("8"), "record"},
		{"none@1", text("8"), engine.ErrDebugPath.Error()},
	} {
		v, err := g.run.SetVariable(t.Context(), 0, tt.path, tt.to)
		switch {
		case err != nil && !strings.Contains(err.Error(), tt.want):
			t.Errorf("setting %s to %s: %v, want %s", tt.path, tt.to, err, tt.want)
		case err == nil && v.GetValue().GetText() != tt.want && (!v.GetValue().GetIsNull() || tt.want != "NULL"):
			t.Errorf("setting %s to %s gives %s, want %s", tt.path, tt.to, v.GetValue(), tt.want)
		}
	}
	if got := g.variables(0); !strings.Contains(got, "a@0=42") || !strings.Contains(got, "mood@9=4") {
		t.Errorf("after refused values the variables are %s", got)
	}
	// Two variables of one name: the inner block's is set, and the outer one stays.
	lines := db.debugSource(t, "values_of(integer, text, text)").GetLines()
	g.want(over, fmt.Sprintf("step values_of:%d", lines[1]))
	if _, err := g.run.SetVariable(t.Context(), 0, "n@15", text("set")); err != nil {
		t.Error(err)
	}
	g.want(over, fmt.Sprintf("step values_of:%d", lines[2]))
	if got := g.variables(0); !strings.Contains(got, "n@15=set!") || !strings.Contains(got, "n@3=2") {
		t.Errorf("an inner variable of the same name: %s", got)
	}
}

func TestDebugStatements(t *testing.T) { eachDebugServer(t, testDebugStatements) }

func testDebugStatements(t *testing.T, url string) {
	db := debugCodeDB(t, url)
	g := openDebug(t, db, engine.DebugCall{Statement: "INSERT INTO dbgtest.orders (item, qty) SELECT 'i' || n, n FROM dbgtest.nums ORDER BY n RETURNING qty"})
	g.breakAt("fires():9")
	g.want(goOn, "breakpoint fires:9")
	if got := g.variables(0); !strings.Contains(got, "twice@3=2") || !strings.Contains(got, "new@0=unshown") {
		t.Errorf("a trigger's variables are %s", got)
	}
	g.want(goOn, "breakpoint fires:9")
	g.breakAt()
	if got := g.resume(goOn); !strings.HasPrefix(got, "returned wrote=true") {
		t.Errorf("the statement: %s", got)
	}
	if want := []string{"1", "2", "3"}; !slices.Equal(g.rows, want) {
		t.Errorf("the statement returned %q, want %q", g.rows, want)
	}
	if err := g.run.Finish(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, db, "SELECT item FROM dbgtest.orders"); len(got) > 0 {
		t.Errorf("rolled back, the table holds %q", got)
	}

	// A function called for each row stops in each, and a step into goes to the first that runs.
	g = openDebug(t, db, engine.DebugCall{Statement: "SELECT dbgtest.leaf(n) FROM dbgtest.nums ORDER BY n"})
	g.want(into, "start leaf:8")
	g.breakAt("leaf(integer):8")
	g.want(goOn, "breakpoint leaf:8")
	g.want(goOn, "breakpoint leaf:8")
	g.want(goOn, "returned wrote=false ")

	// A deferred trigger runs before the choice, not at the COMMIT, where nothing would answer it.
	if _, err := db.pool.Exec(t.Context(), `CREATE CONSTRAINT TRIGGER late AFTER INSERT ON dbgtest.log DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION dbgtest.fires_late()`); err == nil {
		t.Fatal("fires_late is not there yet")
	}
	if _, err := db.pool.Exec(t.Context(), `CREATE FUNCTION dbgtest.fires_late() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM 1; RETURN NULL; END $$;
CREATE CONSTRAINT TRIGGER late AFTER INSERT ON dbgtest.log DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION dbgtest.fires_late()`); err != nil {
		t.Fatal(err)
	}
	g = openDebug(t, db, engine.DebugCall{Statement: "INSERT INTO dbgtest.log VALUES (1, 'kept')"})
	g.breakAt("fires_late():4")
	g.want(goOn, "breakpoint fires_late:4")
	g.want(goOn, "returned wrote=true ")
	if err := g.run.Finish(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, db, "SELECT note FROM dbgtest.log"); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("kept, the table holds %q", got)
	}

	g = openDebug(t, db, engine.DebugCall{Statement: "DO 'BEGIN PERFORM dbgtest.leaf(1); END'"})
	g.breakAt("leaf(integer):8")
	g.want(goOn, "breakpoint leaf:8 < a DO block:0")
	g.want(goOn, "returned wrote=false ")

	g = openDebug(t, db, engine.DebugCall{Statement: "SELECT nope"})
	if got := g.resume(goOn); !strings.HasPrefix(got, `failed ERROR: column "nope" does not exist`) {
		t.Errorf("a statement that fails: %s", got)
	}
}

// TestDebugSignals has the server signal the waiting proxy, as it does for reasons of its own: the run goes on.
func TestDebugSignals(t *testing.T) { eachDebugServer(t, testDebugSignals) }

func testDebugSignals(t *testing.T, url string) {
	db := debugDB(t, url)
	enginetest.Exec(t, db, `CREATE FUNCTION dbgtest.naps() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 0;
BEGIN
  n := n + 1;
  PERFORM pg_sleep(2);
  n := n + 1;
  RETURN n;
END $$`, `CREATE FUNCTION dbgtest.counts() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 0;
BEGIN
  FOR i IN 1..100 LOOP
    n := n + 1;
  END LOOP;
  RETURN n;
END $$`)
	g := callDebug(t, db, "naps()")
	g.breakAt("naps():9", "naps():10")
	g.want(goOn, "breakpoint naps:9")
	signalled := make(chan error, 1)
	go func() {
		for range 3 {
			time.Sleep(400 * time.Millisecond)
			if _, err := db.pool.Exec(context.Background(), "SELECT pg_log_backend_memory_contexts($1)", g.pids()[1]); err != nil {
				signalled <- err
				return
			}
		}
		signalled <- nil
	}()
	g.want(goOn, "breakpoint naps:10")
	if err := <-signalled; err != nil {
		t.Fatal(err)
	}
	if got := g.variables(0); got != "n@3=1" {
		t.Errorf("after the signals the variables are %s", got)
	}
	g.want(over, "step naps:11")
	if got := g.variables(0); got != "n@3=2" {
		t.Errorf("a step after the signals leaves %s", got)
	}
	g.want(goOn, "returned wrote=false ")

	// Others fall anywhere, between the two parts of an answer too.
	g = callDebug(t, db, "counts()")
	g.want(into, "start counts:8")
	pid, quiet, sent := g.pids()[1], make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sent)
		for {
			select {
			case <-quiet:
				return
			case <-time.After(time.Duration(200+rand.IntN(1000)) * time.Millisecond):
				_, _ = db.pool.Exec(context.Background(), "SELECT pg_log_backend_memory_contexts($1)", pid)
			}
		}
	}()
	for i := range 15 {
		g.want(over, "step counts:9")
		if got, want := g.variables(0), fmt.Sprintf("n@3=%d i@5=%d", i, i+1); got != want {
			t.Errorf("amid signals the variables are %s, want %s", got, want)
		}
	}
	close(quiet)
	<-sent
	stop(t, g)
}

func TestDebugReadOnly(t *testing.T) { eachDebugServer(t, testDebugReadOnly) }

func testDebugReadOnly(t *testing.T, url string) {
	full := debugCodeDB(t, url)
	d, err := openParams(t.Context(), nil, engine.Params{URL: url, PoolSize: 4, ReadOnly: true, ApplicationName: "dbselect/test", ConnectTimeout: 10 * time.Second}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	db := &PostgreSQL{d}
	g := callDebug(t, db, "chain(integer)", "1")
	g.want(into, "start chain:9")
	g.want(into, "step twice:6 < chain:9")
	g.breakAt()
	g.want(goOn, "returned wrote=false ")

	g = callDebug(t, db, "top(integer, text)", "1")
	g.want(into, "start top:13")
	if got := g.resume(goOn); !strings.HasPrefix(got, "failed ERROR: cannot execute INSERT in a read-only transaction") {
		t.Errorf("a routine that writes on a read-only connection: %s", got)
	}
	if got := texts(t, full, "SELECT item FROM dbgtest.orders"); len(got) > 0 {
		t.Errorf("a read-only run wrote %q", got)
	}
	if _, err := db.OpenDebug(t.Context(), engine.DebugCall{Statement: "SELECT 1", Abandoned: time.Minute}); err == nil {
		t.Error("a statement is debugged on a read-only connection")
	}
}

func TestDebugHolds(t *testing.T) { eachDebugServer(t, testDebugHolds) }

func testDebugHolds(t *testing.T, url string) {
	db := debugEndsDB(t, url)
	g := callDebug(t, db, "holds()")
	g.breakAt("holds():9")
	g.want(goOn, "breakpoint holds:9")
	waiting := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		_, err := db.pool.Exec(ctx, "UPDATE dbgtest.held SET n = 3 WHERE id = 1")
		waiting <- err
	}()
	time.Sleep(500 * time.Millisecond)
	holds, err := g.run.Holds(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range holds.GetLocks() {
		got = append(got, fmt.Sprintf("%s.%s %s %d", l.GetSchema(), l.GetName(), l.GetMode(), l.GetWaiting()))
	}
	if want := []string{". ExclusiveLock 1", "dbgtest.held RowExclusiveLock 0"}; !slices.Equal(got, want) || !holds.GetTransaction() {
		t.Errorf("holds = %q, transaction %t, want %q", got, holds.GetTransaction(), want)
	}
	cancel()
	if err := <-waiting; err == nil {
		t.Error("the other session did not wait")
	}

	enginetest.Exec(t, db, "DROP DATABASE IF EXISTS dbselect_debug_dropped", "CREATE DATABASE dbselect_debug_dropped TEMPLATE template0")
	go func() {
		_, err := db.pool.Exec(context.WithoutCancel(t.Context()), "DROP DATABASE dbselect_debug_dropped")
		waiting <- err
	}()
	time.Sleep(time.Second)
	if holds, err = g.run.Holds(t.Context()); err != nil {
		t.Fatal(err)
	}
	heldUp := slices.ContainsFunc(holds.GetLocks(), func(l *dbselectv1.DebugLock) bool { return l.GetMode() == "ProcSignalBarrier" && l.GetWaiting() == 1 })
	var version int
	if err := db.pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if heldUp != (version >= 150000) {
		t.Errorf("DROP DATABASE waits: %t, on %d", heldUp, version)
	}
	g.want(goOn, "returned wrote=true ")
	if err := <-waiting; err != nil {
		t.Error(err)
	}
}

// TestDebugReplaced is a routine replaced under a run: a call already begun runs on as it was, and of a later one
// nobody can say what its lines are.
func TestDebugReplaced(t *testing.T) {
	eachDebugServer(t, func(t *testing.T, url string) {
		db := debugDB(t, url)
		replace := func(sql string) {
			if _, err := db.pool.Exec(t.Context(), sql); err != nil {
				t.Fatal(err)
			}
		}
		replace(`
CREATE FUNCTION dbgtest.callee(a int) RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  a := a + 1;
  RETURN a;
END $$;
CREATE FUNCTION dbgtest.outer_f(a int) RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  a := dbgtest.callee(a);
  a := dbgtest.callee(a);
  RETURN a;
END $$;`)
		g := callDebug(t, db, "outer_f(integer)", "1")
		g.breakAt("callee(integer):6")
		g.want(goOn, "breakpoint callee:6 < outer_f:6")
		version := g.version
		if version == "" {
			t.Error("the source has no version")
		}
		replace(`
CREATE OR REPLACE FUNCTION dbgtest.callee(a int) RETURNS int LANGUAGE plpgsql STABLE SET work_mem = '1MB' AS $$
DECLARE added int := 100;
BEGIN
  -- a comment
  a := a + added;
  RETURN a;
END $$`)
		g.want(over, "step callee:7 < outer_f:6")
		if g.version != version {
			t.Errorf("a call already begun has version %q, want %q", g.version, version)
		}
		g.want(out, "step outer_f:7")
		g.want(into, "step callee:0 < outer_f:7")
		if g.version != "" {
			t.Errorf("a later call has version %q", g.version)
		}
		if got := g.variables(0); got != "a@0=2 added@2=100" {
			t.Errorf("variables = %s", got)
		}
		g.want(goOn, "returned wrote=false ")

		g = callDebug(t, db, "outer_f(integer)", "1")
		g.want(into, "start outer_f:6")
		replace("CREATE OR REPLACE FUNCTION dbgtest.callee(a int) RETURNS int LANGUAGE plpgsql AS 'BEGIN END'")
		if got := g.resume(into); !strings.Contains(got, engine.ErrDebugStep.Error()) {
			t.Errorf("a step into a routine that has lost its statements: %s", got)
		}
		g.breakAt("callee(integer):6")
		if got := g.resume(over); !strings.HasPrefix(got, "failed ERROR: control reached end of function without RETURN") {
			t.Errorf("a step over it, with a breakpoint in it: %s", got)
		}
	})
}
