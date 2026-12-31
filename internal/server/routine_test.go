package server

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// runRoutine runs a routine with each value given as text, and answers its outputs.
func runRoutine(ctx context.Context, b *browser, id, schema, routine string, confirmed bool, values ...string) ([]*dbselectv1.RoutineOutput, error) {
	req := dbselectv1.RunRoutineRequest_builder{
		ConnectionId:    proto.String(id),
		QueryId:         proto.String("run"),
		Schema:          proto.String(schema),
		Id:              proto.String(routine),
		WritesConfirmed: proto.Bool(confirmed),
	}.Build()
	for i, v := range values {
		req.SetValues(append(req.GetValues(), dbselectv1.ArgumentValue_builder{
			Index: proto.Uint32(uint32(i)),
			Value: dbselectv1.Cell_builder{Text: proto.String(v)}.Build(),
		}.Build()))
	}
	stream, err := b.db.RunRoutine(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var outputs []*dbselectv1.RoutineOutput
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return outputs, nil
		}
		if err != nil {
			return outputs, err
		}
		if event.HasOutputs() {
			outputs = append(outputs, event.GetOutputs().GetOutputs()...)
		}
	}
}

func TestRoutinesUnsupported(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	_, read := b.db.GetRoutine(ctx, dbselectv1.GetRoutineRequest_builder{ConnectionId: proto.String(id), Schema: proto.String("main"), Id: proto.String("f")}.Build())
	_, alter := b.db.AlterRoutine(ctx, dbselectv1.AlterRoutineRequest_builder{
		ConnectionId: proto.String(id),
		Schema:       proto.String("main"),
		Id:           proto.String("f"),
		Part:         dbselectv1.RoutinePart_ROUTINE_PART_SOURCE.Enum(),
		Source:       proto.String("SELECT 1"),
	}.Build())
	_, run := runRoutine(ctx, b, id, "main", "f", true)
	for name, err := range map[string]error{"read": read, "alter": alter, "run": run} {
		t.Run(name, func(t *testing.T) { wantCode(t, err, connect.CodeUnimplemented) })
	}
}

