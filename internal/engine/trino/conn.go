package trino

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trinodb/trino-go-client/trino"

	"github.com/MicahParks/dbselect/internal/crash"
)

// interruptFor bounds the kill of a statement whose context ended.
const interruptFor = 5 * time.Second

// connector opens connections whose statements stop on the server when their contexts end. The driver cancels a
// query as its rows are closed, but not when the context ended first and no page of the result was waiting: the
// query then runs on until the server gives up on its client, minutes later. So each statement reports its id as
// the server takes it, and when its context ends before it does, system.runtime.kill_query stops it over a
// connection of its own, as KILL QUERY does on MySQL and ClickHouse.
type connector struct {
	driver.Connector
	// kills is a pool of the driver's own connections, which run the kills.
	kills *sql.DB
}

func newConnector(inner driver.Connector) *connector {
	return &connector{Connector: inner, kills: sql.OpenDB(inner)}
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	raw, ok := inner.(*trino.Conn)
	if !ok {
		return inner, nil
	}
	return &conn{Conn: raw, kills: c.kills}, nil
}

// shut closes the kills' pool, and with it the driver's connector. It is not Close: database/sql closes a
// connector that has one with each pool opened on it, and every console is a pool of its own.
func (c *connector) shut() {
	_ = c.kills.Close()
}

// conn is the driver's connection, its statements watched. What database/sql asks of a connection beyond its
// statements is the driver's own: its transaction, its session's reset, its ping.
type conn struct {
	*trino.Conn
	kills *sql.DB
}

func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	inner, err := c.Conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	st, ok := inner.(statement)
	if !ok {
		return inner, nil
	}
	return &stmt{statement: st, kills: c.kills}, nil
}

// statement is the driver's statement: it runs with a context and checks its own arguments.
type statement interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
	driver.NamedValueChecker
}

type stmt struct {
	statement
	kills *sql.DB
}

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	w := watch(ctx, s.kills)
	defer w.end()
	return s.statement.ExecContext(ctx, w.with(args))
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	w := watch(ctx, s.kills)
	inner, err := s.statement.QueryContext(ctx, w.with(args))
	if err != nil {
		w.end()
		return nil, err
	}
	typed, ok := inner.(typedRows)
	if !ok {
		w.end()
		return inner, nil
	}
	return &rows{typedRows: typed, w: w}, nil
}

// typedRows are the driver's rows, with what it tells of each column's type.
type typedRows interface {
	driver.Rows
	driver.RowsColumnTypeScanType
	driver.RowsColumnTypeDatabaseTypeName
	driver.RowsColumnTypeLength
	driver.RowsColumnTypePrecisionScale
	driver.RowsColumnTypeNullable
}

// rows are a query's rows: the query runs until they are closed.
type rows struct {
	typedRows
	w *watcher
}

func (r *rows) Close() error {
	defer r.w.end()
	return r.typedRows.Close()
}

// The driver reports a statement's progress to a value passed under these names, with its query's id.
const (
	progressCallback = "X-Trino-Progress-Callback"
	progressPeriod   = "X-Trino-Progress-Callback-Period"
)

// watcher follows one statement from its start to its end, and kills its query when the context ends first.
type watcher struct {
	ctx context.Context
	id  atomic.Pointer[string]
	// identified closes as the id arrives, and ended as the statement ends: interrupted, where its context had
	// ended by then.
	identified  chan struct{}
	ended       chan struct{}
	interrupted atomic.Bool
	once        sync.Once
}

func watch(ctx context.Context, kills *sql.DB) *watcher {
	w := &watcher{ctx: ctx, identified: make(chan struct{}), ended: make(chan struct{})}
	if ctx.Done() == nil {
		return w
	}
	crash.Go(func() {
		select {
		case <-w.ended:
			if !w.interrupted.Load() {
				return
			}
		case <-ctx.Done():
		}
		// The driver reports the id from a goroutine of its own, which a statement stopped at its first rows
		// can outrun; it has reported by the time the statement's rows are closed.
		select {
		case <-w.identified:
		case <-w.ended:
		case <-time.After(interruptFor):
		}
		id := w.id.Load()
		if id == nil {
			return
		}
		// A query that ended as its context did is not running, which is no trouble.
		bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), interruptFor)
		defer cancel()
		_, _ = kills.ExecContext(bounded, "CALL system.runtime.kill_query(query_id => ?, message => 'Cancelled from dbSelect')", *id)
	})
	return w
}

// Update takes the query's id, which the driver reports once the server has accepted the statement.
func (w *watcher) Update(info trino.QueryProgressInfo) {
	if info.QueryId != "" && w.id.CompareAndSwap(nil, &info.QueryId) {
		close(w.identified)
	}
}

func (w *watcher) end() {
	w.once.Do(func() {
		w.interrupted.Store(w.ctx.Err() != nil)
		close(w.ended)
	})
}

// with adds the watcher to a statement's arguments, unless the caller follows its progress itself.
func (w *watcher) with(args []driver.NamedValue) []driver.NamedValue {
	for _, arg := range args {
		if arg.Name == progressCallback {
			return args
		}
	}
	return append(append([]driver.NamedValue(nil), args...),
		driver.NamedValue{Name: progressCallback, Value: w},
		driver.NamedValue{Name: progressPeriod, Value: time.Hour},
	)
}
