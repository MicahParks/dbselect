package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// connector opens the driver's connections, each wrapped so that a statement whose context ends is stopped on
// the server, and runs setup statements on each, where go-sql-driver has no hook to.
type connector struct {
	driver.Connector
	setup []string
	// open are the server's ids of the connections the DB holds open: its pool's and its consoles'.
	open *sqldb.IDs[int64]
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	out := &conn{Conn: inner, connector: c.Connector}
	setup, err := out.identify(ctx)
	if err == nil {
		for _, statement := range append(setup, c.setup...) {
			if _, err = inner.(driver.ExecerContext).ExecContext(ctx, statement, nil); err != nil {
				break
			}
		}
	}
	if err != nil {
		_ = inner.Close()
		return nil, err
	}
	out.open = c.open
	c.open.Add(out.id)
	return out, nil
}

// conn is one of the driver's connections. The driver closes a connection whose context ends, and the server
// runs its statement on: conn sends KILL QUERY instead, over a connection of its own, and the driver's context
// ends only when the server has not stopped the statement in interruptFor, or in engine.CommitWait where its answer
// must be known. The connection survives a cancel.
type conn struct {
	driver.Conn
	connector driver.Connector
	id        int64
	open      *sqldb.IDs[int64]
}

var (
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.SessionResetter    = (*conn)(nil)
	_ driver.Validator          = (*conn)(nil)
	_ driver.NamedValueChecker  = (*conn)(nil)
)

// identify learns the connection's id, and what MySQL 8 needs set: it answers information_schema's statistics
// from a cache a day old.
func (c *conn) identify(ctx context.Context) ([]string, error) {
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, "SELECT CONNECTION_ID(), VERSION()", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	values := make([]driver.Value, 2)
	if err := rows.Next(values); err != nil {
		return nil, err
	}
	c.id, err = strconv.ParseInt(text(values[0]), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to read the connection's id: %w", err)
	}
	version := text(values[1])
	if strings.Contains(version, "MariaDB") || strings.HasPrefix(version, "5.") {
		return nil, nil
	}
	return []string{"SET SESSION information_schema_stats_expiry = 0"}, nil
}

func text(v driver.Value) string {
	switch v := v.(type) {
	case []byte:
		return string(v)
	case string:
		return v
	}
	return fmt.Sprint(v)
}

// lasting is in the context of a change that outlives its request: the context that ends what runs under
// context.WithoutCancel.
type lasting struct{}

// outlasting is ctx for a change whose statements run to their end though ctx ends, for as long as restoreFor after it.
func outlasting(ctx context.Context) (context.Context, context.CancelFunc) {
	late, end := engine.Outlive(ctx, restoreFor)
	return context.WithValue(ctx, lasting{}, late), end
}

// watch returns the context the driver runs a statement under in place of ctx, and what ends the watch once the
// statement is done. That waits out a kill already sent, so none lands on the connection's next statement.
func (c *conn) watch(ctx context.Context) (context.Context, func(), error) {
	ctx, hear := engine.StopsWith(ctx)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if ctx.Done() == nil {
		late, ok := ctx.Value(lasting{}).(context.Context)
		if !ok {
			return ctx, func() {}, nil
		}
		// A server that says nothing more would be waited for without end.
		if ctx = late; ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	wait := interruptFor
	if hear {
		wait = engine.CommitWait
	}
	driverCtx, closeConn := context.WithCancel(context.WithoutCancel(ctx))
	ended, killed := make(chan struct{}), make(chan struct{})
	var fallback *time.Timer
	stop := context.AfterFunc(ctx, func() {
		defer close(killed)
		fallback = time.AfterFunc(wait, closeConn)
		c.kill(ended)
	})
	return driverCtx, sync.OnceFunc(func() {
		if !stop() {
			close(ended)
			<-killed
			fallback.Stop()
		}
		closeConn()
	}), nil
}

// kill stops the connection's statement, which ended tells the end of.
func (c *conn) kill(ended <-chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), interruptFor)
	defer cancel()
	killer, err := c.connector.Connect(ctx)
	if err != nil {
		return
	}
	defer func() { _ = killer.Close() }()
	_ = sqldb.UntilEnded(ctx, ended, func(ctx context.Context) error {
		_, err := killer.(driver.ExecerContext).ExecContext(ctx, "KILL QUERY "+strconv.FormatInt(c.id, 10), nil)
		return err
	})
}

