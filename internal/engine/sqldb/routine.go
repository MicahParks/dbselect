package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// RoutineRun is a routine's call going on, on a connection of its own.
type RoutineRun struct {
	Conn *sql.Conn
	Send engine.SendRoutine

	r       *Runner
	maxRows int
	sets    uint32
	// ended is the last result set sent, which the next one's start or the run's end ends.
	ended *resultCount
}

// RunRoutine opens a connection for c, and sends the events of call around those call sends: what it returns is the
// call's command tag, or the database's refusal. A read-only connection's call runs in Kit.ReadOnly's bracket. call
// commits, where the driver would not.
func (r *Runner) RunRoutine(ctx context.Context, c engine.RoutineCall, readOnly bool, send engine.SendRoutine, call func(ctx context.Context, run *RoutineRun) (tag string, err error)) error {
	if readOnly && r.kit.ReadOnly == nil {
		return fmt.Errorf("%w a read-only call", engine.ErrUnsupported)
	}
	held, err := r.HoldRoutine(ctx)
	if err != nil {
		return err
	}
	defer held.Close()
	held.settles = true
	return held.Run(ctx, c, readOnly, send, call)
}

// HeldRoutine is a connection of its own for one routine's call, which stays open after it with its transaction.
type HeldRoutine struct {
	r      *Runner
	opened *console
	// settles is a call whose connection is asked whether it outlived it. A debugger's may still be held.
	settles bool
}

// HoldRoutine opens a connection as a console's. Close rolls back what its call left open.
func (r *Runner) HoldRoutine(ctx context.Context) (*HeldRoutine, error) {
	opened, err := r.dial(ctx, r.kit.OpenConsole)
	if err != nil {
		return nil, err
	}
	return &HeldRoutine{r: r, opened: opened}, nil
}

// Commit commits what the call left, where the driver would not.
func (r *RoutineRun) Commit(ctx context.Context) error {
	return r.r.sendCommit(ctx, func(ctx context.Context) error {
		_, err := r.Conn.ExecContext(ctx, "COMMIT")
		return err
	})
}

func (h *HeldRoutine) Conn() *sql.Conn { return h.opened.conn }

func (h *HeldRoutine) Close() { h.opened.Close() }

// Run is RunRoutine on the connection, which it leaves open.
func (h *HeldRoutine) Run(ctx context.Context, c engine.RoutineCall, readOnly bool, send engine.SendRoutine, call func(ctx context.Context, run *RoutineRun) (tag string, err error)) error {
	r, opened := h.r, h.opened
	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	running := engine.NewRunning(cancel)
	defer r.runs.Add(c.QueryID, running)()

	send, failedToSend := send.Failed()
	run := &RoutineRun{Conn: opened.conn, Send: send, r: r, maxRows: c.MaxRows}
	start := time.Now()
	var kept engine.RunCommits
	stopped, err := engine.EachStatement([]sqlsplit.Statement{{}}, send.Event, func(index uint32, _ string) error {
		ctx := qctx
		if h.settles && !readOnly {
			ctx = kept.Typed(qctx, engine.MayCommit)
		}
		fail := r.settled(ctx, opened.conn, running, index, "", start, send.Event, r.failer(ctx, running, index, "", func(event *dbselectv1.ExecuteQueryResponse) error {
			// The position is in the app's own call, which the customer did not write.
			event.GetFailed().GetError().ClearPosition()
			return send.Event(event)
		}))
		if readOnly {
			if _, err := r.kit.ReadOnly(qctx, opened.conn, ""); err != nil {
				return fail(err)
			}
		}
		tag, err := call(qctx, run)
		if err := failedToSend(); err != nil {
			return err
		}
		if err != nil {
			if sendErr := run.endResult(); sendErr != nil {
				return sendErr
			}
			return fail(err)
		}
		done := dbselectv1.StatementDone_builder{
			CommandTag:     proto.String(tag),
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}
		if run.ended != nil {
			done.RowCount = proto.Uint64(run.ended.rows)
			done.Truncated = proto.Bool(run.ended.truncated)
			done.RowCountCapped = proto.Bool(run.ended.capped)
		}
		return send.Event(dbselectv1.ExecuteQueryResponse_builder{Done: done.Build()}.Build())
	})
	if err != nil {
		return err
	}
	return send.Event(engine.Finished(start, stopped && !kept.Unheard && running.Cancelled(qctx), 1, dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
}

func (run *RoutineRun) endResult() error {
	if run.ended == nil {
		return nil
	}
	count := *run.ended
	run.ended = nil
	return run.Send.Event(dbselectv1.ExecuteQueryResponse_builder{ResultDone: dbselectv1.ResultDone_builder{
		Result:         proto.Uint32(run.sets - 1),
		RowCount:       proto.Uint64(count.rows),
		Truncated:      proto.Bool(count.truncated),
		RowCountCapped: proto.Bool(count.capped),
	}.Build()}.Build())
}

// Result sends the result set rows is at, its first rows alone. Those past them are read and counted, so that the
// routine runs to its end, but where they are a cursor's, which leaves them.
func (run *RoutineRun) Result(rows *sql.Rows, cursor bool) error {
	reader, err := run.r.reader(rows)
	if err != nil {
		return err
	}
	// A result set of no columns is a count or a status between those that hold rows.
	if len(reader.columns) == 0 {
		return nil
	}
	if err := run.endResult(); err != nil {
		return err
	}
	limit := stopAt{each: true}
	if cursor {
		limit.rows = run.maxRows
	}
	var total uint64
	run.sets++
	count, err := run.r.stream(rows, reader, 0, run.sets-1, engine.ExecParams{MaxRows: run.maxRows}, limit, &total, func(err error) error { return err }, run.Send.Event)
	run.ended = &count
	return err
}

// Results sends each result set of rows, and closes it.
func (run *RoutineRun) Results(rows *sql.Rows) error {
	defer rows.Close()
	for {
		if err := run.Result(rows, false); err != nil {
			return err
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

// Row reads the one row of a query as cells, each column in its text, with its type.
func (run *RoutineRun) Row(rows *sql.Rows) ([]*dbselectv1.ResultColumn, []*dbselectv1.Cell, error) {
	defer rows.Close()
	reader, err := run.r.reader(rows)
	if err != nil {
		return nil, nil, err
	}
	var cells []*dbselectv1.Cell
	for rows.Next() {
		row, err := reader.row(rows)
		if err != nil {
			return nil, nil, err
		}
		cells = row.GetCells()
	}
	return reader.columns, cells, rows.Err()
}
