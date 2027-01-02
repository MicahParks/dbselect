package mongodb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

// comment marks a run's commands, which Cancel finds in $currentOp to kill.
func comment(queryID string) string {
	return "dbselect " + queryID
}

// Cancel kills the operations of the run for queryID on the server, as mongosh's killOp would, then ends its
// context. It reports whether such a run was going.
func (d *DB) Cancel(queryID string) bool {
	r, ok := d.runs.Get(queryID)
	if !ok {
		return false
	}
	// The run sends no command after this one, so what is found here is its last.
	r.Request()
	killed := d.killNow(comment(queryID))
	r.Cancel()
	if !killed {
		crash.Go(func() { d.killLate(comment(queryID)) })
	}
	return true
}

// killOps kills the login's own operations that carry the comment, and returns how many it found.
func (d *DB) killOps(ctx context.Context, comment string) (int, error) {
	cmd := bson.D{{Key: "currentOp", Value: true}, {Key: "$ownOps", Value: true}, {Key: "command.comment", Value: comment}}
	var reply struct {
		Inprog []struct {
			Opid any `bson:"opid"`
		} `bson:"inprog"`
	}
	if err := d.client.Database(authDatabase).RunCommand(ctx, cmd).Decode(&reply); err != nil {
		return 0, err
	}
	for _, op := range reply.Inprog {
		if err := d.client.Database(authDatabase).RunCommand(ctx, bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: op.Opid}}).Err(); err != nil {
			return len(reply.Inprog), err
		}
	}
	return len(reply.Inprog), nil
}

// console runs the customer's statements on the consoles' client. What a run leaves is the database a use chose
// and, on a replica set, a transaction: a session the console holds until it is committed or aborted.
type console struct {
	d        *DB
	database string
	// transactions is a console that may hold one: a replica set's or a sharded cluster's.
	transactions bool

	mu      sync.Mutex
	session *mongo.Session
	state   dbselectv1.TransactionState
}

// txConsole is a replica set's console, which holds a transaction across runs.
type txConsole struct {
	*console
}

var (
	_ engine.Console    = (*console)(nil)
	_ engine.Transactor = txConsole{}
)

func (d *DB) Console(context.Context) (engine.Console, error) {
	return &console{d: d, database: d.info.Database, state: dbselectv1.TransactionState_TRANSACTION_STATE_NONE}, nil
}

func (r *ReplicaSet) Console(context.Context) (engine.Console, error) {
	return txConsole{&console{d: r.DB, database: r.info.Database, transactions: true, state: dbselectv1.TransactionState_TRANSACTION_STATE_NONE}}, nil
}

// Lost is false: the driver dials again, and a transaction is the server's, by its session's id.
func (c *console) Lost() bool {
	return false
}

func (c *console) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.session.AbortTransaction(ctx)
		c.session.EndSession(ctx)
		c.session = nil
	}
}

func (c txConsole) Transaction() dbselectv1.TransactionState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c txConsole) Commit(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.end(ctx, true)
}

func (c txConsole) Rollback(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.end(ctx, false)
}

// end commits or aborts the transaction, and ends its session. A failed transaction only aborts.
func (c *console) end(ctx context.Context, commit bool) error {
	if c.session == nil {
		return nil
	}
	failed := c.state == dbselectv1.TransactionState_TRANSACTION_STATE_FAILED
	if commit && failed {
		return engine.ErrTransactionFailed
	}
	var err error
	if commit {
		err = commitTransaction(ctx, c.session)
	} else {
		err = c.session.AbortTransaction(ctx)
	}
	if err != nil && commit && !errors.Is(err, engine.ErrCommitUnheard) {
		if broken(err) {
			c.state = dbselectv1.TransactionState_TRANSACTION_STATE_FAILED
		}
		return err
	}
	c.session.EndSession(ctx)
	c.session = nil
	c.state = dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	if commit {
		return err
	}
	return nil
}

// broken is an error after which the server has aborted the transaction: only an abort ends it.
func broken(err error) bool {
	if labeled(err, labelTransient) {
		return true
	}
	var se mongo.ServerError
	return errors.As(err, &se) && se.HasErrorCode(251)
}

func beginTyped(_ context.Context, c *console) (string, []bson.Raw, error) {
	if !c.transactions {
		return "", nil, consoleError("MongoDB holds a transaction on a replica set or a sharded cluster alone")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != nil {
		return "", nil, consoleError("a transaction is already open: commit or abort it first")
	}
	session, err := c.d.consoles.StartSession()
	if err != nil {
		return "", nil, err
	}
	if err := session.StartTransaction(); err != nil {
		session.EndSession(context.Background())
		return "", nil, err
	}
	c.session = session
	c.state = dbselectv1.TransactionState_TRANSACTION_STATE_OPEN
	return "START TRANSACTION", nil, nil
}

func commitTyped(ctx context.Context, c *console) (string, []bson.Raw, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return "COMMIT", nil, c.end(ctx, true)
}

func abortTyped(ctx context.Context, c *console) (string, []bson.Raw, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return "ROLLBACK", nil, c.end(context.WithoutCancel(ctx), false)
}

// within is ctx carrying the console's transaction, where it holds one.
func (c *console) within(ctx context.Context) context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil {
		return ctx
	}
	return mongo.NewSessionContext(ctx, c.session)
}

// failedIn marks the transaction failed when err aborted it.
func (c *console) failedIn(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != nil && broken(err) {
		c.state = dbselectv1.TransactionState_TRANSACTION_STATE_FAILED
	}
}

// CurrentDatabase is the one a use chose, or the connection's.
func (c *console) CurrentDatabase() string {
	return c.database
}

