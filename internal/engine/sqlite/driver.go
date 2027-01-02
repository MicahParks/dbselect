package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const busyFor = 5 * time.Second

// connector opens the file for database/sql. The driver beneath it is this package's own: every value but a
// BLOB is read as the text SQLite renders it to, where a general-purpose driver would turn a number into a Go
// one and a date into a time.
type connector struct {
	file     string
	readOnly bool
	// host serves a database that is no file, in place of the two above.
	host Host
	// alone is a database in memory, which opens no file beside it.
	alone bool
}

var (
	_ driver.Connector      = connector{}
	_ driver.QueryerContext = (*conn)(nil)
	_ driver.ExecerContext  = (*conn)(nil)
	_ driver.ConnBeginTx    = (*conn)(nil)
)

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.host != nil {
		return c.connectHosted(ctx)
	}
	flags := sqlite.OpenReadWrite
	if c.readOnly {
		flags = sqlite.OpenReadOnly
	}
	raw, err := openConn(c.file, flags)
	if err != nil {
		return nil, refused(err, "")
	}
	raw.SetBusyTimeout(busyFor)
	if c.alone {
		raw.Limit(sqlite.LimitAttached, 0)
	}
	opened := &conn{raw: raw}
	if _, err := opened.ExecContext(context.Background(), "PRAGMA foreign_keys = ON", nil); err != nil {
		_ = closeConn(raw)
		return nil, err
	}
	return opened, nil
}

func (c connector) Driver() driver.Driver {
	return c
}

func (c connector) Open(string) (driver.Conn, error) {
	return c.Connect(context.Background())
}

type conn struct {
	raw *sqlite.Conn
	// hosted is the host's part of a connection to a database that is no file, nil on one to a file.
	hosted Hosted
	// reading is set while a read-only query runs, whose authorizer refuses a pragma that sets anything.
	reading bool
}

// begin readies the connection for a statement, and end lets its context go.
func (c *conn) begin(ctx context.Context) {
	ctx, _ = engine.StopsWith(ctx)
	c.raw.SetInterrupt(ctx.Done())
	if c.hosted != nil {
		c.hosted.Begin(ctx)
	}
}

func (c *conn) end() {
	c.raw.SetInterrupt(nil)
}

// ended asks the host whether the rows of the statement begun last can stand.
func (c *conn) ended() error {
	if c.hosted == nil {
		return nil
	}
	if err := c.hosted.Ended(); err != nil {
		return &refusal{code: sqlite.ResultError, message: err.Error(), cause: err}
	}
	return nil
}

// refused is the error of a statement: the host's own where it ended it.
func (c *conn) refused(err error, query string) error {
	out := refused(err, query)
	if c.reading && out.code == sqlite.ResultAuth {
		out.message = "a read-only query changes no setting, so this pragma was not run"
	}
	if c.hosted == nil {
		return out
	}
	if cause := c.hosted.Failed(); cause != nil {
		out.message, out.cause = cause.Error(), cause
	}
	return out
}

func (c *conn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("sqlite: a statement is run, not prepared ahead")
}

func (c *conn) Close() error {
	return closeConn(c.raw)
}

// openMu keeps a connection from being opened while another closes. The library frees a connection first, then forgets
// what it keeps by its address: the authorizer, without which the next statement panics, and the busy handler. The
// address may be a new connection's by then.
var openMu sync.RWMutex

// openConn opens every connection of the app's to a SQLite database, and closeConn closes it.
func openConn(file string, flags ...sqlite.OpenFlags) (*sqlite.Conn, error) {
	openMu.RLock()
	defer openMu.RUnlock()
	return sqlite.OpenConn(file, flags...)
}

func closeConn(raw *sqlite.Conn) error {
	openMu.Lock()
	defer openMu.Unlock()
	return raw.Close()
}

func (c *conn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx takes the write lock at once: a transaction that began by reading could not be retried when it found
// another writer.
func (c *conn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE", nil); err != nil {
		return nil, err
	}
	return tx{c}, nil
}

type tx struct {
	conn *conn
}

// Commit leaves no transaction behind: one the file's readers kept from ending is rolled back.
func (t tx) Commit() error {
	_, err := t.conn.ExecContext(context.Background(), "COMMIT", nil)
	if err != nil {
		_ = t.Rollback()
	}
	return err
}

func (t tx) Rollback() error {
	if t.conn.raw.AutocommitEnabled() {
		return nil
	}
	_, err := t.conn.ExecContext(context.Background(), "ROLLBACK", nil)
	return err
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.begin(ctx)
	defer c.end()
	stmt, err := c.prepare(query, args)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stmt.Finalize() }()
	for {
		more, err := stmt.Step()
		if err != nil {
			return nil, c.refused(err, query)
		}
		if !more {
			return driver.RowsAffected(c.raw.Changes()), nil
		}
	}
}

// QueryContext runs any statement, one that returns no rows included: it is stepped once here, so the statement
// has run, and failed if it will, before the rows are handed over.
func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.begin(ctx)
	stmt, err := c.prepare(query, args)
	if err != nil {
		c.end()
		return nil, err
	}
	r := &rows{conn: c, stmt: stmt, query: query, columns: make([]string, stmt.ColumnCount())}
	for i := range r.columns {
		r.columns[i] = stmt.ColumnName(i)
	}
	if err := r.step(); err != nil {
		_ = r.Close()
		return nil, err
	}
	r.classes = classesOf(ctx, r)
	return r, nil
}

