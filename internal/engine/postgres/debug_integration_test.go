package postgres

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// debugDatabase is the debugger's own: its extension and its functions are in no other test's way.
const debugDatabase = "dbselect_debug"

// eachDebugServer runs test on each server that holds a session, with the address of a database made for it.
func eachDebugServer(t *testing.T, test func(t *testing.T, url string)) {
	eachServer(t, func(t *testing.T, address string) {
		sessionless(t, address)
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/" + debugDatabase
		if !enginetest.DebugsAgain() {
			admin := openDB(t, address)
			drop := "DROP DATABASE IF EXISTS " + debugDatabase + " WITH (FORCE)"
			enginetest.Exec(t, admin, drop, "CREATE DATABASE "+debugDatabase+" TEMPLATE template0")
			t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
		}
		test(t, u.String())
	})
}

const debugSchemaSQL = `
DROP SCHEMA IF EXISTS "dbg ext" CASCADE;
CREATE SCHEMA "dbg ext";
CREATE EXTENSION pldbgapi SCHEMA "dbg ext";
DROP SCHEMA IF EXISTS dbgtest CASCADE;
CREATE SCHEMA dbgtest;
CREATE TABLE dbgtest.orders (id serial PRIMARY KEY, item text, qty int);
CREATE TABLE dbgtest.log (id int, note text);
CREATE FUNCTION dbgtest.leaf(a int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  b int := 2;
BEGIN
  b := b + a;
  RETURN b;
END $$;
CREATE FUNCTION dbgtest.mid(a int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  m int;
BEGIN
  m := dbgtest.leaf(a);
  m := m + dbgtest.leaf(a + 1);
  RETURN m;
END $$;
CREATE FUNCTION dbgtest.top(start int, label text DEFAULT 'x') RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 1;
  words text[] := ARRAY['a', 'b'];
  nothing text;
  fixed CONSTANT int := 7;
  row dbgtest.orders;
  rec record;
BEGIN
  RAISE NOTICE 'starting %', start;
  n := dbgtest.mid(start);
  FOR i IN 1..2 LOOP
    n := n + i;
  END LOOP;
  INSERT INTO dbgtest.orders (item, qty) VALUES (label, n);
  RETURN n;
END $$;
CREATE FUNCTION dbgtest.fires() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  twice int;
BEGIN
  twice := NEW.qty * 2;
  INSERT INTO dbgtest.log VALUES (NEW.id, 'twice ' || twice);
  RETURN NEW;
END $$;
CREATE TRIGGER fires BEFORE INSERT ON dbgtest.orders FOR EACH ROW EXECUTE FUNCTION dbgtest.fires();
`

// debugged is a run as a test drives it.
type debugged struct {
	t   *testing.T
	db  *PostgreSQL
	run engine.DebugRun
	// cut is a run whose way to the server is gone for good.
	cut bool
	// version is of the source the innermost frame of the last stop is in.
	version string

	mu       sync.Mutex
	messages []string
	outputs  []string
	rows     []string
}

func debugDB(t *testing.T, url string) *PostgreSQL {
	t.Helper()
	db := openDB(t, url)
	if _, err := db.pool.Exec(t.Context(), debugSchemaSQL); err != nil {
		t.Fatal(err)
	}
	return &PostgreSQL{db}
}

