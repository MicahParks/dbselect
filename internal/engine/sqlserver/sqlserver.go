// Package sqlserver is the SQL Server engine, on go-mssqldb through database/sql.
package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	DefaultPort = 1433
	idleFor     = 5 * time.Minute
	// maxParams stays under the 2,100 parameters SQL Server takes in one request.
	maxParams = 2000
)

// TLSModes are the values tlsMode takes: the driver's encrypt words, and mandatory without verifying the
// certificate. Empty is optional, as the driver's own default: the login encrypted, the certificate not verified.
var TLSModes = []string{"disable", "optional", "mandatory", "mandatory-unverified", "strict"}

var errSettings = errors.New("the connection settings are not valid")

var dialect = engine.Dialect{
	Quote: quote,
	Param: func(n int) string { return "@p" + strconv.Itoa(n) },
	// A collation that ignores case, whatever the column's, so a pattern matches as on every engine.
	Text: func(expr string) string {
		return "CAST(" + expr + " AS NVARCHAR(MAX)) COLLATE Latin1_General_100_CI_AS"
	},
	Like:        "LIKE",
	Literal:     nLiteral,
	Day:         func(param string) string { return "CAST(" + param + " AS DATE)" },
	NextDay:     func(param string) string { return "DATEADD(day, 1, CAST(" + param + " AS DATE))" },
	EmptyInsert: "DEFAULT VALUES",
	Clauses:     clustering,
	SaysNull: func(dataType string) bool {
		name, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(dataType)), " ")
		return name == "sysname"
	},
}

func quote(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = "[" + strings.ReplaceAll(p, "]", "]]") + "]"
	}
	return strings.Join(quoted, ".")
}

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open database: the pool for the app's own SQL, consoles beside it for the customer's, and the SSH
// tunnel they run over.
type DB struct {
	*sqldb.Runner
	db     *sql.DB
	tunnel *sshtunnel.Tunnel
	signIn *signIn
	info   engine.Info
	driver Driver
	params engine.Params
	// utf8 is a server whose collations sort text by its code points (bytewise).
	utf8 bool
	// json is a server with the types json and vector.
	json bool
	// plan is what the planners read in the server's place: a file's.
	plan *engine.Blueprint
}

var _ engine.DB = (*DB)(nil)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:                   dbselectv1.Engine_ENGINE_SQLSERVER,
		Name:                     "SQL Server",
		Rank:                     3,
		Versions:                 []string{"2019", "2022", "2025"},
		DefaultPort:              DefaultPort,
		TLSModes:                 TLSModes,
		EditorDialect:            "MSSQL",
		FormatDialect:            "transactsql",
		ExplainAnalyze:           true,
		Support:                  support,
		Dump:                     dumpTraits,
		Kerberos:                 true,
		KerberosServicePrincipal: servicePrincipal,
	}}
}

const noReadOnly = "SQL Server holds no session or statement read-only: a login that cannot write is the guarantee"

var support = []engine.Support{
	engine.Full(dbselectv1.Capability_CAPABILITY_EXPLAIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_EDIT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_IMPORT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, noReadOnly),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CONVERT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TEST_DATA, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SERVER_JOBS, "SQL Server Agent's jobs, through msdb's procedures"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB, "sp_start_job"),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "which indexes are used, the slowest queries, and SQL Server's own suggestions of missing indexes, for a login with VIEW SERVER STATE"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, "the database cannot hold a statement to reading, so one is judged by its words: a SELECT that calls a function that writes would run"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, "sqlpackage's .bacpac, of the schema and the data together, imported into a database that holds nothing yet"),
	engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, noReadOnly),
	engine.None(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "SQL Server ends a session with KILL, and cannot cancel its statement alone"),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "the session a request waits behind, from sys.dm_exec_requests"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "the MS_Description extended property, which SQL Server's tools show as the comment"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "ALTER VIEW, which drops an indexed view's indexes"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ROUTINES, "an encrypted one, and one written in .NET, shows no source"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "a table-valued parameter takes no rows, and a cursor handed back is not read"),
	engine.None(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "not built for this database"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "by ALTER, which keeps its permissions"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "from SQL Server's own record, columns included; a routine's ALTER TABLE or CREATE INDEX, which it doesn't record, is found in its source"),
}

