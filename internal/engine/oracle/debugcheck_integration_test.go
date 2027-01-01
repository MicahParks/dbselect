package oracle

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/debugger"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func statementCall(sql string) *dbselectv1.DebugCall {
	return dbselectv1.DebugCall_builder{Statement: proto.String(sql)}.Build()
}

func setCell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

// problems are a check's, as message, fix's SQL, and what else is set.
func problems(check *dbselectv1.CheckDebugResponse) string {
	var out []string
	for _, p := range check.GetProblems() {
		text := p.GetMessage()
		if p.GetBlocks() {
			text += " [blocks]"
		}
		if p.GetPrepare() {
			text += " [prepare]"
		}
		if p.GetStatement() != "" {
			text += " -> " + p.GetStatement()
		}
		out = append(out, text)
	}
	return strings.Join(out, "\n")
}

// settings are how the owner's units were compiled.
func settings(t *testing.T, system engine.DB) string {
	t.Helper()
	return scalar(t, system, `SELECT LISTAGG(name || ' ' || type || ' ' || plsql_optimize_level || ' ' || plsql_code_type || ' ' || plsql_debug || ' ' || plsql_warnings || ' ' ||
nls_length_semantics || ' ' || plsql_ccflags || ' ' || plscope_settings || ' ' || (SELECT status FROM dba_objects o WHERE o.owner = s.owner AND o.object_name = s.name AND o.object_type = s.type), CHR(10)) WITHIN GROUP (ORDER BY name, type)
FROM dba_plsql_object_settings s WHERE owner = '`+debugOwner+`'`)
}

