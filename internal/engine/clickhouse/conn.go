package clickhouse

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	chcolumn "github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	// interruptFor is how long the server has to stop a killed statement before the connection is closed instead.
	interruptFor = 5 * time.Second
	// readOnlyLevel is readonly's value for a statement that may write nothing: it may change any setting but
	// readonly itself, so the driver's own settings still reach the server.
	readOnlyLevel = 2
	// flattened asks the server to write a Dynamic's and a JSON's values each in its own type, so that one past the
	// column's max_types or max_dynamic_paths reads as the others do rather than in the shared form the driver
	// cannot read.
	flattened = "output_format_native_use_flattened_dynamic_and_json_serialization"
)

var (
	errNoTransactions = errors.New("ClickHouse holds no transaction")
	errPanic          = errors.New("the driver failed to read the result")
)

// connector opens the driver's connections, each wrapped so that a statement whose context ends is stopped on the
// server, and keeps the ids of the statements its connections are running. The driver sends no setting of its own:
// each statement sends those its login may change.
type connector struct {
	driver.Connector
	// http gives each connection a session of its own, as the native protocol's connection is one.
	http bool
	// readOnly runs every statement where it may write nothing.
	readOnly bool
	// sessionTimeout is how long, in seconds, an HTTP session waits between statements: zero is the server's default.
	sessionTimeout atomic.Uint64
	running        sqldb.IDs[string]
	// login is what the first connection learned of the login and its server.
	login atomic.Pointer[login]
}

// login is what a statement's settings depend on.
type login struct {
	// readOnly is the login's own readonly: 1 may change no setting, and 2 any but readonly, which it may only keep.
	readOnly int
	// flattened is a server that writes a Dynamic and a JSON flattened when asked: 25.6 and later.
	flattened bool
}

func newConnector(inner driver.Connector, http, readOnly bool) *connector {
	return &connector{Connector: inner, http: http, readOnly: readOnly}
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if c.login.Load() == nil {
		l, err := learn(ctx, inner)
		if err != nil {
			_ = inner.Close()
			return nil, err
		}
		c.login.Store(l)
	}
	wrapped := &conn{Conn: inner, connector: c}
	if c.http {
		wrapped.session = newID()
	}
	return wrapped, nil
}