func (*DB) HoldsTransactions() {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	if qe := kerberos.Describe(err); qe != nil {
		return qe
	}
	var refused mssql.Error
	if !errors.As(err, &refused) {
		return nil
	}
	// The code is the error's number; the detail is what else SQL Server says of it.
	detail := fmt.Sprintf("state %d, level %d", refused.State, refused.Class)
	if refused.ProcName != "" {
		detail += fmt.Sprintf(", in %s at line %d", refused.ProcName, refused.LineNo)
	} else if refused.LineNo > 0 {
		detail += fmt.Sprintf(", line %d", refused.LineNo)
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(refused.Message),
		Code:     proto.String(strconv.Itoa(int(refused.Number))),
		Severity: proto.String("ERROR"),
		Detail:   proto.String(detail),
		// 547 is also a check constraint's refusal, and a row naming a key that is not there.
		Referenced: proto.Bool(refused.Number == 547 && referencing.MatchString(refused.Message) && !otherKind.MatchString(refused.Message)),
	}.Build()
}

// refusedWith reports an error of the server's by any of these numbers.
func refusedWith(err error, numbers ...int32) bool {
	refused, ok := errors.AsType[mssql.Error](err)
	return ok && slices.Contains(numbers, refused.Number)
}

// unseen reports what the server refuses a login that may not see its state.
func unseen(err error) bool { return refusedWith(err, 297, 300, 371) }

// gone are the error of a shutdown, and those Azure SQL's gateway gives for a database that it lost or is moving.
var gone = []int32{6005, 40197, 40501, 40540, 40613, 42108, 42109}

// sessionEnded reports the error of a session that SQL Server ends, by KILL, a shutdown, or a fault, which comes as readily
// after the log has a commit as before it.
func sessionEnded(err error) bool {
	const endsSession = 20
	var refused mssql.Error
	return errors.As(err, new(mssql.ServerError)) || errors.As(err, &refused) && refused.Class >= endsSession || refusedWith(err, gone...)
}

// referencing and otherKind are the kinds of constraint 547 names, words no language translates: REFERENCE alone is a
// row still referenced. A constraint's own name may hold one too.
var (
	referencing = regexp.MustCompile(`\bREFERENCE\b`)
	otherKind   = regexp.MustCompile(`\b(CHECK|FOREIGN KEY)\b`)
)

// line is the line of the statement an error names: not one inside a procedure it called.
func line(err error) int {
	var refused mssql.Error
	if !errors.As(err, &refused) || refused.ProcName != "" {
		return 0
	}
	return int(refused.LineNo)
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	return dr.open(ctx, p, p.InDatabase)
}

// open opens the database p names, or the one named by database when it is not empty.
func (dr Driver) open(ctx context.Context, p engine.Params, database string) (*DB, error) {
	if p.ReadOnly {
		return nil, fmt.Errorf("%w a read-only session", engine.ErrUnsupported)
	}
	cfg, err := config(p)
	if err != nil {
		return nil, err
	}
	if database != "" {
		cfg.Database = database
	}
	var signIn *signIn
	if p.Kerberos != nil {
		if signIn, err = withKerberos(&cfg, *p.Kerberos, p.Password); err != nil {
			return nil, err
		}
	}
	connector := mssql.NewConnectorConfig(cfg)
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH)
		if err != nil {
			signIn.close()
			return nil, err
		}
		connector.Dialer = tunneled{tunnel: tunnel, host: cfg.Host}
	}
	d := &DB{db: sql.OpenDB(connector), tunnel: tunnel, signIn: signIn, driver: dr, params: p}
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	if p.OneConnection {
		d.db.SetMaxOpenConns(1)
	}
	d.db.SetConnMaxIdleTime(idleFor)
	d.Runner = sqldb.New(d.db, connector, sqldb.Kit{
		Dialect:          dialect,
		Syntax:           sqlsplit.TSQL,
		Drains:           true,
		CanStop:          canStop,
		Column:           column,
		Affected:         affected,
		Transaction:      transaction,
		Describe:         describe,
		Commits:          commits,
		HidesAnswer:      true,
		Ended:            sessionEnded,
		MaxParams:        maxParams,
		OneConnection:    p.OneConnection,
		TransactionalDDL: true,
		Savepoints: &sqldb.Savepoints{
			Set:        "SAVE TRANSACTION %s",
			RollbackTo: "ROLLBACK TRANSACTION %s",
		},
		Begin:     "BEGIN TRANSACTION",
		Format:    format,
		Line:      line,
		Changed:   changed,
		Explain:   d.explain,
		Binder:    binder,
		Typed:     d.typed,
		EachTyped: d.eachOwn,
		Keeps:     d.keeps,
		Inexact:   inexact,
		RowKey:    d.rowKey,
		Cascade:   d.cascader,
	})

	var version, major, current, schema, user string
	var edition int
	if err := d.row(ctx, infoSQL).Scan(&version, &major, &current, &schema, &user, &edition); err != nil {
		d.Close()
		return nil, err
	}
	d.utf8, d.json = since(major, edition, utf8From), since(major, edition, jsonFrom)
	if year, ok := years[major]; ok {
		version = year + " (" + version + ")"
	}
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_SQLSERVER,
		ServerVersion: version,
		Database:      current,
		DefaultSchema: schema,
		Username:      user,
		Host:          cfg.Host,
		Port:          uint16(cfg.Port),
	}
	if d.info.Port == 0 {
		d.info.Port = DefaultPort
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// years names a major version as its release is known.
var years = map[string]string{"12": "2014", "13": "2016", "14": "2017", "15": "2019", "16": "2022", "17": "2025"}

// infoSQL describes the session.
const infoSQL = `
SELECT CAST(SERVERPROPERTY('ProductVersion') AS NVARCHAR(128)),
       CAST(SERVERPROPERTY('ProductMajorVersion') AS NVARCHAR(16)),
       DB_NAME(), COALESCE(SCHEMA_NAME(), ''), SUSER_SNAME(), CAST(SERVERPROPERTY('EngineEdition') AS INT)`

// tunneled dials through the SSH tunnel and has the server's name resolved at its far end.
type tunneled struct {
	tunnel *sshtunnel.Tunnel
	host   string
}

func (t tunneled) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return t.tunnel.DialContext(ctx, network, addr)
}

