// Package sqlite is the SQLite engine: zombiezen.com/go/sqlite beneath this package's own database/sql driver.
package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/homedir"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// Schema is the one schema of the catalog: the file itself, as SQLite names it.
const Schema = "main"

const idleFor = 5 * time.Minute

var errFile = errors.New("the file cannot be opened")

var dialect = engine.Dialect{
	Quote:        quote,
	Param:        func(int) string { return "?" },
	Text:         func(expr string) string { return shownText(expr, `'\x' || `) },
	Like:         "LIKE",
	Day:          func(param string) string { return "date(" + param + ")" },
	NextDay:      func(param string) string { return "date(" + param + ", '+1 day')" },
	EmptyInsert:  "DEFAULT VALUES",
	Clauses:      withClauses,
	TableOptions: tableOptions,
}

func quote(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, ".")
}

// Driver opens a file where dbSelect runs, or on a server through its own sqlite3, over SSH.
type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open file: the pool for the app's own SQL, and consoles beside it for the customer's.
type DB struct {
	*sqldb.Runner
	db   *sql.DB
	info engine.Info
	// params opened the file.
	params engine.Params
	// tunnel is the login a file on a server is reached by, nil for a file here.
	tunnel *sshtunnel.Tunnel
	// far is a file reached through a server's sqlite3, and bits one that has ieee754(), which gives a float exactly.
	far, bits bool
	// minor is the version's second number: 45 of 3.45.1.
	minor int
}

var _ engine.DB = (*DB)(nil)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:         dbselectv1.Engine_ENGINE_SQLITE,
		Name:           "SQLite",
		Rank:           11,
		Versions:       []string{"3.54"},
		File:           true,
		EditorDialect:  "SQLite",
		FormatDialect:  "sqlite",
		ExplainAnalyze: true,
		Support:        support,
		Dump:           dumpTraits,
	}}
}

// rebuilt is how SQLite changes what it fixes when a table is made.
const rebuilt = "by making the table again and copying its rows"

var support = []engine.Support{
	engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "the plan's steps, without estimates or costs, which SQLite does not keep; ANALYZE times the whole statement"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ACTIVITY, "a file has no server"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "a file has no server"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "a file has no server"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "a file has no server"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, ""),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "a file is one database"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, rebuilt),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, rebuilt),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, rebuilt),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, rebuilt),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_EDIT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_IMPORT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "PRAGMA query_only, with no database attached and no pragma that changes a setting"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, "a file has no logins"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CONVERT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TEST_DATA, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, ""),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SERVER_JOBS, "a file has no server"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB, "a file has no server"),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "duplicate indexes, foreign keys with none, and an index for a query you write: SQLite counts neither what reads an index nor how long a query takes"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "the file opened read-only"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "SQLite keeps no comments"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "the view dropped and made again in one transaction, with its triggers"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "a trigger cannot be disabled, only dropped"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "SQLite has no sequences"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "the file records foreign keys; what a view or a trigger uses is what SQLite reports as it compiles it"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ROUTINES, "SQLite has no stored functions or procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "SQLite has no stored functions or procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "SQLite has no stored functions or procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "SQLite has no stored functions or procedures"),
}

func (*DB) QueriesReadOnly() {}

func (*DB) HoldsTransactions() {}

func (*DB) OpensReadOnly() {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errFile) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	var refused *refusal
	if !errors.As(err, &refused) {
		return nil
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(refused.message),
		Code:     proto.String(refused.code.String()),
		Severity: proto.String("ERROR"),
		Position: proto.Uint32(refused.position),
		// SQLite gives a row naming a key that is not there the same code: a client has deletes pending to tell.
		Referenced: proto.Bool(refused.code.String() == "SQLITE_CONSTRAINT_FOREIGNKEY"),
	}.Build()
}

// Open opens a file that exists: a mistyped path is an error, never a new database.
func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if p.SSH != nil {
		return dr.openFar(ctx, p)
	}
	file, err := path(p)
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%w: there is no file at %s", errFile, file)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errFile, err)
	case stat.IsDir():
		return nil, fmt.Errorf("%w: %s is a directory", errFile, file)
	}
	source := connector{file: file, readOnly: p.ReadOnly}
	return opened(ctx, p, file, source, source)
}

// openFar opens a file on the server p.SSH reaches.
func (dr Driver) openFar(ctx context.Context, p engine.Params) (engine.DB, error) {
	file := named(p)
	if file == "" {
		return nil, engine.ErrNoTarget
	}
	tunnel, err := dr.Tunnels.Acquire(ctx, *p.SSH)
	if err != nil {
		return nil, err
	}
	d, err := openFar(ctx, p, file, farStarter(tunnel))
	if err != nil {
		tunnel.Close()
		return nil, err
	}
	d.tunnel = tunnel
	d.info.SSHHost = p.SSH.Host
	return d, nil
}

