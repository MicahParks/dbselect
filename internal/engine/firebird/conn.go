package firebird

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
	"unicode"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/nakagami/firebirdsql"
)

var (
	errTransactionOpen = errors.New("a transaction is open: COMMIT or ROLLBACK it first")
	errOption          = errors.New("SET TRANSACTION takes READ ONLY, READ WRITE, WAIT, NO WAIT, SNAPSHOT, SNAPSHOT TABLE STABILITY, and READ COMMITTED, READ ONLY and NO WAIT with READ COMMITTED alone")
)

// connector opens the driver's connections, each wrapped (conn) and its attachment's id read.
type connector struct {
	driver.Connector
	// open are the attachments the DB holds open: its pool's and its consoles'.
	open *sqldb.IDs[int64]
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	out := &conn{inner: inner, open: c.open}
	if out.id, err = out.attachment(ctx); err != nil {
		_ = inner.Close()
		return nil, err
	}
	c.open.Add(out.id)
	return out, nil
}

// conn is one of the driver's connections. The driver commits a statement outside a transaction by COMMIT
// RETAINING, which keeps a refused commit's work in the connection's transaction, and it cannot run COMMIT,
// ROLLBACK, or SET TRANSACTION as SQL: each breaks its transaction handle. So conn runs a statement outside a
// transaction in one of its own, committed after it or rolled back, and runs those three statements itself, as
// isql does: SET TRANSACTION holds a transaction across statements until COMMIT or ROLLBACK.
type conn struct {
	inner driver.Conn
	open  *sqldb.IDs[int64]
	id    int64
	// tx is the transaction statements run in: one SET TRANSACTION began (held), or database/sql's.
	tx   driver.Tx
	held bool
	// over ends the wait for the answer to the commit of a transaction that begin began.
	over context.CancelFunc
}

var (
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.Validator          = (*conn)(nil)
	_ driver.NamedValueChecker  = (*conn)(nil)
)

// attachment reads the connection's attachment id, in a transaction of its own.
func (c *conn) attachment(ctx context.Context) (int64, error) {
	rows, err := c.QueryContext(ctx, "SELECT CURRENT_CONNECTION FROM RDB$DATABASE", nil)
	if err != nil {
		return 0, err
	}
	dest := []driver.Value{nil}
	err = rows.Next(dest)
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	id, ok := dest[0].(int64)
	if !ok {
		return 0, fmt.Errorf("the attachment's id is a %T", dest[0])
	}
	return id, nil
}

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.inner.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *conn) Close() error {
	c.open.Remove(c.id)
	return c.inner.Close()
}

func (c *conn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx is database/sql's transaction: its statements run in it.
func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.tx != nil {
		return nil, errTransactionOpen
	}
	tx, err := c.inner.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	c.tx = tx
	return ended{conn: c}, nil
}

// ended is database/sql's transaction, which the connection forgets as it ends.
type ended struct{ conn *conn }

func (e ended) Commit() error   { return e.conn.end(context.Background(), true) }
func (e ended) Rollback() error { return e.conn.end(context.Background(), false) }

// end commits or rolls back the transaction statements run in. The driver rolls back a commit the server refused.
func (c *conn) end(ctx context.Context, commit bool) error {
	tx, over := c.tx, c.over
	c.tx, c.over, c.held = nil, nil, false
	if tx == nil {
		return nil
	}
	if commit && over != nil {
		defer context.AfterFunc(ctx, over)()
	}
	if commit {
		return tx.Commit()
	}
	return tx.Rollback()
}

// commit is end's by engine.Commit: a transaction whose time is over is rolled back.
func (c *conn) commit(ctx context.Context) error {
	err := engine.Commit(ctx, func(ctx context.Context) error { return c.end(ctx, true) }, func(err error) bool { return describe(err) != nil })
	if c.tx != nil {
		_ = c.end(ctx, false)
	}
	return err
}

// begin begins a transaction that statements run in. The driver bounds a transaction's commit by the context it
// began in, which for a statement's transaction or a tab's ends with the statement: so it begins outside it.
func (c *conn) begin(ctx context.Context, opts driver.TxOptions) error {
	if c.tx != nil {
		return errTransactionOpen
	}
	began, over := context.WithCancel(context.WithoutCancel(ctx))
	tx, err := c.inner.(driver.ConnBeginTx).BeginTx(began, opts)
	if err != nil {
		over()
		return c.kept(err)
	}
	c.tx, c.over = tx, over
	return nil
}

// hold begins a transaction that statements run in until COMMIT or ROLLBACK: SET TRANSACTION's.
func (c *conn) hold(ctx context.Context, opts driver.TxOptions) error {
	if err := c.begin(ctx, opts); err != nil {
		return err
	}
	c.held = true
	return nil
}

