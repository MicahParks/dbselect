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
	"github.com/MicahParks/dbselect/internal/undo"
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
	undoable, _ := conn.DB.(engine.UndoableEditor)
	backs, err := undoneRows(conn, undoable, req)
	if err != nil {
		return nil, err
	}
	if err := engine.Removes(conn.DB, changes); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if req.GetCascade() {
		if req.GetValidateOnly() {
			return nil, connect.NewError(connect.CodeInvalidArgument, "validate_only cannot be set with cascade: PreviewDelete counts what a cascade deletes")
		}
		if len(backs) > 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, "an undo cannot delete the rows that reference another: commit the undo first")
		}
		cascader, err := has[engine.CascadeDeleter](conn.DB, "deleting dependent rows")
		if err != nil {
			return nil, err
		}
		affected, statements, dependents, err := cascader.ApplyCascade(ctx, req.GetSchema(), req.GetName(), changes)
		if err != nil {
			return nil, rpcError(conn.DB, err)
		}
		resp := dbselectv1.CommitChangesResponse_builder{
			Statements:   statements,
			RowsAffected: proto.Uint64(affected),
			Dependents:   dependents,
		}.Build()
		if undoable != nil {
			resp.SetUndo(dbselectv1.CommitUndo_builder{Why: proto.String("This commit cannot be undone: dbSelect did not read the dependent rows it deleted.")}.Build())
		}
		return resp, nil
	}
	stmts, err := editor.Plan(ctx, req.GetSchema(), req.GetName(), changes)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	var undoing []string
	if len(backs) > 0 {
		if undoing, err = undo.Displays(ctx, undoable, req.GetSchema(), req.GetName(), backs); err != nil {
			return nil, undoError(conn.DB, err)
		}
	}
	resp := dbselectv1.CommitChangesResponse_builder{Statements: append(undoing, engine.Displays(stmts)...)}.Build()
	if req.GetValidateOnly() {
		return resp, nil
	}
	if !engine.AppliesTogether(conn.DB) && len(stmts) > 1 {
		traits, _ := s.drivers.TraitsOf(conn.DB.Info().Engine)
		return nil, connect.NewError(connect.CodeInvalidArgument, cmp.Or(traits.Name, "This database")+" applies one change a request: it holds no transaction for more")
	}
	resp.SetRowsAffected(uint64(len(changes.Deletes) + len(changes.Updates) + len(changes.Inserts) + len(backs)))
	if undoable == nil {
		if err := editor.Apply(ctx, stmts); err != nil {
			return nil, rpcError(conn.DB, err)
		}
		return resp, nil
	}
	if len(stmts)+len(backs) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "nothing to change")
	}
	commit, err := undo.Apply(ctx, undoable, req.GetSchema(), req.GetName(), changes, stmts, backs)
	if err != nil {
		return nil, undoError(conn.DB, err)
	}
	used := conn.Undos.Used(backs)
	held := heldUndo(conn, commit)
	held.SetDropped(append(used, held.GetDropped()...))
	resp.SetUndo(held)
	return resp, nil
}

// undoneRows finds the rows of earlier commits that a commit puts back.
func undoneRows(conn *session.Conn, undoable engine.UndoableEditor, req *dbselectv1.CommitChangesRequest) ([]undo.Back, error) {
	backs := make([]undo.Back, len(req.GetUndoes()))
	for i, u := range req.GetUndoes() {
		commit, ok := conn.Undos.Find(u.GetUndoId())
		if !ok || undoable == nil {
			return nil, errNoUndo()
		}
		if commit.Schema != req.GetSchema() || commit.Name != req.GetName() {
			return nil, connect.NewError(connect.CodeInvalidArgument, "the commit to undo changed another table")
		}
		backs[i] = undo.Back{Commit: commit, Row: int(u.GetRow()), Columns: u.GetColumns()}
	}
	return backs, nil
}

func errNoUndo() *connect.Error {
	return connect.NewError(connect.CodeNotFound, "the old values of that commit are no longer held")
}

