package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// farSessions bounds the pool of a file on a server: each connection is an SSH session, of which sshd allows ten on a
// login, its MaxSessions, shared with every console, every other database on it, and each one's keeper.
const farSessions = 3

// farConnector opens a file on a server through the sqlite3 there.
type farConnector struct {
	start    starter
	file     string
	readOnly bool
	// whole carries every read whole (farConn.whole), for a connection that runs what a customer wrote.
	whole  bool
	keeper *keeper
}

var (
	_ driver.Connector       = farConnector{}
	_ driver.QueryerContext  = (*farConn)(nil)
	_ driver.ExecerContext   = (*farConn)(nil)
	_ driver.ConnBeginTx     = (*farConn)(nil)
	_ driver.Validator       = (*farConn)(nil)
	_ driver.SessionResetter = (*farConn)(nil)
)

func (c farConnector) Connect(ctx context.Context) (driver.Conn, error) {
	s, err := c.shell(ctx, c.readOnly)
	if err != nil {
		return nil, err
	}
	return &farConn{from: c, s: s}, nil
}

func (c farConnector) shell(ctx context.Context, readOnly bool) (*shell, error) {
	s, err := openShell(ctx, c.start, c.file, readOnly)
	if err == nil {
		s.keeper = c.keeper
	}
	return s, err
}

func (c farConnector) Driver() driver.Driver { return c }

func (c farConnector) Open(string) (driver.Conn, error) { return c.Connect(context.Background()) }

// farConn is one sqlite3 on the server.
type farConn struct {
	from farConnector
	s    *shell
	// holds is a session with something of its own that ending it would lose: a setting, an attached file, or a
	// temporary table.
	holds bool
	// gone is why the connection is lost.
	gone error
}

func (c *farConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("sqlite: a statement is run, not prepared ahead")
}

func (c *farConn) Close() error {
	if c.s != nil {
		c.s.close()
		c.s = nil
	}
	c.gone = &lostError{"the connection is closed"}
	return nil
}

func (c *farConn) IsValid() bool {
	return c.gone == nil && c.s != nil && c.s.ended == nil
}

// ResetSession finds a session the server ended while it was idle, so the pool opens another.
func (c *farConn) ResetSession(context.Context) error {
	if c.ended(); !c.IsValid() {
		return driver.ErrBadConn
	}
	return nil
}

// ended notes a session whose process has left.
func (c *farConn) ended() {
	if c.s == nil || c.s.ended != nil {
		return
	}
	select {
	case <-c.s.p.Exited():
		_ = c.end(c.s, c.s.open, c.s.lost())
	default:
	}
}

func (c *farConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *farConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE", nil); err != nil {
		return nil, err
	}
	return farTx{ctx, c}, nil
}

type farTx struct {
	// ctx is the transaction's, which bounds the wait for its commit.
	ctx context.Context
	c   *farConn
}

// Commit leaves no transaction behind: one the file's readers kept from ending is rolled back.
func (t farTx) Commit() error {
	_, err := t.c.ExecContext(t.ctx, "COMMIT", nil)
	if errors.Is(err, engine.ErrConnectionLost) {
		return &lostError{"the connection to the server's sqlite3 was lost"}
	}
	if err != nil {
		_ = t.Rollback()
	}
	return err
}

func (t farTx) Rollback() error {
	if t.c.s == nil || t.c.s.ended != nil || !t.c.s.open {
		return nil
	}
	_, err := t.c.ExecContext(context.Background(), "ROLLBACK", nil)
	return err
}

// session is the shell a statement runs on: a new one where the last was ended with nothing to lose.
func (c *farConn) session(ctx context.Context) (*shell, error) {
	if c.ended(); c.gone != nil {
		return nil, c.gone
	}
	if c.s != nil && c.s.ended == nil {
		return c.s, nil
	}
	return c.reopen(ctx, c.from.readOnly)
}

func (c *farConn) reopen(ctx context.Context, readOnly bool) (*shell, error) {
	if c.s != nil {
		c.s.close()
	}
	s, err := c.from.shell(ctx, readOnly)
	if err != nil {
		c.s = nil
		return nil, err
	}
	c.s = s
	return s, nil
}

