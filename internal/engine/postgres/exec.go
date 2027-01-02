package postgres

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// cancelFor bounds delivering a cancel request for a statement stopped at its count limit.
const cancelFor = 5 * time.Second

// endFor bounds waiting for the server to end a connection it was told is done.
const endFor = 2 * time.Second

// Cancel asks the backend running queryID to stop. It reports whether such a query was running.
func (d *DB) Cancel(queryID string) bool {
	r, ok := d.runs.Get(queryID)
	if ok {
		r.Cancel()
	}
	return ok
}

// console is one connection outside the pool, on the pool's settings.
type console struct {
	d    *DB
	conn *pgx.Conn
	kept engine.RunCommits
	// ends waits on Close until the server has ended its side, so whoever opens the next finds this one gone.
	ends bool
}

var _ engine.Console = (*console)(nil)

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	if d.params.OneConnection {
		conn, err := d.pool.Acquire(ctx)
		if err != nil {
			return nil, err
		}
		return &console{d: d, conn: conn.Hijack(), ends: true}, nil
	}
	conn, err := pgx.ConnectConfig(ctx, d.console)
	if err != nil {
		return nil, err
	}
	return &console{d: d, conn: conn}, nil
}

func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	if c.Lost() {
		return engine.ErrConnectionLost
	}
	return c.d.execute(ctx, c.conn.PgConn(), &c.kept, p, send)
}

func (c *console) RunCommits() engine.RunCommits { return c.kept }

func (c *console) Transaction() dbselectv1.TransactionState {
	return transaction(c.conn.PgConn())
}

func transaction(pc *pgconn.PgConn) dbselectv1.TransactionState {
	if pc.IsClosed() {
		return dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	}
	switch pc.TxStatus() {
	case 'T':
		return dbselectv1.TransactionState_TRANSACTION_STATE_OPEN
	case 'E':
		return dbselectv1.TransactionState_TRANSACTION_STATE_FAILED
	}
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE
}

func (c *console) Lost() bool {
	return c.conn.PgConn().IsClosed()
}

// Commit refuses a failed transaction, which PostgreSQL would end by rolling back.
func (c *console) Commit(ctx context.Context) error {
	if c.Transaction() == dbselectv1.TransactionState_TRANSACTION_STATE_FAILED {
		return engine.ErrTransactionFailed
	}
	return c.end(ctx, "COMMIT")
}

func (c *console) Rollback(ctx context.Context) error {
	return c.end(ctx, "ROLLBACK")
}

func (c *console) end(ctx context.Context, statement string) error {
	if c.Transaction() == dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		return nil
	}
	send := func(ctx context.Context) error {
		_, err := c.conn.PgConn().Exec(ctx, statement).ReadAll()
		return err
	}
	c.kept = engine.RunCommits{}
	var err error
	if statement == "COMMIT" {
		if err = engine.Commit(ctx, send, answered); err == nil {
			c.kept.Some = true
			return nil
		}
	} else {
		err = send(ctx)
	}
	if c.Lost() && !errors.Is(err, engine.ErrCommitUnheard) {
		return engine.ErrConnectionLost
	}
	return err
}

func (c *console) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), cancelFor)
	defer cancel()
	if pc := c.conn.PgConn(); c.ends && !pc.IsClosed() {
		_ = pc.Conn().SetDeadline(time.Now().Add(endFor))
		pc.Frontend().Send(&pgproto3.Terminate{})
		if err := pc.Frontend().Flush(); err == nil {
			_, _ = io.Copy(io.Discard, pc.Conn())
		}
	}
	_ = c.conn.Close(ctx)
}

// syntaxOf is how pc's session reads SQL: with standard_conforming_strings off, which PostgreSQL 18 and older take and
// tell of each change of, a backslash escapes in '…'.
func syntaxOf(pc *pgconn.PgConn) sqlsplit.Syntax {
	syntax := sqlsplit.PostgreSQL
	syntax.BackslashEscapes = pc.ParameterStatus("standard_conforming_strings") == "off"
	return syntax
}

