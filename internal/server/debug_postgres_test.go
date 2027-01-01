package server

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/debugger"
)

// TestDebugPostgreSQL is a run over the RPCs, on a connection that confirms writes and on a read-only one, and what
// leaving it does.
func TestDebugPostgreSQL(t *testing.T) {
	address := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if address == "" {
		t.Skip("set DBSELECT_TEST_DATABASE_URL to run")
	}
	// A database of its own keeps the extension out of the other tests' way.
	own, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	own.Path = "/dbselect_rpc_debug"
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		{Name: "server", URL: address},
		{Name: "plain", URL: own.String()},
		{Name: "guarded", URL: own.String(), ConfirmWrites: true},
		{Name: "locked", URL: own.String(), ReadOnly: true},
	}
	b := start(t, cfg).browser(t)
	ctx := t.Context()
	admin := b.connect(t, saved("server")).GetId()
	statements := func(ctx context.Context, sql string) events {
		t.Helper()
		got, err := b.execute(ctx, query(admin, sql))
		if err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%s: %v: %v", sql, err, got)
		}
		return got
	}
	server := admin
	const drop = "DROP DATABASE IF EXISTS dbselect_rpc_debug WITH (FORCE)"
	statements(ctx, drop)
	statements(ctx, "CREATE DATABASE dbselect_rpc_debug TEMPLATE template0")
	t.Cleanup(func() {
		admin = server
		statements(context.WithoutCancel(ctx), drop)
	})
	admin = b.connect(t, saved("plain")).GetId()
	guarded, locked := b.connect(t, saved("guarded")).GetId(), b.connect(t, saved("locked")).GetId()
	const schema = "debugging"
	statements(ctx, "CREATE EXTENSION pldbgapi;\nCREATE SCHEMA "+schema+";\nCREATE TABLE "+schema+".notes (note text);\n"+
		"CREATE FUNCTION "+schema+".note_it(v text) RETURNS bigint LANGUAGE plpgsql AS $$\nDECLARE\n  n bigint;\nBEGIN\n  n := 1;\n  INSERT INTO "+schema+".notes VALUES (v);\n  n := n + 1;\n  RETURN n;\nEND $$")
	one := func(sql string) string {
		t.Helper()
		for _, e := range statements(ctx, sql) {
			if rows := e.GetRows().GetRows(); len(rows) > 0 {
				return rows[0].GetCells()[0].GetText()
			}
		}
		return ""
	}
	unit := dbselectv1.DebugUnit_builder{Kind: dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(), Schema: proto.String(schema), Id: proto.String("note_it(text)"), Part: dbselectv1.RoutinePart_ROUTINE_PART_SOURCE.Enum()}.Build()
	call := dbselectv1.DebugCall_builder{Routine: dbselectv1.DebugRoutineCall_builder{
		Schema: proto.String(schema),
		Id:     proto.String("note_it(text)"),
		Values: []*dbselectv1.ArgumentValue{dbselectv1.ArgumentValue_builder{Index: proto.Uint32(0), Value: dbselectv1.Cell_builder{Text: proto.String("a")}.Build()}.Build()},
	}.Build()}.Build()
	source, err := b.debug.GetDebugSource(ctx, dbselectv1.GetDebugSourceRequest_builder{ConnectionId: proto.String(admin), Unit: unit}.Build())
	if err != nil || len(source.GetSource().GetLines()) != 4 {
		t.Fatalf("the source is %v: %v", source, err)
	}
	lines := source.GetSource().GetLines()
	begin := func(ctx context.Context, id string, confirmed bool, line uint32) (debugStream, error) {
		stream, err := b.debug.StartDebug(ctx, dbselectv1.StartDebugRequest_builder{
			ConnectionId:    proto.String(id),
			DebugId:         proto.String("one"),
			Call:            call,
			WritesConfirmed: proto.Bool(confirmed),
			Breakpoints:     []*dbselectv1.DebugBreakpoint{dbselectv1.DebugBreakpoint_builder{Id: proto.String("b"), Unit: unit, Line: proto.Uint32(line)}.Build()},
		}.Build())
		return debugStream{stream}, err
	}
	resume := func(id string) {
		t.Helper()
		if _, err := b.debug.ResumeDebug(ctx, dbselectv1.ResumeDebugRequest_builder{ConnectionId: proto.String(id), DebugId: proto.String("one"), Step: dbselectv1.DebugStep_DEBUG_STEP_CONTINUE.Enum()}.Build()); err != nil {
			t.Fatal(err)
		}
	}

	check, err := b.debug.CheckDebug(ctx, dbselectv1.CheckDebugRequest_builder{ConnectionId: proto.String(guarded), Call: call}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := check.GetTables(); len(check.GetProblems()) != 0 || len(got) != 1 || got[0].GetName() != "notes" || check.GetPauseLimit().AsDuration() != debugger.ConfirmedPause {
		t.Errorf("the check says %v", check)
	}
	stream, err := begin(ctx, guarded, false, lines[2])
	if err == nil {
		_, err = stream.Receive()
		_ = stream.Close()
	}
	if writes := writesToConfirm(t, err); len(writes) != 1 || writes[0] != schema+".note_it" {
		t.Errorf("writes = %q", writes)
	}

	if stream, err = begin(ctx, guarded, true, lines[2]); err != nil {
		t.Fatal(err)
	}
	paused := stream.until(t, (*dbselectv1.StartDebugResponse).HasPaused).GetPaused()
	if f := paused.GetFrames(); len(f) != 1 || f[0].GetLine() != lines[2] {
		t.Errorf("paused at %v", paused)
	}
	variables, err := b.debug.ListDebugVariables(ctx, dbselectv1.ListDebugVariablesRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one")}.Build())
	if err != nil || len(variables.GetVariables()) != 2 || variables.GetVariables()[0].GetValue().GetText() != "a" {
		t.Errorf("the variables are %v: %v", variables, err)
	}
	set := func(text string) error {
		_, err := b.debug.SetDebugVariable(ctx, dbselectv1.SetDebugVariableRequest_builder{
			ConnectionId: proto.String(guarded), DebugId: proto.String("one"), Path: proto.String(variables.GetVariables()[1].GetPath()),
			Value: dbselectv1.Cell_builder{Text: proto.String(text)}.Build(),
		}.Build())
		return err
	}
	wantCode(t, set("n + 1"), connect.CodeInvalidArgument)
	if err := set("41"); err != nil {
		t.Error(err)
	}
	holds, err := b.debug.GetDebugHolds(ctx, dbselectv1.GetDebugHoldsRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one")}.Build())
	if err != nil || !holds.GetTransaction() || len(holds.GetLocks()) == 0 {
		t.Errorf("it holds %v: %v", holds, err)
	}
	resume(guarded)
	if got := stream.until(t, (*dbselectv1.StartDebugResponse).HasOutputs).GetOutputs().GetOutputs(); len(got) != 1 || got[0].GetValue().GetText() != "42" {
		t.Errorf("handed back %v", got)
	}
	stream.until(t, (*dbselectv1.StartDebugResponse).HasReturned)
	ended, err := b.debug.EndDebug(ctx, dbselectv1.EndDebugRequest_builder{ConnectionId: proto.String(guarded), DebugId: proto.String("one"), Keep: proto.Bool(true)}.Build())
	if err != nil || !ended.GetEnded().GetKept() {
		t.Errorf("kept: %v: %v", ended, err)
	}

	// PostgreSQL itself refuses the write on a read-only connection.
	if stream, err = begin(ctx, locked, false, lines[1]); err != nil {
		t.Fatal(err)
	}
	stream.until(t, (*dbselectv1.StartDebugResponse).HasPaused)
	resume(locked)
	for {
		event, err := stream.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if !event.HasEnded() {
			continue
		}
		if end := event.GetEnded(); end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_FAILED || !strings.Contains(end.GetError().GetMessage(), "read-only transaction") {
			t.Errorf("a write on a read-only connection ended with %v", end)
		}
		break
	}

	for name, leave := range map[string]func(string, context.CancelFunc){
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
			id := b.connect(t, saved("plain")).GetId()
			stream, err := begin(streamCtx, id, false, lines[2])
			if err != nil {
				t.Fatal(err)
			}
			stream.until(t, (*dbselectv1.StartDebugResponse).HasPaused)
			leave(id, cancel)
			for start := time.Now(); one("SELECT count(*) FROM pg_stat_activity WHERE query LIKE '%"+schema+"%note_it%' AND pid <> pg_backend_pid() AND application_name LIKE '% debug%'") != "0"; time.Sleep(100 * time.Millisecond) {
				if time.Since(start) > 10*time.Second {
					t.Fatal("its sessions are still on the server")
				}
			}
			if n := one("SELECT count(*) FROM " + schema + ".notes"); n != "1" {
				t.Errorf("%s notes are left", n)
			}
		})
	}
}