// TestDebugPrepare compiles units for debugging and puts them back to exactly what they were, by an app that did not
// prepare them too.
func TestDebugPrepare(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, "DEBUG CONNECT SESSION",
			"CREATE TABLE kept (id NUMBER)",
			"CREATE FUNCTION plain RETURN NUMBER IS BEGIN RETURN 1; END;",
			"ALTER FUNCTION plain COMPILE PLSQL_OPTIMIZE_LEVEL = 3 PLSQL_WARNINGS = 'ENABLE:SEVERE' NLS_LENGTH_SEMANTICS = CHAR PLSQL_CCFLAGS = 'mine:TRUE, level:3'",
			"CREATE PACKAGE pack AS n NUMBER; PROCEDURE p; END;",
			"CREATE PACKAGE BODY pack AS PROCEDURE p IS BEGIN n := plain; END; END;",
			"CREATE PROCEDURE caller IS BEGIN pack.p; pack.n := plain; END;",
			"CREATE TYPE thing AS OBJECT (n NUMBER, MEMBER FUNCTION twice RETURN NUMBER)",
			"CREATE TYPE BODY thing AS MEMBER FUNCTION twice RETURN NUMBER IS BEGIN RETURN n * 2; END; END;",
			"CREATE TRIGGER fires BEFORE INSERT ON kept FOR EACH ROW BEGIN :NEW.id := 1; END;",
		)
		units := []*dbselectv1.DebugUnit{routineUnit("PLAIN"), routineUnit("PACK"), bodyUnit("PACK"), routineUnit("CALLER"), triggerUnit("FIRES"),
			debugUnitOf(dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TYPE, "THING", routineBody)}
		enginetest.Exec(t, owner, "ALTER PROCEDURE caller COMPILE")
		before := settings(t, system)
		unprepared, err := owner.CheckDebug(t.Context(), routineCallOf("CALLER"))
		if err != nil {
			t.Fatal(err)
		}
		if got := problems(unprepared); !strings.Contains(got, "The specification of DEBUG_OWNER.PACK is not compiled for debugging: the variables it declares do not show. [prepare]") {
			t.Errorf("the problems are\n%s", got)
		}
		plan, err := owner.PlanPrepareDebug(t.Context(), units, false)
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{
			`ALTER FUNCTION "DEBUG_OWNER"."PLAIN" COMPILE PLSQL_OPTIMIZE_LEVEL = 1 PLSQL_CCFLAGS = 'mine:TRUE, level:3,dbselect_optimize_level:3' REUSE SETTINGS`,
			`ALTER PACKAGE "DEBUG_OWNER"."PACK" COMPILE SPECIFICATION PLSQL_OPTIMIZE_LEVEL = 1 PLSQL_CCFLAGS = 'dbselect_optimize_level:2' REUSE SETTINGS`,
			`ALTER PACKAGE "DEBUG_OWNER"."PACK" COMPILE BODY PLSQL_OPTIMIZE_LEVEL = 1 PLSQL_CCFLAGS = 'dbselect_optimize_level:2' REUSE SETTINGS`,
			`ALTER PROCEDURE "DEBUG_OWNER"."CALLER" COMPILE PLSQL_OPTIMIZE_LEVEL = 1 PLSQL_CCFLAGS = 'dbselect_optimize_level:2' REUSE SETTINGS`,
			`ALTER TRIGGER "DEBUG_OWNER"."FIRES" COMPILE PLSQL_OPTIMIZE_LEVEL = 1 PLSQL_DEBUG = TRUE PLSQL_CCFLAGS = 'dbselect_optimize_level:2' REUSE SETTINGS`,
			`ALTER TYPE "DEBUG_OWNER"."THING" COMPILE BODY PLSQL_OPTIMIZE_LEVEL = 1 PLSQL_CCFLAGS = 'dbselect_optimize_level:2' REUSE SETTINGS`,
		} {
			if got := plan.Statements[i].SQL; strings.ReplaceAll(got, `"`, "") != strings.ReplaceAll(want, `"`, "") {
				t.Errorf("statement %d is\n%s\nwant\n%s", i, got, want)
			}
		}
		effects := strings.Join(plan.Effects, "\n")
		for _, want := range []string{"LAST_DDL_TIME", "ORA-04068", "What uses DEBUG_OWNER.PLAIN may be marked invalid", "DEBUG_OWNER.CALLER"} {
			if !strings.Contains(effects, want) {
				t.Errorf("the effects do not say %q:\n%s", want, effects)
			}
		}
		if got := settings(t, system); got != before {
			t.Errorf("a plan alone changed\n%s\nto\n%s", before, got)
		}
		if _, err := owner.ApplyDDL(t.Context(), plan.Statements); err != nil {
			t.Fatal(err)
		}
		if again, err := owner.PlanPrepareDebug(t.Context(), units, false); err != nil || len(again.Statements) != 0 {
			t.Errorf("prepared twice: %v %v", again.Statements, err)
		}
		// Another app finds them, and puts them back.
		other := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), debugOwner, enginetest.LoginPassword)).(*DB)
		check, err := other.CheckDebug(t.Context(), routineCallOf("CALLER"))
		if err != nil {
			t.Fatal(err)
		}
		if len(check.GetPrepared()) != len(units) || len(check.GetProblems()) != 0 {
			t.Errorf("prepared are %v, and the problems\n%s", check.GetPrepared(), problems(check))
		}
		back, err := other.PlanPrepareDebug(t.Context(), check.GetPrepared(), true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.ApplyDDL(t.Context(), back.Statements); err != nil {
			t.Fatal(err)
		}
		enginetest.Exec(t, owner, "ALTER PROCEDURE caller COMPILE REUSE SETTINGS")
		if got := settings(t, system); got != before {
			t.Errorf("put back to\n%s\nfrom\n%s", got, before)
		}
	})
}