// execute splits p.SQL into statements and runs them in order on pc, reporting progress through send. SQL
// failures are events, not errors; the returned error is for transport problems only.
func (d *DB) execute(ctx context.Context, pc *pgconn.PgConn, kept *engine.RunCommits, p engine.ExecParams, send engine.Send) error {
	*kept = engine.RunCommits{}
	items, err := p.Script(syntaxOf(pc))
	if err != nil {
		return err
	}

	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := engine.NewRunning(cancel)
	defer d.runs.Add(p.QueryID, r)()

	reread := p.Reread(items)
	start := time.Now()
	count, stopped, err := engine.EachItem(items, send, func(index uint32, it sqlsplit.Item) error {
		if it.Command != nil {
			return d.answer(qctx, pc, index, it.Command, p, send)
		}
		if refused := d.refused(it.SQL, p, pc); refused != nil {
			return failer(qctx, index, send)(refused)
		}
		ctx := d.committing(qctx, kept, pc, it.SQL, p)
		if it.Input != nil {
			return d.copyIn(ctx, pc, index, it.SQL, *it.Input, send)
		}
		binder := binder
		binder.Syntax = syntaxOf(pc)
		bound, err := p.Bind(it, binder)
		if err != nil {
			return failer(qctx, index, send)(err)
		}
		if p.ReadOnly {
			return d.runReadOnly(qctx, pc, index, bound, p, bound.Send(send))
		}
		return d.runStatement(ctx, pc, index, bound, p, bound.Send(send))
	}, func(it sqlsplit.Item, rest []sqlsplit.Item) ([]sqlsplit.Item, error) {
		return reread(it, rest, syntaxOf(pc))
	})
	if err != nil {
		return err
	}
	return send(engine.Finished(start, stopped && !kept.Unheard && r.Cancelled(qctx), count, transaction(pc)))
}

// refused is why a connection through a pooler refuses a statement it would run, nil where it runs it.
func (d *DB) refused(sql string, p engine.ExecParams, pc *pgconn.PgConn) error {
	if !d.params.Pooler || p.Explain == dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN {
		return nil
	}
	if r := pooled(sql, syntaxOf(pc), pc.TxStatus() != 'I'); r != nil {
		return r
	}
	return nil
}

// failer reports an error the database gave as the statement's event, and stops the statements after it.
func failer(ctx context.Context, index uint32, send engine.Send) func(error) error {
	return func(err error) error {
		err = heard(ctx, err)
		qe := describe(err)
		if ctx.Err() != nil && !errors.Is(err, engine.ErrCommitUnheard) {
			// A cancel request makes pgx report the context, not PostgreSQL's reply; name the cancellation itself.
			qe = dbselectv1.QueryError_builder{Message: proto.String(engine.StoppedText(ctx)), Code: proto.String("57014"), Severity: proto.String("ERROR")}.Build()
		}
		if qe == nil {
			qe = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
		}
		return engine.Fail(send, index, qe)
	}
}

