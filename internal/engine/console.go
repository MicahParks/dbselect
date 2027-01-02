package engine

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// RowBatchSize is the most rows one event of a run carries.
const RowBatchSize = 256

// RowBatchBytes is the size of values past which an event of a run holds no more rows.
const RowBatchBytes = 1 << 20

// SizeOf is about what a row's values take in memory.
func SizeOf(row *dbselectv1.Row) int {
	n := 0
	for _, c := range row.GetCells() {
		n += len(c.GetText()) + 16
	}
	return n
}

// ErrStop ends a run's statements at one that failed, its failure already sent as the statement's event.
var ErrStop = errors.New("stop")

// Sessionless is the console of a database that keeps no session, which runs on the database's own client: nothing
// one run does reaches the next, and there is no connection to lose.
type Sessionless func(ctx context.Context, p ExecParams, send Send) error

func (s Sessionless) Execute(ctx context.Context, p ExecParams, send Send) error {
	return s(ctx, p, send)
}

func (Sessionless) Lost() bool {
	return false
}

func (Sessionless) Close() {}

// Runs are a database's console runs going on, by query ID, so its Cancel finds the one a query names. The zero
// value holds none.
type Runs[T any] struct {
	mu   sync.Mutex
	byID map[string]T
}

// Add holds run as queryID's until the returned func takes it out. An empty queryID holds nothing.
func (r *Runs[T]) Add(queryID string, run T) (remove func()) {
	if queryID == "" {
		return func() {}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[string]T)
	}
	r.byID[queryID] = run
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.byID, queryID)
	}
}

// Get is the run queryID names.
func (r *Runs[T]) Get(queryID string) (T, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.byID[queryID]
	return run, ok
}

// All are the runs going on, by query ID.
func (r *Runs[T]) All() map[string]T {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.byID)
}

// Running is a run Cancel ends: what ends its context, and whether Cancel asked, so a failure the engine's stop
// causes before the context ends reads as cancelled.
type Running struct {
	cancel    context.CancelFunc
	requested atomic.Bool
}

// NewRunning is a run that cancel ends.
func NewRunning(cancel context.CancelFunc) *Running {
	return &Running{cancel: cancel}
}

// Request marks the run as one Cancel ends.
func (r *Running) Request() {
	r.requested.Store(true)
}

// Cancel marks the run and ends its context.
func (r *Running) Cancel() {
	r.Request()
	r.cancel()
}

// Cancelled reports a run Cancel asked to end, or whose context ctx ended.
func (r *Running) Cancelled(ctx context.Context) bool {
	return r.requested.Load() || ctx.Err() != nil
}

// EachStatement sends each statement's start and runs it, in order, up to the first whose run returns ErrStop:
// stopped is that one. err is send's, or run's other than ErrStop.
func EachStatement(stmts []sqlsplit.Statement, send Send, run func(index uint32, sql string) error) (stopped bool, err error) {
	for i, stmt := range stmts {
		err := send(dbselectv1.ExecuteQueryResponse_builder{
			Started: dbselectv1.StatementStarted_builder{
				Index:  proto.Uint32(uint32(i)),
				Offset: proto.Uint32(uint32(stmt.Offset)),
				Length: proto.Uint32(uint32(stmt.Length)),
			}.Build(),
		}.Build())
		if err != nil {
			return false, err
		}
		err = run(uint32(i), stmt.SQL)
		if errors.Is(err, ErrStop) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

// Finished is a run's last event: its time since start, whether it was cancelled, its count of statements, and the
// transaction it leaves the console in.
func Finished(start time.Time, cancelled bool, statements int, tx dbselectv1.TransactionState) *dbselectv1.ExecuteQueryResponse {
	return dbselectv1.ExecuteQueryResponse_builder{
		Finished: dbselectv1.QueryDone_builder{
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
			Cancelled:      proto.Bool(cancelled),
			StatementCount: proto.Uint32(uint32(statements)),
			Transaction:    tx.Enum(),
		}.Build(),
	}.Build()
}

// Fail sends the refusal of the statement at index as its event and returns ErrStop, or send's error.
func Fail(send Send, index uint32, qe *dbselectv1.QueryError) error {
	err := send(dbselectv1.ExecuteQueryResponse_builder{
		Failed: dbselectv1.StatementFailed_builder{
			Index:   proto.Uint32(index),
			Error:   qe,
			Unheard: proto.Bool(strings.HasPrefix(qe.GetMessage(), ErrCommitUnheard.Error())),
		}.Build(),
	}.Build())
	if err != nil {
		return err
	}
	return ErrStop
}