// TestDebugCheck reads, before anything runs, what stands in the way, what the call writes, and what stays.
func TestDebugCheck(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		const other = "DEBUG_OTHER"
		owner, system := debugDB(t, s, "CREATE SYNONYM",
			"CREATE TABLE first (id NUMBER)",
			"CREATE TABLE second (id NUMBER)",
			"CREATE TABLE third (id NUMBER)",
			"CREATE TABLE unwritten (id NUMBER)",
			"CREATE SEQUENCE numbers",
			"CREATE SYNONYM other_name FOR third",
			"CREATE PROCEDURE logs IS\n  PRAGMA AUTONOMOUS_TRANSACTION;\nBEGIN\n  INSERT INTO second VALUES (1);\n  COMMIT;\nEND;",
			"CREATE TRIGGER fires AFTER INSERT ON first FOR EACH ROW BEGIN logs; END;",
			`CREATE PROCEDURE work IS
  n NUMBER;
BEGIN
  INSERT INTO first VALUES (numbers.NEXTVAL);
  UPDATE other_name SET id = 2;
  SELECT COUNT(*) INTO n FROM unwritten;
  EXECUTE IMMEDIATE 'DELETE FROM first';
END;`,
			"CREATE PROCEDURE broken IS BEGIN nowhere; END;",
		)
		drop := "DROP USER " + other + " CASCADE"
		enginetest.Try(t, system, drop)
		t.Cleanup(func() { enginetest.Try(t, system, drop) })
		enginetest.Exec(t, system,
			"CREATE USER "+other+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
			"GRANT CREATE SESSION, CREATE PROCEDURE, DEBUG CONNECT SESSION TO "+other,
			"GRANT EXECUTE ON "+debugOwner+".work TO "+other,
		)
		check := func(db engine.DB, call *dbselectv1.DebugCall) *dbselectv1.CheckDebugResponse {
			t.Helper()
			out, err := db.(engine.Debugger).CheckDebug(t.Context(), call)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		prepared := func(kind, name string) string {
			debug := ""
			if kind == "TRIGGER" {
				debug = " PLSQL_DEBUG = TRUE"
			}
			return " is not compiled for debugging: no breakpoint in it stops, and a step goes over it. [prepare] -> ALTER " + kind + " " + quote(debugOwner, name) +
				" COMPILE PLSQL_OPTIMIZE_LEVEL = 1" + debug + " PLSQL_CCFLAGS = 'dbselect_optimize_level:2' REUSE SETTINGS"
		}

		got := check(owner, routineCallOf("WORK"))
		want := strings.Join([]string{
			"This login may not debug a session of its own. [blocks] -> GRANT DEBUG CONNECT SESSION TO " + quote(debugOwner),
			"DEBUG_OWNER.WORK" + prepared("PROCEDURE", "WORK"),
			"The trigger DEBUG_OWNER.FIRES" + prepared("TRIGGER", "FIRES"),
			"DEBUG_OWNER.LOGS" + prepared("PROCEDURE", "LOGS"),
		}, "\n")
		if problems(got) != want {
			t.Errorf("the problems are\n%s\nwant\n%s", problems(got), want)
		}
		var tables []string
		for _, table := range got.GetTables() {
			tables = append(tables, table.GetName()+" "+strings.Join(table.GetWrites(), ",")+" by "+table.GetUnit().GetId())
		}
		if want := []string{"FIRST INSERT by WORK", "THIRD UPDATE by WORK", "SECOND INSERT by LOGS"}; !slices.Equal(tables, want) {
			t.Errorf("it writes %q, want %q", tables, want)
		}
		if got.GetMoreTables() != namesOnly+" DEBUG_OWNER.WORK, line 7 runs SQL it builds as it runs, which may write to other tables and may commit." {
			t.Errorf("more tables: %q", got.GetMoreTables())
		}
		if want := []string{
			"the numbers taken from the sequence NUMBERS",
			"what the autonomous transaction on line 2 of DEBUG_OWNER.LOGS writes",
			"what was written before the COMMIT on line 5 of DEBUG_OWNER.LOGS",
		}; !slices.Equal(got.GetNotUndone(), want) {
			t.Errorf("not undone: %q", got.GetNotUndone())
		}
		if _, err := owner.OpenDebug(t.Context(), engine.DebugCall{Statement: "BEGIN work; END;", Abandoned: debugger.Abandoned}); err == nil {
			t.Error("a login without the right opened a run")
		}

		if got := problems(check(owner, routineCallOf("BROKEN"))); !strings.Contains(got, "is marked invalid") {
			t.Errorf("an invalid routine: %s", got)
		}
		for sql, want := range map[string]string{
			"ALTER SESSION SET x = 1":             "Only a query, a write, a call, or a block runs code to debug.",
			"SELECT 1 FROM dual; SELECT 2 FROM x": "One statement is debugged at a time.",
			"":                                    "One statement is debugged at a time.",
		} {
			if got := problems(check(owner, statementCall(sql))); !strings.Contains(got, want+" [blocks]") {
				t.Errorf("%q: %s", sql, got)
			}
		}
		if got := check(owner, statementCall("INSERT INTO first VALUES (1)")); len(got.GetTables()) != 2 || got.GetTables()[0].HasUnit() {
			t.Errorf("a statement writes %v", got.GetTables())
		}

		stranger := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), other, enginetest.LoginPassword))
		if got := problems(check(stranger, routineCallOf("WORK"))); !strings.Contains(got, "This login may run DEBUG_OWNER.WORK, and not debug it: no breakpoint in it stops, and a step goes over it. -> GRANT DEBUG ON "+quote(debugOwner, "WORK")+" TO "+quote(other)) {
			t.Errorf("another schema's routine: %s", got)
		}
		enginetest.Exec(t, system, "GRANT DEBUG ON "+debugOwner+".work TO "+other)
		if got := problems(check(stranger, routineCallOf("WORK"))); !strings.Contains(got, "is not compiled for debugging") || strings.Contains(got, "[prepare]") {
			t.Errorf("another schema's routine, with DEBUG on it: %s", got)
		}

		for want, change := range map[string]func(*engine.Params){
			"This connection is read-only":    func(p *engine.Params) { p.ReadOnly = true },
			"Debugging needs two connections": func(p *engine.Params) { p.OneConnection = true },
		} {
			p := engine.Params{URL: enginetest.As(t, s.url(), debugOwner, enginetest.LoginPassword), ConnectTimeout: 10 * time.Second}
			change(&p)
			if p.ReadOnly && s.major == 18 {
				// It has no READ_ONLY, and refuses the connection.
				continue
			}
			db, err := Driver{}.Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range []*dbselectv1.DebugCall{routineCallOf("WORK"), statementCall("BEGIN work; END;")} {
				if got := problems(check(db, call)); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "[blocks]") {
					t.Errorf("want %q of %v: %s", want, call, got)
				}
			}
			if p.ReadOnly {
				if _, err := db.(engine.Debugger).OpenDebug(t.Context(), engine.DebugCall{Statement: "BEGIN work; END;", Abandoned: debugger.Abandoned}); err == nil || err.Error() != readOnlyRoutine {
					t.Errorf("a run on a read-only connection: %v", err)
				}
			}
			db.Close()
		}
	})
}

