package engine

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
	"google.golang.org/protobuf/proto"
)

var (
	ErrNoTarget         = errors.New("a connection needs a URL, a host, or a file")
	ErrRelationNotFound = errors.New("relation not found")
	ErrSequenceNotFound = errors.New("sequence not found")
	ErrNoRowKey         = errors.New("editing needs a primary key, or a unique key over columns that cannot be NULL")
	ErrKeyMoved         = errors.New("the table's key has changed since these rows were read, so nothing was written")
	// ErrInsertOnly is a change of a row on a table whose engine adds rows and finds none again.
	ErrInsertOnly     = errors.New("this table takes new rows alone")
	ErrEmptyQuery     = errors.New("the query contained no statements")
	ErrManyStatements = errors.New("a read-only query is one statement")
	// ErrManyResultSets is a chart's statement that returns a second result set: a chart draws one.
	ErrManyResultSets = errors.New("a chart draws a statement of one result set, and this one returns several")
	// ErrConnectionLost is a console whose connection the database or the network ended.
	ErrConnectionLost = errors.New("the connection to the database was lost")
	// ErrCycle is a delete of rows that reference each other in a cycle, on an engine that checks a foreign key at
	// each row: none of them can go first.
	ErrCycle = errors.New("rows reference each other in a cycle")
	// ErrTransactionFailed is a commit of a transaction a statement failed in: only a rollback ends it.
	ErrTransactionFailed = errors.New("a statement failed in this transaction, so it can only be rolled back")
	// ErrCommitUnheard is a commit that was sent and not answered: the connection or the wait for it ended.
	ErrCommitUnheard = errors.New("the database did not answer the commit, so whether the changes were kept is not known: read the rows again before you repeat them")
	// ErrSessionChanged is a session whose state changed since it was listed: through a pooler, its server
	// connection may serve another client by then.
	ErrSessionChanged = errors.New("the session changed since it was listed, so it was not signalled: refresh the list and try again")
	// ErrPooledReadOnly is a read-only session asked of a connection through a pooler, which holds no session.
	ErrPooledReadOnly = errors.New("a connection through a connection pooler cannot be held read-only: the pooler lends each transaction whichever of its server connections is free, and a read-only session is a setting of one; connect without the pooler, or sign in as a role that cannot write")
)

type Params struct {
	Engine dbselectv1.Engine
	// URL is the engine's connection URL or DSN. When set, the fields below it through File are ignored.
	URL      string
	Host     string
	Port     uint32
	Database string
	Username string
	Password string
	TLSMode  string
	// Protocol is one of the engine's traits' Protocols; empty is the first.
	Protocol string
	File     string
	ReadOnly bool
	// Pooler reaches the server through a connection pooler in transaction mode, on an engine whose traits say so:
	// no statement is prepared by name, and what a session would hold past its transaction is refused.
	Pooler bool
	// ApplicationName tags every server session so an activity view can tell this connection's own apart.
	ApplicationName string
	ConnectTimeout  time.Duration
	PoolSize        int32
	SSH             *sshtunnel.Params
	// Kerberos signs in with Kerberos in place of Username, or beside it on an engine whose traits name a user too;
	// Password is the principal's where its credentials are one.
	Kerberos *kerberos.Params
	// Oracle is Oracle's TNS alias and wallet.
	Oracle *Oracle
	// JWT signs in with Password as a JSON Web Token, on an engine whose traits say so.
	JWT bool
	// ClientCertificate is presented under TLS beside the sign-in, on an engine whose traits say so.
	ClientCertificate *ClientCertificate
	// APIKey signs in with Password as an API key, on an engine whose traits say so.
	APIKey bool
	// AWS is DynamoDB's region and sign-in: an access key whose ID is Username and whose secret is Password, else a
	// profile. Host and Port are then an endpoint in place of the region's own.
	AWS *AWS
	// InDatabase opens that database of the server in place of the one the rest names, a URL's included: a
	// ManyRunner's alone.
	InDatabase string
	// OneConnection opens the database on one connection, which its one console takes over: a ManyRunner's alone,
	// opened for one statement.
	OneConnection bool
	// Files are the customer's data files, each a table, on an engine whose traits say Files.
	Files []*dbselectv1.DataFile
	// FilePasswords open those of them that are workbooks with one, by the path Files names each by.
	FilePasswords map[string]string
}

// AWS is how a connection reaches an AWS region and signs in to it.
type AWS struct {
	// Region is empty to take the profile's.
	Region string
	// Profile is read where Username is empty; empty is AWS_PROFILE's, else default.
	Profile string
	// SessionToken signs in beside a temporary access key.
	SessionToken string
}

// ClientCertificate is a certificate the client presents under TLS and its key: PEM files' paths, a leading ~ the
// home directory.
type ClientCertificate struct {
	Certificate string
	Key         string
}

