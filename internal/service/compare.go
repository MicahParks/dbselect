package service

import (
	"context"
	"fmt"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func (s *Service) CompareSchemas(ctx context.Context, req *dbselectv1.CompareSchemasRequest) (*dbselectv1.CompareSchemasResponse, error) {
	switch {
	case req.HasTargetSnapshot():
		return s.compareWithSnapshot(ctx, req)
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
	g, gctx := crash.WithContext(ctx)
	g.Go(func() (err error) {
		from, err = readCompared(gctx, source, req.GetLive().GetSchema())
		return err
	})
	g.Go(func() (err error) {
		to, err = readCompared(gctx, target, req.GetTarget().GetSchema())
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return dbselectv1.CompareSchemasResponse_builder{
		Differences: engine.Compare(from, to, comparer.Comparison()),
		Uncompared:  engine.UncomparedRoutines(from, to),
	}.Build(), nil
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
	res := dbselectv1.ApplySchemaChangesResponse_builder{Statements: engine.Displays(stmts), Warnings: engine.Warnings(stmts)}.Build()
	if req.GetValidateOnly() {
		res.SetWarnings(append(res.GetWarnings(), engine.Cautions(stmts)...))
		return res, nil
	}
	if err := s.applyDDL(ctx, conn, schemaApplier{remake.Around(comparer), conn.DB}, stmts, false); err != nil {
		return nil, appliedError(err, req.GetChanges(), stmts)
	}
	uncompiled, err := engine.Uncompiled(ctx, conn.DB, req.GetTarget().GetSchema(), req.GetChanges())
	if err != nil {
		// The changes are made whatever this read says.
		s.l.WarnContext(ctx, "failed to read whether the routines compile",
			"connection", conn.ID[:8],
			"error", err,
		)
	}
	res.SetWarnings(append(res.GetWarnings(), uncompiled...))
	return res, nil
}

// schemaApplier applies the statements of a compare's plan, a routine's by its own save.
type schemaApplier struct {
	engine.DDLApplier
	db engine.DB
}

func (a schemaApplier) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	return engine.ApplySchema(ctx, a.db, a.DDLApplier, stmts)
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

// readCompared is a schema with its routines, as readSchema reads it.
func readCompared(ctx context.Context, conn *session.Conn, schema string) (*engine.SchemaSnapshot, error) {
	_, snapshot, err := engine.ReadCompared(ctx, conn.DB, schema)
	if err != nil {
		return nil, schemaError(conn.DB, err)
	}
	return snapshot, nil
}

// engineName is an engine as a person names it.
func (s *Service) engineName(e dbselectv1.Engine) string {
	if t, ok := s.drivers.TraitsOf(e); ok {
		return t.Name
	}
	return engine.Name(e)
}