func (c *console) transaction() dbselectv1.TransactionState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	if p.MayWrite == nil {
		explained := p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED
		p.MayWrite = func(text string) bool { return c.mayWrite(text, explained) }
	}
	stmts, err := p.Pick(split(p.SQL))
	if err != nil {
		return err
	}
	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := engine.NewRunning(cancel)
	defer c.d.runs.Add(p.QueryID, r)()
	start := time.Now()
	stopped, err := engine.EachStatement(stmts, send, func(index uint32, text string) error {
		if r.Cancelled(qctx) {
			cancel()
			return c.failer(qctx, index, send)(context.Canceled)
		}
		return c.statement(qctx, index, text, p, send)
	})
	if err != nil {
		return err
	}
	return send(engine.Finished(start, stopped && r.Cancelled(qctx), len(stmts), c.transaction()))
}

// failer reports an error as the statement's event, and stops the statements after it.
func (c *console) failer(ctx context.Context, index uint32, send engine.Send) func(error) error {
	return func(err error) error {
		c.failedIn(err)
		qe := describe(err)
		switch {
		case ctx.Err() != nil && !errors.Is(err, engine.ErrCommitUnheard):
			qe = dbselectv1.QueryError_builder{Message: proto.String("the statement was cancelled")}.Build()
		case qe == nil:
			qe = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
		}
		return engine.Fail(send, index, qe)
	}
}

func (c *console) statement(ctx context.Context, index uint32, text string, p engine.ExecParams, send engine.Send) error {
	fail := c.failer(ctx, index, send)
	start := time.Now()
	ch, err := parse(text)
	if err != nil {
		return fail(err)
	}
	op, err := c.compile(ch)
	if err != nil {
		return fail(err)
	}
	if op.local != nil {
		tag, docs, err := op.local(ctx, c)
		if err != nil {
			return fail(err)
		}
		return c.sendDocs(index, docs, uint64(len(docs)), false, false, tag, 0, start, send)
	}
	if p.QueryID != "" && slices.Contains(commented, op.name()) && !has(op.command, "comment") {
		op.command = append(op.command, bson.E{Key: "comment", Value: comment(p.QueryID)})
	}
	ctx = c.within(ctx)
	if p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED || op.explain {
		analyze := op.analyze || p.Explain == dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE
		plan, err := c.d.explain(ctx, c.d.consoles, op, analyze)
		if err != nil {
			return fail(err)
		}
		return send(dbselectv1.ExecuteQueryResponse_builder{Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String("EXPLAIN"),
			Plan:           plan,
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build()}.Build())
	}
	db := c.d.consoles.Database(op.database)
	if !op.cursor {
		reply, err := db.RunCommand(ctx, op.command).Raw()
		if err == nil {
			err = replyRefusal(reply)
		}
		if err != nil {
			return fail(err)
		}
		docs, affected := replyRow(reply), uint64(0)
		if op.shape != nil {
			docs, affected = op.shape(reply)
		}
		tag := op.verb
		if op.counts {
			tag += " " + strconv.FormatUint(affected, 10)
		}
		return c.sendDocs(index, docs, uint64(len(docs)), false, false, tag, affected, start, send)
	}
	cursor, err := db.RunCommandCursor(ctx, op.command)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = cursor.Close(context.Background()) }()
	var docs []bson.Raw
	var total uint64
	truncated, capped := false, false
	limit := p.StopAt(text)
	for cursor.Next(ctx) {
		if limit > 0 && total == uint64(limit) {
			capped = true
			break
		}
		total++
		if total > uint64(p.MaxRows) {
			truncated = true
			continue
		}
		docs = append(docs, slices.Clone(cursor.Current))
	}
	if !capped {
		if err := cursor.Err(); err != nil {
			return fail(err)
		}
	}
	tag := ""
	if !capped {
		tag = op.verb + " " + strconv.FormatUint(total, 10)
	}
	return c.sendDocs(index, docs, total, truncated || capped, capped, tag, 0, start, send)
}

// sendDocs sends documents as a statement's result: a column a field, in the order the documents hold them.
func (c *console) sendDocs(index uint32, docs []bson.Raw, total uint64, truncated, capped bool, tag string, affected uint64, start time.Time, send engine.Send) error {
	if len(docs) > 0 || total > 0 {
		s := fieldsOf(docs)
		result := resultOf(s, docs)
		if err := send(dbselectv1.ExecuteQueryResponse_builder{
			Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Columns: result.GetColumns()}.Build(),
		}.Build()); err != nil {
			return err
		}
		rows := result.GetRows()
		for len(rows) > 0 {
			n := min(len(rows), engine.RowBatchSize)
			if err := send(dbselectv1.ExecuteQueryResponse_builder{
				Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Rows: rows[:n]}.Build(),
			}.Build()); err != nil {
				return err
			}
			rows = rows[n:]
		}
	}
	done := dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		RowCount:       proto.Uint64(total),
		RowsAffected:   proto.Uint64(affected),
		Truncated:      proto.Bool(truncated),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}
	if capped {
		done.RowCountCapped = proto.Bool(true)
	} else {
		done.CommandTag = proto.String(tag)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: done.Build()}.Build())
}

// runOne runs one of the app's own operations on the pool: an edit's, a drop's.
func (d *DB) runOne(ctx context.Context, database string, cmd bson.D) (bson.Raw, error) {
	reply, err := d.client.Database(database).RunCommand(ctx, cmd).Raw()
	if err != nil {
		return nil, err
	}
	if err := replyRefusal(reply); err != nil {
		return nil, err
	}
	return reply, nil
}
