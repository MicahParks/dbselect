// Package sqldb is what the engines on database/sql share: reading results as text, streaming a query's
// statements, cancelling one, and editing rows in a transaction. It knows no driver.
package sqldb

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// A PlanReader converts the text a typed EXPLAIN returned on conn to its plan.
type PlanReader func(ctx context.Context, conn *sql.Conn, text string) (*dbselectv1.Plan, error)

// Kit is what one engine tells the shared machinery about itself.
type Kit struct {
	Dialect engine.Dialect
	Syntax  sqlsplit.Syntax
	// SyntaxOf is how conn's session reads text, where a setting changes that. Nil is Syntax on every one.
	SyntaxOf func(ctx context.Context, conn *sql.Conn, text string) (sqlsplit.Syntax, error)
	// Column describes a result column from the driver's name for its type.
	Column func(c *sql.ColumnType) *dbselectv1.ResultColumn
	// ReadOnly puts conn where query cannot write and returns what puts it back, which it returns even with an error,
	// as it is where it refuses the query itself. query is empty for a routine's call.
	ReadOnly func(ctx context.Context, conn *sql.Conn, query string) (restore func(context.Context) error, err error)
	// Vouched is ReadOnly for a query of ExecParams.Vouched, where an engine tells the two apart.
	Vouched func(ctx context.Context, conn *sql.Conn, query string) (restore func(context.Context) error, err error)
	// OneConnection is a pool of one connection that its one console takes over.
	OneConnection bool
	// ReadOnlyEach runs every statement of a console through ReadOnly, for a read-only session on a database
	// that holds a statement read-only and no session.
	ReadOnlyEach bool
	// Affected reports how many rows the statement that just ran on conn changed. verb is its first word.
	Affected func(ctx context.Context, conn *sql.Conn, verb string) (int64, error)
	// Transaction reports conn's transaction. A cancelled context stops a statement and keeps the connection.
	Transaction func(ctx context.Context, conn *sql.Conn) (dbselectv1.TransactionState, error)
	Describe    func(err error) *dbselectv1.QueryError
	// Ended reports the error a session ends with, which is no answer to its commit: that may have been kept before it.
	// Nil is none.
	Ended func(err error) bool
	// Unmade reports the error of a statement that was not run, or that the database said it stopped, where Describe knows
	// neither. Nil is none.
	Unmade func(err error) bool
	// Empty reports the refusal of a statement that held nothing for this server: MySQL's /*!99999 … */ alone.
	Empty func(err error) bool
	// MaxParams is the most parameters one statement takes.
	MaxParams int
	// TransactionalDDL says a schema change is rolled back with its transaction.
	TransactionalDDL bool
	// DDLTx are the options of that transaction.
	DDLTx *sql.TxOptions
	// SaveSession runs before schema changes that hold a statement with Session set, and Restore after them.
	SaveSession string
	// NoTransactions is a database that holds no transaction: its consoles are not Transactors, and Transaction
	// only tells a lost connection.
	NoTransactions bool
	// Savepoints are the engine's savepoint statements, standard SQL's when nil.
	Savepoints *Savepoints
	// Begin opens a transaction: BEGIN when empty.
	Begin string
	// Typed is the dialect for the parameters bound for a relation's columns, for a driver that converts no text
	// to a column's type: an edit's, a cascade's seed, and an import's. Dialect where nil.
	Typed func(ctx context.Context, schema, name string) (engine.Dialect, error)
	// EachTyped is the dialect each of updates is written in, where a value's type is its cell's own and not its column's,
	// as a sql_variant's is. Nil, and none, is the relation's for every one.
	EachTyped func(ctx context.Context, schema, name string, key []string, updates []*dbselectv1.RowUpdate) ([]engine.Dialect, error)
	// RowKey is the columns an edit finds a row of schema.name by, or none.
	RowKey func(ctx context.Context, schema, name string) ([]string, error)
	// Cascade is the engine's part of a cascade walk that reads the catalog on q, its transaction's own connection: the
	// pool may have no other. Its Dialect is the kit's.
	Cascade func(q Queryer) engine.Cascader
	// Session are statements run on a pooled connection before a transaction that writes what the customer typed, or a
	// file's values, and Restore those that put its session back after.
	Session, Restore []string
	// Keeps are a table's columns by name, for an engine that stores less of some values than it is given without a
	// word.
	Keeps func(ctx context.Context, schema, name string) (map[string]Column, error)
	// Explain returns query's plan, its parameters args; with analyze the statement runs, inside RolledBack. Nil is
	// no EXPLAIN.
	Explain func(ctx context.Context, conn *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error)
	// Binder writes a statement's :name placeholders as the driver's parameters, for an engine.ParameterBinder.
	Binder engine.Binder
	// BoundArgs is what the driver takes for a bound statement, where that is not each value once.
	BoundArgs func(b *engine.Bound) []any
	// Prepares is a driver that writes a query's arguments into its text unless the statement is prepared first.
	Prepares bool
	// PlanOf reads a statement typed as an EXPLAIN the engine draws as a tree: what converts the one value the
	// statement returned on conn, nil for any other statement. Nil draws none, and a typed EXPLAIN returns its rows.
	PlanOf func(query string) PlanReader
	// ValuesTyped has a value shown as bytes where it is bytes, whatever its column's type says: a SQLite column holds
	// both, and has the type of its first row's.
	ValuesTyped bool
	// TellsText has a text that reads as the bytes of no text are shown told from them by its class, for an engine whose
	// text holds bytes too.
	TellsText bool
	// Format writes a value the driver hands over typed, for an engine whose protocol sends no text. Nil scans
	// each value as the text the driver received.
	Format func(v any, column *sql.ColumnType) string
	// Inexact is why a value's text, written back to a column as it is shown, would store another value: Cell.inexact.
	Inexact func(v any, column *sql.ColumnType) string
	// Line is the line of the statement an error names, from 1, or zero. A refusal is marked at its first word.
	Line func(err error) int
	// At is the line of the statement an error names and the character on that line, each from 1, or zeros.
	At func(err error) (line, column int)
	// Changed runs an edit's statement and counts the rows it changed, for a driver whose count takes in a
	// trigger's. Nil is the driver's own count.
	Changed func(ctx context.Context, tx *sql.Tx, st engine.Statement) (int64, error)
	// OpenConsole readies a query tab's console when it opens: PlainConsole's is not.
	OpenConsole func(ctx context.Context, conn *sql.Conn) error
	// Commits is what query commits as the customer runs it next on conn, where the engine holds transactions.
	Commits func(conn *sql.Conn, query string, syntax sqlsplit.Syntax) engine.Commits
	// HidesAnswer is a driver that gives a canceled statement's context in place of its answer, so that Affected tells
	// one which had ended by then. Any other stops a statement as engine.StopsWith says, and passes its answer on.
	HidesAnswer bool
	// CommitsOnClose is a driver that commits a connection's open transaction as it closes it, as Oracle's logoff
	// does: a console rolls back first.
	CommitsOnClose bool
	// Offset is where in its statement an error was found, a byte offset from 0, or -1.
	Offset func(err error) int
	// ExecVerbs are the first words of statements the console runs through Exec, for a driver that reports the
	// rows a statement changed in its result alone. They return no rows, but where Returns says one does.
	ExecVerbs []string
	// Returns is a statement among ExecVerbs that returns rows all the same, as Firebird's RETURNING: it runs
	// through Query.
	Returns func(query string) bool
	// DefaultRow is what follows a table's name to insert a row of its defaults, where the dialect's EmptyInsert
	// cannot say it without the table's columns.
	DefaultRow func(ctx context.Context, schema, name string) (string, error)
	// Drains is a driver whose rows, closed or passed for the next result set, are first read to their end: a
	// result of a statement that only reads, left at the rows a run keeps, ends its statement on the server instead,
	// as a count limit does.
	Drains bool
	// Checks is a driver whose rows, closed before their last, say whether those read can stand.
	Checks bool
	// CanStop reports whether query, a statement that only reads, may end so on conn, on a driver that Drains: nil
	// where every one may. held is a connection that may hold a transaction.
	CanStop func(ctx context.Context, conn *sql.Conn, query string, held bool) (bool, error)
	// Answer is the queries that answer a command of the engine's own client, as SQL*Plus's DESCRIBE.
	Answer func(ctx context.Context, conn *sql.Conn, cmd *sqlsplit.Command) ([]Answer, error)
}

