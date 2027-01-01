package oracle

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/debugger"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const debugOwner = "DEBUG_OWNER"

// debugObjects are the suite's, compiled as the server compiles by itself, which is not for debugging.
var debugObjects = []string{
	"CREATE TABLE debugged (note VARCHAR2(200))",
	"CREATE TABLE lines (id NUMBER PRIMARY KEY, label VARCHAR2(30), price NUMBER(8, 2), added DATE)",
	"INSERT INTO lines VALUES (1, 'first', 9.5, DATE '2024-02-03')",
	"INSERT INTO lines VALUES (2, 'second', 1, DATE '2024-02-04')",
	"COMMIT",
	`CREATE FUNCTION inner_f (x IN NUMBER) RETURN NUMBER IS
  r NUMBER;
BEGIN
  r := x * 2; -- twice
  RETURN r;
END;`,
	`CREATE PROCEDURE work (n IN NUMBER, total OUT NUMBER) IS
  note VARCHAR2(40);
BEGIN
  -- blank
  total := n; -- first
  INSERT INTO debugged (note) VALUES ('work'); -- write
  total := inner_f(total); -- call
  note := 'total ' || total; -- after
  DBMS_OUTPUT.PUT_LINE(note);
END;`,
	`CREATE PROCEDURE spins IS
  i NUMBER := 0;
BEGIN
  INSERT INTO debugged (note) VALUES ('spins');
  LOOP
    i := i + 1; -- again
    EXIT WHEN i < 0;
  END LOOP;
END;`,
	`CREATE PROCEDURE waits IS
BEGIN
  INSERT INTO debugged (note) VALUES ('waits');
  UPDATE lines SET price = price + 1 WHERE id = 1;
END;`,
	`CREATE PROCEDURE commits IS
BEGIN
  INSERT INTO debugged (note) VALUES ('commits');
  COMMIT; -- commit
END;`,
	`CREATE PROCEDURE raises IS
BEGIN
  INSERT INTO debugged (note) VALUES ('raises');
  RAISE_APPLICATION_ERROR(-20001, 'no such luck'); -- boom
END;`,
}

func debugUnitOf(kind dbselectv1.DebugUnitKind, name string, part dbselectv1.RoutinePart) *dbselectv1.DebugUnit {
	return dbselectv1.DebugUnit_builder{Kind: kind.Enum(), Schema: proto.String(debugOwner), Id: proto.String(name), Part: part.Enum()}.Build()
}

func routineUnit(name string) *dbselectv1.DebugUnit {
	return debugUnitOf(dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE, name, routineSource)
}

func bodyUnit(name string) *dbselectv1.DebugUnit {
	return debugUnitOf(dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE, name, routineBody)
}

func triggerUnit(name string) *dbselectv1.DebugUnit {
	return debugUnitOf(dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TRIGGER, name, routineSource)
}

func routineCallOf(id string, values ...string) *dbselectv1.DebugCall {
	call := dbselectv1.DebugRoutineCall_builder{Schema: proto.String(debugOwner), Id: proto.String(id)}
	for i, v := range values {
		call.Values = append(call.Values, dbselectv1.ArgumentValue_builder{
			Index: proto.Uint32(uint32(i)),
			Value: dbselectv1.Cell_builder{Text: proto.String(v)}.Build(),
		}.Build())
	}
	return dbselectv1.DebugCall_builder{Routine: call.Build()}.Build()
}

// debugDB makes a schema to debug in, and returns its owner's database and the system's. rights are what the owner has
// beyond a schema of its own.
func debugDB(t *testing.T, s server, rights string, objects ...string) (owner *DB, system engine.DB) {
	t.Helper()
	if s.url() == "" {
		t.Skipf("%s is not set", s.env)
	}
	system = enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	if !enginetest.DebugsAgain() {
		drop := "DROP USER " + debugOwner + " CASCADE"
		enginetest.Try(t, system, drop)
		t.Cleanup(func() { enginetest.Try(t, system, drop) })
		enginetest.Exec(t, system,
			"CREATE USER "+debugOwner+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
			"GRANT CREATE SESSION, CREATE PROCEDURE, CREATE TABLE, CREATE TYPE, CREATE TRIGGER, CREATE SEQUENCE, UNLIMITED TABLESPACE TO "+debugOwner,
		)
		if rights != "" {
			enginetest.Exec(t, system, "GRANT "+rights+" TO "+debugOwner)
		}
	}
	owner = enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), debugOwner, enginetest.LoginPassword)).(*DB)
	if !enginetest.DebugsAgain() {
		enginetest.Exec(t, owner, objects...)
		if wrong := scalar(t, system, "SELECT LISTAGG(name || ' line ' || line || ': ' || text, CHR(10)) WITHIN GROUP (ORDER BY name, sequence) FROM dba_errors WHERE owner = '"+debugOwner+"' AND name <> 'BROKEN' AND attribute = 'ERROR'"); wrong != "" {
			t.Fatal(wrong)
		}
	}
	return owner, system
}