func (c *conn) prepare(query string, args []driver.NamedValue) (*sqlite.Stmt, error) {
	stmt, _, err := c.raw.PrepareTransient(query)
	for err != nil && c.hosted != nil && c.hosted.Again(err) {
		stmt, _, err = c.raw.PrepareTransient(query)
	}
	if err != nil {
		return nil, c.refused(err, query)
	}
	for _, arg := range args {
		at := arg.Ordinal
		if arg.Name != "" {
			// A ? or @name beside it takes a number too, and stays NULL.
			for at = 1; at <= stmt.BindParamCount() && stmt.BindParamName(at) != ":"+arg.Name; at++ {
			}
		}
		switch v := arg.Value.(type) {
		case nil:
			stmt.BindNull(at)
		case string:
			stmt.BindText(at, v)
		case []byte:
			stmt.BindBytes(at, v)
		case int64:
			stmt.BindInt64(at, v)
		case float64:
			stmt.BindFloat(at, v)
		default:
			_ = stmt.Finalize()
			return nil, fmt.Errorf("sqlite: a %T parameter is not supported", v)
		}
	}
	return stmt, nil
}

// transaction reads whether the connection is out of autocommit mode, which is SQLite's open transaction.
func transaction(_ context.Context, c *sql.Conn) (dbselectv1.TransactionState, error) {
	open := false
	err := c.Raw(func(driverConn any) (err error) {
		switch driverConn := driverConn.(type) {
		case *conn:
			open = !driverConn.raw.AutocommitEnabled()
		case *farConn:
			open, err = driverConn.transaction()
		}
		return err
	})
	if open {
		return dbselectv1.TransactionState_TRANSACTION_STATE_OPEN, err
	}
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, err
}

type rows struct {
	conn    *conn
	stmt    *sqlite.Stmt
	query   string
	columns []string
	// waiting holds a row that was stepped to and not yet read.
	waiting bool
	done    bool
	// classes is told of each value's class, where the caller asked.
	classes *classes
}

var _ driver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)

func (r *rows) step() error {
	more, err := r.stmt.Step()
	if err != nil {
		r.done = true
		return r.conn.refused(err, r.query)
	}
	if r.waiting, r.done = more, !more; r.done {
		return r.conn.ended()
	}
	return nil
}

func (r *rows) Columns() []string {
	return r.columns
}

func (r *rows) Close() error {
	_ = r.stmt.Finalize()
	r.conn.end()
	if r.done {
		return nil
	}
	return r.conn.ended()
}

func (r *rows) Next(dest []driver.Value) error {
	if !r.waiting && !r.done {
		if err := r.step(); err != nil {
			return err
		}
	}
	if r.done {
		return io.EOF
	}
	r.waiting = false
	r.classes.row()
	for i := range dest {
		switch r.stmt.ColumnType(i) {
		case sqlite.TypeNull:
			dest[i] = nil
		case sqlite.TypeBlob:
			blob := make([]byte, r.stmt.ColumnLen(i))
			r.stmt.ColumnBytes(i, blob)
			dest[i] = blob
		case sqlite.TypeFloat:
			dest[i] = r.conn.float(r.stmt, i)
			r.classes.number(i)
		case sqlite.TypeInteger:
			dest[i] = r.stmt.ColumnText(i)
			r.classes.number(i)
		default:
			text := r.stmt.ColumnText(i)
			dest[i] = text
			r.classes.string(i, text)
		}
	}
	return nil
}

// ColumnTypeDatabaseTypeName is the storage class of the column's value in the first row, and empty for NULL or
// no row: SQLite types a value, not a column, and the library does not report a declared type.
func (r *rows) ColumnTypeDatabaseTypeName(index int) string {
	if !r.waiting {
		return ""
	}
	switch r.stmt.ColumnType(index) {
	case sqlite.TypeInteger:
		return "INTEGER"
	case sqlite.TypeFloat:
		return "REAL"
	case sqlite.TypeText:
		return "TEXT"
	case sqlite.TypeBlob:
		return "BLOB"
	}
	return ""
}

// refusal is an error SQLite returned, apart from the library's wording of it.
type refusal struct {
	code    sqlite.ResultCode
	message string
	// position is the 1-based character in the statement the error points at, zero when it points at none.
	position uint32
	// cause is the host's error, where it ended the statement.
	cause error
}

func (e *refusal) Error() string {
	return e.message
}

func (e *refusal) Unwrap() error {
	return e.cause
}

// refused turns the library's error for query into a refusal. The library exports the code and the offset; the
// message is what follows the code's own text.
func refused(err error, query string) *refusal {
	out := &refusal{code: sqlite.ErrCode(err), message: err.Error()}
	generic := out.code.Message()
	if _, after, found := strings.Cut(out.message, generic+": "); found {
		out.message = after
	} else if strings.HasSuffix(out.message, generic) {
		out.message = generic
	}
	if offset, ok := sqlite.ErrorOffset(err); ok && offset <= len(query) {
		out.position = uint32(utf8.RuneCountInString(query[:offset])) + 1
	}
	return out
}
