package postgres

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgreSQL finds an operator or a function by its name along search_path, and prefers one of exactly the types given
// to a built-in one it would have to cast for: public."="(oid, regclass), which any login that may create in public can
// make, and which then runs as whoever compares an oid with a regclass. So what the app asks of the catalog is resolved
// with pg_catalog alone on the path (asking), and what it runs on a customer's tables, whose triggers and the functions
// in their views need their own path, names each operator, function, and type by its schema (Dialect.Builtin).

// pathPortal reads the session's search_path once and sets three values from it, a row each, for its transaction alone:
// pg_catalog, by which a statement is then resolved; the path the session has, by which it then runs, so that the names
// it prints are written as the session writes them; and that path again, for what the transaction does next.
const (
	pathPortal = "dbselect_path"
	pathSQL    = `SELECT pg_catalog.set_config('search_path', p.path, true) FROM pg_catalog.unnest(ARRAY['pg_catalog, pg_temp',
  %s, pg_catalog.current_setting('search_path')]) p(path)`
	ownPath = `pg_catalog.current_setting('search_path')`
	// rulePath leaves out a pg_catalog the path names, which is then looked in first.
	rulePath = `pg_catalog.regexp_replace(pg_catalog.regexp_replace(pg_catalog.current_setting('search_path'),
    '^[[:space:]]*"?pg_catalog"?[[:space:]]*(,|$)', ''), ',[[:space:]]*"?pg_catalog"?[[:space:]]*(?=,|$)', '', 'g')`
)

var (
	pathsSQL     = fmt.Sprintf(pathSQL, ownPath)
	rulePathsSQL = fmt.Sprintf(pathSQL, rulePath)
	// printsRule is a statement by which PostgreSQL itself queries pg_rewrite, with bare operators, by the path it runs by.
	printsRule = regexp.MustCompile(`pg_get_(view|rule)def`)
)

// sendAsked sends sql to be resolved and planned with pg_catalog alone on the path and run by the session's own, at most
// limit rows of it where limit is not 0. It is one round trip and, outside a transaction, one of its own, so that the
// session's settings are as they were at its end, through a pooler too. Its replies are sql's from RowDescription or
// NoData to CommandComplete or PortalSuspended.
func sendAsked(fe *pgproto3.Frontend, sql string, types []uint32, values [][]byte, limit uint32) {
	paths := pathsSQL
	if printsRule.MatchString(sql) {
		paths = rulePathsSQL
	}
	fe.SendParse(&pgproto3.Parse{Query: paths})
	fe.SendBind(&pgproto3.Bind{DestinationPortal: pathPortal})
	next := &pgproto3.Execute{Portal: pathPortal, MaxRows: 1}
	fe.SendExecute(next)
	// A portal runs the plan it was bound with, whatever the path is by then.
	fe.SendParse(&pgproto3.Parse{Query: sql, ParameterOIDs: types})
	fe.SendBind(&pgproto3.Bind{Parameters: values})
	fe.SendExecute(next)
	fe.SendDescribe(&pgproto3.Describe{ObjectType: 'P'})
	fe.SendExecute(&pgproto3.Execute{MaxRows: limit})
	fe.SendClose(&pgproto3.Close{ObjectType: 'P'})
	fe.SendExecute(next)
	fe.SendClose(&pgproto3.Close{ObjectType: 'P', Name: pathPortal})
}

// asking is the pool, and askingTx a transaction, whose every query is one the app itself asks of the catalog: each name
// in it is pg_catalog's, whatever another login made, while a name in a value, which it reads as it runs, and a name it
// prints are the session's. What is sent past them, by Exec and by pgconn, is resolved by the session's own path.
type (
	asking struct {
		*pgxpool.Pool
		d *DB
	}
	askingTx struct {
		pgx.Tx
		d *DB
	}
)

func (p *asking) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	conn, err := p.Acquire(ctx)
	if err != nil {
		return &asked{err: err, done: true}, err
	}
	return p.d.ask(ctx, conn.Conn(), conn, sql, args)
}

func (p *asking) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	rows, _ := p.Query(ctx, sql, args...)
	return askedRow{rows}
}

func (p *asking) Begin(ctx context.Context) (pgx.Tx, error) {
	return p.BeginTx(ctx, pgx.TxOptions{})
}