const debugRights = "DEBUG CONNECT SESSION, SELECT_CATALOG_ROLE, ALTER SYSTEM"

// prepare compiles units for debugging, as the app does once asked.
func prepare(t *testing.T, d *DB, units ...*dbselectv1.DebugUnit) {
	t.Helper()
	plan, err := d.PlanPrepareDebug(t.Context(), units, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ApplyDDL(t.Context(), plan.Statements); err != nil {
		t.Fatal(err)
	}
}

func scalar(t *testing.T, db engine.DB, query string) string {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	return enginetest.Value(t, console, query)
}

// debugLeft is what runs have left on the server: their sessions, and locks of the schema's owner.
func debugLeft(system engine.DB) func(t *testing.T) []string {
	return func(t *testing.T) []string {
		t.Helper()
		out := scalar(t, system, fmt.Sprintf(`
SELECT LISTAGG(what, ', ') WITHIN GROUP (ORDER BY what) FROM (
  SELECT s.action || ' ' || s.status || ' ' || s.event AS what FROM v$session s
  WHERE s.username = '%[1]s' AND s.status <> 'KILLED' AND s.action IN ('%[2]s', '%[3]s')
  UNION ALL
  SELECT 'lock ' || l.type || ' ' || l.lmode FROM v$lock l JOIN v$session s ON s.sid = l.sid
  WHERE s.username = '%[1]s' AND l.type IN ('TM', 'TX', 'UL'))`, debugOwner, debuggedAction, debuggerAction))
		if out == "" {
			return nil
		}
		return strings.Split(out, ", ")
	}
}

func debugSuite(t *testing.T, owner *DB, system engine.DB) enginetest.Debugging {
	return enginetest.Debugging{
		DB:    owner,
		Call:  routineCallOf("WORK", "21"),
		Unit:  routineUnit("WORK"),
		Inner: routineUnit("INNER_F"),
		N:     "N",
		Total: "TOTAL",
		X:     "X",
		Rows: func(t *testing.T) int {
			return number(scalar(t, system, "SELECT COUNT(*) FROM "+debugOwner+".debugged"))
		},
		Clear: func(t *testing.T) { enginetest.ExecCommitted(t, system, "DELETE FROM "+debugOwner+".debugged") },
		Left:  debugLeft(system),
		Locks: func(t *testing.T) []string {
			return slices.DeleteFunc(debugLeft(system)(t), func(what string) bool { return !strings.HasPrefix(what, "lock") })
		},
		Spins:     routineCallOf("SPINS"),
		Spun:      routineUnit("SPINS"),
		Waits:     routineCallOf("WAITS"),
		Commits:   routineCallOf("COMMITS"),
		Committed: routineUnit("COMMITS"),
		Lock: func(t *testing.T) func() {
			console, err := system.Console(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			enginetest.Value(t, console, "SELECT id FROM "+debugOwner+".lines WHERE id = 1 FOR UPDATE")
			return console.Close
		},
		Raises: routineCallOf("RAISES"),
		Raised: routineUnit("RAISES"),
	}
}

func TestDebug(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, debugObjects...)
		if !enginetest.DebugsAgain() {
			prepare(t, owner, routineUnit("WORK"), routineUnit("INNER_F"), routineUnit("SPINS"), routineUnit("WAITS"), routineUnit("RAISES"), routineUnit("COMMITS"))
		}
		enginetest.Debug(t, debugSuite(t, owner, system))
	})
}