// learn reads the login's readonly and the server's version over a connection that has sent no setting. A server
// that refuses is taken for one whose login may change any setting, as before either was read, so that a read-only
// statement still sends readonly.
func learn(ctx context.Context, inner driver.Conn) (*login, error) {
	refusedLogin := &login{}
	rows, err := inner.(driver.QueryerContext).QueryContext(ctx, "SELECT toString(getSetting('readonly')), version()", nil)
	var refused *clickhouse.Exception
	if errors.As(err, &refused) {
		return refusedLogin, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	values := make([]driver.Value, 2)
	if err := rows.Next(values); err != nil {
		if errors.As(err, &refused) {
			return refusedLogin, nil
		}
		return nil, err
	}
	level, _ := values[0].(string)
	version, _ := values[1].(string)
	readOnly, err := strconv.Atoi(level)
	if err != nil {
		return refusedLogin, nil
	}
	return &login{readOnly: readOnly, flattened: atLeast(version, 25, 6)}, nil
}

// atLeast is a server version, as version() writes it, no earlier than major.minor.
func atLeast(version string, major, minor int) bool {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	gotMajor, errMajor := strconv.Atoi(parts[0])
	gotMinor, errMinor := strconv.Atoi(parts[1])
	if errMajor != nil || errMinor != nil {
		return false
	}
	return gotMajor > major || gotMajor == major && gotMinor >= minor
}

// stats are what the server reported of a statement as it ran: over HTTP, as it began to answer.
type stats struct {
	read, readBytes, written uint64
	elapsed                  time.Duration
}

// conn is one of the driver's connections. The driver closes a connection whose context ends, and with it the
// session's settings and temporary tables: conn gives each statement an id of its own and sends KILL QUERY for it
// over a connection of its own instead, and the driver's context ends only when the server has not stopped the
// statement in interruptFor. It hands every value over as ClickHouse's text.
type conn struct {
	driver.Conn
	connector *connector
	// readOnly runs the next statements where they may write nothing.
	readOnly bool
	// session is the HTTP session the connection's statements run in, so that they share settings and temporary
	// tables: empty on the native protocol.
	session string
	// whole holds an HTTP result until its statement ends, so that the stats count all of it.
	whole bool
	// broken is a connection the driver failed to read: what it holds is unknown, so it is not used again.
	broken bool

	mu   sync.Mutex
	last stats
}

var (
	_ driver.ConnBeginTx       = (*conn)(nil)
	_ driver.ExecerContext     = (*conn)(nil)
	_ driver.QueryerContext    = (*conn)(nil)
	_ driver.Pinger            = (*conn)(nil)
	_ driver.SessionResetter   = (*conn)(nil)
	_ driver.Validator         = (*conn)(nil)
	_ driver.NamedValueChecker = (*conn)(nil)
)

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// watch returns the context the driver runs a statement under in place of ctx, and what ends the watch once the
// statement is done. That waits out a kill already sent, so none lands on the connection's next statement.
func (c *conn) watch(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if c.broken {
		return nil, nil, driver.ErrBadConn
	}
	id := newID()
	c.mu.Lock()
	c.last = stats{}
	c.mu.Unlock()
	opts := []clickhouse.QueryOption{clickhouse.WithQueryID(id), clickhouse.WithProgress(c.progress)}
	if settings := c.settings(ctx); len(settings) > 0 {
		opts = append(opts, clickhouse.WithSettings(settings))
	}
	driverCtx, closeConn := context.WithCancel(clickhouse.Context(context.WithoutCancel(ctx), opts...))
	c.connector.running.Add(id)
	ended, killed := make(chan struct{}), make(chan struct{})
	var fallback *time.Timer
	stop := context.AfterFunc(ctx, func() {
		defer close(killed)
		fallback = time.AfterFunc(interruptFor, closeConn)
		if err := c.kill(id, ended); err != nil {
			// A login that may not read system.processes cannot kill even its own statement.
			closeConn()
		}
	})
	return driverCtx, sync.OnceFunc(func() {
		if !stop() {
			close(ended)
			<-killed
			fallback.Stop()
		}
		closeConn()
		c.connector.running.Remove(id)
	}), nil
}

// settingsKey holds settings for the statements a context runs, which the driver's own WithSettings would replace
// rather than join: inserting's.
type settingsKey struct{}

// settings are the next statement's: ctx's, and those of the connection's state that its login may change. A login
// whose own readonly is set is already read-only.
func (c *conn) settings(ctx context.Context) clickhouse.Settings {
	settings := clickhouse.Settings{}
	if given, ok := ctx.Value(settingsKey{}).(clickhouse.Settings); ok {
		maps.Copy(settings, given)
	}
	l := c.connector.login.Load()
	if l == nil {
		l = &login{}
	}
	if l.readOnly == 0 && (c.readOnly || c.connector.readOnly) {
		settings["readonly"] = readOnlyLevel
	}
	if l.readOnly != 1 {
		if c.connector.http {
			// A login that cannot kill its statement closes the request instead, which stops a read alone.
			settings["cancel_http_readonly_queries_on_client_close"] = 1
		}
		if l.flattened {
			settings[flattened] = 1
		}
	}
	if c.session != "" {
		settings["session_id"] = c.session
		if timeout := c.connector.sessionTimeout.Load(); timeout > 0 {
			settings["session_timeout"] = timeout
		}
		if c.whole {
			settings["wait_end_of_query"] = 1
		}
	}
	return settings
}

// kill stops the statement of the id, which ended tells the end of.
func (c *conn) kill(id string, ended <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), interruptFor)
	defer cancel()
	killer, err := c.connector.Connector.Connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = killer.Close() }()
	return sqldb.UntilEnded(ctx, ended, func(ctx context.Context) error {
		_, err := killer.(driver.ExecerContext).ExecContext(ctx, "KILL QUERY WHERE query_id = '"+id+"' ASYNC", nil)
		return err
	})
}

func (c *conn) progress(p *clickhouse.Progress) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last.read += p.Rows
	c.last.readBytes += p.Bytes
	c.last.written += p.WroteRows
	c.last.elapsed = max(c.last.elapsed, p.Elapsed)
}

// stats are what the server reported of the last statement.
func (c *conn) stats() stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// fail marks a connection the driver could not read: a server's refusal leaves it as it was, and anything else
// may leave a result half read on it.
func (c *conn) fail(ctx context.Context, err error) error {
	var refused *clickhouse.Exception
	if err != nil && !errors.Is(err, io.EOF) && !errors.As(err, &refused) && ctx.Err() == nil {
		c.broken = true
	}
	if err != nil && !errors.Is(err, io.EOF) && ctx.Err() != nil {
		return ctx.Err()
	}
	var unsupported *chcolumn.UnsupportedColumnTypeError
	if errors.As(err, &unsupported) {
		// The driver names the type only in its message: clickhouse: unsupported column type "…".
		_, quoted, _ := strings.Cut(unsupported.Error(), "column type ")
		if typeName, unquoteErr := strconv.Unquote(quoted); unquoteErr == nil {
			return &unreadableType{typeName: typeName}
		}
	}
	return err
}

// unreadableType is a result with a column of a type the driver cannot read: it fails before a row is read, and
// leaves the connection half read, so the session ends with it.
type unreadableType struct {
	typeName string
}

func (e *unreadableType) Error() string {
	const ended = " The session ended with the query, and its SET settings and temporary tables with it."
	merge, ok := mergeOf(e.typeName)
	if !ok {
		return "dbSelect cannot read a column of type " + e.typeName + ". Select toString(<column>) to see it as the server's text." + ended
	}
	return "A column of type " + e.typeName + " holds aggregate states, which no client can read. Select " +
		"finalizeAggregation(<column>), or " + merge + "(<column>) with GROUP BY, to see their values." + ended
}