func (t tunneled) HostName() string {
	return t.host
}

// Address is the server p names.
func (Driver) Address(p engine.Params) (string, error) {
	cfg, err := config(p)
	if err != nil {
		return "", err
	}
	port := cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	return net.JoinHostPort(cfg.Host, strconv.FormatUint(port, 10)) + cfg.Instance, nil
}

// queueWords are Service Broker's, which take a message off a queue or put one on, from a batch that begins as a
// query.
var queueWords = []string{"RECEIVE", "SEND", "CONVERSATION"}

// OnlyReads and Reopen: CAPABILITY_RUN_ON_MANY.
func (*DB) OnlyReads(sql string) bool {
	return engine.OnlyReads(sql, sqlsplit.TSQL) && loneQuery(sql) && !slices.ContainsFunc(queueWords, func(word string) bool {
		return sqlsplit.HasWord(sql, sqlsplit.TSQL, word)
	})
}

func (d *DB) Reopen(database string) engine.Params {
	params := d.params
	params.InDatabase = cmp.Or(database, d.info.Database)
	return params
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	_ = d.db.Close()
	d.tunnel.Close()
	d.signIn.close()
}

// config turns the fields, or a sqlserver:// URL in the driver's own terms, into the driver's settings.
func config(p engine.Params) (msdsn.Config, error) {
	dsn := p.URL
	if dsn == "" {
		if p.Host == "" {
			return msdsn.Config{}, engine.ErrNoTarget
		}
		port := p.Port
		if port == 0 {
			port = DefaultPort
		}
		query := url.Values{}
		if p.Database != "" {
			query.Set("database", p.Database)
		}
		switch p.TLSMode {
		case "", "optional":
			query.Set("encrypt", "optional")
			query.Set("trustservercertificate", "true")
		case "disable", "strict":
			query.Set("encrypt", p.TLSMode)
		case "mandatory":
			query.Set("encrypt", "mandatory")
		case "mandatory-unverified":
			query.Set("encrypt", "mandatory")
			query.Set("trustservercertificate", "true")
		default:
			return msdsn.Config{}, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
		}
		u := url.URL{
			Scheme:   "sqlserver",
			User:     url.UserPassword(p.Username, p.Password),
			Host:     net.JoinHostPort(p.Host, strconv.Itoa(int(port))),
			RawQuery: query.Encode(),
		}
		dsn = u.String()
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		return cfg, fmt.Errorf("%w: %w", errSettings, err)
	}
	if cfg.Host == "" {
		return cfg, engine.ErrNoTarget
	}
	if p.ApplicationName != "" {
		cfg.AppName = p.ApplicationName
	}
	if p.ConnectTimeout > 0 {
		cfg.DialTimeout = p.ConnectTimeout
	}
	return cfg, nil
}