// TestDebugStays is a login that may end no session: a run that waits for a lock stays until it has it, which the end
// says, and is then rolled back.
func TestDebugStays(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, "DEBUG CONNECT SESSION, SELECT_CATALOG_ROLE", debugObjects...)
		prepare(t, owner, routineUnit("WAITS"))
		d := debugSuite(t, owner, system)
		// 18c now and then takes a break as it waits for a row lock, and no later release does.
		d.Stays, d.LateBreak = true, s.major == 18
		enginetest.DebugWaits(t, d)
	})
}

// TestDebugDeaf is a network that is lost and says so to neither end: the server ends the run by itself, and the app
// gives it up.
func TestDebugDeaf(t *testing.T) { throughMute(t, enginetest.DebugDeaf) }

func TestDebugUnanswered(t *testing.T) { throughMute(t, enginetest.DebugUnanswered) }

func throughMute(t *testing.T, test func(t *testing.T, d enginetest.Debugging, mute *enginetest.Mute)) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, debugObjects...)
		prepare(t, owner, routineUnit("WORK"), routineUnit("INNER_F"))
		mute := enginetest.NewMute(t, "localhost:"+strconv.Itoa(int(s.port)))
		raw := strings.Replace(enginetest.As(t, s.url(), debugOwner, enginetest.LoginPassword), "localhost:"+strconv.Itoa(int(s.port)), mute.Address, 1)
		d := debugSuite(t, owner, system)
		d.DB = enginetest.OpenURL(t, Driver{}, raw)
		test(t, d, mute)
	})
}

// debugShapes declares variables of each kind, and stops on its last line.
const debugShapes = `CREATE PACKAGE BODY shapes AS
  hidden NUMBER := 100;
  most CONSTANT NUMBER := 7;
  TYPE own_t IS RECORD (who VARCHAR2(10), day lines.added%TYPE);
  PROCEDURE p (who IN VARCHAR2, n IN OUT NUMBER, l spec_t) IS
    TYPE rec_t IS RECORD (a NUMBER, b VARCHAR2(20), "c d" DATE);
    TYPE map_t IS TABLE OF VARCHAR2(20) INDEX BY BINARY_INTEGER;
    TYPE texts_t IS TABLE OF NUMBER INDEX BY VARCHAR2(20);
    TYPE recs_t IS TABLE OF rec_t INDEX BY PLS_INTEGER;
    TYPE list_t IS TABLE OF NUMBER;
    TYPE lists_t IS TABLE OF list_t;
    TYPE nest_t IS RECORD (r rec_t, l list_t);
    CURSOR c (least NUMBER) IS SELECT id, label AS named, price * n cost FROM lines WHERE id >= least;
    rec rec_t; own own_t; spec spec_t;
    m map_t; sm texts_t; recs recs_t; nest nest_t;
    list list_t := list_t(5, 6, 7); lists lists_t := lists_t(list_t(1, 2), list_t(3)); none list_t;
    line lines%ROWTYPE;
    priced lines.price%TYPE := 2.5;
    of_c c%ROWTYPE;
    pt point_t := point_t(1, 2); pts points_t := points_t(point_t(3, 4));
    flag BOOLEAN := TRUE;
    day DATE := DATE '2024-02-03';
    at_ TIMESTAMP(3) := TIMESTAMP '2024-01-02 03:04:05.678';
    span INTERVAL DAY TO SECOND := INTERVAL '1 02:03:04' DAY TO SECOND;
    big CLOB := 'clob text'; bin BLOB := HEXTORAW('00FF'); raw_ RAW(4) := HEXTORAW('00FF');
    nat NVARCHAR2(10) := N'x';
    long_ VARCHAR2(32767) := RPAD('x', 5000, 'y');
    nothing VARCHAR2(10);
    parted VARCHAR2(20) := 'a' || CHR(30) || 'b' || CHR(27) || '0' || CHR(31) || 'c';
    "Odd One" NUMBER := 9; "Odd" NUMBER := 8;
    cur SYS_REFCURSOR;
    x NUMBER := 1;
  BEGIN
    rec.a := 1; rec.b := 'bee'; rec."c d" := DATE '2024-02-03';
    own.who := 'me'; spec.a := 11;
    m(1) := 'one'; m(7) := 'seven'; m(-2) := 'less'; sm('k1') := 10; sm('it''s') := 20;
    recs(3).a := 33; recs(3).b := 'three'; nest.r.a := 4; nest.l := list_t(8, 9);
    list.DELETE(2);
    SELECT * INTO line FROM lines WHERE id = 1;
    OPEN c(2); FETCH c INTO of_c; CLOSE c;
    hidden := hidden + 1;
    FOR i IN 1 .. 2 LOOP
      FOR r IN (SELECT id, label FROM lines ORDER BY id) LOOP
        DECLARE
          x VARCHAR2(20) := 'inner';
        BEGIN
          n := n + 1; -- here
        END;
      END LOOP;
    END LOOP;
    n := n * most; -- last
  END;
END;`

