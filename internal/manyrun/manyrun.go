// Package manyrun runs one statement that reads on many databases, a few at a time, and says what came of each.
package manyrun

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

// MaxBytes is the most text of values one run keeps, over all its databases.
const MaxBytes = 128 << 20

// Target is one database of a run.
type Target struct {
	// Server is the server's address and the route to it, which its databases share their few places by.
	Server string
	// AsksSecret is a password that the opening asks the keyring or a command for.
	AsksSecret bool
	// Open opens the database on one connection. The run closes it.
	Open func(ctx context.Context) (engine.DB, error)
	// Describe is the driver's, for an error of Open.
	Describe func(err error) *dbselectv1.QueryError
}

// NotRun is an error of Open that never tried to reach the database.
type NotRun string

func (e NotRun) Error() string {
	return string(e)
}

// Run is one statement on many databases.
type Run struct {
	Gate *Gate
	// Engine is every database's: one of another is not run.
	Engine dbselectv1.Engine
	// SQL is one statement, its Parameters bound on every target.
	SQL        string
	Parameters []*dbselectv1.QueryParameter
	Targets    []Target
	// MaxRows and MaxBytes are what the run keeps of every result together. Shares divides them alike: the count
	// of Targets where it is less.
	MaxRows, MaxBytes, Shares int
	ConnectTimeout            time.Duration
	// Send takes one event at a time.
	Send func(*dbselectv1.RunOnManyResponse) error
}

var (
	// errCut stops a statement whose rows passed its share.
	errCut = errors.New("the target's share is full")

	errManyResultSets = errors.New("the statement returns several result sets, and one grid holds one")
)

// Do runs the statement and returns once every connection it opened is closed. A database that fails is an event;
// the error is Send's, or ctx's.
func (r *Run) Do(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var mu sync.Mutex
	send := func(target int, event *dbselectv1.RunOnManyResponse) error {
		mu.Lock()
		defer mu.Unlock()
		event.SetTarget(uint32(target))
		err := r.Send(event)
		if err != nil {
			cancel(err)
		}
		return err
	}

	var running crash.WaitGroup
	waiting := make([]int, len(r.Targets))
	for i := range waiting {
		waiting[i] = i
	}
	for len(waiting) > 0 && ctx.Err() == nil {
		left := r.Gate.next()
		var full []int
		for _, i := range waiting {
			server := r.Targets[i].Server
			if !r.Gate.enter(server) {
				full = append(full, i)
				continue
			}
			running.Go(func() {
				defer r.Gate.leave(server)
				_ = send(i, r.target(ctx, i, send))
			})
		}
		if waiting = full; len(waiting) == 0 {
			break
		}
		select {
		case <-left:
		case <-ctx.Done():
		}
	}
	for _, i := range waiting {
		_ = send(i, failed(dbselectv1.TargetFailure_TARGET_FAILURE_CANCELLED, nil))
	}
	running.Wait()
	return context.Cause(ctx)
}