// Answer is a query of ours, or one of several, that answers a client's command.
type Answer struct {
	Query string
	Args  []any
	// Optional is one left out where it returns no rows.
	Optional bool
}

// Savepoints set, release, and roll back to a savepoint, each with %s for its name. An empty Release is a
// savepoint that needs none.
type Savepoints struct {
	Set, Release, RollbackTo string
}

var standardSavepoints = Savepoints{
	Set:        "SAVEPOINT %s",
	Release:    "RELEASE SAVEPOINT %s",
	RollbackTo: "ROLLBACK TO SAVEPOINT %s",
}

// savepoint is the engine's statements for the savepoint name.
func (r *Runner) savepoint(name string) Savepoints {
	s := standardSavepoints
	if r.kit.Savepoints != nil {
		s = *r.kit.Savepoints
	}
	named := Savepoints{Set: fmt.Sprintf(s.Set, name), RollbackTo: fmt.Sprintf(s.RollbackTo, name)}
	if s.Release != "" {
		named.Release = fmt.Sprintf(s.Release, name)
	}
	return named
}

// Query runs a statement and hands its rows to read, prepared first where prepare says so and it has arguments:
// they then travel apart from its text, on a driver that would write them into it.
func Query(ctx context.Context, conn *sql.Conn, prepare bool, query string, args []any, read func(*sql.Rows) error) error {
	rows, done, err := open(ctx, conn, prepare, query, args)
	if err != nil {
		return err
	}
	defer done()
	defer rows.Close()
	return read(rows)
}