// Oracle is how Oracle's own clients find and trust a server.
type Oracle struct {
	// TNSAlias names an entry of the tnsnames.ora, in place of Host, Port, and Database.
	TNSAlias string
	// TNSAdmin is the tnsnames.ora's directory; empty is Wallet, else TNS_ADMIN.
	TNSAdmin string
	// Wallet is an auto-login wallet's directory.
	Wallet string
}

type Info struct {
	Engine        dbselectv1.Engine
	ServerVersion string
	Database      string
	DefaultSchema string
	Username      string
	Host          string
	Port          uint16
	File          string
	ReadOnly      bool
	SSHHost       string
	// Privileged is a login whose powers read-only does not hold: ending other sessions, or reading and writing the
	// server's files. Only an engine whose database holds an AI client read-only (CAPABILITY_AI_READ_ONLY) reads it:
	// elsewhere read-only rests on an AI login, not on this one.
	Privileged bool
}

type RowsParams struct {
	Schema  string
	Name    string
	Limit   uint32
	Offset  uint64
	Sort    []*dbselectv1.SortKey
	Filters []*dbselectv1.ColumnFilter
	Where   string
	// ExactCountThreshold is the estimate at or below which rows are counted exactly.
	ExactCountThreshold uint64
	// Merged reads the rows as the table's engine merges them: a MergedCounter's alone.
	Merged bool
	// PageToken is the previous page's next token, on a TokenPager: where this page starts, Offset rows in.
	PageToken string
	// Total is the relation's exact row count where the caller already holds it, zero where it holds none. An
	// engine that reads by Dialect.Page trusts it and counts nothing.
	Total uint64
}

type ExecParams struct {
	QueryID string
	SQL     string
	MaxRows int
	// ReadOnly runs SQL as one statement that the engine lets write nothing, even on a session that may, on a
	// ReadOnlyQuerier. It implies Single.
	ReadOnly bool
	// Vouched is a statement that comes from the customer and not from an AI client. Where a server takes no transaction
	// that would hold it to reading, ReadOnly then stands on the engine's own reading of it. Unset, such a server runs it
	// only as a login that can do nothing but read, and refuses it with a NotHeldError as any other.
	Vouched bool
	// Single refuses SQL of more than one statement with ErrManyStatements.
	Single bool
	// CountLimit stops a statement that only reads once its result passes that many rows: the count it reports is then
	// capped. Zero counts every row.
	CountLimit int
	// Explain runs each statement under EXPLAIN, on an Explainer. ANALYZE executes it and takes back what it did.
	Explain dbselectv1.ExplainMode
	// Plans sends a statement typed as an EXPLAIN the engine draws as a tree the way Explain sends one, its plan
	// in place of its rows, run as it was written. Unset, a typed EXPLAIN returns its rows.
	Plans bool
	// Cursor runs only the statement at this character offset of SQL, or the one before it.
	Cursor *int
	// CountAll reads every row of a result to count it. Unset, a result of a statement that only reads may stop
	// at MaxRows.
	CountAll bool
	// ConfirmWrites refuses, with *WritesNeedConfirming and before any statement runs, a run of statements that
	// may write.
	ConfirmWrites bool
	// ConfirmNoWhere refuses, the same way, a run that holds an UPDATE or a DELETE with no WHERE.
	ConfirmNoWhere bool
	// Agreed says that the customer answered yes to those of both that are unset here and set in it, of the run as it
	// reads before it starts. Reread stops a run that comes to hold other writes.
	Agreed Asked
	// MayWrite tells a statement that may write, in the engine's language. Nil is the SQL syntax's MayWrite where
	// Statements splits by one, and else every statement a write.
	MayWrite func(sql string) bool
	// Parameters are the values of the :name placeholders of SQL's statements, which an engine that BindsParameters
	// binds as its own (Bind).
	Parameters []*dbselectv1.QueryParameter
	// AskParameters refuses, with *ParametersNeeded and before any statement runs, a run of statements holding a
	// placeholder Parameters lacks. Unset with no Parameters, no placeholder is looked for: the text is sent as it
	// stands.
	AskParameters bool
	// LargeReads runs a statement across connections that reads more of a table than one does unasked.
	LargeReads bool
	// Commands reads SQL as the engine's own client would, its commands among the statements (Script): the SQL
	// editor's runs alone. Unset, a command is text the database refuses.
	Commands bool
	// divided says SQL is divided by a SQL syntax, WithSyntax's, which tells a statement's placeholders.
	divided bool
	syntax  sqlsplit.Syntax
	// wordsWrite says MayWrite is syntax's.
	wordsWrite bool
	// locksRows tells a read that locks the rows it reads, where WithSyntax gave the syntax that says so.
	locksRows func(sql string) bool
	// withoutWhere are a statement's writes with no WHERE, where WithSyntax gave the syntax that says so.
	withoutWhere func(sql string) []NoWhere
}