// mergeOf is the -Merge function that finishes an AggregateFunction's states: sumMerge for
// AggregateFunction(sum, UInt64), quantilesMerge(0.5, 0.9) for quantiles(0.5, 0.9)'s.
func mergeOf(typeName string) (string, bool) {
	if family(typeName) != "AggregateFunction" {
		return "", false
	}
	params := args(typeName)
	if len(params) > 1 {
		if _, err := strconv.Atoi(params[0]); err == nil {
			// A state's version may come first: AggregateFunction(1, sumMap, …).
			params = params[1:]
		}
	}
	if len(params) == 0 {
		return "", false
	}
	name, parameters, parametric := strings.Cut(params[0], "(")
	if parametric {
		return name + "Merge(" + parameters, true
	}
	return name + "Merge", true
}

// recovered turns a panic in the driver into an error, and gives up the connection it left half read.
func (c *conn) recovered(err *error) {
	if r := recover(); r != nil {
		c.broken = true
		*err = fmt.Errorf("%w: %v", errPanic, r)
	}
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (_ driver.Rows, err error) {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			c.broken = true
			done()
			err = fmt.Errorf("%w: %v", errPanic, r)
		}
	}()
	inner, err := c.Conn.(driver.QueryerContext).QueryContext(driverCtx, query, args)
	if errors.Is(err, driver.ErrBadConn) && c.Conn.(driver.SessionResetter).ResetSession(ctx) == nil {
		// A statement that sends no block, as SET or DDL, ends its stream at once, which the driver takes for a
		// connection that broke. One still sound had no result.
		done()
		return empty{}, nil
	}
	if err != nil {
		done()
		return nil, c.fail(ctx, err)
	}
	typed := inner.(driver.RowsColumnTypeDatabaseTypeName)
	types := make([]string, len(inner.Columns()))
	for i := range types {
		types[i] = typed.ColumnTypeDatabaseTypeName(i)
	}
	return &rows{Rows: inner, conn: c, ctx: ctx, done: done, types: types}, nil
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (_ driver.Result, err error) {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	defer c.recovered(&err)
	if _, err := c.Conn.(driver.ExecerContext).ExecContext(driverCtx, query, args); err != nil {
		return nil, c.fail(ctx, err)
	}
	return driver.RowsAffected(c.stats().written), nil
}

// BeginTx refuses: the driver's transaction batches inserts, and its rollback closes the connection.
func (c *conn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return nil, errNoTransactions
}

func (c *conn) Ping(ctx context.Context) error {
	if c.broken {
		return driver.ErrBadConn
	}
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c *conn) ResetSession(ctx context.Context) error {
	if c.broken {
		return driver.ErrBadConn
	}
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *conn) IsValid() bool {
	return !c.broken
}

func (c *conn) CheckNamedValue(nv *driver.NamedValue) error {
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(nv)
}

// rows hands each value over as the text ClickHouse would write it, by its column's type.
type rows struct {
	driver.Rows
	conn  *conn
	ctx   context.Context
	done  func()
	types []string
}

var (
	_ driver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)
	_ driver.RowsNextResultSet              = (*rows)(nil)
)

func (r *rows) Next(dest []driver.Value) (err error) {
	defer r.conn.recovered(&err)
	if err := r.Rows.Next(dest); err != nil {
		return r.conn.fail(r.ctx, err)
	}
	for i, v := range dest {
		if text, ok := valueText(v, r.types[i]); ok {
			dest[i] = told(text, v, r.types[i])
		} else {
			dest[i] = nil
		}
	}
	return nil
}

func (r *rows) Close() error {
	defer r.done()
	return r.Rows.Close()
}

func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	return r.types[i]
}

func (r *rows) HasNextResultSet() bool {
	return r.Rows.(driver.RowsNextResultSet).HasNextResultSet()
}

func (r *rows) NextResultSet() error {
	return r.Rows.(driver.RowsNextResultSet).NextResultSet()
}

// empty is the result of a statement that returned none.
type empty struct{}

func (empty) Columns() []string { return nil }

func (empty) Close() error { return nil }

func (empty) Next([]driver.Value) error { return io.EOF }

// raw is the wrapped connection under a pooled one.
func raw(c *sql.Conn, fn func(*conn)) error {
	return c.Raw(func(dc any) error {
		fn(dc.(*conn))
		return nil
	})
}

// readOnly is the Kit's: the query, which is one that reads, runs with readonly set, which it cannot change.
func readOnly(_ context.Context, c *sql.Conn, query string) (func(context.Context) error, error) {
	restore := func(context.Context) error {
		return raw(c, func(c *conn) { c.readOnly = false })
	}
	if err := mayRead(query); err != nil {
		return restore, err
	}
	return restore, raw(c, func(c *conn) { c.readOnly = true })
}

// whole holds the connection's next results until their statements end: the whole of each is counted over HTTP.
func whole(c *sql.Conn) (func() error, error) {
	restore := func() error {
		return raw(c, func(c *conn) { c.whole = false })
	}
	return restore, raw(c, func(c *conn) { c.whole = true })
}

// affected is the rows the last statement wrote, as the server reported its progress.
func affected(_ context.Context, c *sql.Conn, _ string) (int64, error) {
	var n uint64
	err := raw(c, func(c *conn) { n = c.stats().written })
	return int64(n), err
}
