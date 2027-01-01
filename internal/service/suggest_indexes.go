package service

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
)

// mostPlanned is how many queries one request plans at most.
const mostPlanned = 100

// SuggestIndexes runs past the query timeout, as RunIndexReport does: each plan has a short one of its own.
func (s *Service) SuggestIndexes(ctx context.Context, req *dbselectv1.SuggestIndexesRequest, stream dbselectv1connect.DbSelectServiceSuggestIndexesServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	planner, err := has[engine.QueryPlanner](conn.DB, "indexes suggested from a query's plan")
	if err != nil {
		return err
	}
	var queries []engine.PlannedQuery
	for _, q := range req.GetQueries() {
		queries = append(queries, engine.PlannedQuery{QueryStatistic: q})
	}
	if sql := strings.TrimSpace(req.GetStatement()); sql != "" {
		queries = append(queries, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(sql)}.Build(), Typed: true})
	}
	if len(queries) == 0 || len(queries) > mostPlanned {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("a request plans between 1 and %d queries", mostPlanned))
	}
	// A client that no longer reads ends the planning.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	progress := func(n int) {
		if stream.Send(dbselectv1.SuggestIndexesResponse_builder{
			Progress: dbselectv1.SuggestIndexesProgress_builder{Planned: new(uint32(n)), Total: new(uint32(len(queries)))}.Build(),
		}.Build()) != nil {
			stop()
		}
	}
	progress(0)
	suggestions, err := engine.SuggestIndexes(ctx, conn.DB, planner, queries, progress)
	if err != nil {
		return rpcError(conn.DB, err)
	}
	return stream.Send(dbselectv1.SuggestIndexesResponse_builder{Suggestions: suggestions}.Build())
}