func (p *asking) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	tx, err := p.Pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return askingTx{tx, p.d}, nil
}

func (t askingTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.d.ask(ctx, t.Conn(), nil, sql, args)
}

func (t askingTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	rows, _ := t.Query(ctx, sql, args...)
	return askedRow{rows}
}

func (t askingTx) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := t.Tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return askingTx{tx, t.d}, nil
}

// ask runs a catalog query on conn, which goes back to the pool, where it is lent, once its rows are closed or read to
// their end.
func (d *DB) ask(ctx context.Context, conn *pgx.Conn, lent *pgxpool.Conn, sql string, args []any) (pgx.Rows, error) {
	if d.cockroach {
		// It has no operators but its own.
		rows, err := conn.Query(ctx, sql, args...)
		out := &released{Rows: rows, lent: lent}
		if err != nil {
			// Nobody closes the rows of a query that failed.
			out.release()
		}
		return out, err
	}
	a := &asked{conn: conn, lent: lent}
	var built pgx.ExtendedQueryBuilder
	if err := built.Build(conn.TypeMap(), nil, args); err != nil {
		a.end(err)
		return a, err
	}
	a.ask(ctx, conn.PgConn(), sql, built.ParamValues)
	return a, a.err
}

// askRaw is every row of a catalog query on pc, as the server writes each value in text.
func (d *DB) askRaw(ctx context.Context, pc *pgconn.PgConn, sql string, args ...[]byte) ([][][]byte, error) {
	if d.cockroach {
		read := pc.ExecParams(ctx, sql, args, nil, nil, nil).Read()
		return read.Rows, read.Err
	}
	a := &asked{}
	a.ask(ctx, pc, sql, args)
	var rows [][][]byte
	for a.Next() {
		row := make([][]byte, len(a.values))
		for i, v := range a.values {
			row[i] = bytes.Clone(v)
		}
		rows = append(rows, row)
	}
	return rows, a.err
}

// asked are the rows of a catalog query.
type asked struct {
	conn    *pgx.Conn
	lent    *pgxpool.Conn
	replies *replies
	// fields is nil until the query's own replies begin, and told is set once they have ended.
	fields []pgconn.FieldDescription
	told   bool
	values [][]byte
	tag    pgconn.CommandTag
	err    error
	done   bool
}

var _ pgx.Rows = (*asked)(nil)

// ask sends the query and reads to where its own replies begin, or to its refusal.
func (a *asked) ask(ctx context.Context, pc *pgconn.PgConn, sql string, args [][]byte) {
	if err := ctx.Err(); err != nil {
		a.end(err)
		return
	}
	sendAsked(pc.Frontend(), sql, nil, args, 0)
	pc.Frontend().SendSync(&pgproto3.Sync{})
	var err error
	if a.replies, err = flushed(ctx, pc); err != nil {
		a.end(err)
		return
	}
	for a.fields == nil && !a.done {
		a.read()
	}
}

// read takes the next reply.
func (a *asked) read() {
	a.values = nil
	msg, err := a.replies.next()
	if err != nil {
		a.end(err)
		return
	}
	switch msg := msg.(type) {
	case *pgproto3.RowDescription:
		a.fields = fieldsOf(msg)
	case *pgproto3.NoData:
		a.fields = []pgconn.FieldDescription{}
	case *pgproto3.DataRow:
		if a.fields != nil && !a.told {
			a.values = msg.Values
		}
	case *pgproto3.CommandComplete:
		if a.fields != nil && !a.told {
			a.tag, a.told = pgconn.NewCommandTag(string(msg.CommandTag)), true
		}
	case *pgproto3.ErrorResponse:
		if a.err == nil {
			a.err = pgconn.ErrorResponseToPgError(msg)
		}
	case *pgproto3.ReadyForQuery:
		a.end(a.err)
	}
}

// end is the last reply, or the connection's end.
func (a *asked) end(err error) {
	if a.done {
		return
	}
	a.err, a.done, a.values = err, true, nil
	if a.replies != nil {
		a.replies.close()
	}
	if a.lent != nil {
		a.lent.Release()
	}
}

func (a *asked) Next() bool {
	for !a.done {
		if a.read(); a.values != nil {
			return true
		}
	}
	return false
}

func (a *asked) Close() {
	for !a.done {
		a.read()
	}
}

