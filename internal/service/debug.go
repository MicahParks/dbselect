package service

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/debugger"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/session"
)

const (
	debugging = "debugging a routine"

	variablesPage     = 100
	mostVariablesPage = 1000
)

// DebugService debugs routines. A variable's value, a routine's source, and a name of either are the customer's, and
// none is logged.
type DebugService struct {
	store *config.Store
	l     *slog.Logger
}

var _ dbselectv1connect.DebugServiceHandler = (*DebugService)(nil)

func NewDebug(store *config.Store, l *slog.Logger) *DebugService {
	return &DebugService{store: store, l: l}
}

// debugger is the connection of id and its debugger.
func (s *DebugService) debugger(ctx context.Context, id string) (*session.Conn, engine.Debugger, error) {
	conn, err := openConn(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	db, err := has[engine.Debugger](conn.DB, debugging)
	if err != nil {
		return nil, nil, err
	}
	return conn, db, nil
}

// run is the run a request names, and its connection.
func (s *DebugService) run(ctx context.Context, connection, id string) (*session.Conn, *debugger.Run, error) {
	conn, _, err := s.debugger(ctx, connection)
	if err != nil {
		return nil, nil, err
	}
	run, err := conn.Debugs.Get(id)
	if err != nil {
		return nil, nil, debugError(conn.DB, err)
	}
	return conn, run, nil
}

func debugError(db engine.DB, err error) *connect.Error {
	switch {
	case errors.Is(err, engine.ErrDebugRunning), errors.Is(err, engine.ErrDebugEnded), errors.Is(err, engine.ErrDebugStep),
		errors.Is(err, debugger.ErrNotReturned), errors.Is(err, debugger.ErrTaken):
		return connect.NewError(connect.CodeFailedPrecondition, debugger.Sentence(err.Error()))
	case errors.Is(err, engine.ErrDebugPath), errors.Is(err, engine.ErrDebugValue):
		return connect.NewError(connect.CodeInvalidArgument, debugger.Sentence(err.Error()))
	}
	return rpcError(db, err)
}

// pauseLimit is how long a run of the connection's may stand paused where its request says nothing.
func pauseLimit(conn *session.Conn) time.Duration {
	if conn.ConfirmWrites {
		return debugger.ConfirmedPause
	}
	return debugger.Pause
}

func (s *DebugService) CheckDebug(ctx context.Context, req *dbselectv1.CheckDebugRequest) (*dbselectv1.CheckDebugResponse, error) {
	conn, db, err := s.debugger(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	check, err := db.CheckDebug(ctx, req.GetCall())
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	check.SetPauseLimit(durationpb.New(pauseLimit(conn)))
	check.SetMaxPauseLimit(durationpb.New(debugger.MaxPause))
	check.SetAbandonedLimit(durationpb.New(debugger.Abandoned))
	return check, nil
}

func (s *DebugService) GetDebugSource(ctx context.Context, req *dbselectv1.GetDebugSourceRequest) (*dbselectv1.GetDebugSourceResponse, error) {
	conn, db, err := s.debugger(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	source, err := db.DebugSource(ctx, req.GetUnit())
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	return dbselectv1.GetDebugSourceResponse_builder{Source: source}.Build(), nil
}

func (s *DebugService) PrepareDebug(ctx context.Context, req *dbselectv1.PrepareDebugRequest) (*dbselectv1.PrepareDebugResponse, error) {
	conn, _, err := s.debugger(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	preparer, err := has[engine.DebugPreparer](conn.DB, "changing a routine so that it can be debugged, and needs none")
	if err != nil {
		return nil, err
	}
	if conn.DB.Info().ReadOnly {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "this connection is read-only, and this changes the routine in the database")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := preparer.PlanPrepareDebug(ctx, req.GetUnits(), req.GetPutBack())
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	res := dbselectv1.PrepareDebugResponse_builder{Statements: engine.Displays(plan.Statements), Effects: plan.Effects}.Build()
	if req.GetValidateOnly() || len(plan.Statements) == 0 {
		return res, nil
	}
	if _, err := preparer.ApplyDDL(ctx, plan.Statements); err != nil {
		return nil, planError(conn.DB, err)
	}
	s.l.InfoContext(ctx, "routines prepared for debugging",
		"connection", conn.ID[:8],
		"statements", len(plan.Statements),
		"putBack", req.GetPutBack(),
	)
	return res, nil
}

// StartDebug refuses, before anything runs, a call that cannot be made, one its connection wants confirmed, and one the
// engine's check finds no way for.
func (s *DebugService) StartDebug(ctx context.Context, req *dbselectv1.StartDebugRequest, stream dbselectv1connect.DebugServiceStartDebugServerStream) error {
	conn, db, err := s.debugger(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	if req.GetDebugId() == "" {
		return connect.NewError(connect.CodeInvalidArgument, "a debugging needs an id")
	}
	pause := pauseLimit(conn)
	if req.HasPauseLimit() {
		pause = req.GetPauseLimit().AsDuration()
		if pause <= 0 || pause > debugger.MaxPause {
			return connect.NewError(connect.CodeInvalidArgument, "a routine may stand paused for "+config.Duration(debugger.MaxPause).String()+" at most")
		}
	}
	checkCtx, cancel := queryContext(ctx, s.store)
	defer cancel()
	call, name, err := s.call(checkCtx, conn, db, req.GetCall())
	if err != nil {
		return err
	}
	if conn.ConfirmWrites && !req.GetWritesConfirmed() {
		return writesError(&engine.WritesNeedConfirming{Statements: []sqlsplit.Statement{{SQL: name, Length: utf8.RuneCountInString(name)}}})
	}
	check, err := db.CheckDebug(checkCtx, req.GetCall())
	if err != nil {
		return debugError(conn.DB, err)
	}
	cancel()
	var blocks []string
	for _, p := range check.GetProblems() {
		if p.GetBlocks() {
			blocks = append(blocks, p.GetMessage())
		}
	}
	if len(blocks) > 0 {
		return connect.NewError(connect.CodeFailedPrecondition, strings.Join(blocks, "\n"))
	}
	call.NoTransaction, call.StopOnExceptions = req.GetNoTransaction(), req.GetStopOnExceptions()
	call.MaxRows = capRows(s.store, req.GetMaxRows())
	call.QueryID = req.GetDebugId()

	s.l.InfoContext(ctx, "debugging started",
		"connection", conn.ID[:8],
	)
	var end *dbselectv1.DebugEnded
	err = conn.Debugs.Run(ctx, req.GetDebugId(), db, call, debugger.Options{
		Breakpoints: req.GetBreakpoints(),
		StopAtStart: req.GetStopAtStart(),
		Pause:       pause,
		Describe:    conn.DB.Describe,
		Send: func(event *dbselectv1.StartDebugResponse) error {
			if event.HasEnded() {
				end = event.GetEnded()
			}
			return stream.Send(event)
		},
	})
	if err != nil {
		return debugError(conn.DB, err)
	}
	s.l.InfoContext(ctx, "debugging ended",
		"connection", conn.ID[:8],
		"reason", end.GetReason().String(),
		"left", end.GetLeft() != "",
	)
	return nil
}

// call is what a request debugs, with what it is called in a question about it.
func (s *DebugService) call(ctx context.Context, conn *session.Conn, db engine.Debugger, what *dbselectv1.DebugCall) (engine.DebugCall, string, error) {
	switch what.WhichWhat() {
	case dbselectv1.DebugCall_Statement_case:
		sql := what.GetStatement()
		if strings.TrimSpace(sql) == "" {
			return engine.DebugCall{}, "", connect.NewError(connect.CodeInvalidArgument, engine.ErrEmptyQuery.Error())
		}
		return engine.DebugCall{Statement: sql}, sql, nil
	case dbselectv1.DebugCall_Routine_case:
		r := what.GetRoutine()
		routine, err := db.Routine(ctx, r.GetSchema(), r.GetId())
		if err != nil {
			return engine.DebugCall{}, "", rpcError(conn.DB, err)
		}
		call := engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: routine, Values: r.GetValues()}}
		if _, err := call.Arguments(); err != nil {
			return call, "", connect.NewError(connect.CodeInvalidArgument, debugger.Sentence(err.Error()))
		}
		return call, routine.GetSchema() + "." + routine.GetName(), nil
	}
	return engine.DebugCall{}, "", connect.NewError(connect.CodeInvalidArgument, "nothing to debug was named")
}

func (s *DebugService) ResumeDebug(ctx context.Context, req *dbselectv1.ResumeDebugRequest) (*dbselectv1.ResumeDebugResponse, error) {
	conn, run, err := s.run(ctx, req.GetConnectionId(), req.GetDebugId())
	if err != nil {
		return nil, err
	}
	if req.GetStep() == dbselectv1.DebugStep_DEBUG_STEP_UNSPECIFIED {
		return nil, connect.NewError(connect.CodeInvalidArgument, "no step was named")
	}
	if err := run.Resume(req.GetStep()); err != nil {
		return nil, debugError(conn.DB, err)
	}
	return &dbselectv1.ResumeDebugResponse{}, nil
}

func (s *DebugService) SetDebugBreakpoints(ctx context.Context, req *dbselectv1.SetDebugBreakpointsRequest) (*dbselectv1.SetDebugBreakpointsResponse, error) {
	conn, run, err := s.run(ctx, req.GetConnectionId(), req.GetDebugId())
	if err != nil {
		return nil, err
	}
	breakpoints, err := run.SetBreakpoints(ctx, req.GetBreakpoints(), req.GetStopOnExceptions())
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	return dbselectv1.SetDebugBreakpointsResponse_builder{Breakpoints: breakpoints, Passes: run.Passes()}.Build(), nil
}

// use runs use on a paused run.
func (s *DebugService) use(ctx context.Context, connection, id string, use func(engine.DebugRun) error) error {
	conn, run, err := s.run(ctx, connection, id)
	if err != nil {
		return err
	}
	if err := run.Use(use); err != nil {
		return debugError(conn.DB, err)
	}
	return nil
}

func (s *DebugService) ListDebugVariables(ctx context.Context, req *dbselectv1.ListDebugVariablesRequest) (*dbselectv1.ListDebugVariablesResponse, error) {
	skip := 0
	if token := req.GetPageToken(); token != "" {
		var err error
		if skip, err = strconv.Atoi(token); err != nil || skip < 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, "the page token is not one of these variables'")
		}
	}
	limit := min(int(req.GetPageSize()), mostVariablesPage)
	if limit == 0 {
		limit = variablesPage
	}
	var page engine.DebugVariables
	err := s.use(ctx, req.GetConnectionId(), req.GetDebugId(), func(run engine.DebugRun) (err error) {
		page, err = run.Variables(ctx, req.GetFrame(), req.GetPath(), skip, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	res := dbselectv1.ListDebugVariablesResponse_builder{Variables: page.Variables, Incomplete: proto.String(page.Incomplete)}.Build()
	if page.More {
		res.SetNextPageToken(strconv.Itoa(skip + len(page.Variables)))
	}
	return res, nil
}

func (s *DebugService) GetDebugVariable(ctx context.Context, req *dbselectv1.GetDebugVariableRequest) (*dbselectv1.GetDebugVariableResponse, error) {
	var variable *dbselectv1.DebugVariable
	err := s.use(ctx, req.GetConnectionId(), req.GetDebugId(), func(run engine.DebugRun) (err error) {
		variable, err = run.Variable(ctx, req.GetFrame(), req.GetPath())
		return err
	})
	if err != nil {
		return nil, err
	}
	return dbselectv1.GetDebugVariableResponse_builder{Variable: variable}.Build(), nil
}

func (s *DebugService) SetDebugVariable(ctx context.Context, req *dbselectv1.SetDebugVariableRequest) (*dbselectv1.SetDebugVariableResponse, error) {
	if !req.HasValue() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "no value was given")
	}
	var variable *dbselectv1.DebugVariable
	err := s.use(ctx, req.GetConnectionId(), req.GetDebugId(), func(run engine.DebugRun) (err error) {
		variable, err = run.SetVariable(ctx, req.GetFrame(), req.GetPath(), req.GetValue())
		return err
	})
	if err != nil {
		return nil, err
	}
	return dbselectv1.SetDebugVariableResponse_builder{Variable: variable}.Build(), nil
}

func (s *DebugService) GetDebugHolds(ctx context.Context, req *dbselectv1.GetDebugHoldsRequest) (*dbselectv1.GetDebugHoldsResponse, error) {
	conn, run, err := s.run(ctx, req.GetConnectionId(), req.GetDebugId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	holds, err := run.Holds(ctx)
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	return holds, nil
}

func (s *DebugService) ExtendDebug(ctx context.Context, req *dbselectv1.ExtendDebugRequest) (*dbselectv1.ExtendDebugResponse, error) {
	conn, run, err := s.run(ctx, req.GetConnectionId(), req.GetDebugId())
	if err != nil {
		return nil, err
	}
	until, err := run.Extend()
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	return dbselectv1.ExtendDebugResponse_builder{EndTime: timestamppb.New(until)}.Build(), nil
}

func (s *DebugService) EndDebug(ctx context.Context, req *dbselectv1.EndDebugRequest) (*dbselectv1.EndDebugResponse, error) {
	conn, run, err := s.run(ctx, req.GetConnectionId(), req.GetDebugId())
	if err != nil {
		return nil, err
	}
	end, err := run.End(ctx, req.GetKeep())
	if err != nil {
		return nil, debugError(conn.DB, err)
	}
	return dbselectv1.EndDebugResponse_builder{Ended: end}.Build(), nil
}