// Asked are the questions that a run is asked before it starts: ConfirmWrites' and ConfirmNoWhere's.
type Asked struct{ Writes, NoWhere bool }

// Writes reports a statement that may write, by MayWrite.
func (p ExecParams) Writes(sql string) bool {
	return p.MayWrite == nil || p.MayWrite(sql)
}

// WithSyntax is p for an engine whose statements Statements divides by the SQL syntax: MayWrite the syntax's
// where p names none, and a read that locks its rows told by it. The first syntax p is given stands, as the one its
// session was found to read by.
func (p ExecParams) WithSyntax(syntax sqlsplit.Syntax) ExecParams {
	if p.divided {
		return p
	}
	if p.MayWrite == nil || p.wordsWrite {
		p.MayWrite, p.wordsWrite = func(sql string) bool { return MayWrite(sql, syntax) }, true
	}
	p.locksRows = func(sql string) bool { return LocksRows(sql, syntax) }
	p.divided, p.syntax = true, syntax
	p.withoutWhere = func(sql string) []NoWhere { return WithoutWhere(sql, syntax) }
	return p
}

// As is p for an item of its script, which a statement above it may have set its session to read by another syntax than
// the script's first.
func (p ExecParams) As(it sqlsplit.Item) ExecParams {
	if !p.divided || it.ReadsAs(p.syntax) {
		return p
	}
	p.divided = false
	return p.WithSyntax(it.Syntax())
}

// StopAt is the count of rows past which a result of the statement sql is not read, and its count is capped
// there: CountLimit, else MaxRows where sql only reads, locks no row it reads, and CountAll is unset. Zero reads
// every row.
func (p ExecParams) StopAt(sql string) int {
	switch {
	case p.CountLimit > 0:
		return p.CountLimit
	case p.CountAll || p.MaxRows <= 0 || p.Writes(sql) || p.locksRows != nil && p.locksRows(sql):
		return 0
	}
	return p.MaxRows
}

// WritesNeedConfirming refuses a run until the customer agrees to it.
type WritesNeedConfirming struct {
	// Statements are those that may write, on a connection that confirms writes.
	Statements []sqlsplit.Statement
	// Parameters are the names of each one's placeholders, where the run binds them.
	Parameters [][]string
	// Repeats are how many times each statement runs, by its GO's count: zero and one are once.
	Repeats []int
	// NoWhere are the UPDATEs and DELETEs with no WHERE, on any connection.
	NoWhere []NoWhere
}

func (e *WritesNeedConfirming) Error() string {
	if len(e.Statements) == 0 {
		return "an UPDATE or DELETE has no WHERE: confirm it to run"
	}
	return "this connection confirms writes, and these statements may write: confirm them to run"
}

// beside is the first statement it asks of that overlaps none that agreed asks the same of, false for none.
func (e *WritesNeedConfirming) beside(agreed *WritesNeedConfirming) (string, bool) {
	var writes, noWhere spans
	if agreed != nil {
		for _, s := range agreed.Statements {
			writes.add(s)
		}
		for _, n := range agreed.NoWhere {
			noWhere.add(n.Statement)
		}
	}
	for _, s := range e.Statements {
		if writes.add(s) {
			return s.SQL, true
		}
	}
	for _, n := range e.NoWhere {
		if noWhere.add(n.Statement) {
			return n.Statement.SQL, true
		}
	}
	return "", false
}

// NotHeldError refuses an AI client's read-only statement on a server that cannot hold it to reading, for a login that
// may write. Nothing ran.
type NotHeldError struct {
	// Server is what the server does instead, and Login what the login may do, each to follow "it" or stand alone.
	Server string
	Login  string
}

func (e *NotHeldError) Error() string {
	return "this server can't hold a statement to reading: it " + e.Server + ". An AI client's statement runs there only as a login that can do nothing but read, and this one can do more: " + e.Login + ". Nothing was run. Read-only login for AI clients…, in the connection's menu in dbSelect, writes the script for a login that only reads"
}

// UnconfirmedDDL is the refusal of a schema change on a connection that confirms writes: its every statement.
func UnconfirmedDDL(stmts []Statement) *WritesNeedConfirming {
	out := make([]sqlsplit.Statement, len(stmts))
	for i, st := range stmts {
		out[i] = sqlsplit.Statement{SQL: st.Display}
	}
	return &WritesNeedConfirming{Statements: out}
}

// Statements divides SQL into what a run executes, by the engine's syntax.
func (p ExecParams) Statements(syntax sqlsplit.Syntax) ([]sqlsplit.Statement, error) {
	items, err := p.statements(syntax)
	return withoutItems(items), err
}