func (d *DB) runStatement(ctx context.Context, pc *pgconn.PgConn, index uint32, bound *engine.Bound, p engine.ExecParams, send engine.Send) error {
	if engine.CommitsOf(ctx) == engine.IsCommit {
		return d.commitTyped(ctx, pc, index, bound.SQL, send)
	}
	fail := failer(ctx, index, send)
	sql, args := bound.SQL, argsOf(bound)
	prefix := ""
	switch p.Explain {
	case dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN:
		prefix = d.explainPrefix(false)
	case dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE:
		if d.cockroach && len(args.values) > 0 {
			return fail(errAnalyzeParameters)
		}
		prefix = d.explainPrefix(true)
		begin, end := "BEGIN", "ROLLBACK"
		if pc.TxStatus() != 'I' {
			// Inside the customer's transaction, only what the statement did is taken back.
			begin, end = "SAVEPOINT dbselect_analyze", "ROLLBACK TO SAVEPOINT dbselect_analyze; RELEASE SAVEPOINT dbselect_analyze"
		}
		if _, err := pc.Exec(ctx, begin).ReadAll(); err != nil {
			return fail(err)
		}
		defer func() {
			_, _ = pc.Exec(context.WithoutCancel(ctx), end).ReadAll()
		}()
	}

	start := time.Now()
	if prefix != "" {
		added := utf8.RuneCountInString(prefix)
		return d.explain(ctx, pc, index, prefix+sql, args, start, placed(fail, added, added), send)
	}
	if p.Plans {
		if typed, head, added, ok := d.typedExplain(sql); ok {
			return d.explain(ctx, pc, index, typed, args, start, placed(fail, head, added), send)
		}
	}
	p = p.Counted(sql, syntaxOf(pc))
	switch limit := p.WithSyntax(syntaxOf(pc)).StopAt(sql); {
	case limit == 0:
	case p.CountLimit == 0:
		return d.readLimited(ctx, pc, index, sql, args, limit, limit, start, fail, send)
	case pc.TxStatus() != 'I':
		// The cancel that stops it elsewhere would fail the transaction, and a COMMIT after it roll back.
		return d.readLimited(ctx, pc, index, sql, args, limit, min(limit, p.MaxRows), start, fail, send)
	}
	if len(args.values) > 0 {
		_, err := d.readResult(ctx, pc, pc.ExecParams(ctx, sql, args.values, args.types, nil, nil), index, p, start, fail, send)
		return err
	}
	mrr := pc.Exec(ctx, sql)
	for mrr.NextResult() {
		capped, err := d.readResult(ctx, pc, mrr.ResultReader(), index, p, start, fail, send)
		if err != nil || capped {
			mrr.Close()
			return err
		}
	}
	if err := mrr.Close(); err != nil {
		return fail(err)
	}
	return nil
}

// runReadOnly runs one statement inside a read-only transaction that is rolled back. The statement travels by
// the extended protocol, where the server itself refuses more than one: text the splitter misread cannot end
// the transaction and write after it.
func (d *DB) runReadOnly(ctx context.Context, pc *pgconn.PgConn, index uint32, bound *engine.Bound, p engine.ExecParams, send engine.Send) error {
	fail := failer(ctx, index, send)
	sql, args := bound.SQL, argsOf(bound)
	defer func() {
		for _, end := range d.readOnlyEnd() {
			_, _ = pc.Exec(context.WithoutCancel(ctx), end).ReadAll()
		}
	}()
	for _, begin := range d.readOnlyBegin() {
		if _, err := pc.Exec(ctx, begin).ReadAll(); err != nil {
			return fail(err)
		}
	}
	if d.params.OneConnection {
		if err := d.describeTypes(ctx, pc, sql, args); err != nil {
			return fail(err)
		}
	}
	start := time.Now()
	if p.CountLimit == 0 {
		if limit := p.WithSyntax(syntaxOf(pc)).StopAt(sql); limit > 0 {
			return d.readLimited(ctx, pc, index, sql, args, limit, limit, start, fail, send)
		}
	}
	_, err := d.readResult(ctx, pc, pc.ExecParams(ctx, sql, args.values, args.types, nil, nil), index, p, start, fail, send)
	return err
}

