package service

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/session"
)

func (s *Service) GetRoutine(ctx context.Context, req *dbselectv1.GetRoutineRequest) (*dbselectv1.GetRoutineResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	reader, err := has[engine.RoutineReader](conn.DB, "reading a routine")
	if err != nil {
		return nil, err
	}
	routine, err := s.routine(ctx, conn, reader, req.GetSchema(), req.GetId())
	if err != nil {
		return nil, err
	}
	return dbselectv1.GetRoutineResponse_builder{Routine: routine}.Build(), nil
}

func (s *Service) routine(ctx context.Context, conn *session.Conn, reader engine.RoutineReader, schema, id string) (*dbselectv1.RoutineDetails, error) {
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	routine, err := reader.Routine(ctx, schema, id)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return routine, nil
}

// RunRoutine asks before every run on a connection that confirms writes: nothing tells a routine that writes from
// one that does not.
func (s *Service) RunRoutine(ctx context.Context, req *dbselectv1.RunRoutineRequest, stream dbselectv1connect.DbSelectServiceRunRoutineServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	runner, err := has[engine.RoutineRunner](conn.DB, "running a routine")
	if err != nil {
		return err
	}
	routine, err := s.routine(ctx, conn, runner, req.GetSchema(), req.GetId())
	if err != nil {
		return err
	}
	call := engine.RoutineCall{QueryID: req.GetQueryId(), Routine: routine, Values: req.GetValues(), MaxRows: s.maxRows(req.GetMaxRows())}
	if _, err := call.Arguments(); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if conn.ConfirmWrites && !req.GetWritesConfirmed() {
		sql := routine.GetSchema() + "." + routine.GetName()
		return writesError(&engine.WritesNeedConfirming{Statements: []sqlsplit.Statement{{SQL: sql, Length: utf8.RuneCountInString(sql)}}})
	}
	if err := runner.RunRoutine(ctx, call, stream.Send); err != nil {
		return planError(conn.DB, err)
	}
	return nil
}

func (s *Service) AlterRoutine(ctx context.Context, req *dbselectv1.AlterRoutineRequest) (*dbselectv1.AlterRoutineResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	alterer, err := has[engine.RoutineAlterer](conn.DB, "changing a routine")
	if err != nil {
		return nil, err
	}
	routine, err := s.routine(ctx, conn, alterer, req.GetSchema(), req.GetId())
	if err != nil {
		return nil, err
	}
	if why := routine.GetUneditable(); why != "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, why)
	}
	now := engine.SourceOf(routine, req.GetPart())
	changed := now != req.GetOriginalSource()
	if changed && !req.GetValidateOnly() {
		return nil, connect.NewError(connect.CodeAborted, engine.ErrRoutineChanged.Error())
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := alterer.PlanRoutine(ctx, routine, req.GetPart(), req.GetSource())
	if err != nil {
		return nil, routineError(conn.DB, err, req.GetSource())
	}
	statements := append(engine.Displays(plan.Setup), engine.Displays(plan.Statements)...)
	res := dbselectv1.AlterRoutineResponse_builder{
		Statements:     statements,
		Warnings:       plan.Warnings,
		Id:             proto.String(plan.ID),
		ReplacedSource: proto.String(now),
		Drops:          proto.Bool(plan.Drops),
	}
	if req.GetValidateOnly() {
		if changed {
			res.Warnings = append([]string{"It was changed in the database after you opened it. Saving replaces that change."}, res.Warnings...)
		}
		return res.Build(), nil
	}
	if err := alterer.ApplyRoutine(ctx, plan); err != nil {
		return nil, routineError(conn.DB, err, req.GetSource())
	}
	s.l.InfoContext(ctx, "routine changed",
		"connection", conn.ID[:8],
		"statements", len(statements),
	)
	// The change is made whatever this read says.
	if after, err := alterer.Routine(ctx, req.GetSchema(), plan.ID); err == nil {
		res.Errors = after.GetErrors()
	}
	return res.Build(), nil
}

// routineError is a change of a routine that was refused, the refusal's place turned to a character of source.
func routineError(db engine.DB, err error, source string) *connect.Error {
	if lost, ok := errors.AsType[*engine.RoutineLost](err); ok {
		return connect.NewError(connect.CodeDataLoss, lost.Error())
	}
	refused, ok := errors.AsType[*engine.RoutineRefused](err)
	if !ok {
		return planError(db, err)
	}
	qe := db.Describe(refused.Err)
	if qe == nil {
		return planError(db, err)
	}
	if refused.What != "" {
		qe.SetMessage(refused.What + ": " + qe.GetMessage())
	}
	qe.ClearPosition()
	if refused.Line > 0 {
		qe.SetPosition(lineStart(source, refused.Line))
	}
	return refusedError(qe)
}

// lineStart is the first character of a line of text, both counted from 1, or of its last line.
func lineStart(text string, line int) uint32 {
	at := 1
	lines := strings.SplitAfter(text, "\n")
	for _, before := range lines[:min(line, len(lines))-1] {
		at += utf8.RuneCountInString(before)
	}
	return uint32(at)
}