// TestDebugUnprepared is a breakpoint DBMS_DEBUG would take and never stop at: it is refused, and says what puts it right.
func TestDebugUnprepared(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, debugObjects...)
		d := debugSuite(t, owner, system)
		breakpoint := d.At(t, d.Unit, "first")
		run := enginetest.StartDebug(t, owner, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{breakpoint}})
		run.Returned(t)
		b := run.Started.GetBreakpoints()[0]
		if b.GetState() != dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_REFUSED || b.GetWhy() != "DEBUG_OWNER.WORK is not compiled for debugging: compile it for debugging first" {
			t.Errorf("the breakpoint is %v", b)
		}
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	})
}

// TestDebugWaitsThenStops is a routine that runs for longer than one wait of the debugger's: it still stops at the
// breakpoint past that, and goes on by steps.
func TestDebugWaitsThenStops(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, debugObjects...)
		prepare(t, owner, routineUnit("WAITS"), routineUnit("WORK"))
		d := debugSuite(t, owner, system)
		release := d.Lock(t)
		run := enginetest.StartDebug(t, owner, statementCall("BEGIN\n  waits;\n  work(1, :1);\nEND;"), debugger.Options{})
		if end := run.Ended(t); end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_FAILED {
			t.Errorf("a statement with a parameter: %v", end)
		}
		run = enginetest.StartDebug(t, owner, statementCall("DECLARE\n  n NUMBER := 4;\nBEGIN\n  waits;\n  work(n, n);\n  n := n + 1;\nEND;"),
			debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "first")}})
		time.Sleep(4 * time.Second)
		release()
		p := run.Paused(t)
		if f := p.GetFrames(); len(f) != 2 || f[0].GetName() != "WORK" || f[1].GetSource() == "" || f[1].GetLine() != 5 {
			t.Fatalf("paused at %v", p)
		}
		if v := run.Value(t, 1, "n"); v.GetValue().GetText() != "4" {
			t.Errorf("the block's n is %v", v)
		}
		if p = run.Step(t, dbselectv1.DebugStep_DEBUG_STEP_OVER); p.GetFrames()[0].GetLine() != d.At(t, d.Unit, "write").GetLine() {
			t.Errorf("a step came to %v", p)
		}
		p = run.Step(t, dbselectv1.DebugStep_DEBUG_STEP_OUT)
		if f := p.GetFrames(); len(f) != 1 || f[0].GetLine() != 5 && f[0].GetLine() != 6 {
			t.Errorf("a step out came to %v", p)
		}
		run.Go(t)
		run.Returned(t)
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
		if n := d.Rows(t); n != 0 {
			t.Errorf("%d rows are left", n)
		}
	})
}