func (d *PostgreSQL) debugRoutine(t *testing.T, id string) *dbselectv1.RoutineDetails {
	t.Helper()
	r, err := d.Routine(t.Context(), "dbgtest", id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func openDebug(t *testing.T, db *PostgreSQL, call engine.DebugCall) *debugged {
	t.Helper()
	return openDebugFor(t, db, call, 2*time.Minute)
}

func openDebugFor(t *testing.T, db *PostgreSQL, call engine.DebugCall, abandoned time.Duration) *debugged {
	t.Helper()
	g := &debugged{t: t, db: db}
	call.MaxRows, call.Abandoned = 100, abandoned
	call.Send = func(e *dbselectv1.RunRoutineResponse) error {
		g.mu.Lock()
		defer g.mu.Unlock()
		switch {
		case e.HasMessage():
			g.messages = append(g.messages, e.GetMessage())
		case e.HasOutputs():
			for _, o := range e.GetOutputs().GetOutputs() {
				g.outputs = append(g.outputs, o.GetName()+"="+o.GetValue().GetText())
			}
		case e.GetRun().HasRows():
			for _, row := range e.GetRun().GetRows().GetRows() {
				g.rows = append(g.rows, row.GetCells()[0].GetText())
			}
		}
		return nil
	}
	run, err := db.OpenDebug(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	g.run = run
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if left := run.Stop(ctx); left != "" && !g.cut {
			t.Errorf("left: %s", left)
		}
	})
	return g
}

func callDebug(t *testing.T, db *PostgreSQL, id string, values ...string) *debugged {
	t.Helper()
	call := engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, id)}}
	for i, v := range values {
		call.Values = append(call.Values, dbselectv1.ArgumentValue_builder{Index: proto.Uint32(uint32(i)), Value: dbselectv1.Cell_builder{Text: proto.String(v)}.Build()}.Build())
	}
	return openDebug(t, db, call)
}

// resume takes a step and says where the run is then, as "leaf:12 < mid:9", or how it ended.
func (g *debugged) resume(step dbselectv1.DebugStep) string {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(g.t.Context(), 30*time.Second)
	defer cancel()
	stop, err := g.run.Resume(ctx, step)
	if err != nil {
		return "error " + err.Error()
	}
	if frames := stop.Paused.GetFrames(); len(frames) > 0 {
		g.version = frames[0].GetVersion()
	}
	return stopped(stop)
}

func stopped(stop engine.DebugStop) string {
	stack := func(frames []*dbselectv1.DebugFrame) string {
		var out []string
		for _, f := range frames {
			name, _, _ := strings.Cut(strings.TrimPrefix(f.GetName(), "dbgtest."), "(")
			out = append(out, fmt.Sprintf("%s:%d", name, f.GetLine()))
		}
		return strings.Join(out, " < ")
	}
	switch {
	case stop.Lost:
		return fmt.Sprint("lost ", stop.Err)
	case stop.Paused != nil:
		reason := strings.ToLower(strings.TrimPrefix(stop.Paused.GetReason().String(), "DEBUG_PAUSE_REASON_"))
		return reason + " " + stack(stop.Paused.GetFrames())
	case stop.Returned != nil:
		return fmt.Sprintf("returned wrote=%t %s", stop.Returned.GetWrote(), strings.Join(stop.Returned.GetNotUndone(), "; "))
	}
	return fmt.Sprintf("failed %v in %s", stop.Err, stack(stop.Frames))
}

func (g *debugged) want(step dbselectv1.DebugStep, want string) {
	g.t.Helper()
	if got := g.resume(step); got != want {
		g.t.Fatalf("%s = %q, want %q", step, got, want)
	}
}

func (g *debugged) breakAt(places ...string) []string {
	g.t.Helper()
	var bs []*dbselectv1.DebugBreakpoint
	for i, p := range places {
		id, line, _ := strings.Cut(p, ":")
		var n uint32
		_, _ = fmt.Sscan(line, &n)
		bs = append(bs, dbselectv1.DebugBreakpoint_builder{
			Id: proto.String(fmt.Sprint("b", i)), Line: proto.Uint32(n),
			Unit: dbselectv1.DebugUnit_builder{Kind: dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(), Schema: proto.String("dbgtest"), Id: proto.String(id)}.Build(),
		}.Build())
	}
	got, err := g.run.SetBreakpoints(g.t.Context(), bs, false)
	if err != nil {
		g.t.Fatal(err)
	}
	var out []string
	for _, b := range got {
		out = append(out, fmt.Sprintf("%s %d %s", strings.ToLower(strings.TrimPrefix(b.GetState().String(), "DEBUG_BREAKPOINT_STATE_")), b.GetLine(), b.GetWhy()))
	}
	return out
}

