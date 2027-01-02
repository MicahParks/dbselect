package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/nativetool"
	"github.com/MicahParks/dbselect/internal/session"
)

// ListDatabaseTools finds each tool: a connection's, fitted to its server, or every tool a dump or a restore runs,
// for the settings page. A tool's problem is why it cannot run, or what of it the server refuses, which a run goes
// ahead with.
func (s *Service) ListDatabaseTools(ctx context.Context, req *dbselectv1.ListDatabaseToolsRequest) (*dbselectv1.ListDatabaseToolsResponse, error) {
	locator := nativetool.System(s.store.Config().ToolPaths)
	names := nativetool.Names()
	var info engine.Info
	if req.GetConnectionId() != "" {
		conn, tools, err := openAs[engine.DumpRestorer](ctx, req.GetConnectionId(), "a dump through the database's own tool")
		if err != nil {
			return nil, err
		}
		names, info = tools.ToolNames(), conn.DB.Info()
	}
	found := make([]*dbselectv1.DatabaseTool, len(names))
	var wg crash.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			f, err := locator.Pick(ctx, name, info.Engine, info.ServerVersion)
			tool := dbselectv1.DatabaseTool_builder{
				Name:       proto.String(name),
				Path:       proto.String(f.Path),
				Version:    proto.String(f.Version),
				Overridden: proto.Bool(f.Overridden || locator.Overrides[name] != ""),
			}
			switch {
			case err != nil:
				tool.Problem = proto.String(err.Error())
			case f.Warning != "":
				tool.Problem = proto.String(f.Warning)
			}
			found[i] = tool.Build()
		})
	}
	wg.Wait()
	return dbselectv1.ListDatabaseToolsResponse_builder{Tools: found}.Build(), nil
}

func (s *Service) DumpDatabase(ctx context.Context, req *dbselectv1.DumpDatabaseRequest, stream dbselectv1connect.DbSelectServiceDumpDatabaseServerStream) error {
	return s.toolRun(ctx, req.GetConnectionId(), req.GetRunId(), func(ctx context.Context, job nativetool.Job) error {
		_, err := job.Dump(ctx, req, func(e *dbselectv1.ToolRunEvent) {
			_ = stream.Send(dbselectv1.DumpDatabaseResponse_builder{Event: e}.Build())
		})
		return err
	})
}

func (s *Service) RestoreDatabase(ctx context.Context, req *dbselectv1.RestoreDatabaseRequest, stream dbselectv1connect.DbSelectServiceRestoreDatabaseServerStream) error {
	return s.toolRun(ctx, req.GetConnectionId(), req.GetRunId(), func(ctx context.Context, job nativetool.Job) error {
		_, err := job.Restore(ctx, req, func(e *dbselectv1.ToolRunEvent) {
			_ = stream.Send(dbselectv1.RestoreDatabaseResponse_builder{Event: e}.Build())
		})
		return err
	})
}

func (s *Service) CancelToolRun(ctx context.Context, req *dbselectv1.CancelToolRunRequest) (*dbselectv1.CancelToolRunResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if !conn.CancelToolRun(req.GetRunId()) {
		return nil, connect.NewError(connect.CodeNotFound, session.ErrNoToolRun.Error())
	}
	return &dbselectv1.CancelToolRunResponse{}, nil
}

// toolRun runs a dump or a restore of the connection's database as the connection's one run, which CancelToolRun
// and the stream's end stop.
func (s *Service) toolRun(ctx context.Context, connectionID, runID string, run func(context.Context, nativetool.Job) error) error {
	if runID == "" {
		return connect.NewError(connect.CodeInvalidArgument, "run_id must name the run, which CancelToolRun stops by it")
	}
	conn, tools, err := openAs[engine.DumpRestorer](ctx, connectionID, "a dump through the database's own tool")
	if err != nil {
		return err
	}
	job, err := s.toolJob(ctx, conn, tools)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end, err := conn.BeginToolRun(runID, cancel)
	if err != nil {
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	defer end()
	return toolError(run(ctx, job))
}

// toolJob is a run of the open connection's database by its saved connection's settings, whose secret is read
// again: the session keeps none. A connection opened once has no settings to give a tool.
func (s *Service) toolJob(ctx context.Context, conn *session.Conn, tools engine.DumpRestorer) (nativetool.Job, error) {
	if conn.SavedName == "" {
		return nativetool.Job{}, connect.NewError(connect.CodeFailedPrecondition, "a connection opened once, or another database opened from one, keeps no settings to give a database's own tool: save the connection, and dump or restore from it")
	}
	cfg := s.store.Config()
	entry, ok := cfg.Connection(conn.SavedName)
	if !ok {
		return nativetool.Job{}, connect.NewError(connect.CodeFailedPrecondition, "the saved connection "+conn.SavedName+" is gone: connect again")
	}
	rctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout.Std())
	defer cancel()
	resolved, err := entry.Resolved(rctx, s.secrets)
	if err != nil {
		if _, unread := errors.AsType[*config.SecretError](err); unread {
			return nativetool.Job{}, connect.NewError(connect.CodeFailedPrecondition, err.Error())
		}
		return nativetool.Job{}, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	params := resolved.Params(cfg)
	if aimOf(params) != conn.Aim {
		return nativetool.Job{}, connect.NewError(connect.CodeFailedPrecondition, "the saved connection "+conn.SavedName+" was changed since this one was opened, and may name another database: connect again")
	}
	info := conn.DB.Info()
	params.ReadOnly = params.ReadOnly || info.ReadOnly
	traits, _ := s.drivers.TraitsOf(info.Engine)
	return nativetool.Job{
		Params:  params,
		Info:    info,
		Tools:   tools,
		Traits:  traits,
		Tunnel:  nativetool.TunnelOf(conn.DB),
		Locator: nativetool.System(cfg.ToolPaths),
		L:       s.l,
	}, nil
}

// aimOf is the sum of what says which database the parameters open, and as whom.
func aimOf(p engine.Params) [sha256.Size]byte {
	aim := struct {
		Engine              dbselectv1.Engine
		URL, Host, Database string
		Port                uint32
		Username, File      string
		Oracle              *engine.Oracle
		SSHHost, SSHUser    string
		SSHPort             uint32
		SSHJump             []string
	}{Engine: p.Engine, URL: p.URL, Host: p.Host, Database: p.Database, Port: p.Port, Username: p.Username, File: p.File, Oracle: p.Oracle}
	if p.SSH != nil {
		aim.SSHHost, aim.SSHUser, aim.SSHPort, aim.SSHJump = p.SSH.Host, p.SSH.User, p.SSH.Port, p.SSH.Jump
	}
	told, _ := json.Marshal(aim)
	return sha256.Sum256(told)
}

// toolError is a run's error for the caller. A tool that ran to an exit code other than 0 has sent its end, which
// says so: the stream ends well.
func toolError(err error) error {
	var refused *nativetool.Refused
	var missing *nativetool.Missing
	var exited *nativetool.ExitError
	switch {
	case err == nil, errors.As(err, &exited):
		return nil
	case errors.As(err, &refused), errors.As(err, &missing):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, nativetool.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, nativetool.ErrExists):
		return connect.NewError(connect.CodeAlreadyExists, err.Error())
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, "the run was cancelled")
	}
	return connect.NewError(connect.CodeUnavailable, err.Error())
}