// TestDebugTrigger debugs the statement that fires triggers, and reads and sets the row they are at.
func TestDebugTrigger(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, append(slices.Clone(debugObjects),
			`CREATE TRIGGER each_row
  BEFORE UPDATE ON lines
  FOR EACH ROW
  -- a comment before its code
DECLARE
  rise NUMBER;
BEGIN
  rise := :NEW.price - :OLD.price;
  :NEW.label := 'up ' || rise; -- set
  rise := 0; -- seen
END;`,
			`CREATE TRIGGER compound FOR INSERT ON debugged COMPOUND TRIGGER
  seen NUMBER := 0;
  BEFORE EACH ROW IS
  BEGIN
    seen := seen + 1;
    :NEW.note := :NEW.note || '!'; -- row
  END BEFORE EACH ROW;
  AFTER STATEMENT IS
  BEGIN
    DBMS_OUTPUT.PUT_LINE('seen ' || seen); -- statement
  END AFTER STATEMENT;
END;`)...)
		prepare(t, owner, triggerUnit("EACH_ROW"), triggerUnit("COMPOUND"))
		d := debugSuite(t, owner, system)
		run := enginetest.StartDebug(t, owner, statementCall("UPDATE lines SET price = price + 2 WHERE id <= 2"), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, triggerUnit("EACH_ROW"), "set")}})
		if b := run.Started.GetBreakpoints()[0]; b.GetLine() != 9 {
			t.Errorf("the breakpoint is %v", b)
		}
		for row, want := range []string{"RISE=2 :NEW.ID=1 :NEW.LABEL=first :NEW.PRICE=11.5 :NEW.ADDED=2024-02-03 00:00:00 :OLD.ID=1 :OLD.LABEL=first :OLD.PRICE=9.5 :OLD.ADDED=2024-02-03 00:00:00", "RISE=2 :NEW.ID=2 "} {
			p := run.Paused(t)
			if f := p.GetFrames(); len(f) != 1 || f[0].GetName() != "EACH_ROW" || f[0].GetUnit().GetKind() != dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_TRIGGER {
				t.Fatalf("paused at %v", p)
			}
			if got := debugTree(run, t, ""); !strings.HasPrefix(got, want) {
				t.Errorf("row %d shows\n%s\nwant\n%s", row+1, got, want)
			}
			if row == 0 {
				if v := run.Value(t, 0, ":new.price"); v.GetValue().GetText() != "11.5" {
					t.Errorf(":new.price is %v", v)
				}
				if p = run.Step(t, dbselectv1.DebugStep_DEBUG_STEP_OVER); p.GetFrames()[0].GetLine() != 10 {
					t.Errorf("a step came to %v", p)
				}
				if v, err := run.Set(t, 0, ":new.label", setCell("mine")); err != nil || v.GetValue().GetText() != "mine" {
					t.Errorf(":new.label set: %v %v", v, err)
				}
				for _, path := range []string{":new.price", ":old.label"} {
					if v, err := run.Set(t, 0, path, setCell("70")); !errors.Is(err, engine.ErrDebugValue) {
						t.Errorf("%s was set to %v: %v", path, v, err)
					}
				}
			}
			run.Go(t)
		}
		run.Returned(t)
		if end, err := run.End(t.Context(), true); err != nil || !end.GetKept() {
			t.Errorf("kept: %v %v", end, err)
		}
		if got := scalar(t, system, "SELECT LISTAGG(label || ' ' || price, ', ') WITHIN GROUP (ORDER BY id) FROM "+debugOwner+".lines"); got != "mine 11.5, up 2 3" {
			t.Errorf("the table holds %q", got)
		}

		run = enginetest.StartDebug(t, owner, statementCall("INSERT INTO debugged (note) SELECT label FROM lines"), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{
			d.At(t, triggerUnit("COMPOUND"), "row"), d.At(t, triggerUnit("COMPOUND"), "statement"),
		}})
		for _, want := range []string{"1", "2", "2"} {
			run.Paused(t)
			if v := run.Value(t, 0, "seen"); v.GetValue().GetText() != want {
				t.Errorf("seen is %v, want %s", v, want)
			}
			run.Go(t)
		}
		run.Returned(t)
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
		if got := run.Messages(); !slices.Equal(got, []string{"seen 2"}) {
			t.Errorf("printed %q", got)
		}

		for _, tt := range []struct {
			sql, comment, path, value string
			unit                      *dbselectv1.DebugUnit
		}{
			{"UPDATE lines SET price = price + 2 WHERE id <= 2", "set", ":new.price", "5", triggerUnit("EACH_ROW")},
			{"INSERT INTO debugged (note) SELECT label FROM lines", "row", "seen", "2", triggerUnit("COMPOUND")},
		} {
			b := d.At(t, tt.unit, tt.comment)
			b.SetCondition(dbselectv1.DebugCondition_builder{
				Path: proto.String(tt.path), Comparison: dbselectv1.DebugComparison_DEBUG_COMPARISON_EQUAL.Enum(), Value: proto.String(tt.value),
			}.Build())
			run = enginetest.StartDebug(t, owner, statementCall(tt.sql), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{b}})
			if p := run.Paused(t); len(p.GetUnjudged()) > 0 || p.GetFrames()[0].GetLine() != b.GetLine() {
				t.Errorf("%s = %s: %v", tt.path, tt.value, p)
			}
			if v := run.Value(t, 0, tt.path); v.GetValue().GetText() != tt.value {
				t.Errorf("%s is %v, want %s", tt.path, v, tt.value)
			}
			run.Go(t)
			run.Returned(t)
			if _, err := run.End(t.Context(), false); err != nil {
				t.Error(err)
			}
		}
	})
}

