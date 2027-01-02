package elasticsearch

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// closeTimeout bounds freeing a cursor, which runs after its run's context may have ended.
const closeTimeout = 5 * time.Second

// Cancel ends the run for queryID: its request's connection closes, which Elasticsearch takes as its client gone and
// cancels the statement's task; OpenSearch's tasks are cancelled by the run (cancelTasks). It reports whether such a
// run was going.
func (d *DB) Cancel(queryID string) bool {
	r, ok := d.runs.Get(queryID)
	if ok {
		r.cancel()
	}
	return ok
}

// Console runs the customer's SQL on the database's own client: the REST API keeps no session.
func (d *DB) Console(context.Context) (engine.Console, error) {
	return engine.Sessionless(d.execute), nil
}

// errCancelled is the cause a run Cancel ended gives its context.
var errCancelled = errors.New("the run was cancelled")

func (d *DB) syntax() sqlsplit.Syntax {
	if d.openSearch() {
		return sqlsplit.OpenSearch
	}
	return sqlsplit.Elasticsearch
}

// execute runs p.SQL statement by statement, each a request of its own: the endpoint takes one. ExecParams.ReadOnly
// needs nothing more than Single, which Statements holds it to: the endpoint writes nothing.
func (d *DB) execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	stmts, err := p.Statements(d.syntax())
	if err != nil {
		return err
	}
	qctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	live := &liveRun{cancel: func() { cancel(errCancelled) }}
	defer d.runs.Add(p.QueryID, live)()

	start := time.Now()
	stopped, err := engine.EachStatement(stmts, send, func(index uint32, sql string) error {
		live.statement.Store(&sql)
		return d.runStatement(qctx, index, sql, p, send)
	})
	if err != nil {
		return err
	}
	cancelled := stopped && qctx.Err() != nil
	if cancelled && d.openSearch() && p.QueryID != "" {
		if found, err := d.cancelTasks(context.Background(), p.QueryID); err == nil && !found {
			crash.Go(func() { d.cancelLate(p.QueryID) })
		}
	}
	return send(engine.Finished(start, cancelled, len(stmts), dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
}

// lineColumn is where a parser or a verifier says it stopped: Elasticsearch's "line 1:8:", each from 1.
var lineColumn = regexp.MustCompile(`line (\d+):(\d+)`)

// position is the character of the statement, from 1, that a refusal names; zero where it names none.
func position(message, sql string) uint32 {
	m := lineColumn.FindStringSubmatch(message)
	if m == nil {
		return 0
	}
	line, _ := strconv.Atoi(m[1])
	col, _ := strconv.Atoi(m[2])
	offset := 0
	for range line - 1 {
		i := strings.IndexByte(sql[offset:], '\n')
		if i < 0 {
			return 0
		}
		offset += i + 1
	}
	return uint32(utf8.RuneCountInString(sql[:offset]) + col)
}

// failer reports an error as the statement's event, and stops the statements after it.
func failer(ctx context.Context, index uint32, sql string, send engine.Send) func(error) error {
	return func(err error) error {
		qe := describe(err)
		switch {
		case ctx.Err() != nil:
			qe = dbselectv1.QueryError_builder{Message: proto.String("the statement was cancelled")}.Build()
		case qe == nil:
			qe = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
		default:
			qe.SetPosition(position(qe.GetMessage(), sql))
		}
		return engine.Fail(send, index, qe)
	}
}

func (d *DB) runStatement(ctx context.Context, index uint32, sql string, p engine.ExecParams, send engine.Send) error {
	fail := failer(ctx, index, sql, send)
	switch p.Explain {
	case dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN:
		return d.explain(ctx, index, sql, send)
	case dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE:
		return fail(fmt.Errorf("%s explains a statement without running it, so there is no ANALYZE", d.name()))
	}
	start := time.Now()
	pg, err := d.sql(ctx, sqlRequest{query: sql, opaqueID: p.QueryID})
	if err != nil {
		return fail(err)
	}
	columns := make([]*dbselectv1.ResultColumn, len(pg.columns))
	for i, c := range pg.columns {
		columns[i] = resultColumn(c.Name, c.Type)
	}
	err = send(dbselectv1.ExecuteQueryResponse_builder{
		Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Columns: columns}.Build(),
	}.Build())
	if err != nil {
		d.closeCursor(pg.cursor)
		return err
	}

	var batch []*dbselectv1.Row
	var total uint64
	truncated, capped := false, false
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := send(dbselectv1.ExecuteQueryResponse_builder{
			Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Rows: batch}.Build(),
		}.Build())
		batch = nil
		return err
	}
	cursor := pg.cursor
	defer func() { d.closeCursor(cursor) }()
	limit := p.WithSyntax(d.syntax()).StopAt(sql)
read:
	for {
		for _, values := range pg.rows {
			if limit > 0 && total == uint64(limit) {
				capped = true
				break read
			}
			total++
			if total > uint64(p.MaxRows) {
				truncated = true
				continue
			}
			cells := make([]*dbselectv1.Cell, len(values))
			for j, v := range values {
				cells[j] = textOf(v)
			}
			batch = append(batch, dbselectv1.Row_builder{Cells: cells}.Build())
			if len(batch) == engine.RowBatchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		// OpenSearch's cursor after a statement sent no fetch_size skips rows: the statement stops at its first page.
		if cursor == "" || d.openSearch() {
			break
		}
		if pg, err = d.next(ctx, cursor, p.QueryID); err != nil {
			return fail(err)
		}
		cursor = pg.cursor
	}
	if err := flush(); err != nil {
		return err
	}
	done := dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		RowCount:       proto.Uint64(total),
		Truncated:      proto.Bool(truncated || capped || cursor != ""),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}
	if capped || cursor != "" {
		done.RowCountCapped = proto.Bool(true)
	} else {
		done.CommandTag = proto.String(fmt.Sprintf("%s %d", sqldb.Verb(sql), total))
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: done.Build()}.Build())
}

// explain sends a statement's plan as its end: Elasticsearch's executable plan, OpenSearch's operators from
// _explain.
func (d *DB) explain(ctx context.Context, index uint32, sql string, send engine.Send) error {
	start := time.Now()
	var plan *dbselectv1.Plan
	var err error
	if d.openSearch() {
		plan, err = d.openSearchPlan(ctx, sql)
	} else {
		plan, err = d.executablePlan(ctx, sql)
	}
	if err != nil {
		return failer(ctx, index, sql, send)(err)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{
		Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String("EXPLAIN"),
			Plan:           plan,
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}
