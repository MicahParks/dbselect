package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func (s *Service) ExecuteQuery(ctx context.Context, req *dbselectv1.ExecuteQueryRequest, stream dbselectv1connect.DbSelectServiceExecuteQueryServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	if req.GetConsoleId() == "" {
		return connect.NewError(connect.CodeInvalidArgument, "console_id must name the query tab's console")
	}
	if req.GetExplain() != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
		if _, err := has[engine.Explainer](conn.DB, "EXPLAIN as a plan"); err != nil {
			return err
		}
	}
	maxRows := int(req.GetMaxRows())
	if limit := s.store.Config().MaxQueryRows; maxRows <= 0 || maxRows > limit {
		maxRows = limit
	}
	p := engine.ExecParams{QueryID: req.GetQueryId(), SQL: req.GetSql(), MaxRows: maxRows, Explain: req.GetExplain(), Plans: true, CountAll: req.GetCountAll()}
	// A plan alone runs nothing, so it asks nothing.
	p.ConfirmWrites = conn.ConfirmWrites && !req.GetWritesConfirmed() && req.GetExplain() != dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN
	if req.HasCursor() {
		cursor := int(req.GetCursor())
		p.Cursor = &cursor
	}
	err = conn.UseConsole(ctx, req.GetConsoleId(), true, func(ctx context.Context, console engine.Console) error {
		return console.Execute(ctx, p, stream.Send)
	})
	if err != nil {
		return rpcError(conn.DB, err)
	}
	return nil
}

func (s *Service) CancelQuery(ctx context.Context, req *dbselectv1.CancelQueryRequest) (*dbselectv1.CancelQueryResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if !conn.DB.Cancel(req.GetQueryId()) {
		return nil, connect.NewError(connect.CodeNotFound, "no such query is running")
	}
	return &dbselectv1.CancelQueryResponse{}, nil
}

func (s *Service) ListConsoles(ctx context.Context, req *dbselectv1.ListConsolesRequest) (*dbselectv1.ListConsolesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	var consoles []*dbselectv1.Console
	for _, c := range conn.Consoles() {
		consoles = append(consoles, dbselectv1.Console_builder{Id: proto.String(c.ID), Transaction: c.Transaction.Enum()}.Build())
	}
	return dbselectv1.ListConsolesResponse_builder{Consoles: consoles}.Build(), nil
}

func (s *Service) CommitTransaction(ctx context.Context, req *dbselectv1.CommitTransactionRequest) (*dbselectv1.CommitTransactionResponse, error) {
	tx, err := s.endTransaction(ctx, req.GetConnectionId(), req.GetConsoleId(), false)
	if err != nil {
		return nil, err
	}
	return dbselectv1.CommitTransactionResponse_builder{Transaction: tx.Enum()}.Build(), nil
}

// RollbackTransaction succeeds on a transaction the server already rolled back.
func (s *Service) RollbackTransaction(ctx context.Context, req *dbselectv1.RollbackTransactionRequest) (*dbselectv1.RollbackTransactionResponse, error) {
	tx, err := s.endTransaction(ctx, req.GetConnectionId(), req.GetConsoleId(), true)
	if err != nil {
		return nil, err
	}
	return dbselectv1.RollbackTransactionResponse_builder{Transaction: tx.Enum()}.Build(), nil
}

func (s *Service) endTransaction(ctx context.Context, connectionID, consoleID string, rollback bool) (dbselectv1.TransactionState, error) {
	conn, err := openConn(ctx, connectionID)
	if err != nil {
		return 0, err
	}
	if _, err := has[engine.Transactional](conn.DB, "transactions"); err != nil {
		return 0, err
	}
	end := engine.Transactor.Commit
	if rollback {
		end = engine.Transactor.Rollback
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	tx := dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	err = conn.UseConsole(ctx, consoleID, false, func(ctx context.Context, console engine.Console) error {
		transactor, ok := console.(engine.Transactor)
		if !ok {
			return errUnsupported("transactions")
		}
		err := end(transactor, ctx)
		tx = transactor.Transaction()
		return err
	})
	if rollback && errors.Is(err, session.ErrTransactionEnded) {
		err = nil
	}
	if err != nil {
		return 0, rpcError(conn.DB, err)
	}
	return tx, nil
}

func (s *Service) CloseConsole(ctx context.Context, req *dbselectv1.CloseConsoleRequest) (*dbselectv1.CloseConsoleResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	conn.CloseConsole(req.GetConsoleId())
	return &dbselectv1.CloseConsoleResponse{}, nil
}
