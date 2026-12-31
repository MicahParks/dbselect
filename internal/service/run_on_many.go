package service

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/manyrun"
	"github.com/MicahParks/dbselect/internal/session"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

func (s *Service) RunOnMany(ctx context.Context, req *dbselectv1.RunOnManyRequest, stream dbselectv1connect.DbSelectServiceRunOnManyServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	runner, err := has[engine.ManyRunner](conn.DB, "a run on many databases")
	if err != nil {
		return err
	}
	switch {
	case req.GetQueryId() == "":
		return connect.NewError(connect.CodeInvalidArgument, "query_id must name the run, which CancelQuery stops by it")
	case len(req.GetTargets()) == 0:
		return connect.NewError(connect.CodeInvalidArgument, "a run on many databases needs one to run on")
	}
	stmt, err := readsOne(conn.DB, runner, req)
	if err != nil {
		return rpcError(conn.DB, err)
	}

	start := time.Now()
	cfg := s.store.Config()
	name := "dbselect/" + session.NewID()[:8]
	targets := make([]manyrun.Target, len(req.GetTargets()))
	for i, t := range req.GetTargets() {
		targets[i] = s.runTarget(cfg, conn.DB, runner, t, name)
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	running := engine.NewRunning(cancel)
	defer conn.Runs.Add(req.GetQueryId(), running)()
	if err := stream.Send(dbselectv1.RunOnManyResponse_builder{
		Started: dbselectv1.StatementStarted_builder{Offset: new(uint32(stmt.Offset)), Length: new(uint32(stmt.Length))}.Build(),
	}.Build()); err != nil {
		return err
	}
	run := &manyrun.Run{
		Gate:           &s.many,
		Engine:         conn.DB.Info().Engine,
		SQL:            stmt.SQL,
		Targets:        targets,
		MaxRows:        cfg.MaxQueryRows,
		MaxBytes:       manyrun.MaxBytes,
		Shares:         int(req.GetShares()),
		ConnectTimeout: cfg.ConnectTimeout.Std(),
		Send:           stream.Send,
	}
	if !req.GetAsWritten() {
		run.Parameters = req.GetParameters()
	}
	err = run.Do(rctx)
	s.l.InfoContext(ctx, "ran on many databases",
		"connection", conn.ID[:8],
		"targets", len(targets),
		"cancelled", running.Cancelled(rctx),
	)
	if ctx.Err() != nil {
		return connect.NewError(connect.CodeCanceled, "the run was cancelled")
	}
	if err != nil && !running.Cancelled(rctx) {
		return err
	}
	return stream.Send(dbselectv1.RunOnManyResponse_builder{
		Finished: dbselectv1.RunOnManyDone_builder{
			Cancelled:      new(running.Cancelled(rctx)),
			DurationMillis: new(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}

// readsOne is the one statement a request runs, refused before any database is reached where it may write, and then
// where a placeholder of it has no value.
func readsOne(db engine.DB, runner engine.ManyRunner, req *dbselectv1.RunOnManyRequest) (sqlsplit.Statement, error) {
	p := engine.ExecParams{SQL: req.GetSql(), Single: true}
	if req.HasCursor() {
		p.Cursor = new(int(req.GetCursor()))
	}
	stmts, err := p.Statements(runner.ParameterSyntax())
	if errors.Is(err, engine.ErrManyStatements) {
		return sqlsplit.Statement{}, connect.NewError(connect.CodeInvalidArgument, "a run on many databases takes one statement: put the cursor in one, or select one")
	}
	if err != nil {
		return sqlsplit.Statement{}, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	stmt := stmts[0]
	if !runner.OnlyReads(stmt.SQL) {
		refusal := writesError(&engine.WritesNeedConfirming{Statements: stmts})
		refused := connect.NewError(connect.CodeFailedPrecondition, "a run on many databases only reads, and this statement may write: it was sent to no database")
		for _, detail := range refusal.Details() {
			refused = refused.WithDetail(detail)
		}
		return sqlsplit.Statement{}, refused
	}
	asks := engine.ExecParams{SQL: stmt.SQL, Single: true}
	if err := withParameters(&asks, db, req.GetParameters(), req.GetAsWritten()); err != nil {
		return sqlsplit.Statement{}, err
	}
	_, err = asks.Statements(runner.ParameterSyntax())
	return stmt, err
}

// runTarget is a target as the run opens it. One it cannot open is a target still, whose Open says why.
func (s *Service) runTarget(cfg config.Config, db engine.DB, runner engine.ManyRunner, t *dbselectv1.RunTarget, name string) manyrun.Target {
	driver, _ := s.drivers.For(db.Info().Engine)
	opens := func(p engine.Params) func(ctx context.Context) (engine.DB, error) {
		p.ApplicationName, p.PoolSize, p.OneConnection = name, 1, true
		p.ConnectTimeout = cfg.ConnectTimeout.Std()
		return func(ctx context.Context) (engine.DB, error) { return driver.Open(ctx, p) }
	}
	if t.GetSavedName() == "" {
		p := runner.Reopen(t.GetDatabase())
		return manyrun.Target{Server: serverOf(driver, p), Open: opens(p), Describe: driver.Describe}
	}
	notRun := func(why string) manyrun.Target {
		return manyrun.Target{Open: func(context.Context) (engine.DB, error) { return nil, manyrun.NotRun(why) }}
	}
	entry, ok := cfg.Connection(t.GetSavedName())
	switch {
	case !ok:
		return notRun("It is no longer saved.")
	case engine.KinOf(entry.EngineOf()) != engine.KinOf(db.Info().Engine):
		return notRun("It is another kind of database: a run on many is of one.")
	case entry.ImportedFrom != "":
		return notRun("Its password was not given: connect to it once first.")
	}
	return manyrun.Target{
		Server:     serverOf(driver, entry.Params(cfg)),
		AsksSecret: entry.AsksSecret(),
		Open: func(ctx context.Context) (engine.DB, error) {
			resolved, err := entry.Resolved(ctx, s.secrets)
			if err != nil {
				return nil, manyrun.NotRun(err.Error())
			}
			p := resolved.Params(cfg)
			p.InDatabase = t.GetDatabase()
			return opens(p)(ctx)
		},
		Describe: driver.Describe,
	}
}

// serverOf names the server p reaches and its route, so the databases of one share its places however each is saved.
// One that cannot be told apart shares the places of the others that cannot.
func serverOf(driver engine.Driver, p engine.Params) string {
	address := ""
	if a, ok := driver.(engine.Addresser); ok {
		address, _ = a.Address(p)
	}
	if host, port, err := net.SplitHostPort(address); err == nil && config.IsLoopback(host) {
		address = "localhost:" + port
	}
	return strings.ToLower(address) + route(p.SSH)
}

func route(p *sshtunnel.Params) string {
	if p == nil {
		return ""
	}
	return " by " + strings.ToLower(strings.Join(append(slices.Clone(p.Jump), p.Host, strconv.Itoa(int(p.Port))), " "))
}