// holding reports a transaction SET TRANSACTION began.
func (c *conn) holding() bool {
	return c.held
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if handled, err := c.control(ctx, query); handled {
		return driver.ResultNoRows, err
	}
	ctx, _ = engine.StopsWith(ctx)
	exec := c.inner.(driver.ExecerContext)
	if c.tx != nil {
		result, err := exec.ExecContext(ctx, query, args)
		return result, c.kept(err)
	}
	if err := c.begin(ctx, driver.TxOptions{}); err != nil {
		return nil, err
	}
	result, err := exec.ExecContext(ctx, query, args)
	if err != nil {
		_ = c.end(ctx, false)
		return nil, sqldb.NotKept{Err: c.kept(err)}
	}
	return result, c.kept(c.commit(ctx))
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if handled, err := c.control(ctx, query); handled {
		return noRows{}, err
	}
	ctx, _ = engine.StopsWith(ctx)
	queryer := c.inner.(driver.QueryerContext)
	own := c.tx == nil
	if own {
		if err := c.begin(ctx, driver.TxOptions{}); err != nil {
			return nil, err
		}
	}
	inner, err := queryer.QueryContext(ctx, query, args)
	if err != nil {
		if own {
			_ = c.end(ctx, false)
			return nil, sqldb.NotKept{Err: c.kept(err)}
		}
		return nil, c.kept(err)
	}
	found, _ := ctx.Value(encodedKey{}).(*encoded)
	return &rows{Rows: inner, conn: c, commit: own, ctx: ctx, encoded: found}, nil
}

// kept is err without the driver's ErrBadConn while the wire is in step. The driver evicts a connection whose
// statement's context ended, but the cancel it sends leaves the connection and its transaction as they were, and
// database/sql would close a console for it.
func (c *conn) kept(err error) error {
	if err == nil || !errors.Is(err, driver.ErrBadConn) || !c.IsValid() {
		return err
	}
	return stripped{err}
}

// stripped is an error with every ErrBadConn it wraps taken out.
type stripped struct{ error }

func (s stripped) Unwrap() []error {
	var out []error
	var walk func(error)
	walk = func(err error) {
		switch e := err.(type) {
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				walk(inner)
			}
		default:
			if err != driver.ErrBadConn {
				out = append(out, err)
			}
		}
	}
	walk(s.error)
	return out
}

// rows are a statement's rows, committed once closed where they are in a transaction of their own.
type rows struct {
	driver.Rows
	conn   *conn
	commit bool
	ctx    context.Context
	// encoded is told of each value, where the caller asked.
	encoded *encoded
}

func (r *rows) Next(dest []driver.Value) error {
	err := r.Rows.Next(dest)
	if errors.Is(err, io.EOF) {
		return err
	}
	if err == nil {
		r.encoded.row(dest)
	}
	return r.conn.kept(err)
}

func (r *rows) Close() error {
	err := r.conn.kept(r.Rows.Close())
	if !r.commit {
		return err
	}
	if err != nil {
		_ = r.conn.end(r.ctx, false)
		return err
	}
	return r.conn.kept(r.conn.commit(r.ctx))
}

// ColumnTypeDatabaseTypeName and the rest pass on the driver's column types, which database/sql finds by
// assertion.
func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	name := r.Rows.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(i)
	subType, ok := r.subType(i)
	switch {
	case !ok:
	case name == "BLOB":
		return blobName + strconv.Itoa(subType)
	case subType == octets && (name == "TEXT" || name == "VARYING" || name == "CSTRING"):
		return name + octetsName
	}
	return name
}

const (
	// octets is the character set of text that is bytes.
	octets     = 1
	octetsName = " OCTETS"
	blobName   = "BLOB SUB_TYPE "
)

// subType is a BLOB's kind and the character set of text, which the driver reads and does not tell.
func (r *rows) subType(i int) (int, bool) {
	v := reflect.Indirect(reflect.ValueOf(r.Rows))
	for _, name := range []string{"stmt", "resultXsqlda"} {
		if v.Kind() != reflect.Struct {
			return 0, false
		}
		v = reflect.Indirect(v.FieldByName(name))
	}
	if v.Kind() != reflect.Slice || i >= v.Len() || v.Index(i).Kind() != reflect.Struct {
		return 0, false
	}
	sub := v.Index(i).FieldByName("sqlsubtype")
	if !sub.IsValid() || !sub.CanInt() {
		return 0, false
	}
	return int(sub.Int()), true
}

func (r *rows) ColumnTypeLength(i int) (int64, bool) {
	return r.Rows.(driver.RowsColumnTypeLength).ColumnTypeLength(i)
}

func (r *rows) ColumnTypeNullable(i int) (bool, bool) {
	return r.Rows.(driver.RowsColumnTypeNullable).ColumnTypeNullable(i)
}

func (r *rows) ColumnTypePrecisionScale(i int) (int64, int64, bool) {
	return r.Rows.(driver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(i)
}

func (r *rows) ColumnTypeScanType(i int) reflect.Type {
	return r.Rows.(driver.RowsColumnTypeScanType).ColumnTypeScanType(i)
}

// noRows is the result of a statement conn ran itself.
type noRows struct{}

func (noRows) Columns() []string         { return nil }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return io.EOF }

func (c *conn) Ping(ctx context.Context) error {
	return c.inner.(driver.Pinger).Ping(ctx)
}