// end is called with a statement's error. A session that ended is replaced at the next statement where it held
// nothing; else the connection is lost.
func (c *farConn) end(s *shell, open bool, err error) error {
	if s.ended == nil {
		return err
	}
	stopped := s.stopped.Load()
	if s.commits && errors.Is(err, engine.ErrConnectionLost) {
		// Neither a rollback nor a stop is known of one that may have committed.
		if err, stopped = error(&lostError{"the connection to the server's sqlite3 was lost"}), false; s.endedWell {
			err = nil
		}
	}
	if !open && !c.holds {
		if stopped && err != nil {
			return &refusal{code: sqlite.ResultInterrupt, message: "interrupted"}
		}
		return err
	}
	c.gone = s.ended
	if stopped && err != nil {
		return &lostError{"the server's sqlite3 ends its session with the statement it stops, so what was not committed is rolled back"}
	}
	return err
}

// keeps are the statements that leave nothing in a session but a transaction, which is read after each.
var keeps = []string{"SELECT", "VALUES", "WITH", "INSERT", "UPDATE", "DELETE", "REPLACE", "EXPLAIN", "BEGIN", "COMMIT", "END",
	"ROLLBACK", "SAVEPOINT", "RELEASE", "DROP", "ALTER", "ANALYZE", "REINDEX", "VACUUM"}

func (c *farConn) note(st shellText) {
	if st.verb() == "ATTACH" || st.verb() == "DETACH" {
		c.s.vetted = vetted{}
	}
	if slices.Contains(keeps, st.verb()) {
		return
	}
	if st.verb() == "CREATE" && !strings.Contains(strings.ToUpper(st.text), "TEMP") {
		return
	}
	c.holds = true
}

func (c *farConn) prepared(query string, args []driver.NamedValue) (shellText, error) {
	written, swaps, err := bound(query, args)
	if err != nil {
		return shellText{}, err
	}
	st, err := forShell(written)
	st.swaps = swaps
	var refused *refusal
	switch {
	case errors.As(err, &refused) && refused.position > 0:
		refused.position = uint32(utf8.RuneCountInString(written[:refused.position-1])) + 1
		st.origin(refused)
	case err == nil && len(swaps) > 0 && slices.Contains(keepsText, st.verb()):
		return st, refuse(0, "parameters are not allowed in this statement")
	}
	return st, err
}

// keepsText are the statements whose text SQLite keeps, or names a column after. It takes a parameter in only one, a
// table made of a query.
var keepsText = []string{"CREATE", "ALTER"}

// placed moves a refusal's position from the text sent to the text the customer wrote.
func placed(err error, st shellText) error {
	var refused *refusal
	if errors.As(err, &refused) && refused.position > 0 && st.text != "" {
		refused.position += uint32(st.skipped)
		st.origin(refused)
	}
	return err
}

func (c *farConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	st, err := c.prepared(query, args)
	if err != nil {
		return nil, err
	}
	s, err := c.session(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.vet(ctx, s, st); err != nil {
		return nil, err
	}
	n, err := c.exec(ctx, s, st)
	return driver.RowsAffected(n), placed(err, st)
}

func (c *farConn) exec(ctx context.Context, s *shell, st shellText) (int64, error) {
	c.note(st)
	open := s.open
	stop := c.watch(ctx, s)
	n, err := func() (int64, error) {
		if err := s.ask(st, changesSQL); err != nil {
			return 0, err
		}
		for {
			row, err := s.row(nil)
			if err != nil {
				return 0, s.why(st, err)
			}
			if row == nil {
				break
			}
		}
		refused := s.finish(st)
		if s.ended != nil {
			return 0, refused
		}
		n, err := s.number()
		if refused != nil {
			return 0, refused
		}
		return n, err
	}()
	stop()
	return n, c.end(s, open || s.open, err)
}

const changesSQL = "SELECT changes();"

// number reads the one whole number a statement returns.
func (s *shell) number() (int64, error) {
	var last []value
	for {
		row, err := s.row(nil)
		if err != nil {
			return 0, err
		}
		if row == nil {
			break
		}
		last = row
	}
	if said, err := s.said(); err != nil {
		return 0, err
	} else if said != "" || len(last) != 1 {
		return 0, fmt.Errorf("%w: a count", errOutput)
	}
	return strconv.ParseInt(last[0].text, 10, 64)
}

// watch interrupts s when ctx ends, until the func it returns is called, which waits for an interrupt under way.
func (c *farConn) watch(ctx context.Context, s *shell) func() {
	ctx, hear := engine.StopsWith(ctx)
	s.commits, s.endedWell = hear || engine.Committing(ctx), false
	wait := interruptFor
	if hear {
		wait = engine.CommitWait
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		s.stopped.Store(true)
		s.interruptIn(wait)
	})
	return func() {
		if !stop() {
			<-done
			_ = s.lost()
		}
	}
}

// printed is a float as an exact read has it, which a server's SQLite may round, or write as the app's does not. A far
// read has instead a token and the float's exact parts, or its digits where there is no function for them, and the
// driver writes it as the app's own does. The token is this process's alone, so no text a file holds reads as one.
const printed = "printf('%!.17g', "