// cause is the error a statement stopped for its context reports: the context's, as the driver's own would be.
func cause(ctx context.Context, err error) error {
	if err != nil && !errors.Is(err, io.EOF) && ctx.Err() != nil {
		if errors.As(err, new(*mysql.MySQLError)) && !sessionEnded(err) {
			return &stopped{ctx.Err()}
		}
		return ctx.Err()
	}
	return err
}

// stopped is a context's error of a statement whose refusal the server answered.
type stopped struct{ error }

func (s *stopped) Unwrap() error { return s.error }

// unmade reports the error of a statement that the server stopped, or that the driver had no connection to send on.
func unmade(err error) bool {
	return errors.As(err, new(*stopped)) || errors.Is(err, driver.ErrBadConn)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return nil, err
	}
	inner, err := c.Conn.(driver.QueryerContext).QueryContext(driverCtx, query, args)
	if err != nil {
		done()
		return nil, cause(ctx, err)
	}
	c.tell(ctx)
	return &rows{Rows: inner, ctx: ctx, done: done}, nil
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	result, err := c.Conn.(driver.ExecerContext).ExecContext(driverCtx, query, args)
	return result, cause(ctx, err)
}

func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	inner, err := c.Conn.(driver.ConnBeginTx).BeginTx(driverCtx, opts)
	if err != nil {
		return nil, cause(ctx, err)
	}
	return tx{Tx: inner, conn: c, ctx: ctx}, nil
}

// tx is a transaction whose commit waits for its answer as long as its context lasts, which the driver's does not look
// at.
type tx struct {
	driver.Tx
	conn *conn
	ctx  context.Context
}

func (t tx) Commit() error {
	_, err := t.conn.Conn.(driver.ExecerContext).ExecContext(t.ctx, "COMMIT", nil)
	return err
}

func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	inner, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(driverCtx, query)
	if err != nil {
		return nil, cause(ctx, err)
	}
	return &stmt{Stmt: inner, conn: c}, nil
}

func (c *conn) Ping(ctx context.Context) error {
	driverCtx, done, err := c.watch(ctx)
	if err != nil {
		return err
	}
	defer done()
	return cause(ctx, c.Conn.(driver.Pinger).Ping(driverCtx))
}

func (c *conn) Close() error {
	c.open.Remove(c.id)
	return c.Conn.Close()
}

func (c *conn) ResetSession(ctx context.Context) error {
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *conn) IsValid() bool {
	return c.Conn.(driver.Validator).IsValid()
}

func (c *conn) CheckNamedValue(nv *driver.NamedValue) error {
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(nv)
}

// The flags of the status the server sends after every statement it takes.
const (
	statusInTrans            = 1
	statusAutocommit         = 1 << 1
	statusNoBackslashEscapes = 1 << 9
)

// has reads a flag of the last status the server sent, which go-sql-driver keeps and does not export. MySQL has no
// variable an unprivileged login can ask for its transaction instead.
func (c *conn) has(flag uint64) (bool, error) {
	v := reflect.ValueOf(c.Conn)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	status := v.FieldByName("status")
	if !status.IsValid() || !status.CanUint() {
		return false, fmt.Errorf("go-sql-driver's %s has no status flags", v.Type())
	}
	return status.Uint()&flag != 0, nil
}

// transaction asks for a status after the last statement, which an error does not carry, and reads it.
func transaction(ctx context.Context, c *sql.Conn) (dbselectv1.TransactionState, error) {
	if _, err := c.ExecContext(ctx, "DO 0"); err != nil {
		return dbselectv1.TransactionState_TRANSACTION_STATE_UNSPECIFIED, err
	}
	var open bool
	err := c.Raw(func(driverConn any) error {
		var err error
		open, err = driverConn.(*conn).has(statusInTrans)
		return err
	})
	switch {
	case err != nil:
		return dbselectv1.TransactionState_TRANSACTION_STATE_UNSPECIFIED, err
	case open:
		return dbselectv1.TransactionState_TRANSACTION_STATE_OPEN, nil
	}
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, nil
}

// rows ends its statement's watch when it is closed: the statement runs on the server until its rows are read.
type rows struct {
	driver.Rows
	ctx  context.Context
	done func()
}

var (
	_ driver.RowsNextResultSet              = (*rows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)
	_ driver.RowsColumnTypeNullable         = (*rows)(nil)
	_ driver.RowsColumnTypePrecisionScale   = (*rows)(nil)
	_ driver.RowsColumnTypeScanType         = (*rows)(nil)
)