func (c *conn) IsValid() bool {
	return c.inner.(driver.Validator).IsValid()
}

func (c *conn) CheckNamedValue(nv *driver.NamedValue) error {
	return c.inner.(driver.NamedValueChecker).CheckNamedValue(nv)
}

// control runs COMMIT, ROLLBACK, and SET TRANSACTION, which the driver cannot. ROLLBACK TO SAVEPOINT is the
// server's.
func (c *conn) control(ctx context.Context, query string) (bool, error) {
	words := leadingWords(query)
	switch {
	case isEnd(words, "COMMIT"):
		return true, c.commit(ctx)
	case isEnd(words, "ROLLBACK"):
		return true, c.end(ctx, false)
	case len(words) >= 2 && words[0] == "SET" && words[1] == "TRANSACTION":
		opts, err := transactionOptions(words[2:])
		if err != nil {
			return true, err
		}
		return true, c.hold(ctx, opts)
	}
	return false, nil
}

// isEnd is COMMIT or ROLLBACK, with WORK or without.
func isEnd(words []string, verb string) bool {
	return len(words) >= 1 && words[0] == verb && (len(words) == 1 || len(words) == 2 && words[1] == "WORK")
}

// leadingWords are a statement's words in upper case, past its comments, up to its first other character.
func leadingWords(query string) []string {
	var words []string
	s := strings.TrimSpace(query)
	for s != "" {
		switch {
		case strings.HasPrefix(s, "--"):
			_, s, _ = strings.Cut(s, "\n")
		case strings.HasPrefix(s, "/*"):
			var found bool
			if _, s, found = strings.Cut(s, "*/"); !found {
				return words
			}
		default:
			end := strings.IndexFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && r != '_' })
			if end == 0 {
				return words
			}
			if end < 0 {
				end = len(s)
			}
			words = append(words, strings.ToUpper(s[:end]))
			s = s[end:]
		}
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
	}
	return words
}

// transactionOptions reads SET TRANSACTION's options into what the driver can begin: READ COMMITTED, read-only
// or not and with NO WAIT or not, SNAPSHOT, and SNAPSHOT TABLE STABILITY, each read-write and waiting. SNAPSHOT
// is the default, as Firebird's.
func transactionOptions(words []string) (driver.TxOptions, error) {
	isolation, readOnly, noWait := sql.LevelRepeatableRead, false, false
	for len(words) > 0 {
		word := words[0]
		words = words[1:]
		// takes consumes the words given when they come next.
		takes := func(want ...string) bool {
			if len(words) < len(want) {
				return false
			}
			for i, w := range want {
				if words[i] != w {
					return false
				}
			}
			words = words[len(want):]
			return true
		}
		switch {
		case word == "ISOLATION" && takes("LEVEL"):
		case word == "READ" && takes("ONLY"):
			readOnly = true
		case word == "READ" && takes("WRITE"):
			readOnly = false
		case word == "READ" && takes("COMMITTED"):
			isolation = sql.LevelReadCommitted
			_ = takes("RECORD_VERSION") || takes("READ", "CONSISTENCY")
		case word == "SNAPSHOT" && takes("TABLE", "STABILITY"), word == "SNAPSHOT" && takes("TABLE"):
			isolation = sql.LevelSerializable
		case word == "SNAPSHOT":
			isolation = sql.LevelRepeatableRead
		case word == "WAIT":
			noWait = false
		case word == "NO" && takes("WAIT"):
			noWait = true
		default:
			return driver.TxOptions{}, unsupportedOption(word)
		}
	}
	switch {
	case (readOnly || noWait) && isolation != sql.LevelReadCommitted:
		return driver.TxOptions{}, fmt.Errorf("the driver begins a READ ONLY or NO WAIT transaction only READ COMMITTED: %w", errOption)
	case noWait:
		return driver.TxOptions{Isolation: driver.IsolationLevel(firebirdsql.LevelReadCommittedNoWait), ReadOnly: readOnly}, nil
	}
	return driver.TxOptions{Isolation: driver.IsolationLevel(isolation), ReadOnly: readOnly}, nil
}

func unsupportedOption(option string) error {
	return fmt.Errorf("the driver cannot begin a transaction with %s: %w", option, errOption)
}

// raw is the wrapped connection under a console's database/sql one.
func raw(c *sql.Conn, fn func(*conn) error) error {
	return c.Raw(func(dc any) error {
		w, ok := dc.(*conn)
		if !ok {
			return fmt.Errorf("the connection is a %T", dc)
		}
		return fn(w)
	})
}

// readOnly holds a read-only transaction READ COMMITTED for one statement: Firebird refuses it a write, a
// transaction's DDL, and an autonomous transaction's write. It is rolled back after.
func readOnly(ctx context.Context, c *sql.Conn, _ string) (func(context.Context) error, error) {
	restore := func(ctx context.Context) error {
		return raw(c, func(w *conn) error { return w.end(ctx, false) })
	}
	return restore, raw(c, func(w *conn) error { return w.begin(ctx, driver.TxOptions{ReadOnly: true}) })
}
