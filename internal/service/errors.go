package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func errNoConnection() *connect.Error {
	return connect.NewError(connect.CodeUnauthenticated, "no such database connection in this browser session")
}

func errUnsupported(what string) *connect.Error {
	return connect.NewError(connect.CodeUnimplemented, "this database engine does not support "+what)
}

// rpcError maps a query failure to an RPC error, attaching the database's own details for the client to render.
func rpcError(db engine.DB, err error) *connect.Error {
	var cerr *connect.Error
	switch {
	case errors.As(err, &cerr):
		return cerr
	case errors.Is(err, engine.ErrRelationNotFound), errors.Is(err, engine.ErrSequenceNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, engine.ErrNoRowKey), errors.Is(err, engine.ErrInsertOnly), errors.Is(err, engine.ErrCycle), errors.Is(err, engine.ErrSessionChanged):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, engine.ErrEmptyQuery):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, session.ErrConsoleBusy), errors.Is(err, session.ErrTransactionEnded), errors.Is(err, engine.ErrTransactionFailed):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, "the request timed out")
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err.Error())
	}
	if qe := db.Describe(err); qe != nil {
		return refusedError(qe)
	}
	return connect.NewError(connect.CodeUnavailable, err.Error())
}

// refusedError carries a database's own refusal to the client, which renders its code, detail, and position.
func refusedError(qe *dbselectv1.QueryError) *connect.Error {
	return withQueryError(connect.NewError(connect.CodeInvalidArgument, qe.GetMessage()), qe)
}

// withQueryError attaches the database's refusal to cerr, for the client to render.
func withQueryError(cerr *connect.Error, qe *dbselectv1.QueryError) *connect.Error {
	if detail, derr := connectproto.NewErrorDetail(qe); derr == nil {
		cerr = cerr.WithDetail(detail)
	}
	return cerr
}

// saveError answers a failed change to the config: the caller's own error, a config the rules refuse, or a
// file that could not be read or written.
func saveError(ctx context.Context, l *slog.Logger, store *config.Store, err error) error {
	var cerr *connect.Error
	switch {
	case errors.As(err, &cerr):
		return cerr
	case errors.Is(err, config.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	l.ErrorContext(ctx, "the config file was not saved",
		"path", store.Path(),
		"error", err,
	)
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the config file %s was not saved: %v", store.Path(), err))
}
