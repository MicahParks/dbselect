package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// NotKept is the error of a statement that the driver ended before its commit was sent, so nothing it did is kept.
type NotKept struct{ Err error }

func (e NotKept) Error() string { return e.Err.Error() }
func (e NotKept) Unwrap() error { return e.Err }

// answersFor is how long a connection has to show that it outlived a statement.
const answersFor = 5 * time.Second

// errEnded is a statement that had ended as its cancel arrived, which was sent as done.
var errEnded = errors.New("the statement had ended")

// commits is what query, which runs next on conn, commits.
func (r *Runner) commits(conn *sql.Conn, query string, syntax sqlsplit.Syntax, p engine.ExecParams) engine.Commits {
	if r.kit.Commits == nil || p.ReadOnly || r.kit.ReadOnlyEach || p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
		return engine.CommitsNothing
	}
	return r.kit.Commits(conn, query, syntax)
}

// sent is the context a statement is sent with. database/sql takes the answer away from one whose context has ended, so
// that of a statement which may commit ends for its driver alone.
func (r *Runner) sent(ctx context.Context) context.Context {
	switch {
	case engine.CommitsOf(ctx) == engine.CommitsNothing:
		return ctx
	case !r.kit.HidesAnswer:
		return engine.HearOut(ctx)
	}
	// The connection is asked after, and a driver closes one whose time limit passed where it keeps one that was canceled.
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	context.AfterFunc(ctx, cancel)
	return out
}

// settled is fail for ctx's statement, which began at start: it tells an answer from a connection that gave none.
func (r *Runner) settled(ctx context.Context, conn *sql.Conn, run *engine.Running, index uint32, verb string, start time.Time, send engine.Send, fail func(error) error) func(error) error {
	switch engine.CommitsOf(ctx) {
	case engine.CommitsNothing:
		return fail
	case engine.IsCommit:
		return func(err error) error {
			if errors.Is(err, engine.ErrCommitUnheard) {
				err = engine.Unheard(ctx, err)
			}
			return fail(err)
		}
	}
	return func(err error) error {
		_, notKept := errors.AsType[NotKept](err)
		switch {
		case notKept, r.answered(err):
			return fail(err)
		case errors.Is(err, engine.ErrCommitUnheard):
			return fail(engine.Unheard(ctx, err))
		case !r.kit.HidesAnswer || !run.Cancelled(ctx) || engine.CommitsOf(ctx) != engine.CommitsItself:
			if !r.answers(ctx, conn, err) {
				err = engine.Unheard(ctx, err)
			}
			return fail(err)
		}
		// One that was stopped changed no row. Nothing is asked before it, whose own count would be read.
		asking, done := context.WithTimeout(context.WithoutCancel(ctx), answersFor)
		defer done()
		changed, asked := r.kit.Affected(asking, conn, verb)
		switch {
		case asked != nil:
			return fail(engine.Unheard(ctx, asked))
		case changed == 0:
			return fail(err)
		}
		if err := send(dbselectv1.ExecuteQueryResponse_builder{Done: doneWith(index, fmt.Sprintf("%s %d", verb, changed), changed, start)}.Build()); err != nil {
			return err
		}
		return errEnded
	}
}

// answers reports a connection that outlived its statement, which failed with err: it was answered, or never sent.
func (r *Runner) answers(ctx context.Context, conn *sql.Conn, err error) bool {
	if errors.Is(err, engine.ErrConnectionLost) {
		return false
	}
	asking, done := context.WithTimeout(context.WithoutCancel(ctx), answersFor)
	defer done()
	_, err = r.kit.Transaction(asking, conn)
	return err == nil
}

// commitTyped sends a commit the customer typed as Commit sends its own.
func (r *Runner) commitTyped(ctx context.Context, conn *sql.Conn, index uint32, query string, start time.Time, fail func(error) error, send engine.Send) error {
	err := engine.Commit(ctx, func(ctx context.Context) error {
		_, err := conn.ExecContext(ctx, query)
		return err
	}, func(err error) bool { return r.answered(err) || r.answers(ctx, conn, err) })
	if err != nil {
		return fail(err)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: doneWith(index, Verb(query), 0, start)}.Build())
}

func doneWith(index uint32, tag string, changed int64, start time.Time) *dbselectv1.StatementDone {
	return dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		CommandTag:     proto.String(tag),
		RowsAffected:   proto.Uint64(uint64(max(changed, 0))),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}.Build()
}