func (a *asked) Err() error                                   { return a.err }
func (a *asked) CommandTag() pgconn.CommandTag                { return a.tag }
func (a *asked) FieldDescriptions() []pgconn.FieldDescription { return a.fields }
func (a *asked) RawValues() [][]byte                          { return a.values }
func (a *asked) Conn() *pgx.Conn                              { return a.conn }
func (a *asked) TypeMap() *pgtype.Map                         { return a.conn.TypeMap() }

func (a *asked) Scan(dest ...any) error {
	if scanner, ok := dest[0].(pgx.RowScanner); ok && len(dest) == 1 {
		return scanner.ScanRow(a)
	}
	err := pgx.ScanRow(a.conn.TypeMap(), a.fields, a.values, dest...)
	if err != nil {
		a.Close()
		a.err = err
	}
	return err
}

func (a *asked) Values() ([]any, error) {
	out := make([]any, len(a.values))
	for i := range out {
		if err := a.conn.TypeMap().Scan(a.fields[i].DataTypeOID, a.fields[i].Format, a.values[i], &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// askedRow is the first of rows.
type askedRow struct {
	rows pgx.Rows
}

func (r askedRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		return errOr(r.rows.Err(), pgx.ErrNoRows)
	}
	if err := r.rows.Scan(dest...); err != nil {
		return err
	}
	r.rows.Close()
	return r.rows.Err()
}

func errOr(err, other error) error {
	if err != nil {
		return err
	}
	return other
}

// askOn is one row of a catalog query on a connection that is held.
func (d *DB) askOn(ctx context.Context, conn *pgx.Conn, sql string, args ...any) pgx.Row {
	rows, _ := d.ask(ctx, conn, nil, sql, args)
	return askedRow{rows}
}

// released gives lent back to the pool once its rows are read.
type released struct {
	pgx.Rows
	lent *pgxpool.Conn
	once sync.Once
}

func (r *released) Next() bool {
	more := r.Rows.Next()
	if !more {
		r.release()
	}
	return more
}

func (r *released) Close() {
	r.Rows.Close()
	r.release()
}

func (r *released) release() {
	if r.lent != nil {
		r.once.Do(r.lent.Release)
	}
}

// replies are what the server answers to messages the app sent itself, past pgx, read to ReadyForQuery. A context that
// ends stops the statement on the server by a cancel request, as it does a ResultReader's, and its replies are still
// read to their end: the connection is left ready or closed, never mid-statement.
type replies struct {
	pc *pgconn.PgConn
	// interrupt stops the statement, and ended settles a stop under way.
	interrupt func()
	ended     func()
}

// flushed sends what pc's frontend holds and begins to read what comes back.
func flushed(ctx context.Context, pc *pgconn.PgConn) (*replies, error) {
	if err := pc.Frontend().Flush(); err != nil {
		hangUp(pc)
		return nil, err
	}
	stop := canceler{conn: pc, hangUpAfter: 2 * cancelFor}
	var interrupted bool
	var once sync.Once
	interrupt := func() {
		once.Do(func() {
			interrupted = true
			stop.HandleCancel(ctx)
		})
	}
	unwatch := context.AfterFunc(ctx, interrupt)
	return &replies{pc: pc, interrupt: interrupt, ended: func() {
		unwatch()
		// Waits for an interrupt under way, and keeps one from beginning after it.
		once.Do(func() {})
		if interrupted {
			stop.HandleUnwatchAfterCancel()
		}
	}}, nil
}

func (r *replies) next() (pgproto3.BackendMessage, error) {
	msg, err := r.pc.ReceiveMessage(context.Background())
	if err != nil {
		hangUp(r.pc)
	}
	return msg, err
}

func (r *replies) close() {
	r.ended()
}

func fieldsOf(msg *pgproto3.RowDescription) []pgconn.FieldDescription {
	out := make([]pgconn.FieldDescription, len(msg.Fields))
	for i, f := range msg.Fields {
		out[i] = pgconn.FieldDescription{Name: string(f.Name), TableOID: f.TableOID, TableAttributeNumber: f.TableAttributeNumber,
			DataTypeOID: f.DataTypeOID, DataTypeSize: f.DataTypeSize, TypeModifier: f.TypeModifier, Format: f.Format}
	}
	return out
}