func debugTree(s *enginetest.DebugSession, t *testing.T, path string) string {
	t.Helper()
	page := s.List(t, 0, path)
	var out []string
	for _, v := range page.Variables {
		text := v.GetName() + "="
		switch {
		case v.GetUnshown() != "":
			text += "?"
		case v.GetExpandable():
			text += "{" + strconv.Itoa(int(v.GetCount())) + "}"
		case v.GetValue().GetIsNull():
			text += "NULL"
		default:
			text += v.GetValue().GetText()
		}
		if v.GetCut() {
			text += "~"
		}
		out = append(out, text)
	}
	if page.Incomplete != "" {
		out = append(out, "…")
	}
	return strings.Join(out, " ")
}

func TestDebugVariables(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, _ := debugDB(t, s, debugRights, append(slices.Clone(debugObjects),
			"CREATE TYPE point_t AS OBJECT (x NUMBER, y NUMBER)",
			"CREATE TYPE points_t AS TABLE OF point_t",
			"CREATE PACKAGE shapes AS\n  counter NUMBER := 3;\n  TYPE spec_t IS RECORD (a NUMBER);\n  PROCEDURE p (who IN VARCHAR2, n IN OUT NUMBER, l spec_t);\nEND;",
			debugShapes,
			"CREATE PROCEDURE shaped (n IN OUT NUMBER) IS\n  l shapes.spec_t;\nBEGIN\n  shapes.p('ada', n, l);\nEND;")...)
		prepare(t, owner, routineUnit("SHAPES"), bodyUnit("SHAPES"), routineUnit("SHAPED"))
		d := debugSuite(t, owner, nil)
		run := enginetest.StartDebug(t, owner, routineCallOf("SHAPED", "1"), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, bodyUnit("SHAPES"), "here")}})
		p := run.Paused(t)
		if f := p.GetFrames(); len(f) != 2 || f[0].GetName() != "P" || f[1].GetName() != "SHAPED" {
			t.Fatalf("the stack is %v", f)
		}
		for path, want := range map[string]string{
			"": "WHO=ada N=1 L={0} REC={0} OWN={0} SPEC={0} M={3} SM={0} RECS={1} NEST={0} LIST={2} LISTS={2} NONE=NULL LINE={0} PRICED=2.5 OF_C={0} " +
				"PT={0} PTS={1} FLAG=true DAY=2024-02-03 00:00:00 AT_=2024-01-02 03:04:05.678 SPAN=+01 02:03:04.000000 BIG=clob text BIN=? RAW_=\\x00ff " +
				"NAT=? LONG_=? NOTHING=NULL PARTED=a\x1eb\x1b0\x1fc Odd One=? Odd=8 CUR=? X=? I=1 R={0} X=inner HIDDEN=101 MOST=7 COUNTER=3",
			"rec":      "A=1 B=bee c d=?",
			"own":      "WHO=me DAY=NULL",
			"spec":     "A=11",
			"m":        "(-2)=less (1)=one (7)=seven",
			"sm":       "…",
			"recs":     "(3)={0}",
			"recs(3)":  "A=33 B=three c d=?",
			"nest":     "R={0} L={2}",
			"nest.r":   "A=4 B=NULL c d=?",
			"nest.l":   "(1)=8 (2)=9",
			"list":     "(1)=5 (3)=7",
			"lists":    "(1)=? (2)=?",
			"lists(1)": "…",
			"line":     "ID=1 LABEL=first PRICE=9.5 ADDED=2024-02-03 00:00:00",
			"of_c":     "…",
			"r":        "ID=1 LABEL=first",
			"pt":       "X=1 Y=2",
			"pts":      "(1)={0}",
			"pts(1)":   "X=3 Y=4",
			"shapes":   "",
		} {
			if path == "shapes" {
				continue
			}
			if got := debugTree(run, t, path); got != want {
				t.Errorf("%q holds\n%s\nwant\n%s", path, got, want)
			}
		}
		for path, want := range map[string]string{
			"sm('k1')": "10", "SM('it''s')": "20", "recs(3).b": "three", "shapes.hidden": "101", "hidden": "101",
			`"Odd"`: "8", "of_c.cost": "1", "x": "inner", "pts(1).y": "4",
		} {
			if v := run.Value(t, 0, path); v.GetValue().GetText() != want {
				t.Errorf("%s is %v, want %s", path, v, want)
			}
		}
		for path, to := range map[string][2]string{
			"n": {"5", "5"}, "rec.b": {"it's", "it's"}, "m(7)": {"new", "new"}, "recs(3).a": {"-1.5", "-1.5"}, "flag": {"false", "false"},
			"day": {"2025-06-07 08:09:10", "2025-06-07 08:09:10"}, "at_": {"2025-06-07 08:09:10.123", "2025-06-07 08:09:10.123"},
			"line.label": {"2 words; x", "2 words; x"}, "priced": {"3.25", "3.25"}, "shapes.hidden": {"7", "7"}, `"Odd"`: {"7", "7"},
			"raw_": {`\xAB01`, `\xab01`}, "x": {"changed", "changed"}, "pt.x": {"6", "6"},
		} {
			v, err := run.Set(t, 0, path, dbselectv1.Cell_builder{Text: proto.String(to[0])}.Build())
			if err != nil || v.GetValue().GetText() != to[1] {
				t.Errorf("%s set to %s: %v %v", path, to[0], v, err)
			}
		}
		if v, err := run.Set(t, 0, "rec.b", dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()); err != nil || !v.GetValue().GetIsNull() {
			t.Errorf("set to NULL: %v %v", v, err)
		}
		for path, to := range map[string]string{"n": "x", "who": "me", "i": "3", "most": "1", "rec": "1", "list": "1", "big": "x", "priced": "1e900", "day": "soon", "nat": "x", "raw_": "ABC"} {
			if v, err := run.Set(t, 0, path, dbselectv1.Cell_builder{Text: proto.String(to)}.Build()); !errors.Is(err, engine.ErrDebugValue) {
				t.Errorf("%s set to %s: %v %v", path, to, v, err)
			}
		}
		if got := debugTree(run, t, ""); !strings.Contains(got, "N=5") {
			t.Errorf("after the changes: %s", got)
		}
		if v := run.Value(t, 1, "n"); v.GetValue().GetText() != "1" && v.GetValue().GetText() != "5" {
			t.Errorf("the caller's n is %v", v)
		}
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	})
}