// TestDebugExceptions stops where an exception is raised, whether or not anything handles it.
func TestDebugExceptions(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, append(slices.Clone(debugObjects), `CREATE PROCEDURE handles IS
  mine EXCEPTION;
  n NUMBER;
BEGIN
  BEGIN
    SELECT 1 INTO n FROM lines WHERE id = 99; -- none
  EXCEPTION WHEN NO_DATA_FOUND THEN
    DBMS_OUTPUT.PUT_LINE('none'); -- handled
  END;
  BEGIN
    RAISE mine; -- mine
  EXCEPTION WHEN mine THEN NULL;
  END;
  n := 1 / 0; -- zero
END;`)...)
		prepare(t, owner, routineUnit("HANDLES"))
		d := debugSuite(t, owner, system)
		run := enginetest.StartDebug(t, owner, routineCallOf("HANDLES"), debugger.Options{})
		if end := run.Ended(t); end.GetError().GetCode() != "ORA-01476" || len(end.GetFrames()) != 1 || end.GetFrames()[0].GetLine() != d.At(t, routineUnit("HANDLES"), "zero").GetLine() {
			t.Errorf("ended with %v", end)
		}

		run = enginetest.StartDebugOnExceptions(t, owner, routineCallOf("HANDLES"), debugger.Options{})
		for _, want := range []struct{ at, code, message string }{
			{"none", "ORA-01403", "no data found"},
			{"mine", "ORA-06510", "an exception the code declares was raised"},
			{"zero", "ORA-01476", "divisor is equal to zero"},
		} {
			p := run.Paused(t)
			if p.GetReason() != dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_EXCEPTION || p.GetException().GetCode() != want.code || p.GetException().GetMessage() != want.message {
				t.Errorf("paused for %v, want %v", p, want)
			}
			if got := p.GetFrames()[0].GetLine(); got != d.At(t, routineUnit("HANDLES"), want.at).GetLine() {
				t.Errorf("%s was raised at line %d", want.at, got)
			}
			run.Go(t)
		}
		run.Ended(t)
	})
}