func (p ExecParams) statements(syntax sqlsplit.Syntax) ([]sqlsplit.Item, error) {
	items, err := sqlsplit.Divide(p.SQL, p.reading(syntax))
	if err != nil {
		return nil, err
	}
	return p.WithSyntax(syntax).pick(items)
}

// reading is syntax as it divides SQL. The statement at a Cursor runs alone, in the session as it is now, whatever the
// text above it would set.
func (p ExecParams) reading(syntax sqlsplit.Syntax) sqlsplit.Syntax {
	if p.Cursor != nil {
		syntax.Modes = ""
	}
	return syntax
}

func withoutItems(items []sqlsplit.Item) []sqlsplit.Statement {
	var out []sqlsplit.Statement
	for _, it := range items {
		out = append(out, it.Statement)
	}
	return out
}

// Pick is what a run executes of SQL's statements, divided by an engine's own splitter: the one at Cursor where it
// is set. None is ErrEmptyQuery, more than one where ReadOnly or Single asks for one is ErrManyStatements, one with
// a placeholder no value was given for where AskParameters is set is *ParametersNeeded, and one that may write where
// ConfirmWrites is set, or an UPDATE or DELETE with no WHERE where ConfirmNoWhere is, is *WritesNeedConfirming.
func (p ExecParams) Pick(stmts []sqlsplit.Statement) ([]sqlsplit.Statement, error) {
	items, err := p.pick(sqlsplit.Items(stmts, p.syntax))
	return withoutItems(items), err
}

func (p ExecParams) pick(items []sqlsplit.Item) ([]sqlsplit.Item, error) {
	if len(items) == 0 {
		return nil, ErrEmptyQuery
	}
	if p.Cursor != nil {
		items = []sqlsplit.Item{sqlsplit.ItemAt(items, *p.Cursor)}
	}
	if (p.ReadOnly || p.Single) && len(items) > 1 {
		return nil, ErrManyStatements
	}
	if err := p.judge(items); err != nil {
		return nil, err
	}
	return items, nil
}

// judge refuses a run of items before any of it runs: one that needs a value, and one that may write where the
// customer is asked first. It judges what the database is sent: the block SQL*Plus's EXECUTE makes.
func (p ExecParams) judge(items []sqlsplit.Item) error {
	if needed := p.needed(items); needed != nil {
		return needed
	}
	return p.judgeWrites(items)
}

func (p ExecParams) judgeWrites(items []sqlsplit.Item) error {
	if !p.ConfirmWrites && !p.ConfirmNoWhere {
		return nil
	}
	var refusal WritesNeedConfirming
	var writes, noWhere spans
	ask := func(it sqlsplit.Item) {
		if it.Command != nil {
			return
		}
		p := p.As(it)
		if p.ConfirmWrites && p.Writes(it.SQL) && writes.add(it.Statement) {
			refusal.Statements = append(refusal.Statements, it.Statement)
			refusal.Parameters = append(refusal.Parameters, p.names(it))
			refusal.Repeats = append(refusal.Repeats, it.Repeat)
		}
		if !p.ConfirmNoWhere || p.withoutWhere == nil {
			return
		}
		every := p.withoutWhere(it.SQL)
		if len(every) == 0 || !noWhere.add(it.Statement) {
			return
		}
		for _, found := range every {
			found.Statement, found.Parameters, found.Repeat = it.Statement, p.names(it), it.Repeat
			refusal.NoWhere = append(refusal.NoWhere, found)
		}
	}
	for _, it := range items {
		ask(it)
	}
	p.eachReading(items, ask)
	if len(refusal.Statements)+len(refusal.NoWhere) > 0 {
		return &refusal
	}
	return nil
}

// spans are the parts of a script that statements hold, in its order, none of which overlap.
type spans []sqlsplit.Statement

// add takes in a statement that overlaps none taken before, and reports whether it did.
func (s *spans) add(stmt sqlsplit.Statement) bool {
	at, found := slices.BinarySearchFunc(*s, stmt, func(a, b sqlsplit.Statement) int { return cmp.Compare(a.Offset, b.Offset) })
	if found || at > 0 && (*s)[at-1].Offset+(*s)[at-1].Length > stmt.Offset || at < len(*s) && stmt.Offset+stmt.Length > (*s)[at].Offset {
		return false
	}
	*s = slices.Insert(*s, at, stmt)
	return true
}

// eachReading calls ask with what a run may hold in place of the items after one that is Unsure: its text is divided
// again once the session says how it reads, and the customer is asked before that.
func (p ExecParams) eachReading(items []sqlsplit.Item, ask func(sqlsplit.Item)) {
	seen := sqlsplit.Begun{}
	left := slices.DeleteFunc(slices.Clone(items), func(it sqlsplit.Item) bool { return !it.Unsure() })
	for len(left) > 0 {
		it := left[len(left)-1]
		left = left[:len(left)-1]
		for _, reading := range it.Syntax().Readings() {
			rest, _ := it.Rest(reading, p.Commands, seen)
			rest = ended(rest)
			for _, it := range rest {
				ask(it)
			}
			if len(rest) > 0 && rest[len(rest)-1].Unsure() {
				left = append(left, rest[len(rest)-1])
			}
		}
	}
}

