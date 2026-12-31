package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	defaultJobRuns = 50
	maxJobRuns     = 1000
)

func (s *Service) ListServerJobs(ctx context.Context, req *dbselectv1.ListServerJobsRequest) (*dbselectv1.ListServerJobsResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	keeper, err := has[engine.JobKeeper](conn.DB, "the server's scheduled jobs")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	jobs, err := keeper.Jobs(ctx)
	if err != nil {
		return nil, jobError(conn.DB, err)
	}
	return dbselectv1.ListServerJobsResponse_builder{Scheduler: jobs.Scheduler, Jobs: jobs.Jobs, ReadTime: jobs.ReadTime}.Build(), nil
}

func (s *Service) ListServerJobRuns(ctx context.Context, req *dbselectv1.ListServerJobRunsRequest) (*dbselectv1.ListServerJobRunsResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	keeper, err := has[engine.JobKeeper](conn.DB, "the server's scheduled jobs")
	if err != nil {
		return nil, err
	}
	limit := int(min(req.GetPageSize(), maxJobRuns))
	if limit == 0 {
		limit = defaultJobRuns
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	runs, err := keeper.JobRuns(ctx, req.GetJob(), limit)
	if err != nil {
		return nil, jobError(conn.DB, err)
	}
	return dbselectv1.ListServerJobRunsResponse_builder{Runs: runs.Runs, More: proto.Bool(runs.More && limit < maxJobRuns), Note: proto.String(runs.Note)}.Build(), nil
}

func (s *Service) RunServerJob(ctx context.Context, req *dbselectv1.RunServerJobRequest) (*dbselectv1.RunServerJobResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	runner, err := has[engine.JobRunner](conn.DB, "running a scheduled job now")
	if err != nil {
		return nil, err
	}
	if err := mayChangeJobs(conn.DB.Info().ReadOnly, conn.ConfirmWrites, req.GetWritesConfirmed()); err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	said, err := runner.RunJob(ctx, req.GetJob())
	if err != nil {
		return nil, jobError(conn.DB, err)
	}
	return dbselectv1.RunServerJobResponse_builder{Message: proto.String(said)}.Build(), nil
}

func (s *Service) SetServerJobEnabled(ctx context.Context, req *dbselectv1.SetServerJobEnabledRequest) (*dbselectv1.SetServerJobEnabledResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	keeper, err := has[engine.JobKeeper](conn.DB, "the server's scheduled jobs")
	if err != nil {
		return nil, err
	}
	if err := mayChangeJobs(conn.DB.Info().ReadOnly, conn.ConfirmWrites, req.GetWritesConfirmed()); err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	said, err := keeper.SetJobEnabled(ctx, req.GetJob(), req.GetEnabled())
	if err != nil {
		return nil, jobError(conn.DB, err)
	}
	return dbselectv1.SetServerJobEnabledResponse_builder{Message: proto.String(said)}.Build(), nil
}

// mayChangeJobs refuses what the connection holds the window to. A read-only session does not itself stop a job from
// being started or turned off: the procedures that do it write in the scheduler's own transactions.
func mayChangeJobs(readOnly, confirmWrites, confirmed bool) error {
	switch {
	case readOnly:
		return connect.NewError(connect.CodeFailedPrecondition, "this session is read-only, so no job of the server's is run, enabled, or disabled from it")
	case confirmWrites && !confirmed:
		return connect.NewError(connect.CodeFailedPrecondition, "this connection confirms writes, and running, enabling, or disabling a job was not confirmed")
	}
	return nil
}

func jobError(db engine.DB, err error) error {
	if errors.Is(err, engine.ErrJobNotFound) {
		return connect.NewError(connect.CodeNotFound, err.Error())
	}
	return rpcError(db, err)
}
