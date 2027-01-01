package service

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// measureFor and measureMost are how long Measure now lets the server run between its reads, unless told and at most.
	measureFor  = time.Minute
	measureMost = 10 * time.Minute
)

var errOtherEngine = errors.New("it is a connection to another kind of database")

// RunIndexReport runs past the query timeout: each of its reads has a short one of its own.
func (s *Service) RunIndexReport(ctx context.Context, req *dbselectv1.RunIndexReportRequest, stream dbselectv1connect.DbSelectServiceRunIndexReportServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	reporter, err := has[engine.IndexReporter](conn.DB, "the index report")
	if err != nil {
		return err
	}
	if len(req.GetSchemas()) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, "an index report needs a schema")
	}
	// A client that no longer reads ends the report: a step is sent from inside a read.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	step := func(step dbselectv1.IndexReportStep, replica string) {
		if stream.Send(dbselectv1.RunIndexReportResponse_builder{
			Progress: dbselectv1.IndexReportProgress_builder{Step: step.Enum(), Replica: proto.String(replica)}.Build(),
		}.Build()) != nil {
			stop()
		}
	}
	facts, err := reporter.IndexFacts(ctx, req.GetSchemas(), func(at dbselectv1.IndexReportStep) { step(at, "") })
	if err != nil {
		return rpcError(conn.DB, err)
	}
	facts.NotReplicas(req.GetNotReplicas())
	if facts.UseRead {
		for _, name := range slices.Compact(slices.Sorted(slices.Values(req.GetReplicas()))) {
			step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_REPLICA, name)
			if err := s.countReplica(ctx, conn.DB.Info().Engine, name, facts, req); err != nil {
				if ctx.Err() != nil {
					return rpcError(conn.DB, ctx.Err())
				}
				facts.MissServer(name, connectMessage(err))
			}
		}
	}
	report, err := engine.ReportIndexes(ctx, reporter, facts, req.GetSchemas())
	if err != nil {
		return rpcError(conn.DB, err)
	}
	if lister, ok := conn.DB.(engine.QueryLister); ok {
		step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES, "")
		counters, err := lister.QueryCounters(ctx, false)
		if err == nil {
			err = readTexts(ctx, lister, false, counters)
		}
		if ctx.Err() != nil {
			return rpcError(conn.DB, ctx.Err())
		}
		switch {
		case err != nil:
			report.SetGaps(append(report.GetGaps(), engine.UnreadPart(conn.DB, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES, err)))
		case len(counters.Gaps) > 0 && len(counters.Queries) == 0:
			report.SetGaps(append(report.GetGaps(), counters.Gaps...))
		default:
			report.SetGaps(append(report.GetGaps(), counters.Gaps...))
			report.SetQueries(counters.Statistics())
		}
	}
	return stream.Send(dbselectv1.RunIndexReportResponse_builder{Report: report}.Build())
}

// countReplica opens a saved connection to a replica, read-only where its engine can be, counts what reads the indexes
// there, and closes it.
func (s *Service) countReplica(ctx context.Context, kind dbselectv1.Engine, name string, facts *engine.IndexFacts, req *dbselectv1.RunIndexReportRequest) error {
	readOnly := s.drivers.Supports(kind, dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION)
	params, _, err := connectParams(ctx, s.store.Config(), s.secrets, dbselectv1.ConnectRequest_builder{SavedName: proto.String(name), ReadOnly: proto.Bool(readOnly)}.Build())
	if err != nil {
		return err
	}
	driver, ok := s.drivers.For(params.Engine)
	if !ok {
		return errOtherEngine
	}
	params.ApplicationName = "dbselect/report"
	opening, cancel := context.WithTimeout(ctx, params.ConnectTimeout)
	defer cancel()
	db, err := driver.Open(opening, params)
	if err != nil {
		return connectError(driver.Describe, err)
	}
	defer db.Close()
	if db.Info().Engine != kind {
		return errOtherEngine
	}
	reporter, err := has[engine.IndexReporter](db, "the index report")
	if err != nil {
		return err
	}
	other, err := reporter.IndexFacts(ctx, req.GetSchemas(), func(dbselectv1.IndexReportStep) {})
	if err != nil {
		return rpcError(db, err)
	}
	other.NotReplicas(req.GetNotReplicas())
	return facts.AddServer(name, other)
}

// readTexts keeps the slowest of the statements counted, with their text.
func readTexts(ctx context.Context, lister engine.QueryLister, live bool, counters *engine.QueryCounters) error {
	counters.All = 0
	for _, q := range counters.Queries {
		counters.All += q.Total
	}
	counters.Queries = counters.Slowest()
	return lister.QueryTexts(ctx, live, counters.Queries)
}

// MeasureQueries waits past the query timeout, until its interval is over or the client goes.
func (s *Service) MeasureQueries(ctx context.Context, req *dbselectv1.MeasureQueriesRequest) (*dbselectv1.MeasureQueriesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	lister, err := has[engine.QueryLister](conn.DB, "statistics of its statements")
	if err != nil {
		return nil, err
	}
	interval := measureFor
	if req.HasInterval() {
		interval = req.GetInterval().AsDuration()
	}
	if interval <= 0 || interval > measureMost {
		return nil, connect.NewError(connect.CodeInvalidArgument, "an interval is more than nothing and at most ten minutes")
	}
	read := func() (*engine.QueryCounters, error) {
		counters, err := lister.QueryCounters(ctx, true)
		if err != nil {
			return nil, rpcError(conn.DB, err)
		}
		if len(counters.Gaps) > 0 && len(counters.Queries) == 0 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, counters.Gaps[0].GetMessage())
		}
		return counters, nil
	}
	before, err := read()
	if err != nil {
		return nil, err
	}
	wait := time.NewTimer(interval)
	defer wait.Stop()
	select {
	case <-ctx.Done():
		return nil, rpcError(conn.DB, ctx.Err())
	case <-wait.C:
	}
	after, err := read()
	if err != nil {
		return nil, err
	}
	ran := before.Between(after)
	if err := readTexts(ctx, lister, true, ran); err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.MeasureQueriesResponse_builder{Queries: ran.Statistics()}.Build(), nil
}
