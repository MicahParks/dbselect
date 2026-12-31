package service

import (
	"context"
	"fmt"

	"connectrpc.com/connect/v2"
	"golang.org/x/sync/errgroup"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func (s *Service) CompareSchemas(ctx context.Context, req *dbselectv1.CompareSchemasRequest) (*dbselectv1.CompareSchemasResponse, error) {
	switch {
	case req.HasDbml():
		return s.compareDBML(ctx, req)
	case req.HasSnapshot():
		return s.compareSnapshot(ctx, req)
	}
	source, err := openConn(ctx, req.GetLive().GetConnectionId())
	if err != nil {
		return nil, err
	}
	target, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	if req.GetLive().GetSchema() == "" || req.GetTarget().GetSchema() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "a compare needs a schema on each side")
	}
	if from, to := source.DB.Info().Engine, target.DB.Info().Engine; from != to {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("a schema is compared with one of its own engine, and these are %s and %s", s.engineName(from), s.engineName(to)))
	}
	comparer, err := has[engine.SchemaComparer](target.DB, "comparing schemas")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	var from, to *engine.SchemaSnapshot
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		_, from, err = readSchema(gctx, source, req.GetLive().GetSchema())
		return err
	})
	g.Go(func() (err error) {
		_, to, err = readSchema(gctx, target, req.GetTarget().GetSchema())
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return dbselectv1.CompareSchemasResponse_builder{Differences: engine.Compare(from, to, comparer.Comparison())}.Build(), nil
}

func (s *Service) ApplySchemaChanges(ctx context.Context, req *dbselectv1.ApplySchemaChangesRequest) (*dbselectv1.ApplySchemaChangesResponse, error) {
	conn, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	comparer, err := has[engine.SchemaComparer](conn.DB, "comparing schemas")
	if err != nil {
		return nil, err
	}
	if req.GetTarget().GetSchema() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the changes need the schema they change")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	if req.HasStagedAgainst() {
		changed, err := engine.ChangedSince(ctx, conn.DB, req.GetTarget().GetSchema(), req.GetChanges(), req.GetStagedAgainst())
		if err != nil {
			return nil, planError(conn.DB, err)
		}
		if len(changed) > 0 {
			return nil, changedError(req.GetTarget().GetSchema(), changed)
		}
	}
	remake, err := engine.RemakeViews(ctx, conn.DB, req.GetTarget().GetSchema(), req.GetChanges(), req.GetRemakeViews())
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	stmts, err := engine.PlanSchemaAround(ctx, conn.DB, req.GetTarget().GetSchema(), req.GetChanges(), remake)
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	switch {
	case req.GetValidateOnly():
	case conn.DB.Info().ReadOnly:
		return nil, connect.NewError(connect.CodeFailedPrecondition, "this session is read-only, so nothing is applied from it")
	case conn.ConfirmWrites && !req.GetWritesConfirmed():
		return nil, writesError(engine.UnconfirmedDDL(stmts))
	}
	if err := s.applyDDL(ctx, conn, remake.Around(comparer), stmts, req.GetValidateOnly()); err != nil {
		return nil, appliedError(err, req.GetChanges(), stmts)
	}
	return dbselectv1.ApplySchemaChangesResponse_builder{Statements: engine.Displays(stmts)}.Build(), nil
}

func (s *Service) AssessSchemaChanges(ctx context.Context, req *dbselectv1.AssessSchemaChangesRequest) (*dbselectv1.AssessSchemaChangesResponse, error) {
	conn, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	if _, err := has[engine.ImpactAssessor](conn.DB, "saying what a structure change locks"); err != nil {
		return nil, err
	}
	if req.GetTarget().GetSchema() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the changes need the schema they change")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	tables, err := engine.AssessSchema(ctx, conn.DB, req.GetTarget().GetSchema(), req.GetChanges(), req.GetAsListed())
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	_, together := conn.DB.(engine.TransactionalDDL)
	return dbselectv1.AssessSchemaChangesResponse_builder{Tables: tables, OneTransaction: new(together)}.Build(), nil
}

// readSchema is a schema as the catalog lists it and all of it read, one the catalog does not list not_found.
func readSchema(ctx context.Context, conn *session.Conn, schema string) (*dbselectv1.Schema, *engine.SchemaSnapshot, error) {
	listed, snapshot, err := engine.ReadWhole(ctx, conn.DB, schema)
	if err != nil {
		return nil, nil, schemaError(conn.DB, err)
	}
	return listed, snapshot, nil
}

// engineName is an engine as a person names it.
func (s *Service) engineName(e dbselectv1.Engine) string {
	if t, ok := s.drivers.TraitsOf(e); ok {
		return t.Name
	}
	return engine.Name(e)
}
