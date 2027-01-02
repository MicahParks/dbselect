package service

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func (s *Service) AlterTable(ctx context.Context, req *dbselectv1.AlterTableRequest) (*dbselectv1.AlterTableResponse, error) {
	conn, alterer, err := openAs[engine.TableAlterer](ctx, req.GetConnectionId(), "altering a table")
	if err != nil {
		return nil, err
	}
	if err := engine.Refused(conn.DB, req.GetChanges()); err != nil {
		return nil, planError(conn.DB, err)
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	change := dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: proto.String(req.GetName()), Changes: req.GetChanges()}.Build()}.Build()
	remake, err := engine.RemakeViews(ctx, conn.DB, req.GetSchema(), []*dbselectv1.SchemaChange{change}, req.GetRemakeViews())
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	stmts, err := engine.PlanAlterAround(ctx, alterer, req.GetSchema(), req.GetName(), req.GetChanges(), remake)
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	if err := s.applyDDL(ctx, conn, remake.Around(alterer), stmts, req.GetValidateOnly()); err != nil {
		return nil, appliedError(err, []*dbselectv1.SchemaChange{change}, stmts)
	}
	return dbselectv1.AlterTableResponse_builder{Statements: engine.Displays(stmts), Warnings: engine.Warnings(stmts)}.Build(), nil
}

func (s *Service) CreateTable(ctx context.Context, req *dbselectv1.CreateTableRequest) (*dbselectv1.CreateTableResponse, error) {
	conn, creator, err := openAs[engine.TableCreator](ctx, req.GetConnectionId(), "creating a table")
	if err != nil {
		return nil, err
	}
	if req.GetName() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "a table needs a name")
	}
	traits, _ := s.drivers.TraitsOf(conn.DB.Info().Engine)
	if err := engine.CheckOptions(traits.CreateOptions, req.GetTable()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	stmts, err := creator.PlanCreate(req.GetSchema(), req.GetName(), req.GetTable())
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	if err := s.applyDDL(ctx, conn, creator, stmts, req.GetValidateOnly()); err != nil {
		return nil, err
	}
	return dbselectv1.CreateTableResponse_builder{Statements: engine.Displays(stmts)}.Build(), nil
}

func (s *Service) GetSequence(ctx context.Context, req *dbselectv1.GetSequenceRequest) (*dbselectv1.GetSequenceResponse, error) {
	conn, alterer, err := openAs[engine.SequenceAlterer](ctx, req.GetConnectionId(), "reading a sequence")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	sequence, err := alterer.Sequence(ctx, req.GetSchema(), req.GetName())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.GetSequenceResponse_builder{Sequence: sequence}.Build(), nil
}

func (s *Service) AlterSequence(ctx context.Context, req *dbselectv1.AlterSequenceRequest) (*dbselectv1.AlterSequenceResponse, error) {
	conn, alterer, err := openAs[engine.SequenceAlterer](ctx, req.GetConnectionId(), "changing a sequence")
	if err != nil {
		return nil, err
	}
	if !req.HasChange() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "nothing to change")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	stmts, err := alterer.PlanSequence(ctx, req.GetSchema(), req.GetName(), req.GetChange())
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	if err := s.applyDDL(ctx, conn, alterer, stmts, req.GetValidateOnly()); err != nil {
		return nil, err
	}
	return dbselectv1.AlterSequenceResponse_builder{Statements: engine.Displays(stmts)}.Build(), nil
}

func (s *Service) DropTable(ctx context.Context, req *dbselectv1.DropTableRequest) (*dbselectv1.DropTableResponse, error) {
	conn, dropper, err := openAs[engine.TableDropper](ctx, req.GetConnectionId(), "dropping a table")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	stmts, err := dropper.PlanDrop(req.GetSchema(), req.GetName())
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	if err := s.applyDDL(ctx, conn, dropper, stmts, false); err != nil {
		return nil, err
	}
	return dbselectv1.DropTableResponse_builder{Statements: engine.Displays(stmts)}.Build(), nil
}

func (s *Service) GenerateReadOnlyLoginScript(ctx context.Context, req *dbselectv1.GenerateReadOnlyLoginScriptRequest) (*dbselectv1.GenerateReadOnlyLoginScriptResponse, error) {
	conn, scripter, err := openAs[engine.LoginScripter](ctx, req.GetConnectionId(), "a read-only login script")
	if err != nil {
		return nil, err
	}
	login := engine.Login{Username: strings.TrimSpace(req.GetUsername()), Password: req.GetPassword()}
	switch {
	case login.Username == "":
		return nil, connect.NewError(connect.CodeInvalidArgument, "the login needs a name")
	case login.Password == "":
		return nil, connect.NewError(connect.CodeInvalidArgument, "the login needs a password")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	sql, err := scripter.ReadOnlyLoginScript(ctx, login)
	if err != nil {
		return nil, planError(conn.DB, err)
	}
	return dbselectv1.GenerateReadOnlyLoginScriptResponse_builder{Sql: proto.String(sql)}.Build(), nil
}

// applyDDL runs a schema change unless it is only to be shown. A refusal says how many statements stay applied.
func (s *Service) applyDDL(ctx context.Context, conn *session.Conn, applier engine.DDLApplier, stmts []engine.Statement, validateOnly bool) error {
	if validateOnly {
		return nil
	}
	applied, err := applier.ApplyDDL(ctx, stmts)
	if err != nil {
		applied = engine.StaysApplied(stmts, applied)
		withApplied := func(cerr *connect.Error) *connect.Error {
			return withDetail(cerr, dbselectv1.QueryError_builder{Message: proto.String(cerr.Message()), Applied: proto.Uint32(uint32(applied))}.Build())
		}
		if lost, ok := errors.AsType[*engine.RoutineLost](err); ok {
			return withApplied(connect.NewError(connect.CodeDataLoss, lost.Error()))
		}
		if left, ok := errors.AsType[*engine.LeftOut](err); ok {
			return withApplied(connect.NewError(connect.CodeDataLoss, left.Error()))
		}
		if qe := conn.DB.Describe(err); qe != nil {
			if refused, ok := errors.AsType[*engine.RoutineRefused](err); ok && refused.What != "" {
				qe.SetMessage(refused.What + ": " + qe.GetMessage())
			}
			qe.SetApplied(uint32(applied))
			return refusedError(qe)
		}
		cerr := rpcError(conn.DB, err)
		if applied > 0 {
			// A connection lost midway keeps what was applied before it too.
			return withApplied(cerr)
		}
		return cerr
	}
	s.l.InfoContext(ctx, "schema changed",
		"connection", conn.ID[:8],
		"statements", len(stmts),
	)
	return nil
}

// planError is a schema change that cannot be written as statements: the caller's mistake, unless the engine
// had to ask the database.
func planError(db engine.DB, err error) *connect.Error {
	if errors.Is(err, engine.ErrUnsupported) {
		return connect.NewError(connect.CodeUnimplemented, err.Error())
	}
	if errors.Is(err, engine.ErrRelationNotFound) || errors.Is(err, engine.ErrSequenceNotFound) || errors.Is(err, engine.ErrRoutineNotFound) || errors.Is(err, engine.ErrViewsChanged) || errors.Is(err, engine.ErrCommitUnheard) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || db.Describe(err) != nil {
		return rpcError(db, err)
	}
	return connect.NewError(connect.CodeInvalidArgument, err.Error())
}