// open is Query's rows; done lets go of the statement they came from, once they are closed.
func open(ctx context.Context, conn *sql.Conn, prepare bool, query string, args []any) (rows *sql.Rows, done func(), err error) {
	if !prepare || len(args) == 0 {
		rows, err = conn.QueryContext(ctx, query, args...)
		return rows, func() {}, err
	}
	stmt, err := conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	rows, err = stmt.QueryContext(ctx, args...)
	if err != nil {
		_ = stmt.Close()
		return nil, nil, err
	}
	return rows, func() { _ = stmt.Close() }, nil
}

// OneText reads the first row's one value as text.
func OneText(text *string) func(*sql.Rows) error {
	return func(rows *sql.Rows) error {
		if !rows.Next() {
			return errors.Join(rows.Err(), sql.ErrNoRows)
		}
		if err := rows.Scan(text); err != nil {
			return err
		}
		return rows.Close()
	}
}

type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Runner is one database's pool, which runs the app's own SQL, and the consoles it opens beside the pool for the
// customer's.
type Runner struct {
	db        *sql.DB
	connector driver.Connector
	kit       Kit
	runs      engine.Runs[*engine.Running]
}

// New takes the pool and the connector it opens connections with, which opens each console's.
func New(db *sql.DB, connector driver.Connector, kit Kit) *Runner {
	return &Runner{db: db, connector: connector, kit: kit}
}

func Args(cells []*dbselectv1.Cell) []any {
	out := make([]any, len(cells))
	for i, c := range cells {
		out[i] = engine.Arg(c)
	}
	return out
}

func TextArgs(args []string) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a
	}
	return out
}

// ReadAll runs one statement and returns its whole result as text.
func (r *Runner) ReadAll(ctx context.Context, q Queryer, query string, args ...any) (*dbselectv1.ResultSet, error) {
	return r.ReadTyped(ctx, q, nil, query, args...)
}

