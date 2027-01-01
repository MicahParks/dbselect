package server

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/debugger"
)

// debugStream is a run over the wire.
type debugStream struct {
	dbselectv1connect.DebugServiceStartDebugClientStream
}

// until is the first event of a kind, past the others.
func (s debugStream) until(t *testing.T, is func(*dbselectv1.StartDebugResponse) bool) *dbselectv1.StartDebugResponse {
	t.Helper()
	for {
		event, err := s.Receive()
		if err != nil {
			t.Fatalf("the stream ended: %v", err)
		}
		if is(event) {
			return event
		}
		if event.HasEnded() {
			t.Fatalf("the run ended: %v", event.GetEnded())
		}
	}
}

// TestDebugOracle is a run over the RPCs, and the guards the service holds before one starts.
func TestDebugOracle(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_ORACLE_URL")
	if raw == "" {
		t.Skip("set DBSELECT_TEST_ORACLE_URL to run")
	}
	const user, password = "DEBUG_RPC", "Debug-rpc-1"
	as := func(name, password string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword(name, password)
		return u.String()
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		{Name: "system", URL: as("system", "dbselect-sys")},
		{Name: "plain", URL: as(user, password)},
		{Name: "guarded", URL: as(user, password), ConfirmWrites: true},
		{Name: "locked", URL: as(user, password), ReadOnly: true},
	}
	b := start(t, cfg).browser(t)
	ctx := t.Context()
	run := func(ctx context.Context, id, sql string) events {
		t.Helper()
		got, err := b.execute(ctx, query(id, sql))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	system := b.connect(t, saved("system")).GetId()
	const drop = "DROP USER " + user + " CASCADE"
	run(ctx, system, drop)
	var opened []string
	open := func(name string) string {
		t.Helper()
		id := b.connect(t, saved(name)).GetId()
		opened = append(opened, id)
		return id
	}
	t.Cleanup(func() {
		for _, id := range opened {
			_, _ = b.db.Disconnect(context.WithoutCancel(ctx), dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(id)}.Build())
		}
		for range 20 {
			if got := run(context.WithoutCancel(ctx), system, drop); !strings.Contains(got.kinds(), "failed") {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Error("the user was not dropped")
	})
	for _, sql := range []string{
		"CREATE USER " + user + ` IDENTIFIED BY "` + password + `"`,
		"GRANT CREATE SESSION, CREATE PROCEDURE, CREATE TABLE, UNLIMITED TABLESPACE, DEBUG CONNECT SESSION, SELECT_CATALOG_ROLE, ALTER SYSTEM TO " + user,
	} {
		if got := run(ctx, system, sql); strings.Contains(got.kinds(), "failed") {
			t.Fatal(got)
		}
	}
	plain, guarded, locked := open("plain"), open("guarded"), open("locked")
	for _, sql := range []string{
		"CREATE TABLE notes (note VARCHAR2(20))",
		"CREATE PROCEDURE note_it (v IN VARCHAR2, n OUT NUMBER) IS\nBEGIN\n  INSERT INTO notes VALUES (v);\n  SELECT COUNT(*) INTO n FROM notes;\nEND;",
	} {
		if got := run(ctx, plain, sql); strings.Contains(got.kinds(), "failed") {
			t.Fatal(got)
		}
	}
	count := func(from string) string {
		t.Helper()
		got := run(ctx, system, "SELECT COUNT(*) FROM "+from)
		for _, e := range got {
			if rows := e.GetRows().GetRows(); len(rows) > 0 {
				return rows[0].GetCells()[0].GetText()
			}
		}
		t.Fatalf("counting %s gave %v", from, got)
		return ""
	}
	notes := func() string { return count(user + ".notes") }
	unit := dbselectv1.DebugUnit_builder{Kind: dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(), Schema: proto.String(user), Id: proto.String("NOTE_IT"), Part: dbselectv1.RoutinePart_ROUTINE_PART_SOURCE.Enum()}.Build()
	call := dbselectv1.DebugCall_builder{Routine: dbselectv1.DebugRoutineCall_builder{
		Schema: proto.String(user),
		Id:     proto.String("NOTE_IT"),
		Values: []*dbselectv1.ArgumentValue{dbselectv1.ArgumentValue_builder{Index: proto.Uint32(0), Value: dbselectv1.Cell_builder{Text: proto.String("a")}.Build()}.Build()},
	}.Build()}.Build()
	condition := dbselectv1.DebugCondition_builder{Path: proto.String("v"), Comparison: dbselectv1.DebugComparison_DEBUG_COMPARISON_EQUAL.Enum()}
	begin := func(ctx context.Context, id, debugID string, confirmed bool, line uint32) (debugStream, error) {
		stream, err := b.debug.StartDebug(ctx, dbselectv1.StartDebugRequest_builder{
			ConnectionId:    proto.String(id),
			DebugId:         proto.String(debugID),
			Call:            call,
			WritesConfirmed: proto.Bool(confirmed),
			Breakpoints:     []*dbselectv1.DebugBreakpoint{dbselectv1.DebugBreakpoint_builder{Id: proto.String("b"), Unit: unit, Line: proto.Uint32(line), Condition: condition.Build()}.Build()},
		}.Build())
		return debugStream{stream}, err
	}
	refused := func(id string, confirmed bool) error {
		stream, err := begin(ctx, id, "refused", confirmed, 4)
		if err == nil {
			_, err = stream.Receive()
			_ = stream.Close()
		}
		return err
	}

	check, err := b.debug.CheckDebug(ctx, dbselectv1.CheckDebugRequest_builder{ConnectionId: proto.String(guarded), Call: call}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := check.GetTables(); len(got) != 1 || got[0].GetName() != "NOTES" || check.GetPauseLimit().AsDuration() != debugger.ConfirmedPause {
		t.Errorf("the check says %v", check)
	}
	if p := check.GetProblems(); len(p) != 1 || !p[0].GetPrepare() {
		t.Fatalf("the problems are %v", p)
	}
	_, err = b.debug.PrepareDebug(ctx, dbselectv1.PrepareDebugRequest_builder{ConnectionId: proto.String(locked), Units: []*dbselectv1.DebugUnit{unit}}.Build())
	if err == nil {
		t.Error("a read-only connection compiled a routine")
	}
	plan, err := b.debug.PrepareDebug(ctx, dbselectv1.PrepareDebugRequest_builder{ConnectionId: proto.String(plain), Units: []*dbselectv1.DebugUnit{unit}, ValidateOnly: proto.Bool(true)}.Build())
	if err != nil || len(plan.GetStatements()) != 1 || len(plan.GetEffects()) == 0 {
		t.Errorf("the plan is %v: %v", plan, err)
	}
	source := func() *dbselectv1.DebugSource {
		t.Helper()
		got, err := b.debug.GetDebugSource(ctx, dbselectv1.GetDebugSourceRequest_builder{ConnectionId: proto.String(plain), Unit: unit}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return got.GetSource()
	}
	if s := source(); s.GetUndebuggable() == "" || !s.GetPreparable() {
		t.Errorf("a plan alone left %v", s)
	}
	if _, err := b.debug.PrepareDebug(ctx, dbselectv1.PrepareDebugRequest_builder{ConnectionId: proto.String(plain), Units: []*dbselectv1.DebugUnit{unit}}.Build()); err != nil {
		t.Fatal(err)
	}
	if s := source(); s.GetUndebuggable() != "" || len(s.GetLines()) == 0 {
		t.Errorf("once prepared, the source is %v", s)
	}

	if writes := writesToConfirm(t, refused(guarded, false)); len(writes) != 1 || writes[0] != user+".NOTE_IT" {
		t.Errorf("writes = %q", writes)
	}
	if err := refused(locked, true); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("a routine on a read-only connection: %v", err)
	}
	routine := call
	call = dbselectv1.DebugCall_builder{Statement: proto.String("BEGIN " + user + ".note_it('a', :1); END;")}.Build()
	wantCode(t, refused(locked, true), connect.CodeFailedPrecondition)
	call = routine

	condition.Value = proto.String("b")
	stream, err := begin(ctx, guarded, "passes", true, 4)
	if err != nil {
		t.Fatal(err)
	}
	if e := stream.until(t, func(e *dbselectv1.StartDebugResponse) bool { return e.GetRunning().GetPassed() > 0 || e.HasPaused() }); e.HasPaused() {
		t.Errorf("stopped where the condition does not hold: %v", e)
	}
	stream.until(t, (*dbselectv1.StartDebugResponse).HasReturned)
	if _, err := b.debug.EndDebug(ctx, dbselectv1.EndDebugRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("passes")}.Build()); err != nil {
		t.Error(err)
	}
	stream.until(t, (*dbselectv1.StartDebugResponse).HasEnded)

	condition.Value = proto.String("a")
	if stream, err = begin(ctx, guarded, "one", true, 4); err != nil {
		t.Fatal(err)
	}
	paused := stream.until(t, (*dbselectv1.StartDebugResponse).HasPaused).GetPaused()
	if f := paused.GetFrames(); len(f) != 1 || f[0].GetLine() != 4 || len(paused.GetUnjudged()) > 0 {
		t.Errorf("paused at %v", paused)
	}
	if left := time.Until(paused.GetEndTime().AsTime()); left > debugger.ConfirmedPause || left < debugger.ConfirmedPause/2 {
		t.Errorf("the pause ends in %s", left)
	}
	variables, err := b.debug.ListDebugVariables(ctx, dbselectv1.ListDebugVariablesRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one")}.Build())
	if err != nil || len(variables.GetVariables()) != 2 || variables.GetVariables()[0].GetValue().GetText() != "a" {
		t.Errorf("the variables are %v: %v", variables, err)
	}
	holds, err := b.debug.GetDebugHolds(ctx, dbselectv1.GetDebugHoldsRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one")}.Build())
	if err != nil || !holds.GetTransaction() {
		t.Errorf("it holds %v: %v", holds, err)
	}
	_, err = b.debug.EndDebug(ctx, dbselectv1.EndDebugRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one"), Keep: proto.Bool(true)}.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = b.debug.GetDebugVariable(ctx, dbselectv1.GetDebugVariableRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one"), Path: proto.String(":v")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if _, err := b.debug.ResumeDebug(ctx, dbselectv1.ResumeDebugRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one"), Step: dbselectv1.DebugStep_DEBUG_STEP_CONTINUE.Enum()}.Build()); err != nil {
		t.Fatal(err)
	}
	stream.until(t, (*dbselectv1.StartDebugResponse).HasReturned)
	ended, err := b.debug.EndDebug(ctx, dbselectv1.EndDebugRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one"), Keep: proto.Bool(true)}.Build())
	if err != nil || !ended.GetEnded().GetKept() {
		t.Errorf("kept: %v: %v", ended, err)
	}
	stream.until(t, (*dbselectv1.StartDebugResponse).HasEnded)
	if _, err := stream.Receive(); !errors.Is(err, io.EOF) {
		t.Errorf("after its end the stream gave %v", err)
	}
	if n := notes(); n != "1" {
		t.Errorf("%s notes are kept", n)
	}

	for name, leave := range map[string]func(id string, cancel context.CancelFunc){
		"a tab closed": func(_ string, cancel context.CancelFunc) { cancel() },
		"a disconnect": func(id string, _ context.CancelFunc) {
			if _, err := b.db.Disconnect(ctx, dbselectv1.DisconnectRequest_builder{ConnectionId: proto.String(id)}.Build()); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			streamCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			plain := open("plain")
			stream, err := begin(streamCtx, plain, "left", false, 4)
			if err != nil {
				t.Fatal(err)
			}
			stream.until(t, (*dbselectv1.StartDebugResponse).HasPaused)
			leave(plain, cancel)
			for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
				n := count("v$session WHERE username = '" + user + "' AND action LIKE 'debug%'")
				if n == "0" {
					break
				}
				if time.Since(start) > 10*time.Second {
					t.Fatalf("%s sessions are still on the server", n)
				}
			}
			if n := notes(); n != "1" {
				t.Errorf("%s notes are left", n)
			}
		})
	}
}