func TestRoutines(t *testing.T) {
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set DBSELECT_TEST_DATABASE_URL to run")
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		{Name: "plain", URL: url},
		{Name: "guarded", URL: url, ConfirmWrites: true},
		{Name: "locked", URL: url, ReadOnly: true},
	}
	b := start(t, cfg).browser(t)
	ctx := t.Context()
	plain, guarded, locked := b.connect(t, saved("plain")).GetId(), b.connect(t, saved("guarded")).GetId(), b.connect(t, saved("locked")).GetId()
	const schema, routine = "dbselect_rpc_routines", "note_it(text)"
	const drop = "DROP SCHEMA IF EXISTS " + schema + " CASCADE;\n"
	statements := func(t *testing.T, ctx context.Context, sql string) events {
		t.Helper()
		got, err := b.execute(ctx, query(plain, sql))
		if err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%s: %v: %v", sql, err, got)
		}
		return got
	}
	statements(t, ctx, drop+"CREATE SCHEMA "+schema+";\nCREATE TABLE "+schema+".notes (note text);\n"+
		"CREATE FUNCTION "+schema+".note_it(v text) RETURNS bigint LANGUAGE sql AS $$ INSERT INTO "+schema+".notes VALUES (v); SELECT count(*) FROM "+schema+".notes $$")
	t.Cleanup(func() { statements(t, context.WithoutCancel(ctx), drop) })
	notes := func(t *testing.T) string {
		t.Helper()
		return statements(t, ctx, "SELECT count(*) FROM "+schema+".notes")[2].GetRows().GetRows()[0].GetCells()[0].GetText()
	}

	t.Run("a run is asked about where writes are confirmed", func(t *testing.T) {
		_, err := runRoutine(ctx, b, guarded, schema, routine, false, "a")
		if writes := writesToConfirm(t, err); len(writes) != 1 || writes[0] != schema+".note_it" {
			t.Errorf("writes = %q", writes)
		}
		if n := notes(t); n != "0" {
			t.Errorf("a refused run wrote %s rows", n)
		}
		outputs, err := runRoutine(ctx, b, guarded, schema, routine, true, "a")
		if err != nil || len(outputs) != 1 || outputs[0].GetValue().GetText() != "1" {
			t.Errorf("a confirmed run: %v: %v", err, outputs)
		}
	})
	t.Run("a read-only connection writes nothing, confirmed or not", func(t *testing.T) {
		before := notes(t)
		outputs, err := runRoutine(ctx, b, locked, schema, routine, true, "b")
		if len(outputs) != 0 || notes(t) != before {
			t.Errorf("a read-only run: %v: %v, %s rows after %s", err, outputs, notes(t), before)
		}
	})
	t.Run("a value short is refused", func(t *testing.T) {
		_, err := runRoutine(ctx, b, plain, schema, routine, true)
		wantCode(t, err, connect.CodeInvalidArgument)
	})

	read := func(t *testing.T) string {
		t.Helper()
		got, err := b.db.GetRoutine(ctx, dbselectv1.GetRoutineRequest_builder{ConnectionId: proto.String(plain), Schema: proto.String(schema), Id: proto.String(routine)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return got.GetRoutine().GetSource()
	}
	alter := func(id, source, original string, validateOnly bool) (*dbselectv1.AlterRoutineResponse, error) {
		return b.db.AlterRoutine(ctx, dbselectv1.AlterRoutineRequest_builder{
			ConnectionId:   proto.String(id),
			Schema:         proto.String(schema),
			Id:             proto.String(routine),
			Part:           dbselectv1.RoutinePart_ROUTINE_PART_SOURCE.Enum(),
			Source:         proto.String(source),
			OriginalSource: proto.String(original),
			ValidateOnly:   proto.Bool(validateOnly),
		}.Build())
	}
	source := read(t)
	changed := strings.Replace(source, "SELECT count(*)", "SELECT 7 + count(*)", 1)
	t.Run("a source changed since it was read is not replaced unseen", func(t *testing.T) {
		if _, err := alter(plain, changed, "what it was", false); connect.CodeOf(err) != connect.CodeAborted {
			t.Errorf("err = %v, want aborted", err)
		}
		plan, err := alter(plain, changed, "what it was", true)
		if err != nil || plan.GetReplacedSource() != source || len(plan.GetWarnings()) != 1 || !strings.Contains(plan.GetWarnings()[0], "after you opened it") {
			t.Errorf("the plan over a changed source: %v: %v", err, plan)
		}
		if read(t) != source {
			t.Error("a plan or a refused save changed the routine")
		}
	})
	t.Run("a refused source is marked and changes nothing", func(t *testing.T) {
		wrong := strings.Replace(source, "AS $function$", "AS\n$function$ SELEKT;", 1)
		lineOf := strings.Index(wrong, "$function$ SELEKT")
		_, err := alter(plain, wrong, source, true)
		if qe := queryError(t, err); !strings.Contains(qe.GetMessage(), "SELEKT") || int(qe.GetPosition()) != lineOf+1 {
			t.Errorf("error = %v, want one at the start of its line, %d", qe, lineOf+1)
		}
	})
	t.Run("a read-only connection saves nothing", func(t *testing.T) {
		if _, err := alter(locked, changed, source, false); err == nil || read(t) != source {
			t.Errorf("err = %v, and the source is %q", err, read(t))
		}
	})
	t.Run("a save replaces it", func(t *testing.T) {
		saved, err := alter(plain, changed, source, false)
		if err != nil || saved.GetId() != routine || saved.GetDrops() || !strings.Contains(read(t), "7 + count(*)") {
			t.Errorf("save: %v: %v", err, saved)
		}
	})
}
