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
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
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
	raw, err := sqlite.OpenConn(c.file, flags)
	if err != nil {
		return nil, refused(err, "")
	}
	raw.SetBusyTimeout(busyFor)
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
}

// begin readies the connection for a statement, and end lets its context go.
func (c *conn) begin(ctx context.Context) {
	c.raw.SetInterrupt(ctx.Done())
	if c.hosted != nil {
		c.hosted.Begin(ctx)
	}
}

func (c *conn) end() {
	c.raw.SetInterrupt(nil)
}

// refused is the error of a statement: the host's own where it ended it.
func (c *conn) refused(err error, query string) error {
	out := refused(err, query)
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

// closingMu keeps a connection from being given an authorizer while another closes. The library frees a connection
// first, then forgets the authorizer of its address, which may be the new one's by then: SQLite would call none.
var closingMu sync.Mutex

func closeConn(raw *sqlite.Conn) error {
	closingMu.Lock()
	defer closingMu.Unlock()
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

// readOnly brackets a read-only query. SQLite has no read-only transaction: query_only refuses a write, and a
// limit of no attached databases refuses ATTACH, which would open another file to read.
func readOnly(ctx context.Context, c *sql.Conn) (func(context.Context) error, error) {
	var restore func(context.Context) error
	var err error
	far(c, func(f *farConn) { restore, err = f.holdReadOnly(ctx) })
	if restore != nil {
		return func(ctx context.Context) (err error) {
			far(c, func(*farConn) { err = restore(ctx) })
			return err
		}, err
	}
	limit := func(databases int32) (was int32) {
		_ = c.Raw(func(driverConn any) error {
			was = driverConn.(*conn).raw.Limit(sqlite.LimitAttached, databases)
			return nil
		})
		return was
	}
	attached := limit(0)
	statements, err := sqldb.Bracket([]string{"PRAGMA query_only = ON"}, []string{"PRAGMA query_only = OFF"})(ctx, c)
	return func(ctx context.Context) error {
		limit(attached)
		return statements(ctx)
	}, err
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
}

var _ driver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)

func (r *rows) step() error {
	more, err := r.stmt.Step()
	if err != nil {
		r.done = true
		return r.conn.refused(err, r.query)
	}
	r.waiting, r.done = more, !more
	return nil
}

func (r *rows) Columns() []string {
	return r.columns
}

func (r *rows) Close() error {
	_ = r.stmt.Finalize()
	r.conn.end()
	return nil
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
		default:
			dest[i] = r.stmt.ColumnText(i)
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