// setTo sets a variable of the innermost frame, and returns what it then shows.
func (g *debugged) setTo(path, text string) string {
	v, err := g.run.SetVariable(g.t.Context(), 0, path, dbselectv1.Cell_builder{Text: proto.String(text)}.Build())
	if err != nil {
		return "error " + err.Error()
	}
	return v.GetPath() + "=" + v.GetValue().GetText()
}

func (g *debugged) variables(frame uint32) string {
	g.t.Helper()
	page, err := g.run.Variables(g.t.Context(), frame, "", 0, 100)
	if err != nil {
		return "error " + err.Error()
	}
	var out []string
	for _, v := range page.Variables {
		text := v.GetValue().GetText()
		if v.GetValue().GetIsNull() {
			text = "NULL"
		}
		if v.GetUnshown() != "" {
			text = "unshown"
		}
		out = append(out, v.GetPath()+"="+text)
	}
	return strings.Join(out, " ")
}

const (
	into = dbselectv1.DebugStep_DEBUG_STEP_INTO
	over = dbselectv1.DebugStep_DEBUG_STEP_OVER
	out  = dbselectv1.DebugStep_DEBUG_STEP_OUT
	goOn = dbselectv1.DebugStep_DEBUG_STEP_CONTINUE
)

func TestDebugSteps(t *testing.T) { eachDebugServer(t, testDebugSteps) }

func testDebugSteps(t *testing.T, url string) {
	db := debugDB(t, url)
	source, err := db.DebugSource(t.Context(), dbselectv1.DebugUnit_builder{Kind: dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(), Schema: proto.String("dbgtest"), Id: proto.String("top(integer, text)")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Split(source.GetSource(), "\n")
	var marked []string
	for _, line := range source.GetLines() {
		marked = append(marked, strings.TrimSpace(text[line-1]))
	}
	if got, want := strings.Join(marked, " | "), "RAISE NOTICE 'starting %', start; | n := dbgtest.mid(start); | FOR i IN 1..2 LOOP | n := n + i; | INSERT INTO dbgtest.orders (item, qty) VALUES (label, n); | RETURN n;"; got != want {
		t.Errorf("the lines a breakpoint may stand on are\n%s, want\n%s", got, want)
	}

	g := callDebug(t, db, "top(integer, text)", "5")
	g.want(into, "start top:13")
	if got, want := g.variables(0), "start@0=5 label@0=x n@3=1 words@4={a,b} nothing@5=NULL fixed@6=7 row@7=unshown rec@8=unshown i@12=NULL"; got != want {
		t.Errorf("variables = %s, want %s", got, want)
	}
	g.want(over, "step top:14")
	if want := []string{"starting 5"}; !slices.Equal(g.messages, want) {
		t.Errorf("messages = %q, want %q", g.messages, want)
	}
	g.want(into, "step mid:8 < top:14")
	g.want(into, "step leaf:8 < mid:8 < top:14")
	if got, want := g.variables(0)+" < "+g.variables(1), "a@0=5 b@3=2 < a@0=5 m@3=NULL"; got != want {
		t.Errorf("variables = %s, want %s", got, want)
	}
	if got := g.variables(2); !strings.HasPrefix(got, "start@0=5 label@0=x n@3=1") {
		t.Errorf("the outermost frame's variables = %s", got)
	}
	g.want(out, "step mid:9 < top:14")
	g.want(over, "step mid:10 < top:14")
	g.want(over, "step top:15")
	g.want(over, "step top:16")
	g.want(goOn, "returned wrote=true Numbers taken from the sequence dbgtest.orders_id_seq")
	if want := []string{"=18"}; !slices.Equal(g.outputs, want) {
		t.Errorf("outputs = %q, want %q", g.outputs, want)
	}
	if err := g.run.Finish(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}
