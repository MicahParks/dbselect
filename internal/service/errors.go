package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/across"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/folder"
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
	var writes *engine.WritesNeedConfirming
	var needed *engine.ParametersNeeded
	var refused *engine.CommandsRefused
	var value *engine.ValueError
	switch {
	// It may hold the error that ended the wait, which would say that nothing came of it.
	case errors.Is(err, engine.ErrCommitUnheard):
		return connect.NewError(connect.CodeUnknown, err.Error())
	case errors.As(err, &value):
		return connect.NewError(connect.CodeInvalidArgument, value.Error())
	case errors.As(err, &cerr):
		return cerr
	case errors.As(err, &writes):
		return writesError(writes)
	case errors.As(err, &needed):
		return parametersError(needed)
	case errors.As(err, &refused):
		return connect.NewError(connect.CodeInvalidArgument, refused.Error())
	case errors.As(err, new(*across.LargeRead)), errors.As(err, new(*across.NotOpen)):
		return acrossError(err)
	case errors.Is(err, engine.ErrRelationNotFound), errors.Is(err, engine.ErrSequenceNotFound), errors.Is(err, engine.ErrRoutineNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, engine.ErrNoRowKey), errors.Is(err, engine.ErrKeyMoved), errors.Is(err, engine.ErrInsertOnly), errors.Is(err, engine.ErrCycle), errors.Is(err, engine.ErrSessionChanged),
		errors.Is(err, engine.ErrViewsChanged), errors.Is(err, engine.ErrViewNotWhole):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, engine.ErrEmptyQuery):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, session.ErrClosed):
		return errNoConnection()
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

// writesError refuses a run the customer has not agreed to, with its statements that may write and its writes with
// no WHERE for the client to show before it asks again.
func writesError(w *engine.WritesNeedConfirming) *connect.Error {
	cerr := connect.NewError(connect.CodeFailedPrecondition, w.Error())
	text := func(s sqlsplit.Statement, parameters []string, repeat int) *dbselectv1.StatementText {
		return dbselectv1.StatementText_builder{
			Offset:     proto.Uint32(uint32(s.Offset)),
			Length:     proto.Uint32(uint32(s.Length)),
			Sql:        proto.String(s.SQL),
			Parameters: parameters,
			Repeat:     proto.Uint32(uint32(repeat)),
		}.Build()
	}
	var b dbselectv1.WritesNeedConfirming_builder
	for i, s := range w.Statements {
		var parameters []string
		if i < len(w.Parameters) {
			parameters = w.Parameters[i]
		}
		var repeat int
		if i < len(w.Repeats) {
			repeat = w.Repeats[i]
		}
		b.Statements = append(b.Statements, text(s, parameters, repeat))
	}
	for _, n := range w.NoWhere {
		b.WithoutWhere = append(b.WithoutWhere, dbselectv1.WriteWithoutWhere_builder{
			Statement: text(n.Statement, n.Parameters, n.Repeat),
			Write:     n.Verb.Enum(),
			Table:     proto.String(n.Table),
			EveryRow:  proto.Bool(n.EveryRow),
		}.Build())
	}
	return withDetail(cerr, b.Build())
}

// unconfirmed refuses a write that the customer has not agreed to and that sql shows whole.
func unconfirmed(sql string) *connect.Error {
	return writesError(&engine.WritesNeedConfirming{Statements: []sqlsplit.Statement{{SQL: sql, Length: utf8.RuneCountInString(sql)}}})
}

// parametersError refuses a run whose placeholders need values, with their names for the client to ask by.
func parametersError(needed *engine.ParametersNeeded) *connect.Error {
	cerr := connect.NewError(connect.CodeFailedPrecondition, needed.Error())
	return withDetail(cerr, dbselectv1.ParametersNeeded_builder{Missing: needed.Missing, Unreadable: needed.Unreadable}.Build())
}

// changedError refuses changes to tables that are not as they were staged against, naming each.
func changedError(schema string, changed []*dbselectv1.ChangedTable) *connect.Error {
	names := make([]string, len(changed))
	for i, t := range changed {
		names[i] = schema + "." + t.GetName()
	}
	cerr := connect.NewError(connect.CodeFailedPrecondition, "changed in the database since the changes were staged, so nothing was applied: "+strings.Join(names, ", "))
	return withDetail(cerr, dbselectv1.TablesChanged_builder{Tables: changed}.Build())
}

// appliedError adds to a schema change's refusal which of the changes stay applied, where some do.
func appliedError(err error, changes []*dbselectv1.SchemaChange, stmts []engine.Statement) error {
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return err
	}
	for _, detail := range cerr.Details() {
		msg, derr := connectproto.UnmarshalErrorDetail(detail)
		if derr != nil {
			continue
		}
		if qe, ok := msg.(*dbselectv1.QueryError); ok && qe.GetApplied() > 0 {
			return withDetail(cerr, dbselectv1.ChangesApplied_builder{
				Statements: engine.Displays(stmts),
				Applied:    proto.Uint32(qe.GetApplied()),
				Changes:    engine.AppliedChanges(changes, stmts, int(qe.GetApplied())),
			}.Build())
		}
	}
	return err
}

// refusedError carries a database's own refusal to the client, which renders its code, detail, and position.
func refusedError(qe *dbselectv1.QueryError) *connect.Error {
	return withDetail(connect.NewError(connect.CodeInvalidArgument, qe.GetMessage()), qe)
}

// withDetail attaches msg to cerr, for the client to render.
func withDetail(cerr *connect.Error, msg proto.Message) *connect.Error {
	if detail, derr := connectproto.NewErrorDetail(msg); derr == nil {
		cerr = cerr.WithDetail(detail)
	}
	return cerr
}

// saveError answers a failed change to the config or the folder: the caller's own error, what the rules refuse, or a
// file that could not be read or written.
func saveError(ctx context.Context, l *slog.Logger, store *config.Store, err error) error {
	var cerr *connect.Error
	switch {
	case errors.As(err, &cerr):
		return cerr
	case errors.Is(err, chart.ErrNotFound):
		return errNoChart()
	case errors.Is(err, chart.ErrNoDashboard):
		return errNoDashboard()
	case errors.Is(err, config.ErrInvalid), errors.Is(err, folder.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, folder.ErrExists):
		return connect.NewError(connect.CodeAlreadyExists, err.Error())
	case errors.Is(err, folder.ErrChanged), errors.Is(err, chart.ErrChanged):
		return connect.NewError(connect.CodeAborted, err.Error())
	case errors.Is(err, folder.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, folder.ErrUnavailable):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	l.ErrorContext(ctx, "the config file was not saved",
		"path", store.Path(),
		"error", err,
	)
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the config file %s was not saved: %v", store.Path(), err))
}
