package service

import (
	"cmp"
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func (s *Service) CommitChanges(ctx context.Context, req *dbselectv1.CommitChangesRequest) (*dbselectv1.CommitChangesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	editor, err := has[engine.Editor](conn.DB, "editing rows")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	changes := engine.Changes{Deletes: req.GetDeletes(), Updates: req.GetUpdates(), Inserts: req.GetInserts()}
	if err := engine.Removes(conn.DB, changes); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if req.GetCascade() {
		if req.GetValidateOnly() {
			return nil, connect.NewError(connect.CodeInvalidArgument, "validate_only cannot be set with cascade: PreviewDelete counts what a cascade deletes")
		}
		cascader, err := has[engine.CascadeDeleter](conn.DB, "deleting dependent rows")
		if err != nil {
			return nil, err
		}
		affected, statements, dependents, err := cascader.ApplyCascade(ctx, req.GetSchema(), req.GetName(), changes)
		if err != nil {
			return nil, rpcError(conn.DB, err)
		}
		return dbselectv1.CommitChangesResponse_builder{
			Statements:   statements,
			RowsAffected: proto.Uint64(affected),
			Dependents:   dependents,
		}.Build(), nil
	}
	stmts, err := editor.Plan(ctx, req.GetSchema(), req.GetName(), changes)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	resp := dbselectv1.CommitChangesResponse_builder{Statements: engine.Displays(stmts)}.Build()
	if req.GetValidateOnly() {
		return resp, nil
	}
	if !engine.AppliesTogether(conn.DB) && len(stmts) > 1 {
		traits, _ := s.drivers.TraitsOf(conn.DB.Info().Engine)
		return nil, connect.NewError(connect.CodeInvalidArgument, cmp.Or(traits.Name, "This database")+" applies one change a request: it holds no transaction for more")
	}
	if err := editor.Apply(ctx, stmts); err != nil {
		return nil, rpcError(conn.DB, err)
	}
	resp.SetRowsAffected(uint64(len(changes.Deletes) + len(changes.Updates) + len(changes.Inserts)))
	return resp, nil
}

func (s *Service) PreviewDelete(ctx context.Context, req *dbselectv1.PreviewDeleteRequest) (*dbselectv1.PreviewDeleteResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	cascader, err := has[engine.CascadeDeleter](conn.DB, "previewing dependent rows")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	dependents, err := cascader.PreviewDelete(ctx, req.GetSchema(), req.GetName(), req.GetKeys())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	var total uint64
	for _, d := range dependents {
		total += d.GetRowCount()
	}
	return dbselectv1.PreviewDeleteResponse_builder{Dependents: dependents, TotalRows: proto.Uint64(total)}.Build(), nil
}

func (s *Service) BeginImport(ctx context.Context, req *dbselectv1.BeginImportRequest) (*dbselectv1.BeginImportResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	importer, err := has[engine.Importer](conn.DB, "importing")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	id, err := conn.BeginImport(func() (engine.Import, error) {
		return importer.BeginImport(ctx, req.GetSchema(), req.GetName(), req.GetColumns())
	})
	if err != nil {
		return nil, importError(conn.DB, err)
	}
	s.l.InfoContext(ctx, "import begun",
		"connection", conn.ID[:8],
		"columns", len(req.GetColumns()),
	)
	return dbselectv1.BeginImportResponse_builder{ImportId: proto.String(id)}.Build(), nil
}

func (s *Service) ImportRows(ctx context.Context, req *dbselectv1.ImportRowsRequest) (*dbselectv1.ImportRowsResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	rows, err := conn.ImportRows(ctx, req.GetImportId(), req.GetRows())
	if err != nil {
		return nil, importError(conn.DB, err)
	}
	return dbselectv1.ImportRowsResponse_builder{RowsInserted: proto.Uint64(rows)}.Build(), nil
}

func (s *Service) CommitImport(ctx context.Context, req *dbselectv1.CommitImportRequest) (*dbselectv1.CommitImportResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	rows, err := conn.CommitImport(ctx, req.GetImportId())
	if err != nil {
		return nil, importError(conn.DB, err)
	}
	s.l.InfoContext(ctx, "import committed",
		"connection", conn.ID[:8],
		"rows", rows,
	)
	return dbselectv1.CommitImportResponse_builder{RowsInserted: proto.Uint64(rows)}.Build(), nil
}

func (s *Service) CancelImport(ctx context.Context, req *dbselectv1.CancelImportRequest) (*dbselectv1.CancelImportResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	conn.CancelImport(req.GetImportId())
	return &dbselectv1.CancelImportResponse{}, nil
}

// importError tells the caller which row of an import the database refused, beside what rpcError tells.
func importError(db engine.DB, err error) *connect.Error {
	var refused *engine.RowError
	switch {
	case errors.Is(err, session.ErrImportOpen):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, session.ErrNoImport), errors.Is(err, engine.ErrImportEnded):
		return connect.NewError(connect.CodeNotFound, session.ErrNoImport.Error())
	case errors.Is(err, engine.ErrNoImportColumns):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.As(err, &refused):
		// A row the engine refused itself, as one without a value per column, has no QueryError of the database's: its
		// own message stands in.
		qe := db.Describe(refused.Err)
		if qe == nil {
			qe = dbselectv1.QueryError_builder{Message: proto.String(refused.Err.Error())}.Build()
		}
		qe.SetRow(refused.Row)
		return refusedError(qe)
	}
	return rpcError(db, err)
}