// ChartParams runs a chart's one statement: read-only on a ReadOnlyQuerier, and on another engine as the SQL
// editor would, since its database cannot refuse a write. A chart says how many rows its statement returned, so
// every one is counted.
func ChartParams(db DB, sql string, maxRows int) ExecParams {
	_, readOnly := db.(ReadOnlyQuerier)
	return ExecParams{SQL: sql, MaxRows: maxRows, ReadOnly: readOnly, Single: true, CountAll: true}
}

type Send func(*dbselectv1.ExecuteQueryResponse) error

// DB is one open database, with what every engine can do. An engine adds to it by implementing the optional
// interfaces below: each is a Capability the client is told about.
type DB interface {
	Info() Info
	Close()
	// Describe turns one of this engine's errors into what the client shows, or nil when the database did not
	// refuse the caller's request.
	Describe(err error) *dbselectv1.QueryError

	Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error)
	Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error)
	Rows(ctx context.Context, p RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error)
	Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error)
	DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error)

	// Console opens a connection outside the pool for the customer's SQL. The pool runs only the app's own.
	Console(ctx context.Context) (Console, error)
	// Cancel stops the statement running for queryID on any of the database's consoles.
	Cancel(queryID string) bool
}

// DataFiles is a database whose tables are the customer's own data files.
type DataFiles interface {
	// OpenFiles are the files open, as the parameters named them, and those that could not be opened.
	OpenFiles() ([]*dbselectv1.DataFile, []*dbselectv1.UnopenedFile)
	OpenFile(table string) (*dbselectv1.OpenFile, error)
	FileProblems(ctx context.Context, table string) ([]*dbselectv1.FileProblem, error)
	SummarizeColumn(ctx context.Context, table, column string) (*dbselectv1.ColumnSummary, error)
	// FindRow is how many rows come before a table's first whose Row.number is number or more, and whether it is that.
	FindRow(ctx context.Context, table string, number uint64) (place uint64, found bool, err error)
	// SetFiles changes the files open. One already open and asked for as it was is not read again, unless it changed on
	// disk; one that was open and cannot be again is an error that changes nothing. passwords are as
	// Params.FilePasswords, and one given before holds while its file is open.
	SetFiles(ctx context.Context, files []*dbselectv1.DataFile, passwords map[string]string) error
}

// RowsProgresser is a database whose tables are read through for a filter or a sort by this process.
type RowsProgresser interface {
	// RowsProgress is how much is done of what Rows and Count look for in a table, from 0 to 1, and whether they do.
	RowsProgress(schema, name string) (share float64, looking bool)
}

// RowExporter reads every row a grid pages through, for rows that no statement returns as the grid shows them.
type RowExporter interface {
	// ExportRows hands send all of p's rows, whatever page p names, or fails. Cancel stops it by its query ID.
	ExportRows(ctx context.Context, queryID string, p RowsParams, send func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error) error
}

// FilePreviewer is the Driver of a DataFiles, and the DataFiles itself, which knows the passwords of those open.
type FilePreviewer interface {
	PreviewFile(ctx context.Context, file *dbselectv1.DataFile, rows int) (*dbselectv1.FilePreview, error)
}

// Editor edits a table's rows: inserts, and updates and deletes by row key.
type Editor interface {
	// Plan renders a table's pending changes as the statements Apply runs. An insert needs no row key.
	Plan(ctx context.Context, schema, name string, c Changes) ([]Statement, error)
	// Apply runs the statements in one transaction. Each must change exactly one row, or nothing is changed. An
	// engine that holds no transaction plans inserts alone and says what Apply keeps of a refusal.
	Apply(ctx context.Context, stmts []Statement) error
}

// MergedCounter is a database some of whose tables merge their rows after they are written, and that reads them
// merged when asked: RowsParams.Merged, and this count.
type MergedCounter interface {
	CountMerged(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error)
}

// TokenPager is a database whose browse reads a page after another by a token, not by an offset: DynamoDB's
// LastEvaluatedKey. RowsPage is Rows with the token of the page after it, empty at the end. Without a token, or
// with one it can no longer read, it reads from the start and skips Offset rows.
type TokenPager interface {
	RowsPage(ctx context.Context, p RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, string, error)
}

// Definer is a database whose Relation leaves a definition out where it is slow to read, marking it
// RelationDetails.definition_deferred, and reads it here.
type Definer interface {
	Definition(ctx context.Context, schema, name string) (string, error)
}