func affected(ctx context.Context, conn *sql.Conn, _ string) (int64, error) {
	var n int64
	err := conn.QueryRowContext(ctx, "SELECT CAST(@@ROWCOUNT AS BIGINT)").Scan(&n)
	return n, err
}

// changed runs an edit and reads its own count.
func changed(ctx context.Context, tx *sql.Tx, st engine.Statement) (int64, error) {
	var n int64
	err := countedEdit(ctx, tx, st.SQL+countRows, sqldb.Args(st.Args), &n)
	return n, err
}

// setOperators join a SELECT to the one before it in one result set.
var setOperators = []string{"UNION", "ALL", "EXCEPT", "INTERSECT"}

// statementLeads begin a T-SQL statement that reads no rows and that no query holds outside parentheses. One
// typed after a query without a semicolon is in the query's batch, and would not run if the batch were stopped.
var statementLeads = []string{
	"BEGIN", "COMMIT", "ROLLBACK", "SAVE", "SET", "USE", "DECLARE", "IF", "WHILE", "PRINT", "RAISERROR", "THROW",
	"WAITFOR", "RETURN", "GOTO", "BREAK", "CONTINUE", "OPEN", "CLOSE", "DEALLOCATE", "DBCC", "CHECKPOINT", "DENY",
	"BACKUP", "RESTORE", "RECONFIGURE", "SHUTDOWN", "REVERT", "SETUSER", "ENABLE", "DISABLE", "ADD", "BULK",
	"READTEXT", "WRITETEXT", "UPDATETEXT",
}

// loneQuery reports a batch that is one query and nothing else: it begins as one, its SELECTs outside
// parentheses make one result set, where a batch of several written without a semicolon sends a result set for
// each, and no other statement follows it.
func loneQuery(query string) bool {
	first := sqlsplit.Words(query, sqlsplit.TSQL, 1)
	if len(first) == 0 || !slices.Contains([]string{"SELECT", "WITH"}, strings.ToUpper(first[0])) {
		return false
	}
	for _, lead := range statementLeads {
		if _, _, found := sqlsplit.CutWord(query, sqlsplit.TSQL, lead); found {
			return false
		}
	}
	_, rest, _ := sqlsplit.CutWord(query, sqlsplit.TSQL, "SELECT")
	for {
		before, after, found := sqlsplit.CutWord(rest, sqlsplit.TSQL, "SELECT")
		if !found {
			return true
		}
		words := sqlsplit.Words(before, sqlsplit.TSQL, 1<<20)
		if len(words) == 0 || !slices.Contains(setOperators, strings.ToUpper(words[len(words)-1])) {
			return false
		}
		rest = after
	}
}

// canStop reports whether a result of query, a batch that only reads, may end the batch at the rows a run keeps,
// by the attention that stops it. Only a batch that is one query: an attention ends the whole batch, so a later
// result set or a COMMIT after the query would never run. Not one that reads a function of the statement before
// it, @@ROWCOUNT or @@ERROR, which the question below would answer. And not, on a connection that may hold a
// transaction, while one is open under XACT_ABORT: an attention rolls it back.
func canStop(ctx context.Context, conn *sql.Conn, query string, held bool) (bool, error) {
	if !loneQuery(query) {
		return false, nil
	}
	if !held {
		return true, nil
	}
	if strings.Contains(query, "@@") {
		return false, nil
	}
	var kept bool
	err := conn.QueryRowContext(ctx, "SELECT CAST(CASE WHEN @@TRANCOUNT > 0 AND @@OPTIONS & 16384 <> 0 THEN 0 ELSE 1 END AS BIT)").Scan(&kept)
	return kept, err
}

// transaction reads XACT_STATE(): a transaction that can only be rolled back is failed.
func transaction(ctx context.Context, conn *sql.Conn) (dbselectv1.TransactionState, error) {
	var state int64
	if err := conn.QueryRowContext(ctx, "SELECT CAST(XACT_STATE() AS BIGINT)").Scan(&state); err != nil {
		return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, err
	}
	switch state {
	case 1:
		return dbselectv1.TransactionState_TRANSACTION_STATE_OPEN, nil
	case -1:
		return dbselectv1.TransactionState_TRANSACTION_STATE_FAILED, nil
	}
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, nil
}