var floatToken = newToken()

func (d *DB) farRead(read func(string) string) func(string) string {
	as := "'" + floatToken + "' || printf('%!.20g', "
	if d.bits {
		as = "'" + floatToken + "' || ieee754("
	}
	return func(expr string) string {
		const name = "\x00"
		return strings.ReplaceAll(strings.ReplaceAll(read(name), printed, as), name, expr)
	}
}

func floated(text string) string {
	class, written, ok := strings.Cut(text, floatToken)
	if !ok || len(class) > 1 {
		return text
	}
	f, err := strconv.ParseFloat(written, 64)
	if parts, ok := strings.CutPrefix(written, "ieee754("); ok {
		var mantissa int64
		var exponent int
		_, err = fmt.Sscanf(parts, "%d,%d)", &mantissa, &exponent)
		f = math.Ldexp(float64(mantissa), exponent)
	}
	if err != nil && !math.IsInf(f, 0) {
		return text
	}
	return class + own.text("SELECT "+printed+"?)", f)
}

type farRows struct {
	c       *farConn
	s       *shell
	st      shellText
	stop    func()
	columns []string
	// paired rows hold after each value the bytes of a text the shell cuts short, or of a float, else NULL.
	paired bool
	// short is a result that ends soon after the rows a caller keeps.
	short bool
	open  bool
	// next is a row that was read and not yet handed over.
	next []value
	// failed is what refused the row after next.
	failed error
	done   bool
	// classes is rows' own.
	classes *classes
}

var _ driver.RowsColumnTypeDatabaseTypeName = (*farRows)(nil)

// QueryContext runs any statement, and returns once its first row or its end is read, as conn's does.
func (c *farConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.rows(ctx, query, args)
	if err != nil {
		return nil, err
	}
	rows.classes = classesOf(ctx, rows)
	return rows, nil
}