// readResult sends one result's columns, its rows up to p.MaxRows, and its command tag. An error the database
// gave goes through fail. A result past p.CountLimit is capped: its statement is cancelled, and nothing more of
// it can be read.
func (d *DB) readResult(ctx context.Context, pc *pgconn.PgConn, rr *pgconn.ResultReader, index uint32, p engine.ExecParams, start time.Time, fail func(error) error, send engine.Send) (capped bool, err error) {
	fds := slices.Clone(rr.FieldDescriptions())
	if len(fds) > 0 {
		columns, err := d.columnsBeside(ctx, fds)
		if err != nil {
			return false, fail(err)
		}
		err = send(dbselectv1.ExecuteQueryResponse_builder{
			Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Columns: columns}.Build(),
		}.Build())
		if err != nil {
			return false, err
		}
	}
	var batch []*dbselectv1.Row
	size := 0
	var total uint64
	truncated := false
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := send(dbselectv1.ExecuteQueryResponse_builder{
			Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Rows: batch}.Build(),
		}.Build())
		batch, size = nil, 0
		return err
	}
	for rr.NextRow() {
		if p.CountLimit > 0 && total == uint64(p.CountLimit) {
			capped = true
			break
		}
		total++
		if total > uint64(p.MaxRows) {
			truncated = true
			continue
		}
		row := engine.RowOf(rr.Values())
		batch = append(batch, row)
		if size += engine.SizeOf(row); len(batch) == engine.RowBatchSize || size >= engine.RowBatchBytes {
			if err := flush(); err != nil {
				return false, err
			}
		}
	}
	if err := flush(); err != nil {
		return false, err
	}
	if capped {
		// The rows past the limit are not read: the statement is cancelled where it is, and so has no tag.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelFor)
		_ = pc.CancelRequest(cctx)
		cancel()
		_, _ = rr.Close()
		return true, send(dbselectv1.ExecuteQueryResponse_builder{
			Done: dbselectv1.StatementDone_builder{
				Index:          proto.Uint32(index),
				RowCount:       proto.Uint64(total),
				Truncated:      proto.Bool(true),
				RowCountCapped: proto.Bool(true),
				DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
			}.Build(),
		}.Build())
	}
	tag, err := rr.Close()
	if err != nil {
		return false, fail(err)
	}
	return false, send(dbselectv1.ExecuteQueryResponse_builder{
		Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String(tag.String()),
			RowsAffected:   proto.Uint64(uint64(tag.RowsAffected())),
			RowCount:       proto.Uint64(total),
			Truncated:      proto.Bool(truncated),
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}

// readLimited runs sql, a statement that only reads, and sends what readResult sends of it, its rows up to shown.
// It travels by the extended protocol's unnamed statement with a row limit of one past limit: a result that
// reaches it is capped, its portal suspended there and closed, so the rows past it are never produced and, with no
// cancel request, a transaction the connection holds goes on.
func (d *DB) readLimited(ctx context.Context, pc *pgconn.PgConn, index uint32, sql string, args arguments, limit, shown int, start time.Time, fail func(error) error, send engine.Send) error {
	fe := pc.Frontend()
	fe.SendParse(&pgproto3.Parse{Query: sql, ParameterOIDs: args.types})
	fe.SendBind(&pgproto3.Bind{Parameters: args.values})
	fe.SendDescribe(&pgproto3.Describe{ObjectType: 'P'})
	fe.SendExecute(&pgproto3.Execute{MaxRows: uint32(limit) + 1})
	fe.SendClose(&pgproto3.Close{ObjectType: 'P'})
	return d.readSent(ctx, pc, index, limit, shown, start, fail, send)
}

// readSent reads a statement whose messages pc's frontend holds, and sends its rows up to shown. One capped at limit, 0
// for none, was sent to stop a row past it, and its rows past shown are counted.
func (d *DB) readSent(ctx context.Context, pc *pgconn.PgConn, index uint32, limit, shown int, start time.Time, fail func(error) error, send engine.Send) error {
	pc.Frontend().SendSync(&pgproto3.Sync{})
	r, err := flushed(ctx, pc)
	if err != nil {
		return fail(err)
	}
	defer r.close()

	var batch []*dbselectv1.Row
	size := 0
	var total uint64
	var tag pgconn.CommandTag
	var refused, sendErr error
	// described is set once the statement's own replies begin, and told once they have ended.
	capped, described, told := false, false, false
	// deliver sends an event unless one before it could not be sent: the statement is then stopped, and the rest
	// of its replies read and dropped.
	deliver := func(event *dbselectv1.ExecuteQueryResponse) {
		if sendErr != nil || refused != nil {
			return
		}
		if sendErr = send(event); sendErr != nil {
			r.interrupt()
		}
	}
	flush := func() {
		if len(batch) > 0 {
			deliver(dbselectv1.ExecuteQueryResponse_builder{
				Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Rows: batch}.Build(),
			}.Build())
			batch, size = nil, 0
		}
	}
	for ready := false; !ready; {
		msg, err := r.next()
		if err != nil {
			if sendErr != nil {
				return sendErr
			}
			return fail(err)
		}
		switch msg := msg.(type) {
		case *pgproto3.RowDescription:
			described = true
			columns, err := d.columnsBeside(ctx, fieldsOf(msg))
			if err != nil {
				if refused == nil {
					refused = err
				}
				r.interrupt()
				continue
			}
			deliver(dbselectv1.ExecuteQueryResponse_builder{
				Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Columns: columns}.Build(),
			}.Build())
		case *pgproto3.NoData:
			described = true
		case *pgproto3.DataRow:
			if !described || told {
				continue
			}
			if limit > 0 && total == uint64(limit) {
				capped = true
				continue
			}
			total++
			if sendErr != nil || refused != nil || total > uint64(shown) {
				continue
			}
			row := engine.RowOf(msg.Values)
			batch = append(batch, row)
			if size += engine.SizeOf(row); len(batch) == engine.RowBatchSize || size >= engine.RowBatchBytes {
				flush()
			}
		case *pgproto3.CommandComplete:
			if described && !told {
				tag, told = pgconn.NewCommandTag(string(msg.CommandTag)), true
			}
		case *pgproto3.PortalSuspended:
			told = described
		case *pgproto3.ErrorResponse:
			if refused == nil {
				refused = pgconn.ErrorResponseToPgError(msg)
			}
		case *pgproto3.ReadyForQuery:
			ready = true
		}
	}
	flush()
	switch {
	case sendErr != nil:
		return sendErr
	case refused != nil:
		return fail(refused)
	}
	done := dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		RowCount:       proto.Uint64(total),
		Truncated:      proto.Bool(capped || total > uint64(shown)),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}
	if capped {
		done.RowCountCapped = proto.Bool(true)
	} else {
		done.CommandTag = proto.String(tag.String())
		done.RowsAffected = proto.Uint64(uint64(tag.RowsAffected()))
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: done.Build()}.Build())
}