// TestDebugKeeps is what a rollback leaves, which the end tells: a COMMIT inside, and an autonomous transaction.
func TestDebugKeeps(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, append(slices.Clone(debugObjects),
			`CREATE PACKAGE many AS
  TYPE rows_t IS REF CURSOR;
  PROCEDURE p (asked IN DATE, found OUT SYS_REFCURSOR);
  PROCEDURE p (asked IN VARCHAR2);
END;`,
			`CREATE PACKAGE BODY many AS
  ready NUMBER;
  PROCEDURE p (asked IN DATE, found OUT SYS_REFCURSOR) IS
  BEGIN
    INSERT INTO debugged (note) VALUES ('kept');
    COMMIT;
    INSERT INTO debugged (note) VALUES ('undone');
    OPEN found FOR SELECT id, label FROM lines WHERE added > asked ORDER BY id; -- opens
  END;
  PROCEDURE p (asked IN VARCHAR2) IS
  BEGIN
    DBMS_OUTPUT.PUT_LINE(asked); -- text
  END;
BEGIN
  ready := 1; -- first use
END;`)...)
		prepare(t, owner, bodyUnit("MANY"))
		many, err := owner.Routine(t.Context(), debugOwner, "MANY")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range many.GetRoutines() {
			ids = append(ids, r.GetId())
		}
		if len(ids) != 2 {
			t.Fatalf("the package's routines are %v", ids)
		}
		d := debugSuite(t, owner, system)
		run := enginetest.StartDebug(t, owner, routineCallOf(ids[0], "2024-02-03 12:00:00"), debugger.Options{StopAtStart: true, Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, bodyUnit("MANY"), "opens")}})
		p := run.Paused(t)
		if f := p.GetFrames(); p.GetReason() != dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_START || f[0].GetName() != "P" || f[0].GetLine() > 5 {
			t.Errorf("the start is %v", p)
		}
		run.Step(t, dbselectv1.DebugStep_DEBUG_STEP_CONTINUE)
		if v := run.Value(t, 0, "asked"); v.GetValue().GetText() != "2024-02-03 12:00:00" {
			t.Errorf("asked is %v", v)
		}
		run.Go(t)
		returned := run.Returned(t)
		if kept := returned.GetNotUndone(); len(kept) != 1 || !strings.Contains(kept[0], "the COMMIT on line 6") {
			t.Errorf("not undone: %q", kept)
		}
		if run.Rows != 1 {
			t.Errorf("the cursor handed back %d rows", run.Rows)
		}
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
		if got := scalar(t, system, "SELECT LISTAGG(note, ', ') FROM "+debugOwner+".debugged"); got != "kept" {
			t.Errorf("the table holds %q", got)
		}

		run = enginetest.StartDebug(t, owner, routineCallOf(ids[1], "é and more"), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, bodyUnit("MANY"), "text")}})
		run.Paused(t)
		if v := run.Value(t, 0, "asked"); v.GetValue().GetText() != "é and more" {
			t.Errorf("asked is %v", v)
		}
		run.Go(t)
		run.Ended(t)
		if got := run.Messages(); !slices.Equal(got, []string{"é and more"}) {
			t.Errorf("printed %q", got)
		}
	})
}

// TestDebugUnseen is a login that may read none of the server's sessions: it debugs, and is told what it cannot see.
func TestDebugUnseen(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, "DEBUG CONNECT SESSION", debugObjects...)
		prepare(t, owner, routineUnit("WORK"))
		d := debugSuite(t, owner, system)
		run := enginetest.StartDebug(t, owner, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "call")}})
		run.Paused(t)
		holds, err := run.Holds(t.Context())
		if err != nil || holds.GetUnreadable() == "" || holds.GetStatement() != "GRANT SELECT_CATALOG_ROLE TO "+quote(debugOwner) {
			t.Errorf("holds %v %v", holds, err)
		}
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	})
}

// TestDebugPrints is output longer than one piece of what the debugger hands back, and text with its marks.
func TestDebugPrints(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		owner, system := debugDB(t, s, debugRights, append(slices.Clone(debugObjects), `CREATE PROCEDURE prints IS
  n NUMBER;
BEGIN
  DBMS_OUTPUT.PUT_LINE(RPAD('é', 1000, 'é'));
  DBMS_OUTPUT.PUT_LINE('');
  DBMS_OUTPUT.PUT_LINE('>.a' || CHR(10) || 'b' || CHR(30) || 'c');
  FOR i IN 1 .. 300 LOOP DBMS_OUTPUT.PUT_LINE(i); END LOOP;
  UPDATE lines SET price = 1;
  n := 0; -- updated
  n := SQL%ROWCOUNT;
  n := n + 0; -- counted
END;`)...)
		prepare(t, owner, routineUnit("PRINTS"))
		d := debugSuite(t, owner, system)
		unit := routineUnit("PRINTS")
		run := enginetest.StartDebug(t, owner, routineCallOf("PRINTS"), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, unit, "updated"), d.At(t, unit, "counted")}})
		run.Paused(t)
		got := run.Messages()
		if len(got) != 303 || got[0] != strings.Repeat("é", 1000) || got[1] != "" || got[2] != ">.a\nb\x1ec" || got[302] != "300" {
			t.Errorf("%d lines were printed, the first %q", len(got), fmt.Sprint(got[:min(len(got), 4)]))
		}
		run.Go(t)
		run.Paused(t)
		if v := run.Value(t, 0, "n"); v.GetValue().GetText() != "2" {
			t.Errorf("reading what was printed changed SQL%%ROWCOUNT to %v", v)
		}
		run.Go(t)
		run.Returned(t)
		if _, err := run.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	})
}