// Definition is a relation's definition: the Definer's, else Relation's.
func Definition(ctx context.Context, db DB, schema, name string) (string, error) {
	if d, ok := db.(Definer); ok {
		return d.Definition(ctx, schema, name)
	}
	r, err := db.Relation(ctx, schema, name)
	return r.GetDefinition(), err
}

// Distinct is a GROUP BY's result of a value and its count, read for limit values and one more, as DistinctValues
// returns it: at most limit, truncated where there were more.
func Distinct(result *dbselectv1.ResultSet, limit uint32) ([]*dbselectv1.DistinctValue, bool) {
	rows := result.GetRows()
	truncated := uint32(len(rows)) > limit
	if truncated {
		rows = rows[:limit]
	}
	values := make([]*dbselectv1.DistinctValue, len(rows))
	for i, row := range rows {
		n, _ := strconv.ParseUint(row.GetCells()[1].GetText(), 10, 64)
		values[i] = dbselectv1.DistinctValue_builder{Value: row.GetCells()[0], Count: proto.Uint64(n)}.Build()
	}
	return values, truncated
}

type Importer interface {
	// BeginImport opens a transaction for rows of a value per column. It outlives ctx: the caller ends it.
	BeginImport(ctx context.Context, schema, name string, columns []string) (Import, error)
}

// DDLApplier runs the statements a schema change was planned as.
type DDLApplier interface {
	// ApplyDDL runs the statements: in one transaction on a TransactionalDDL engine, and otherwise up to the
	// first the database refuses. It returns how many stay applied.
	ApplyDDL(ctx context.Context, stmts []Statement) (int, error)
}

type TableCreator interface {
	DDLApplier
	PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]Statement, error)
}

type TableAlterer interface {
	DDLApplier
	// PlanAlter renders a table's pending structure changes as the statements ApplyDDL runs, in their order. A
	// change the engine cannot make is ErrUnsupported.
	PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]Statement, error)
}

type TableDropper interface {
	DDLApplier
	PlanDrop(schema, name string) ([]Statement, error)
}

// SequenceAlterer is an engine that reads a sequence's settings and changes them.
type SequenceAlterer interface {
	DDLApplier
	Sequence(ctx context.Context, schema, name string) (*dbselectv1.SequenceDetails, error)
	// PlanSequence renders the change as the statements ApplyDDL runs.
	PlanSequence(ctx context.Context, schema, name string, change *dbselectv1.SequenceChange) ([]Statement, error)
}

// ViewCreator is an engine that makes a view of a query, the text after AS, and drops one.
type ViewCreator interface {
	DDLApplier
	// PlanCreateView names the view's columns where any are given, and leaves them to the query where none is.
	PlanCreateView(schema string, view *dbselectv1.NewView) ([]Statement, error)
	PlanDropView(schema, name string) ([]Statement, error)
}

// SequenceCreator is an engine that makes a sequence of SequenceDetails' settings, and drops one.
type SequenceCreator interface {
	DDLApplier
	PlanCreateSequence(schema, name string, s *dbselectv1.SequenceDetails) ([]Statement, error)
	PlanDropSequence(schema, name string) ([]Statement, error)
}

// SequenceOwner is an engine whose sequences go with the column that owns them, and the statement that gives one to it.
type SequenceOwner interface {
	OwnSequence(schema, sequence, table, column string) string
}

// EnumCreator is an engine that makes and drops an enum type.
type EnumCreator interface {
	PlanCreateEnum(schema, name string, labels []string) []Statement
	PlanDropEnum(schema, name string) []Statement
}

// ReadOnlyQuerier is an engine whose consoles take ExecParams.ReadOnly: a statement the database lets write
// nothing. Without it ReadOnly is ErrUnsupported.
type ReadOnlyQuerier interface{ QueriesReadOnly() }

// LoginHolder is a ReadOnlyQuerier some of whose servers hold a login to reading and no statement. HoldsLogin is a
// NotHeldError on such a one, where the database's own login may write.
type LoginHolder interface {
	HoldsLogin(ctx context.Context) error
}

// ReadOnlySessions is an engine that opens a session the database holds read-only, as Params.ReadOnly asks.
type ReadOnlySessions interface{ OpensReadOnly() }

// Transactional is an engine whose consoles are Transactors.
type Transactional interface{ HoldsTransactions() }

// TogetherEditor is an Editor whose Apply keeps a commit's statements all or none though its consoles hold no
// transaction: ClickHouse's, whose last INSERT keeps a commit's staged rows or none.
type TogetherEditor interface{ AppliesTogether() }

// AppliesTogether reports an engine whose commit keeps its every change or none, so one may hold many: a
// Transactional engine, or a TogetherEditor.
func AppliesTogether(db DB) bool {
	_, transactional := db.(Transactional)
	_, together := db.(TogetherEditor)
	return transactional || together
}

