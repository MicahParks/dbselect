package service

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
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
	p := engine.ExecParams{QueryID: req.GetQueryId(), SQL: req.GetSql(), MaxRows: s.maxRows(req.GetMaxRows()), Explain: req.GetExplain(), Plans: true, CountAll: req.GetCountAll(), Commands: true, LargeReads: req.GetLargeReads()}
	if err := withParameters(&p, conn.DB, req.GetParameters(), req.GetAsWritten()); err != nil {
		return err
	}
	// A plan alone runs nothing, so it asks nothing.
	if req.GetExplain() != dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN {
		asked := engine.Asked{Writes: conn.ConfirmWrites, NoWhere: s.asksNoWhere(conn, false)}
		if req.GetWritesConfirmed() {
			p.Agreed = asked
		} else {
			p.ConfirmWrites, p.ConfirmNoWhere = asked.Writes, asked.NoWhere
		}
	}
	if req.HasCursor() {
		cursor := int(req.GetCursor())
		p.Cursor = &cursor
	}
	err = conn.UseConsole(ctx, req.GetConsoleId(), true, func(ctx context.Context, console engine.Console) error {
		err := console.Execute(ctx, p, stream.Send)
		var refused *engine.CommandsRefused
		if !errors.As(err, &refused) {
			return err
		}
		if err := engine.RefusedEvents(refused, stream.Send); err != nil {
			return err
		}
		return stream.Send(engine.Finished(time.Now(), false, 0, engine.TransactionOf(console)))
	})
	if err != nil {
		return rpcError(conn.DB, err)
	}
	return nil
}

// maxRows is how many rows of a result set a run returns: what was asked, up to the setting.
func (s *Service) maxRows(asked uint32) int { return capRows(s.store, asked) }

func capRows(store *config.Store, asked uint32) int {
	limit := store.Config().MaxQueryRows
	if n := int(asked); n > 0 && n < limit {
		return n
	}
	return limit
}

// asksNoWhere reports a run whose UPDATE or DELETE with no WHERE waits for the customer's word: every one the window
// starts while the setting is on, but on a read-only session, where the database refuses it.
func (s *Service) asksNoWhere(conn *session.Conn, confirmed bool) bool {
	return !confirmed && s.store.Config().ConfirmNoWhere && !conn.DB.Info().ReadOnly
}

// withParameters has p bind the values given for its placeholders, and refuse one without a value, on an engine that
// binds them. On any other, and for a query sent as it is written, a :name is the text's own.
func withParameters(p *engine.ExecParams, db engine.DB, parameters []*dbselectv1.QueryParameter, asWritten bool) error {
	_, binds := db.(engine.ParameterBinder)
	switch {
	case asWritten, !binds && len(parameters) == 0:
		return nil
	case !binds:
		return errUnsupported("a query's parameters")
	}
	p.Parameters, p.AskParameters = parameters, true
	return nil
}

func (s *Service) ListPlaceholders(ctx context.Context, req *dbselectv1.ListPlaceholdersRequest) (*dbselectv1.ListPlaceholdersResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	binder, err := has[engine.ParameterBinder](conn.DB, "a query's parameters")
	if err != nil {
		return nil, err
	}
	var out []*dbselectv1.Placeholder
	for _, ph := range engine.Placeholders(req.GetSql(), binder.ParameterSyntax()) {
		out = append(out, dbselectv1.Placeholder_builder{Name: proto.String(ph.Name), Misplacement: ph.Misplacement.Enum()}.Build())
	}
	return dbselectv1.ListPlaceholdersResponse_builder{Placeholders: out}.Build(), nil
}

func (s *Service) CancelQuery(ctx context.Context, req *dbselectv1.CancelQueryRequest) (*dbselectv1.CancelQueryResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if run, ok := conn.Runs.Get(req.GetQueryId()); ok {
		run.Cancel()
		return &dbselectv1.CancelQueryResponse{}, nil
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