// hangUp closes a connection left where its replies can no longer be read.
func hangUp(pc *pgconn.PgConn) {
	ctx, cancel := context.WithTimeout(context.Background(), cancelFor)
	defer cancel()
	_ = pc.Close(ctx)
}

// placed is fail for a statement sent under an EXPLAIN the customer did not write as sent: its first head
// characters hold added more than what they wrote, so an error's position past them moves back by added, and one
// inside them is the statement's start.
func placed(fail func(error) error, head, added int) func(error) error {
	return func(err error) error {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Position > 0 {
			moved := *pgErr
			moved.Position = max(pgErr.Position-int32(added), 1)
			if int(pgErr.Position) <= head {
				moved.Position = 1
			}
			err = &moved
		}
		return fail(err)
	}
}

// explain runs an EXPLAIN and sends its plan as the statement's end, in place of its rows.
func (d *DB) explain(ctx context.Context, pc *pgconn.PgConn, index uint32, sql string, args arguments, start time.Time, fail func(error) error, send engine.Send) error {
	var lines []string
	if len(args.values) > 0 {
		rr := pc.ExecParams(ctx, sql, args.values, args.types, nil, nil)
		lines = explainLines(rr, lines)
		if _, err := rr.Close(); err != nil {
			return fail(err)
		}
		return d.sendPlan(index, lines, start, fail, send)
	}
	mrr := pc.Exec(ctx, sql)
	for mrr.NextResult() {
		rr := mrr.ResultReader()
		lines = explainLines(rr, lines)
		if _, err := rr.Close(); err != nil {
			_ = mrr.Close()
			return fail(err)
		}
	}
	if err := mrr.Close(); err != nil {
		return fail(err)
	}
	return d.sendPlan(index, lines, start, fail, send)
}

func (d *DB) sendPlan(index uint32, lines []string, start time.Time, fail func(error) error, send engine.Send) error {
	plan, err := d.planOf(strings.Join(lines, "\n"))
	if err != nil {
		return fail(err)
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