// TestDebugReach is what a check says of a call whose source does not say what it writes, and of its commits.
func TestDebugReach(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		const other = "DEBUG_OTHER"
		owner, system := debugDB(t, s, debugRights, debugObjects...)
		drop := "DROP USER " + other + " CASCADE"
		enginetest.Try(t, system, drop)
		t.Cleanup(func() { enginetest.Try(t, system, drop) })
		enginetest.Exec(t, system,
			"CREATE USER "+other+" IDENTIFIED BY \""+enginetest.LoginPassword+"\" QUOTA UNLIMITED ON users",
			"CREATE TABLE "+other+".theirs (id NUMBER)",
			"CREATE PACKAGE "+other+".hidden AS one CONSTANT NUMBER := 1; PROCEDURE p; END;",
			"CREATE PACKAGE BODY "+other+".hidden AS PROCEDURE p IS BEGIN INSERT INTO theirs VALUES (1); COMMIT; END; END;",
			"GRANT EXECUTE ON "+other+".hidden TO "+debugOwner,
		)
		write := "  INSERT INTO debugged (note) VALUES ('x');\n"
		enginetest.Exec(t, owner,
			"CREATE PROCEDURE calls IS\nBEGIN\n"+write+"  debug_other.hidden.p;\nEND;",
			"CREATE PROCEDURE reads IS\n  n NUMBER;\nBEGIN\n  n := debug_other.hidden.one;\nEND;",
			"CREATE PROCEDURE defines IS\nBEGIN\n"+write+"  EXECUTE IMMEDIATE 'CREATE TABLE made (n NUMBER)';\nEND;",
			"CREATE PROCEDURE builds (what VARCHAR2) IS\nBEGIN\n"+write+"  EXECUTE IMMEDIATE what;\nEND;",
			"CREATE PROCEDURE spells IS\nBEGIN\n"+write+"  EXECUTE IMMEDIATE 'alter session set nls_date_format = ''YYYY''';\nEND;",
			"CREATE PROCEDURE gathers IS\nBEGIN\n"+write+"  DBMS_STATS.GATHER_TABLE_STATS(USER, 'LINES');\nEND;",
			"CREATE PROCEDURE narrows IS\nBEGIN\n  UPDATE (SELECT price FROM lines WHERE id = 1) SET price = 2;\nEND;",
		)
		for name, want := range map[string][2]string{
			"CALLS":   {"DEBUGGED", "what DEBUG_OTHER.HIDDEN commits, whose code this login may not read"},
			"READS":   {"", ""},
			"DEFINES": {"DEBUGGED", "what was written before the CREATE on line 4 of DEBUG_OWNER.DEFINES, which commits"},
			"BUILDS":  {"DEBUGGED", "what the SQL built on line 4 of DEBUG_OWNER.BUILDS may commit"},
			"SPELLS":  {"DEBUGGED", ""},
			"GATHERS": {"DEBUGGED", "what DBMS_STATS may commit, called on line 4 of DEBUG_OWNER.GATHERS"},
			"NARROWS": {"LINES", ""},
		} {
			got, err := owner.CheckDebug(t.Context(), routineCallOf(name))
			if err != nil {
				t.Fatal(err)
			}
			var tables []string
			for _, table := range got.GetTables() {
				tables = append(tables, table.GetName())
			}
			if strings.Join(tables, " ") != want[0] || strings.Join(got.GetNotUndone(), "; ") != want[1] {
				t.Errorf("%s writes %q, and leaves %q", name, tables, got.GetNotUndone())
			}
			if hidden := strings.Contains(got.GetMoreTables(), "DEBUG_OTHER.HIDDEN shows this login none"); hidden != (name == "CALLS") {
				t.Errorf("%s: more tables: %s", name, got.GetMoreTables())
			}
		}

		// One that commits and is stopped before its end leaves as much.
		prepare(t, owner, routineUnit("COMMITS"))
		d := debugSuite(t, owner, system)
		run := enginetest.StartDebug(t, owner, routineCallOf("COMMITS"), debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, routineUnit("COMMITS"), "commit")}})
		run.Paused(t)
		run.Step(t, dbselectv1.DebugStep_DEBUG_STEP_OVER)
		end, err := run.End(t.Context(), false)
		if err != nil || end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED || !slices.Equal(end.GetNotUndone(), []string{"what was written before the COMMIT on line 4 of DEBUG_OWNER.COMMITS"}) {
			t.Errorf("stopped past a COMMIT: %v %v", end, err)
		}
		if d.Rows(t) != 1 {
			t.Errorf("there are %d rows", d.Rows(t))
		}
	})
}