// Next writes the year 0 as the server does, which reads the text 0 as the year 2000.
func (r *rows) Next(dest []driver.Value) error {
	if err := r.Rows.Next(dest); err != nil {
		return cause(r.ctx, err)
	}
	for i, v := range dest {
		if n, ok := v.(int64); ok && n == 0 && r.ColumnTypeDatabaseTypeName(i) == "YEAR" {
			dest[i] = []byte(yearZero)
		}
	}
	return nil
}

func (r *rows) Close() error {
	err := r.Rows.Close()
	r.done()
	return cause(r.ctx, err)
}

func (r *rows) HasNextResultSet() bool {
	return r.Rows.(driver.RowsNextResultSet).HasNextResultSet()
}

func (r *rows) NextResultSet() error {
	return cause(r.ctx, r.Rows.(driver.RowsNextResultSet).NextResultSet())
}

func (r *rows) ColumnTypeDatabaseTypeName(index int) string {
	return r.Rows.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(index)
}

func (r *rows) ColumnTypeNullable(index int) (bool, bool) {
	return r.Rows.(driver.RowsColumnTypeNullable).ColumnTypeNullable(index)
}

func (r *rows) ColumnTypePrecisionScale(index int) (int64, int64, bool) {
	return r.Rows.(driver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(index)
}

func (r *rows) ColumnTypeScanType(index int) reflect.Type {
	return r.Rows.(driver.RowsColumnTypeScanType).ColumnTypeScanType(index)
}

// stmt is a prepared statement on a conn, which the driver uses for parameters it cannot interpolate.
type stmt struct {
	driver.Stmt
	conn *conn
}

var (
	_ driver.StmtExecContext   = (*stmt)(nil)
	_ driver.StmtQueryContext  = (*stmt)(nil)
	_ driver.NamedValueChecker = (*stmt)(nil)
)

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	driverCtx, done, err := s.conn.watch(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	result, err := s.Stmt.(driver.StmtExecContext).ExecContext(driverCtx, args)
	return result, cause(ctx, err)
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	driverCtx, done, err := s.conn.watch(ctx)
	if err != nil {
		return nil, err
	}
	inner, err := s.Stmt.(driver.StmtQueryContext).QueryContext(driverCtx, args)
	if err != nil {
		done()
		return nil, cause(ctx, err)
	}
	s.conn.tell(ctx)
	return &preparedRows{rows{Rows: inner, ctx: ctx, done: done}}, nil
}

// preparedRows are a prepared statement's, whose FLOAT and DOUBLE arrive as numbers where any other statement's
// arrive as the server's text.
type preparedRows struct{ rows }

func (r *preparedRows) Next(dest []driver.Value) error {
	if err := r.rows.Next(dest); err != nil {
		return err
	}
	for i, v := range dest {
		_, decimals, ok := r.ColumnTypePrecisionScale(i)
		if !ok || decimals > maxScale {
			decimals = -1
		}
		switch v := v.(type) {
		case float32:
			if decimals < 0 && r.ctx.Value(wholeFloats{}) != nil {
				dest[i] = []byte(wholeFloat(v))
				continue
			}
			dest[i] = []byte(floatText(float64(v), int(decimals), 32))
		case float64:
			dest[i] = []byte(floatText(v, int(decimals), 64))
		}
	}
	return nil
}

// floatText writes a number as the server does: with a column's own decimals, or where it has none, -1, a FLOAT by
// its first six digits and a DOUBLE by all it needs, with an exponent past 15 places.
func floatText(v float64, decimals, bits int) string {
	if decimals >= 0 {
		return strconv.FormatFloat(v, 'f', decimals, bits)
	}
	digits := -1
	if bits == 32 {
		digits = 5
	}
	return digitsOf(v, digits, bits)
}

// wholeFloats marks the context of a prepared statement whose FLOATs are read with every digit they hold.
type wholeFloats struct{}

// wholeFloat is a FLOAT in the fewest digits that read back as it.
func wholeFloat(v float32) string { return digitsOf(float64(v), -1, 32) }

func digitsOf(v float64, digits, bits int) string {
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(v, 'e', digits, bits), "e")
	if strings.Contains(mantissa, ".") {
		mantissa = strings.TrimRight(strings.TrimRight(mantissa, "0"), ".")
	}
	places, _ := strconv.Atoi(exponent)
	if places >= -15 && places < 15 {
		rounded, _ := strconv.ParseFloat(mantissa+"e"+exponent, 64)
		return strconv.FormatFloat(rounded, 'f', -1, 64)
	}
	return mantissa + "e" + strconv.Itoa(places)
}

func (s *stmt) CheckNamedValue(nv *driver.NamedValue) error {
	return s.Stmt.(driver.NamedValueChecker).CheckNamedValue(nv)
}