func openFar(ctx context.Context, p engine.Params, file string, start starter) (*DB, error) {
	own := farConnector{start: start, file: file, readOnly: p.ReadOnly, keeper: newKeeper(start)}
	customers := own
	customers.whole = true
	if p.PoolSize <= 0 || p.PoolSize > farSessions {
		p.PoolSize = farSessions
	}
	d, err := opened(ctx, p, file, own, customers)
	if err != nil {
		return nil, err
	}
	d.far = true
	// Where this user may not write the file, SQLite opens it to read.
	err = d.onShell(ctx, func(s *shell) { d.info.ReadOnly = d.info.ReadOnly || !s.writable })
	if err != nil {
		d.Close()
		return nil, err
	}
	var encoding, one string
	d.bits = d.db.QueryRowContext(ctx, "SELECT ieee754(1.0)").Scan(&one) == nil && one == "ieee754(1,0)"
	err = d.db.QueryRowContext(ctx, "PRAGMA encoding").Scan(&encoding)
	if err == nil && encoding != "UTF-8" && d.minor < 40 {
		err = fmt.Errorf("%w: the file holds its text as %s, whose blobs the server's sqlite3, %s, does not write as they are: 3.40 or later does", errFile, encoding, d.info.ServerVersion)
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// onShell gives fn a session of the pool.
func (d *DB) onShell(ctx context.Context, fn func(*shell)) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return conn.Raw(func(c any) error {
		fn(c.(*farConn).s)
		return nil
	})
}

// opened is file's DB: its pool opens connections with own, and its consoles with customers.
func opened(ctx context.Context, p engine.Params, file string, own, customers driver.Connector) (*DB, error) {
	if p.OneConnection {
		own = customers
	}
	d := &DB{db: sql.OpenDB(own), params: p}
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	if p.OneConnection {
		d.db.SetMaxOpenConns(1)
	}
	d.db.SetConnMaxIdleTime(idleFor)
	d.Runner = sqldb.New(d.db, customers, d.kit())

	// Reading the schema is what tells a database from any other file.
	var version string
	var objects int
	err := d.db.QueryRowContext(ctx, "SELECT sqlite_version(), (SELECT COUNT(*) FROM sqlite_master)").Scan(&version, &objects)
	if err != nil {
		d.Close()
		return nil, err
	}
	d.minor = minorOf(version)
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_SQLITE,
		ServerVersion: version,
		Database:      filepath.Base(file),
		DefaultSchema: Schema,
		File:          file,
		ReadOnly:      p.ReadOnly,
	}
	return d, nil
}

// Address is the file p names.
func (Driver) Address(p engine.Params) (string, error) {
	return path(p)
}

// OnlyReads and Reopen: CAPABILITY_RUN_ON_MANY. A file is one database, so Reopen names no other.
func (*DB) OnlyReads(sql string) bool {
	return engine.OnlyReads(sql, sqlsplit.SQLite)
}

func (d *DB) Reopen(string) engine.Params {
	return d.params
}

func (d *DB) kit() sqldb.Kit {
	return sqldb.Kit{
		Dialect:     dialect,
		Syntax:      sqlsplit.SQLite,
		Column:      column,
		ReadOnly:    readOnly,
		Affected:    affected,
		Transaction: transaction,
		Describe:    describe,
		Commits:     commits,
		ValuesTyped: true,
		// SQLite's limit before 3.32, which every build takes.
		MaxParams:        999,
		OneConnection:    d.params.OneConnection,
		TransactionalDDL: true,
		Explain:          d.explain,
		Binder:           binder,
		Typed:            d.typed,
		RowKey:           d.rowKey,
		Cascade:          d.cascader,
	}
}

func (d *DB) Info() engine.Info {
	return d.info
}

// Lacks is the dump and the restore of a file on a server, which this machine's sqlite3 cannot open.
func (d *DB) Lacks(capability dbselectv1.Capability) bool {
	return d.far && capability == dbselectv1.Capability_CAPABILITY_DUMP_RESTORE
}

func (d *DB) Close() {
	_ = d.db.Close()
	d.tunnel.Close()
}

// named is the path the parameters name, as it was written.
func named(p engine.Params) string {
	if p.URL == "" {
		return p.File
	}
	_, file, _ := strings.Cut(p.URL, ":")
	return strings.TrimPrefix(file, "//")
}

// path is the file the parameters name, absolute. A URL is sqlite: and a path; a leading ~/ is the home directory.
func path(p engine.Params) (string, error) {
	file := named(p)
	if file == "" {
		return "", engine.ErrNoTarget
	}
	file, err := filepath.Abs(homedir.Expand(file))
	if err != nil {
		return "", fmt.Errorf("%w: %w", errFile, err)
	}
	return file, nil
}

var counted = []string{"INSERT", "UPDATE", "DELETE", "REPLACE", "WITH"}

// affected reads changes(), which only a statement that writes rows sets: after any other it still holds the
// count of the write before.
func affected(ctx context.Context, conn *sql.Conn, verb string) (int64, error) {
	for _, writes := range counted {
		if verb == writes {
			var n int64
			err := conn.QueryRowContext(ctx, "SELECT changes()").Scan(&n)
			return n, err
		}
	}
	return 0, nil
}

// categoryOf classifies a declared type as SQLite reads one, by the words in it, after the names that say more
// than their affinity does. An empty type is a column declared with none, or a NULL.
func categoryOf(declared string) dbselectv1.TypeCategory {
	name := strings.ToUpper(declared)
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(name, word) {
				return true
			}
		}
		return false
	}
	switch {
	case name == "":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED
	case has("JSON"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
	case has("DATE", "TIME"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	case has("INT"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
	case has("CHAR", "CLOB", "TEXT"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	case has("BLOB"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
}

func column(c *sql.ColumnType) *dbselectv1.ResultColumn {
	return resultColumn(c.Name(), c.DatabaseTypeName())
}

func resultColumn(name, typeName string) *dbselectv1.ResultColumn {
	return dbselectv1.ResultColumn_builder{
		Name:     proto.String(name),
		DataType: proto.String(strings.ToLower(typeName)),
		Category: categoryOf(typeName).Enum(),
	}.Build()
}

func isSystem(relation string) bool {
	return strings.HasPrefix(strings.ToLower(relation), "sqlite_")
}