// Console is one connection that runs the customer's SQL, so what a run sets, locks, or leaves open stays on it
// until it is closed. One request at a time uses it.
type Console interface {
	// Execute runs p.SQL statement by statement, reporting progress through send. A statement the database
	// refuses is an event, not an error.
	Execute(ctx context.Context, p ExecParams, send Send) error
	// Lost reports a connection the database or the network ended: what it held is gone.
	Lost() bool
	// Close closes the connection, which rolls back what is open.
	Close()
}

// Transactor is the console of a Transactional engine: a transaction held across its runs.
type Transactor interface {
	// Transaction is the connection's transaction as the database last reported it.
	Transaction() dbselectv1.TransactionState
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// TransactionOf is the console's transaction, none on a console that holds none.
func TransactionOf(console Console) dbselectv1.TransactionState {
	if tx, ok := console.(Transactor); ok {
		return tx.Transaction()
	}
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE
}

// CallConsoler is an engine whose console for one call is not a query tab's: Oracle's commits each statement, as
// every other engine's console does, where a tab's holds what it writes in a transaction until Commit.
type CallConsoler interface {
	CallConsole(ctx context.Context) (Console, error)
}

// Run executes p on a console of its own, closed when it ends: nothing it sets, locks, or leaves open reaches
// another call.
func Run(ctx context.Context, db DB, p ExecParams, send Send) error {
	if _, ok := db.(ReadOnlyQuerier); p.ReadOnly && !ok {
		return unsupported("a read-only query")
	}
	open := db.Console
	if c, ok := db.(CallConsoler); ok {
		open = c.CallConsole
	}
	console, err := open(ctx)
	if err != nil {
		return err
	}
	defer console.Close()
	return console.Execute(ctx, p, send)
}

// ManyRunner is an engine that runs one statement on many databases at once: CAPABILITY_RUN_ON_MANY. A
// ReadOnlyQuerier's databases hold the statement to reading; any other's trust OnlyReads.
type ManyRunner interface {
	ParameterBinder
	// OnlyReads judges by its words one statement that returns rows and may write nothing, not even its session's
	// settings.
	OnlyReads(sql string) bool
	// Reopen is what opens database on this one's server with its login and its route; empty is this one.
	Reopen(database string) Params
}

// RunDatabaseLister is a ManyRunner that is no DatabaseLister: its server's databases are schemas of one
// connection, and a run opens each as its own.
type RunDatabaseLister interface {
	RunDatabases(ctx context.Context) ([]*dbselectv1.Database, error)
}

// Addresser is a Driver that tells the server p reaches, host and port, without reaching it.
type Addresser interface {
	Address(p Params) (string, error)
}

type Explainer interface{ Explains() }

// ParameterBinder is an engine whose consoles bind ExecParams.Parameters, and the syntax their placeholders are
// found by: CAPABILITY_QUERY_PARAMETERS.
type ParameterBinder interface{ ParameterSyntax() sqlsplit.Syntax }

// Session is one session of the activity view: BackendActivity's pid, on Oracle its serial, and on ClickHouse
// the query it lists in place of a session.
type Session struct {
	PID     int64
	Serial  int64
	QueryID string
	// StateChange is when the session's state last changed as it was listed, where the engine guards by it
	// (PostgreSQL's): a session changed since is not signalled. Zero is unguarded.
	StateChange time.Time
}

type ActivityLister interface {
	Activity(ctx context.Context) (Activity, error)
}

// Activity is the sessions an ActivityLister lists.
type Activity struct {
	Backends []*dbselectv1.BackendActivity
	// ReadTime is when they were read, on the clock their times are on: the server's, or this machine's where the
	// engine reckons them from the seconds the server reports. Zero where the engine reads none.
	ReadTime time.Time
}

// LockWaitLister is an ActivityLister whose sessions name the ones they wait on for a lock:
// BackendActivity.blocked_by, or blocked_by_query_ids.
type LockWaitLister interface{ ListsLockWaits() }

// Holders are the sessions a lock wait names as BackendActivity.blocked_by lists them: each once, the lowest
// first, and neither the waiter itself nor zero, which is no session.
func Holders[ID int64 | string](waiter ID, ids []ID) []ID {
	var out []ID
	var none ID
	for _, id := range ids {
		if id != none && id != waiter {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// SessionTerminator ends another session, which rolls back its transaction.
type SessionTerminator interface {
	Terminate(ctx context.Context, s Session) error
}

// QueryCanceller cancels another session's statement and leaves the session connected.
type QueryCanceller interface {
	CancelQuery(ctx context.Context, s Session) error
}

type CascadeDeleter interface {
	PreviewDelete(ctx context.Context, schema, name string, keys []*dbselectv1.RowKey) ([]*dbselectv1.DependentRows, error)
	// ApplyCascade runs a table's pending changes in one transaction as Plan and Apply do, first deleting every
	// row that references a deleted one. It returns the rows changed and the statements run.
	ApplyCascade(ctx context.Context, schema, name string, c Changes) (uint64, []string, []*dbselectv1.DependentRows, error)
}

type DatabaseLister interface {
	Databases(ctx context.Context) ([]*dbselectv1.Database, error)
	Clone(ctx context.Context, database string) (DB, error)
}

// LoginScripter writes the SQL that makes a login able to read the open database and nothing else, for the
// customer to read and run: making a login takes rights the app does not assume the customer's has.
type LoginScripter interface {
	ReadOnlyLoginScript(ctx context.Context, login Login) (string, error)
}

// SchemaDiagrammer reads a schema's tables, their key columns, and their foreign keys: CAPABILITY_ER_DIAGRAM.
type SchemaDiagrammer interface {
	SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error)
}

// SchemaDocumenter is an engine whose catalog and diagram read all a schema document says of a schema:
// CAPABILITY_SCHEMA_DOCUMENT.
type SchemaDocumenter interface {
	SchemaDiagrammer
	DocumentsSchemas()
}

// SchemaComparer is an engine whose planners make every change a schema compare finds: CAPABILITY_SCHEMA_COMPARE.
type SchemaComparer interface {
	TableCreator
	TableAlterer
	TableDropper
	// Comparison is what a compare must know of the engine beyond its catalog.
	Comparison() Comparison
}

// Login is a login to make: its name and its password.
type Login struct {
	Username string
	Password string
}

// FoldedName is a login's name as a script writes it on an engine that folds a bare name to upper case: bare
// where it is a plain identifier, so it signs in by any case, else quoted.
func FoldedName(name string, quote func(...string) string) string {
	if plainName.MatchString(name) {
		return name
	}
	return quote(name)
}

var plainName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// UserSchemas are the names of the schemas db's catalog shows without the system's, which a login script grants
// reads on.
func UserSchemas(ctx context.Context, db DB) ([]string, error) {
	schemas, err := db.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, schema := range schemas {
		if !schema.GetSystem() {
			names = append(names, schema.GetName())
		}
	}
	return names, nil
}

type Driver interface {
	// Traits are the engines the driver opens, one each.
	Traits() []Traits
	Open(ctx context.Context, p Params) (DB, error)
	// Describe is DB.Describe for an error from Open.
	Describe(err error) *dbselectv1.QueryError
}

// Drivers are the engines a build can open, by the engine a connection names.
type Drivers map[dbselectv1.Engine]Driver

// Traits are every engine the drivers open.
func (d Drivers) Traits() []Traits {
	var out []Traits
	for _, driver := range d {
		out = append(out, driver.Traits()...)
	}
	return out
}

// TraitsOf finds an engine's traits.
func (d Drivers) TraitsOf(e dbselectv1.Engine) (Traits, bool) {
	for _, t := range d.Traits() {
		if t.Engine == e {
			return t, true
		}
	}
	return Traits{}, false
}

// Supports reports a capability an engine's driver declares, full or partial: what is known before a database is
// open.
func (d Drivers) Supports(e dbselectv1.Engine, capability dbselectv1.Capability) bool {
	t, ok := d.TraitsOf(e)
	return ok && supported(declared(t, capability).Level)
}

// SupportsFully reports a capability an engine's driver declares with nothing left out.
func (d Drivers) SupportsFully(e dbselectv1.Engine, capability dbselectv1.Capability) bool {
	t, ok := d.TraitsOf(e)
	return ok && declared(t, capability).Level == dbselectv1.Support_SUPPORT_FULL
}

// For finds the engine's driver. MariaDB is reached through MySQL's, CockroachDB through PostgreSQL's, Valkey
// through Redis's, and OpenSearch through Elasticsearch's.
func (d Drivers) For(e dbselectv1.Engine) (Driver, bool) {
	driver, ok := d[KinOf(e)]
	return driver, ok
}

// KinOf is the engine whose driver opens e: a connection saved as either may turn out to be the other.
func KinOf(e dbselectv1.Engine) dbselectv1.Engine {
	switch e {
	case dbselectv1.Engine_ENGINE_MARIADB:
		return dbselectv1.Engine_ENGINE_MYSQL
	case dbselectv1.Engine_ENGINE_COCKROACHDB:
		return dbselectv1.Engine_ENGINE_POSTGRESQL
	case dbselectv1.Engine_ENGINE_VALKEY:
		return dbselectv1.Engine_ENGINE_REDIS
	case dbselectv1.Engine_ENGINE_OPENSEARCH:
		return dbselectv1.Engine_ENGINE_ELASTICSEARCH
	}
	return e
}