func (c *farConn) rows(ctx context.Context, query string, args []driver.NamedValue) (*farRows, error) {
	st, err := c.prepared(query, args)
	if err != nil {
		return nil, err
	}
	s, err := c.session(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.vet(ctx, s, st); err != nil {
		return nil, err
	}
	if st.reads && st.text != changesSQL && (c.from.whole || sqldb.IsExact(ctx)) {
		rows, err := c.whole(ctx, s, st)
		if rows != nil || err != nil {
			return rows, err
		}
		// SQLite refused what names its columns, so it refuses the statement, and says why of the text itself.
		if s, err = c.session(ctx); err != nil {
			return nil, err
		}
		if err := c.vet(ctx, s, st); err != nil {
			return nil, err
		}
	}
	rows, err := c.query(ctx, s, st, false)
	if err != nil {
		return nil, placed(err, st)
	}
	rows.columns = st.named(rows.columns)
	return rows, nil
}

func (c *farConn) query(ctx context.Context, s *shell, st shellText, paired bool) (*farRows, error) {
	c.note(st)
	r := &farRows{c: c, s: s, st: st, paired: paired, open: s.open, stop: c.watch(ctx, s)}
	err := s.ask(st, "")
	if err == nil {
		var header []value
		if header, err = s.row(nil); err == nil {
			for _, name := range header {
				r.columns = append(r.columns, name.text)
			}
			if header == nil {
				err = r.end()
			} else {
				err = r.read()
			}
		} else {
			err = s.why(st, err)
		}
	}
	if err != nil {
		r.close()
		if err = c.end(s, r.open || s.open, err); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// whole runs a read so that the shell writes it exactly, which on its own it does not: it names no column of a result
// without rows, cuts text short at a zero byte, rounds a float, and has no way to end a result early but to end the session. So the
// columns are asked for first, by the read joined to one row and given none of its own, and then the read with, beside
// each column, the bytes of a text that holds a zero byte or of a float. LIMIT with OFFSET keeps SQLite from folding the read into
// the statement around it, which would work out each column more than once. A nil result is a read SQLite refuses.
func (c *farConn) whole(ctx context.Context, s *shell, st shellText) (*farRows, error) {
	inner := strings.TrimSuffix(st.text, ";")
	names, err := c.names(ctx, s, inner)
	if names == nil || err != nil {
		return nil, err
	}
	if len(names) > maxWhole {
		return nil, refuse(0, "a result of more than %d columns cannot be read from a server whole: name fewer", maxWhole)
	}
	result := "dbselect_" + s.token[len(s.token)-8:]
	columns, selected := make([]string, len(names)), make([]string, len(names))
	for i := range names {
		name := "c" + strconv.Itoa(i)
		columns[i] = name
		bits := ""
		if s.bits {
			bits = " WHEN 'real' THEN ieee754_to_blob(" + name + ")"
		}
		selected[i] = name + ", CASE typeof(" + name + ") WHEN 'text' THEN CASE WHEN instr(" + name + ", char(0)) > 0 THEN CAST(char(65279) || " + name + " AS BLOB) END" + bits + " END"
	}
	limit := -1
	if rows := sqldb.RowsRead(ctx); rows > 0 {
		limit = rows + 1
	}
	around, err := forShell("WITH " + result + " (" + strings.Join(columns, ", ") + ") AS (SELECT * FROM (\n" + inner + "\n) LIMIT " +
		strconv.Itoa(limit) + " OFFSET 0) SELECT " + strings.Join(selected, ", ") + " FROM " + result)
	if err != nil {
		return nil, err
	}
	around.words = st.words
	r, err := c.query(ctx, s, around, true)
	if err != nil {
		return nil, unplaced(err)
	}
	r.columns = st.named(names)
	r.short = limit > 0
	return r, nil
}

// unplaced drops a refusal's position, which is in the text around the customer's.
func unplaced(err error) error {
	var refused *refusal
	if errors.As(err, &refused) {
		refused.position = 0
	}
	return err
}

// maxWhole is half the columns SQLite returns.
const maxWhole = 999

func (c *farConn) names(ctx context.Context, s *shell, inner string) ([]string, error) {
	st, err := forShell("SELECT * FROM (SELECT 1) LEFT JOIN (SELECT * FROM (SELECT * FROM (\n" + inner + "\n) LIMIT -1 OFFSET 0) LIMIT 0)")
	if err != nil {
		return nil, nil
	}
	r, err := c.query(ctx, s, st, false)
	var refused *refusal
	if errors.As(err, &refused) && s.ended == nil && refused.code != sqlite.ResultInterrupt && refused.code != sqlite.ResultBusy {
		return nil, nil
	}
	if err != nil {
		return nil, unplaced(err)
	}
	r.short = true
	defer func() { _ = r.Close() }()
	if len(r.columns) < 2 {
		return nil, fmt.Errorf("%w: a result's columns", errOutput)
	}
	names := r.columns[1:]
	// A second column of one name is id:1 once it is read from a subquery.
	for i, name := range names {
		if at := strings.LastIndexByte(name, ':'); at > 0 && slices.Contains(names[:i], name[:at]) {
			if _, err := strconv.ParseUint(name[at+1:], 10, 64); err == nil {
				names[i] = name[:at]
			}
		}
	}
	return names, nil
}

func (r *farRows) read() error {
	row, err := r.s.row(r.next)
	if err != nil {
		return r.s.why(r.st, err)
	}
	if row == nil {
		return r.end()
	}
	r.next = row
	return nil
}

// end reads what follows the last row.
func (r *farRows) end() error {
	r.next, r.done = nil, true
	return r.s.finish(r.st)
}

func (r *farRows) close() {
	r.done = true
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
}

func (r *farRows) Columns() []string { return r.columns }

// Close leaves the session where its next statement can follow: what is left of a short result is read, and any other
// is interrupted, which ends the session.
func (r *farRows) Close() error {
	if r.stop == nil {
		return nil
	}
	var err error
	if !r.done && r.s.ended == nil {
		if r.short {
			for !r.done && err == nil {
				err = r.read()
			}
		} else {
			r.s.interrupt()
			_ = r.s.lost()
		}
	}
	r.close()
	_ = r.c.end(r.s, r.open || r.s.open, nil)
	return nil
}

func (r *farRows) Next(dest []driver.Value) error {
	if r.failed != nil {
		err := r.failed
		r.failed, r.done = nil, true
		r.close()
		return r.c.end(r.s, r.open || r.s.open, err)
	}
	if r.done {
		return io.EOF
	}
	step := 1
	if r.paired {
		step = 2
	}
	if len(r.next) != len(dest)*step {
		return fmt.Errorf("%w: a row of %d values", errOutput, len(r.next))
	}
	r.classes.row()
	for i := range dest {
		v := r.next[i*step]
		if r.paired && v.class == "REAL" {
			if f, ok := ieee(r.next[i*step+1].bytes); ok {
				v.float = f
			}
		} else if r.paired && r.next[i*step+1].class != "" {
			whole, err := unmarked(r.next[i*step+1].bytes)
			if err != nil {
				return err
			}
			v = value{class: "TEXT", text: whole}
		}
		switch v.class {
		case "":
			dest[i] = nil
		case "BLOB":
			dest[i] = v.bytes
		case "REAL":
			dest[i] = own.text("SELECT ?", v.float)
			r.classes.number(i)
		case "INTEGER":
			dest[i] = v.text
			r.classes.number(i)
		default:
			text := floated(v.text)
			dest[i] = text
			r.classes.string(i, text)
		}
	}
	if err := r.read(); err != nil {
		// The row in hand is handed over first, and what refused the next is the next call's.
		r.failed = err
	}
	return nil
}

// unmarked is the text of bytes in the database's encoding, which the byte order mark they start with tells.
func unmarked(raw []byte) (string, error) {
	if text, ok := bytes.CutPrefix(raw, []byte("\uFEFF")); ok {
		return string(text), nil
	}
	if len(raw) < 2 || len(raw)%2 != 0 {
		return "", fmt.Errorf("%w: a text's bytes", errOutput)
	}
	var order binary.ByteOrder = binary.LittleEndian
	if raw[0] == 0xFE {
		order = binary.BigEndian
	}
	units := make([]uint16, len(raw)/2-1)
	for i := range units {
		units[i] = order.Uint16(raw[2*i+2:])
	}
	return string(utf16.Decode(units)), nil
}

func (r *farRows) ColumnTypeDatabaseTypeName(index int) string {
	if r.done || r.next == nil {
		return ""
	}
	if r.paired {
		index *= 2
	}
	return r.next[index].class
}

// holdReadOnly runs what follows on a sqlite3 opened -readonly, which no statement undoes, and -safe, without which
// a query writes a file by a function of the shell's. query_only keeps a temporary table out too.
func (c *farConn) holdReadOnly(ctx context.Context) (func(context.Context) error, error) {
	kept := func(context.Context) error { return nil }
	s, err := c.session(ctx)
	if err != nil {
		return kept, err
	}
	if s.open || c.holds {
		return kept, refuse(0, "a read-only query cannot run in a session that holds a transaction or settings of its own")
	}
	if !s.safe {
		return kept, refuse(0, "the server's sqlite3, %s, cannot hold a query read-only: its -safe lets a query write files. Version 3.40.1 or later can", s.server)
	}
	if !s.readOnly {
		if _, err := c.reopen(ctx, true); err != nil {
			return kept, err
		}
	}
	bracket := func(on string) func(context.Context) error {
		return func(ctx context.Context) error {
			if c.s == nil || c.s.ended != nil {
				return nil
			}
			st, err := forShell("PRAGMA query_only = " + on)
			if err == nil {
				_, err = c.exec(ctx, c.s, st)
			}
			c.holds = false
			return err
		}
	}
	return func(ctx context.Context) error {
		if err := bracket("OFF")(ctx); err != nil {
			return err
		}
		if !c.from.readOnly {
			c.leave()
		}
		return nil
	}, bracket("ON")(ctx)
}

// leave ends the session, so the next statement opens another as the connection was opened.
func (c *farConn) leave() {
	if c.s != nil {
		c.s.close()
	}
}

func (c *farConn) transaction() (open bool, err error) {
	return c.gone == nil && c.s != nil && c.s.ended == nil && c.s.open, c.gone
}

// far runs fn on the connection where it is one to a server.
func far(c *sql.Conn, fn func(*farConn)) {
	_ = c.Raw(func(driverConn any) error {
		if f, ok := driverConn.(*farConn); ok {
			fn(f)
		}
		return nil
	})
}

// farProcess is a process over SSH.
type farProcess struct{ *sshtunnel.Process }

func (p farProcess) Write(b []byte) (int, error) { return p.Stdin.Write(b) }
func (p farProcess) Out() io.Reader              { return p.Stdout }
func (p farProcess) Err() io.Reader              { return p.Stderr }
func (p farProcess) End()                        { _ = p.Stdin.Close() }

// Signal asks sshd, which one before OpenSSH 7.9 ignores, then a kill of its own.
func (p farProcess) Signal(ctx context.Context, name string, pid int) {
	p.Process.Signal(name)
	select {
	case <-p.Exited():
		return
	case <-time.After(300 * time.Millisecond):
	}
	if pid > 1 {
		_ = p.Beside(ctx, "/bin/sh -c 'kill -"+name+" "+strconv.Itoa(pid)+"'")
	}
}

func farStarter(tunnel *sshtunnel.Tunnel) starter {
	return func(ctx context.Context, command string) (process, error) {
		p, err := tunnel.Start(ctx, command)
		if err != nil {
			return nil, err
		}
		return farProcess{p}, nil
	}
}