// target runs the statement on one database and returns its last event, its connection closed.
func (r *Run) target(ctx context.Context, i int, send func(int, *dbselectv1.RunOnManyResponse) error) (last *dbselectv1.RunOnManyResponse) {
	var crashed error
	defer func() {
		if crashed != nil {
			last = failed(dbselectv1.TargetFailure_TARGET_FAILURE_REFUSED, message(crashed.Error()))
		}
	}()
	defer crash.Reported(&crashed)
	t := r.Targets[i]
	opening := dbselectv1.TargetOpening_builder{SecretAsked: &t.AsksSecret}.Build()
	if err := send(i, dbselectv1.RunOnManyResponse_builder{Opening: opening}.Build()); err != nil {
		return cancelled()
	}
	octx, opened := context.WithTimeout(ctx, r.ConnectTimeout)
	defer opened()
	db, err := t.Open(octx)
	if err != nil {
		return r.unopened(ctx, t, err)
	}
	defer db.Close()
	if refusal := r.refuses(db); refusal != "" {
		return failed(dbselectv1.TargetFailure_TARGET_FAILURE_NOT_RUN, message(refusal))
	}
	runs := dbselectv1.TargetRunning_builder{Database: new(db.Info().Database)}.Build()
	if err := send(i, dbselectv1.RunOnManyResponse_builder{Running: runs}.Build()); err != nil {
		return cancelled()
	}

	// stopped ends this statement alone on its server: closing the rows of some drivers reads them all.
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	shares := max(r.Shares, len(r.Targets))
	kept := share{bytes: max(1, r.MaxBytes/shares)}
	var refused *dbselectv1.QueryError
	var millis uint64
	_, readOnly := db.(engine.ReadOnlyQuerier)
	p := engine.ExecParams{
		SQL: r.SQL, MaxRows: max(1, r.MaxRows/shares), ReadOnly: readOnly, Vouched: true, Single: true,
		Parameters: r.Parameters, AskParameters: len(r.Parameters) > 0,
	}
	start := time.Now()
	err = engine.Run(sctx, db, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasColumns() && e.GetColumns().GetResult() > 0:
			stop()
			return errManyResultSets
		case e.HasColumns():
			return send(i, dbselectv1.RunOnManyResponse_builder{Columns: e.GetColumns()}.Build())
		case e.HasRows():
			rows := kept.take(e.GetRows().GetRows())
			if len(rows) > 0 {
				if err := send(i, dbselectv1.RunOnManyResponse_builder{Rows: dbselectv1.RowBatch_builder{Rows: rows}.Build()}.Build()); err != nil {
					return err
				}
			}
			if kept.full {
				stop()
				return errCut
			}
		case e.HasDone():
			kept.full = e.GetDone().GetTruncated() || e.GetDone().GetRowCountCapped()
			millis = e.GetDone().GetDurationMillis()
		case e.HasFailed():
			refused = e.GetFailed().GetError()
		}
		return nil
	})
	if errors.Is(err, errCut) {
		err, refused, millis = nil, nil, uint64(time.Since(start).Milliseconds())
	}
	switch {
	case ctx.Err() != nil:
		return cancelled()
	case err != nil:
		if refused = db.Describe(err); refused == nil {
			refused = message(err.Error())
		}
		fallthrough
	case refused != nil:
		return failed(dbselectv1.TargetFailure_TARGET_FAILURE_REFUSED, refused)
	}
	return dbselectv1.RunOnManyResponse_builder{
		Done: dbselectv1.TargetDone_builder{RowCount: &kept.rows, CutShort: &kept.full, DurationMillis: &millis}.Build(),
	}.Build()
}

// refuses is why an open database does not run the statement, empty where it does: what its connection was saved as
// may not be what answers.
func (r *Run) refuses(db engine.DB) string {
	runner, ok := db.(engine.ManyRunner)
	switch {
	case !ok || db.Info().Engine != r.Engine:
		return "It is another kind of database: a run on many is of one."
	case !runner.OnlyReads(r.SQL):
		return "This statement may write, and a run on many databases only reads."
	}
	return ""
}

func (r *Run) unopened(ctx context.Context, t Target, err error) *dbselectv1.RunOnManyResponse {
	if ctx.Err() != nil {
		return cancelled()
	}
	if notRun, ok := errors.AsType[NotRun](err); ok {
		return failed(dbselectv1.TargetFailure_TARGET_FAILURE_NOT_RUN, message(notRun.Error()))
	}
	qe := t.Describe(err)
	switch {
	case qe != nil:
	case errors.Is(err, context.DeadlineExceeded):
		qe = message("timed out connecting to the database")
	default:
		qe = message(err.Error())
	}
	return failed(dbselectv1.TargetFailure_TARGET_FAILURE_UNREACHED, qe)
}

func message(text string) *dbselectv1.QueryError {
	return dbselectv1.QueryError_builder{Message: proto.String(text)}.Build()
}

func cancelled() *dbselectv1.RunOnManyResponse {
	return failed(dbselectv1.TargetFailure_TARGET_FAILURE_CANCELLED, nil)
}

func failed(reason dbselectv1.TargetFailure, err *dbselectv1.QueryError) *dbselectv1.RunOnManyResponse {
	return dbselectv1.RunOnManyResponse_builder{
		Failed: dbselectv1.TargetFailed_builder{Reason: &reason, Error: err}.Build(),
	}.Build()
}

// share is what one database may still send of the run's bytes, and the rows it has sent.
type share struct {
	bytes int
	rows  uint64
	// full is a result of more rows than were sent.
	full bool
}

// take is the rows of a batch that fit.
func (s *share) take(rows []*dbselectv1.Row) []*dbselectv1.Row {
	for i, row := range rows {
		if s.bytes -= engine.SizeOf(row); s.bytes < 0 {
			s.full = true
			return rows[:i]
		}
		s.rows++
	}
	return rows
}