// TestDebugPinned is the code a paused run is in, which nobody compiles meanwhile: who waits for it is told.
func TestDebugPinned(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, debugObjects...)
		prepare(t, owner, routineUnit("WORK"))
		d := debugSuite(t, owner, system)
		run := enginetest.StartDebug(t, owner, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "call")}})
		run.Paused(t)
		waiting := func() uint32 {
			holds, err := run.Holds(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			locks := holds.GetLocks()
			if len(locks) == 0 || locks[len(locks)-1].GetMode() != "library cache pin" {
				t.Fatalf("it holds %v", locks)
			}
			return locks[len(locks)-1].GetWaiting()
		}
		if n := waiting(); n != 0 {
			t.Errorf("%d sessions wait for its code", n)
		}
		compiled := make(chan error, 1)
		other := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), debugOwner, enginetest.LoginPassword)).(*DB)
		go func() {
			_, err := other.db.ExecContext(t.Context(), "ALTER PROCEDURE work COMPILE")
			compiled <- err
		}()
		for began := time.Now(); waiting() != 1; time.Sleep(100 * time.Millisecond) {
			if time.Since(began) > 20*time.Second {
				t.Fatal("nobody waits for its code")
			}
		}
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
		if err := <-compiled; err != nil {
			t.Errorf("compiled once it ended: %v", err)
		}
	})
}
