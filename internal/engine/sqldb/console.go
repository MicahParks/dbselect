package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// console is one connection outside the pool: a database/sql pool of its own that never opens a second, so a
// connection the database ends is reported lost rather than replaced.
type console struct {
	r    *Runner
	db   *sql.DB
	conn *sql.Conn
	tx   dbselectv1.TransactionState
	// stale is a transaction not read since a run began: the connection may hold one tx does not say.
	stale bool
	lost  bool
	kept  engine.RunCommits
}

var _ engine.Console = (*console)(nil)

// Console opens a query tab's console, readied by Kit.OpenConsole.
func (r *Runner) Console(ctx context.Context) (engine.Console, error) {
	return r.console(ctx, r.kit.OpenConsole)
}

// PlainConsole opens a console as the driver opens a connection, without Kit.OpenConsole.
func (r *Runner) PlainConsole(ctx context.Context) (engine.Console, error) {
	return r.console(ctx, nil)
}

func (r *Runner) console(ctx context.Context, ready func(context.Context, *sql.Conn) error) (engine.Console, error) {
	c, err := r.dial(ctx, ready)
	if err != nil {
		return nil, err
	}
	if r.kit.NoTransactions {
		return untransacted{c}, nil
	}
	return c, nil
}

func (r *Runner) dial(ctx context.Context, ready func(context.Context, *sql.Conn) error) (*console, error) {
	db := r.db
	if !r.kit.OneConnection {
		db = sql.OpenDB(r.connector)
		db.SetMaxOpenConns(1)
	}
	conn, err := db.Conn(context.WithValue(ctx, consoleKey{}, true))
	if err == nil && ready != nil {
		if err = ready(ctx, conn); err != nil {
			_ = conn.Close()
		}
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &console{r: r, db: db, conn: conn, tx: dbselectv1.TransactionState_TRANSACTION_STATE_NONE}, nil
}

type consoleKey struct{}

// ForConsole reports a connection that a connector opens for the customer's own statements, whose session outlives each.
func ForConsole(ctx context.Context) bool {
	return ctx.Value(consoleKey{}) != nil
}

// Alone runs fn on a connection of its own, outside the pool, and closes it.
func (r *Runner) Alone(ctx context.Context, fn func(conn *sql.Conn) error) error {
	c, err := r.dial(ctx, nil)
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(c.conn)
}

// untransacted is the console of a database that holds no transaction: it has no Commit or Rollback.
type untransacted struct{ engine.Console }

func (c *console) Transaction() dbselectv1.TransactionState {
	return c.tx
}

// RunCommits is engine.CommitTeller's.
func (c *console) RunCommits() engine.RunCommits { return c.kept }

func (c *console) Lost() bool {
	return c.lost
}

func (c *console) Commit(ctx context.Context) error {
	return c.end(ctx, "COMMIT")
}

func (c *console) Rollback(ctx context.Context) error {
	return c.end(ctx, "ROLLBACK")
}

func (c *console) end(ctx context.Context, statement string) error {
	switch {
	case c.tx == dbselectv1.TransactionState_TRANSACTION_STATE_NONE:
		return nil
	case c.tx == dbselectv1.TransactionState_TRANSACTION_STATE_FAILED && statement == "COMMIT":
		return engine.ErrTransactionFailed
	}
	send := func(ctx context.Context) error {
		_, err := c.conn.ExecContext(ctx, statement)
		return err
	}
	c.kept = engine.RunCommits{}
	var err error
	if statement == "COMMIT" {
		err = c.r.sendCommit(ctx, send)
		c.kept.Some = err == nil
	} else {
		err = send(ctx)
	}
	c.refresh(ctx)
	if c.lost && !c.kept.Some && !errors.Is(err, engine.ErrCommitUnheard) {
		return engine.ErrConnectionLost
	}
	return err
}

// closeRollback bounds the rollback a driver that commits on close needs first.
const closeRollback = 5 * time.Second

func (c *console) Close() {
	if c.r.kit.CommitsOnClose && !c.lost {
		ctx, cancel := context.WithTimeout(context.Background(), closeRollback)
		_, _ = c.conn.ExecContext(ctx, "ROLLBACK")
		cancel()
	}
	_ = c.conn.Close()
	_ = c.db.Close()
}

// refresh asks the connection for its transaction. A connection that cannot answer is lost.
func (c *console) refresh(ctx context.Context) {
	var tx dbselectv1.TransactionState
	// A connection that did not answer a commit is not waited for again.
	err := engine.ErrConnectionLost
	if !c.kept.Unheard {
		tx, err = c.r.kit.Transaction(context.WithoutCancel(ctx), c.conn)
	}
	if err != nil {
		c.lost, c.tx = true, dbselectv1.TransactionState_TRANSACTION_STATE_NONE
		_ = c.conn.Raw(func(any) error { return driver.ErrBadConn })
		return
	}
	c.tx, c.stale = tx, false
}

// Execute splits p.SQL into statements and runs them in order, reporting progress through send. A statement the
// database refuses is an event; the returned error is for transport problems.
func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	if p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED && c.r.kit.Explain == nil {
		return fmt.Errorf("%w EXPLAIN as a plan", engine.ErrUnsupported)
	}
	if c.lost {
		return engine.ErrConnectionLost
	}
	c.kept = engine.RunCommits{}
	r := c.r
	syntax, binder := r.kit.Syntax, r.kit.Binder
	if r.kit.SyntaxOf != nil {
		var err error
		if syntax, err = r.kit.SyntaxOf(ctx, c.conn, p.SQL); err != nil {
			if c.refresh(ctx); c.lost {
				return engine.ErrConnectionLost
			}
			return err
		}
		binder.Syntax = syntax
	}
	p = p.WithSyntax(syntax)
	items, err := p.Script(syntax)
	if err != nil {
		return err
	}

	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := engine.NewRunning(cancel)
	defer r.runs.Add(p.QueryID, run)()

	// The run's first statement finds the connection as the last run left it; one after it, as no one has read.
	idle := !c.stale && c.tx == dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	c.stale = true
	reread := p.Reread(items)
	start := time.Now()
	count, stopped, err := engine.EachItem(items, send, func(index uint32, it sqlsplit.Item) error {
		if it.Command != nil {
			return r.answer(qctx, c.conn, run, index, it.Command, p, send)
		}
		p, binder := p.As(it), binder
		if !it.ReadsAs(binder.Syntax) {
			binder.Syntax = it.Syntax()
		}
		bound, err := p.Bind(it, binder)
		if err != nil {
			return r.failer(qctx, run, index, it.SQL, send)(err)
		}
		args := bound.Args
		if r.kit.BoundArgs != nil {
			args = r.kit.BoundArgs(bound)
		}
		if p.ReadOnly || r.kit.ReadOnlyEach {
			return r.runReadOnly(qctx, c.conn, run, index, bound.SQL, args, p, bound.Send(send))
		}
		return engine.Repeat(it, index, bound.Send(send), func(send engine.Send) error {
			ctx := c.kept.Typed(qctx, r.commits(c.conn, bound.SQL, binder.Syntax, p))
			err := r.runStatement(ctx, c.conn, run, index, bound.SQL, args, p, !idle || index > 0 || it.Repeat > 1, send)
			if errors.Is(err, errEnded) {
				return nil
			}
			return err
		})
	}, func(it sqlsplit.Item, rest []sqlsplit.Item) ([]sqlsplit.Item, error) {
		if r.kit.SyntaxOf == nil || !it.Syntax().SetsModes(it.SQL) {
			return rest, nil
		}
		now, err := r.kit.SyntaxOf(qctx, c.conn, p.SQL)
		if err != nil {
			return nil, err
		}
		return reread(it, rest, now)
	})
	if err != nil {
		return err
	}
	cancelled := stopped && !c.kept.Unheard && run.Cancelled(qctx)
	c.refresh(ctx)
	return send(engine.Finished(start, cancelled, count, c.tx))
}

// answer runs what answers a command of the engine's own client, on the tab's own connection.
func (r *Runner) answer(ctx context.Context, conn *sql.Conn, run *engine.Running, index uint32, cmd *sqlsplit.Command, p engine.ExecParams, send engine.Send) error {
	send = engine.Described(send)
	fail := r.failer(ctx, run, index, cmd.Name, send)
	if r.kit.Answer == nil {
		return fail(fmt.Errorf("%w %s", engine.ErrUnsupported, cmd.Name))
	}
	answers, err := r.kit.Answer(ctx, conn, cmd)
	if err != nil {
		return fail(err)
	}
	j := engine.Join(index, send)
	j.Tag = cmd.Name
	for i, a := range answers {
		if err := r.runStatement(ctx, conn, run, index, a.Query, a.Args, engine.ExecParams{MaxRows: p.MaxRows, CountAll: p.CountAll}, true, j.Part(i == len(answers)-1, a.Optional)); err != nil {
			return err
		}
	}
	return nil
}

// Cancel asks the connection running queryID to stop. It reports whether such a query was running.
func (r *Runner) Cancel(queryID string) bool {
	run, ok := r.runs.Get(queryID)
	if ok {
		run.Cancel()
	}
	return ok
}
