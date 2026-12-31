package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Service) ListDependencies(ctx context.Context, req *dbselectv1.ListDependenciesRequest) (*dbselectv1.ListDependenciesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if _, err := has[engine.DependencyReader](conn.DB, "listing dependencies"); err != nil {
		return nil, err
	}
	switch {
	case req.GetObject().GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_UNSPECIFIED || req.GetObject().GetName() == "":
		return nil, connect.NewError(connect.CodeInvalidArgument, "the list needs the object it is of")
	case req.GetDirection() == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_UNSPECIFIED:
		return nil, connect.NewError(connect.CodeInvalidArgument, "the list needs its direction")
	case req.GetColumn() != "" && req.GetDirection() == dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES:
		return nil, connect.NewError(connect.CodeInvalidArgument, "what an object uses is listed for the whole object, not for one column")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	level, err := engine.ListDependencies(ctx, conn.DB, engine.DependencyQuery{Object: req.GetObject(), Column: req.GetColumn(), Direction: req.GetDirection()})
	if errors.Is(err, engine.ErrUnsupported) {
		return nil, planError(conn.DB, err)
	}
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.ListDependenciesResponse_builder{Level: level}.Build(), nil
}

func (s *Service) AssessDependents(ctx context.Context, req *dbselectv1.AssessDependentsRequest) (*dbselectv1.AssessDependentsResponse, error) {
	conn, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	if _, err := has[engine.DependencyReader](conn.DB, "listing dependencies"); err != nil {
		return nil, err
	}
	if req.GetTarget().GetSchema() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the changes need the schema they change")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	changes, err := engine.AssessDependents(ctx, conn.DB, req.GetTarget().GetSchema(), req.GetChanges())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.AssessDependentsResponse_builder{Changes: changes}.Build(), nil
}