// heldUndo keeps what a commit changed with its connection, and tells the client what of it can be put back.
func heldUndo(conn *session.Conn, commit *undo.Commit) *dbselectv1.CommitUndo {
	out := dbselectv1.CommitUndo_builder{Why: proto.String(commit.Why), Triggers: proto.Bool(commit.Triggers)}.Build()
	var missing []*dbselectv1.LeftRow
	for _, r := range commit.Rows {
		if r.Why != "" {
			missing = append(missing, leftRow(undo.Left{Label: r.Label, Why: r.Why}))
		}
	}
	out.SetMissing(missing)
	if commit.Covered() > 0 {
		commit.ID = session.NewID()
		out.SetUndoId(commit.ID)
		out.SetDropped(conn.Undos.Hold(commit))
	}
	return out
}

func leftRow(l undo.Left) *dbselectv1.LeftRow {
	return dbselectv1.LeftRow_builder{Label: proto.String(l.Label), Why: proto.String(l.Why)}.Build()
}

// undoError tells the caller which row an undo found changed, beside what rpcError tells.
func undoError(db engine.DB, err error) *connect.Error {
	var changed *undo.ChangedError
	if errors.As(err, &changed) || errors.Is(err, undo.ErrStructure) {
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	return rpcError(db, err)
}

var stagedKinds = map[undo.Kind]dbselectv1.StagedKind{
	undo.Inserted: dbselectv1.StagedKind_STAGED_KIND_DELETE,
	undo.Updated:  dbselectv1.StagedKind_STAGED_KIND_UPDATE,
	undo.Deleted:  dbselectv1.StagedKind_STAGED_KIND_INSERT,
}

func (s *Service) StageUndo(ctx context.Context, req *dbselectv1.StageUndoRequest) (*dbselectv1.StageUndoResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	undoable, err := has[engine.UndoableEditor](conn.DB, "undoing a commit")
	if err != nil {
		return nil, err
	}
	commit, ok := conn.Undos.Find(req.GetUndoId())
	if !ok {
		return nil, errNoUndo()
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	staged, left, err := undo.Stage(ctx, undoable, commit)
	if err != nil {
		return nil, undoError(conn.DB, err)
	}
	resp := &dbselectv1.StageUndoResponse{}
	rows := make([]*dbselectv1.StagedRow, len(staged))
	for i, r := range staged {
		rows[i] = dbselectv1.StagedRow_builder{Row: proto.Uint32(uint32(r.Row)), Kind: stagedKinds[r.Kind].Enum(), Key: r.Key, Values: r.Values}.Build()
	}
	resp.SetRows(rows)
	lefts := make([]*dbselectv1.LeftRow, len(left))
	for i, l := range left {
		lefts[i] = leftRow(l)
	}
	resp.SetLeft(lefts)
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
	id, err := conn.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) {
		var table *dbselectv1.RelationDetails
		if req.GetParquet() {
			var err error
			if table, err = conn.DB.Relation(ctx, req.GetSchema(), req.GetName()); err != nil {
				return nil, nil, err
			}
		}
		imp, err := importer.BeginImport(ctx, req.GetSchema(), req.GetName(), req.GetColumns())
		return imp, table, err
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
	rows, cut, err := conn.CommitImport(ctx, req.GetImportId())
	if err != nil {
		return nil, importError(conn.DB, err)
	}
	s.l.InfoContext(ctx, "import committed",
		"connection", conn.ID[:8],
		"rows", rows,
	)
	return dbselectv1.CommitImportResponse_builder{RowsInserted: proto.Uint64(rows), Cut: cut}.Build(), nil
}

func (s *Service) CancelImport(ctx context.Context, req *dbselectv1.CancelImportRequest) (*dbselectv1.CancelImportResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	end := conn.CancelImport(req.GetImportId())
	if end.Left.Last > 0 {
		s.l.WarnContext(ctx, "an import may have left rows",
			"connection", conn.ID[:8],
			"rows", end.Left.Last-end.Left.First+1,
		)
	}
	return dbselectv1.CancelImportResponse_builder{
		RowsCommitted: proto.Uint64(end.Committed),
		FirstRowLeft:  proto.Uint64(end.Left.First),
		LastRowLeft:   proto.Uint64(end.Left.Last),
	}.Build(), nil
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