// ReadTyped is ReadAll for an engine whose driver hands values over typed: typed, where it is set, may put text in a
// row's values before they are written as text.
func (r *Runner) ReadTyped(ctx context.Context, q Queryer, typed func(columns []*dbselectv1.ResultColumn, row []any), query string, args ...any) (*dbselectv1.ResultSet, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reader, err := r.reader(rows)
	if err != nil {
		return nil, err
	}
	if typed != nil {
		reader.rewrite, reader.whole = typed, make([]any, len(reader.dest))
		for i := range reader.dest {
			reader.dest[i] = &heldAt{reader, i}
		}
	}
	var out []*dbselectv1.Row
	most, size := ctx.Value(withinKey{}), 0
	for rows.Next() {
		row, err := reader.row(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
		if most == nil {
			continue
		}
		if size += engine.SizeOf(row); size >= most.(int) {
			if err := rows.Close(); err != nil {
				return nil, err
			}
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return dbselectv1.ResultSet_builder{Columns: reader.columns, Rows: out}.Build(), nil
}

// Each runs a query and hands every row to fn.
func Each(ctx context.Context, q Queryer, query string, args []any, fn func(rows *sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

type reader struct {
	columns []*dbselectv1.ResultColumn
	types   []*sql.ColumnType
	cells   []*dbselectv1.Cell
	dest    []any
	format  func(any, *sql.ColumnType) string
	inexact func(any, *sql.ColumnType) string
	// valuesTyped is Kit.ValuesTyped.
	valuesTyped bool
	// tellsText is Kit.TellsText.
	tellsText bool
	// rewrite is ReadTyped's, and whole the row that it is given.
	rewrite func(columns []*dbselectv1.ResultColumn, row []any)
	whole   []any
	// scratch is what text writes a value in, until the next, and never nil, which is NULL.
	scratch []byte
}

// cellAt reads the nth column's value of a row. It is made a cell within Scan: a []byte is the driver's, and a canceled
// query's rows, which Scan alone holds open, take its memory back at any time.
type cellAt struct {
	*reader
	n int
}

func (c *cellAt) Scan(v any) error {
	text, err := c.text(c.n, v)
	if err != nil {
		return err
	}
	switch {
	case text == nil:
		c.cells[c.n] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	case c.bytes(c.n) || !utf8.Valid(text):
		c.cells[c.n] = dbselectv1.Cell_builder{Text: proto.String(`\x` + hex.EncodeToString(text))}.Build()
	default:
		c.cells[c.n] = dbselectv1.Cell_builder{Text: proto.String(string(text))}.Build()
		if c.tellsText && likeBytes(text) {
			c.cells[c.n].SetClass(dbselectv1.CellClass_CELL_CLASS_TEXT)
		}
	}
	if c.inexact != nil && text != nil {
		if why := c.inexact(v, c.types[c.n]); why != "" {
			c.cells[c.n].SetInexact(why)
		}
	}
	return nil
}

// likeBytes reports text that reads as the bytes of no text are shown.
func likeBytes(text []byte) bool {
	digits, ok := bytes.CutPrefix(text, []byte(`\x`))
	if !ok {
		return false
	}
	value, err := hex.DecodeString(string(digits))
	return err == nil && !utf8.Valid(value)
}

// bytes says whether all that the nth column holds is bytes.
func (r *reader) bytes(n int) bool {
	return !r.valuesTyped && r.columns[n].GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
}

// heldAt keeps the nth column's value until the whole row is read, in memory of its own.
type heldAt struct {
	*reader
	n int
}

func (h *heldAt) Scan(v any) error {
	if b, ok := v.([]byte); ok {
		v = bytes.Clone(b)
	}
	h.whole[h.n] = v
	return nil
}

func (r *Runner) reader(rows *sql.Rows) (*reader, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, fmt.Errorf("failed to read the result's columns: %w", err)
	}
	out := &reader{
		columns: make([]*dbselectv1.ResultColumn, len(types)),
		types:   types,
		dest:    make([]any, len(types)),
		format:  r.kit.Format,
		inexact: r.kit.Inexact,
		scratch: make([]byte, 0, 64),
	}
	out.tellsText = r.kit.TellsText
	if out.valuesTyped = r.kit.ValuesTyped; out.valuesTyped {
		out.format = func(v any, _ *sql.ColumnType) string {
			if b, ok := v.([]byte); ok {
				return `\x` + hex.EncodeToString(b)
			}
			return v.(string)
		}
	}
	for i, t := range types {
		out.columns[i] = r.kit.Column(t)
		out.dest[i] = &cellAt{out, i}
	}
	return out, nil
}

func (r *reader) row(rows *sql.Rows) (*dbselectv1.Row, error) {
	r.cells = make([]*dbselectv1.Cell, len(r.dest))
	if err := rows.Scan(r.dest...); err != nil {
		return nil, fmt.Errorf("failed to read a row: %w", err)
	}
	if r.rewrite != nil {
		r.rewrite(r.columns, r.whole)
		for i, v := range r.whole {
			if err := (&cellAt{r, i}).Scan(v); err != nil {
				return nil, fmt.Errorf("failed to read a row: %w", err)
			}
		}
	}
	return dbselectv1.Row_builder{Cells: r.cells}.Build(), nil
}

// text is the nth column's value as a result shows it, nil for NULL alone: sql.RawBytes makes a first row's empty text
// nil too.
func (r *reader) text(n int, v any) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case []byte:
		// A nil one is NULL, as Oracle's driver hands over a NULL LOB read as a LONG RAW.
		if v == nil || r.format == nil || r.bytes(n) {
			return v, nil
		}
	case string:
		if r.format == nil {
			r.scratch = append(r.scratch[:0], v...)
			return r.scratch, nil
		}
	}
	if r.format != nil {
		return []byte(r.format(v, r.types[n])), nil
	}
	text, ok := appendPlain(r.scratch[:0], v)
	if !ok {
		return nil, fmt.Errorf("the driver handed over a %T", v)
	}
	r.scratch = text
	return text, nil
}

// dialectFor is the dialect for the parameters bound for a relation's columns.
func (r *Runner) dialectFor(ctx context.Context, schema, name string) (engine.Dialect, error) {
	if r.kit.Typed == nil {
		return r.kit.Dialect, nil
	}
	return r.kit.Typed(ctx, schema, name)
}

// Filtered is the dialect a browse's filters are rendered in: the relation's own where there are any.
func (r *Runner) Filtered(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter) (engine.Dialect, error) {
	if len(filters) == 0 {
		return r.kit.Dialect, nil
	}
	return r.dialectFor(ctx, schema, name)
}

// Apply runs the statements in one transaction, requiring each to change exactly one row.
func (r *Runner) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) == 0 {
		return errors.New("nothing to change")
	}
	tx, end, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer end()
	if err := r.applyOn(ctx, tx.Tx, stmts); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// begin opens a transaction that writes what the customer typed, on a pooled connection whose session is the kit's for
// it. end rolls back what was not committed, and gives the connection back as it was.
func (r *Runner) begin(ctx context.Context) (tx *KeptTx, end func(), err error) {
	conn, err := r.ready(ctx)
	if err != nil {
		return nil, nil, err
	}
	if tx, err = r.BeginKept(ctx, conn, nil); err != nil {
		r.release(conn)
		return nil, nil, err
	}
	return tx, func() {
		_ = tx.Rollback()
		r.release(conn)
	}, nil
}

// ready takes a connection of the pool and makes its session the kit's for a write, which release puts back.
func (r *Runner) ready(ctx context.Context) (*sql.Conn, error) {
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	for _, statement := range r.kit.Session {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			r.release(conn)
			return nil, err
		}
	}
	return conn, nil
}

// release puts a connection's session back and returns it to the pool, which loses one that cannot be.
func (r *Runner) release(conn *sql.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), restoreWait)
	defer cancel()
	for _, statement := range r.kit.Restore {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			break
		}
	}
	_ = conn.Close()
}

// restoreWait bounds putting a session back.
const restoreWait = 5 * time.Second

// applyOn runs the statements in tx, requiring each to change exactly one row.
func (r *Runner) applyOn(ctx context.Context, tx *sql.Tx, stmts []engine.Statement) error {
	for _, st := range stmts {
		affected, err := r.changed()(ctx, tx, st)
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("%s matched %d rows instead of one, so nothing was changed", st.Display, affected)
		}
	}
	return nil
}

// changed runs a statement and counts the rows it changed, the engine's way.
func (r *Runner) changed() func(context.Context, *sql.Tx, engine.Statement) (int64, error) {
	if r.kit.Changed != nil {
		return r.kit.Changed
	}
	return rowsAffected
}

func rowsAffected(ctx context.Context, tx *sql.Tx, st engine.Statement) (int64, error) {
	result, err := tx.ExecContext(ctx, st.SQL, Args(st.Args)...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
