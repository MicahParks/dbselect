// Package oracle is the Oracle engine, on go-ora through database/sql.
package oracle

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	goora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/configurations"
	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/homedir"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
	"github.com/MicahParks/dbselect/internal/tnsnames"
)

const (
	DefaultPort = 1521
	idleFor     = 5 * time.Minute
	maxParams   = 65535
)

// TLSModes are the values tlsMode takes: no TLS, the default; TCPS trusting any certificate; and TCPS verified.
var TLSModes = []string{"disable", "require", "verify"}

var errSettings = errors.New("the connection settings are not valid")

var dialect = engine.Dialect{
	Quote: quote,
	Param: func(n int) string { return ":" + strconv.Itoa(n) },
	// A collation that ignores case, whatever the column's, so a pattern matches as on every engine.
	Text:    func(expr string) string { return "TO_CHAR(" + expr + ") COLLATE BINARY_CI" },
	Like:    "LIKE",
	Day:     func(param string) string { return "TO_DATE(" + param + ", 'YYYY-MM-DD')" },
	NextDay: func(param string) string { return "TO_DATE(" + param + ", 'YYYY-MM-DD') + 1" },
	// Oracle has no DEFAULT VALUES: defaultRow names a column.
	InsertRows: func(rows [][]string) string {
		selects := make([]string, len(rows))
		for i, params := range rows {
			selects[i] = "SELECT " + strings.Join(params, ", ") + " FROM sys.dual"
		}
		return strings.Join(selects, " UNION ALL ")
	},
	Clauses: withState,
}

func quote(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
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
	db        *sql.DB
	tunnel    *sshtunnel.Tunnel
	initiator *kerberos.Initiator
	info      engine.Info
	driver    Driver
	params    engine.Params
	// domain and name are the database's DB_DOMAIN and DB_NAME, which a pluggable database's service is named by.
	domain, name string
	// text is how the login's sessions compare and sort text.
	text textOrder
	// major is the server's version, as 23.
	major int
	// narrow is a database whose character set is not Unicode, which an NVARCHAR2 and an NCLOB hold more than.
	narrow bool
	// plan is what the planners read in the server's place: a file's.
	plan *engine.Blueprint
	// described are the schemas whose tables a data compare, a conversion, or a query across databases may read.
	described described
	// putsBackWithin is a test's putBackWithin.
	putsBackWithin time.Duration
}

var _ engine.DB = (*DB)(nil)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:         dbselectv1.Engine_ENGINE_ORACLE,
		Name:           "Oracle",
		Rank:           1,
		Versions:       []string{"18c", "21c", "26ai"},
		DefaultPort:    DefaultPort,
		TLSModes:       TLSModes,
		Kerberos:       true,
		EditorDialect:  "PLSQL",
		FormatDialect:  "plsql",
		ExplainAnalyze: true,
		Support:        support,
		Dump:           dumpTraits,
	}}
}

var support = []engine.Support{
	engine.Full(dbselectv1.Capability_CAPABILITY_EXPLAIN, "ANALYZE reads V$SQL_PLAN_STATISTICS_ALL, which SELECT_CATALOG_ROLE grants"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, "every session where V$SESSION is granted, else the login's own"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "a common user in the root whose CONTAINER_DATA takes them in sees the pluggable databases, each opened by its service"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, "Oracle commits before and after each DDL statement"),
	engine.Full(dbselectv1.Capability_CAPABILITY_EDIT, "by ROWID where a table has no key and its rows do not move"),
	engine.Full(dbselectv1.Capability_CAPABILITY_IMPORT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, "a write opens a transaction that waits for Commit, as in Oracle's own tools"),
	engine.None(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "a statement can turn Oracle's read-only session off, and a scheduler job made inside it writes: a login that cannot write is the guarantee"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CONVERT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TEST_DATA, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SERVER_JOBS, "Oracle Scheduler's jobs"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB, "DBMS_SCHEDULER.RUN_JOB"),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "which indexes are used and the slowest queries for a login with SELECT_CATALOG_ROLE; no view of a paid pack is read"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, "the database cannot hold a statement to reading, so one is judged by its words: a SELECT that calls a function that writes would run"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, "Data Pump writes the file in a directory on the server"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "READ_ONLY, since 21c, a default the session can turn off; 18c refuses it"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "ALTER SYSTEM CANCEL SQL, which needs ALTER SYSTEM"),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "ALTER SYSTEM KILL SESSION, which needs ALTER SYSTEM"),
	engine.Full(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "V$SESSION's BLOCKING_SESSION"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "a view's, by CREATE OR REPLACE VIEW, which keeps its columns' names; a materialized view's query stays, since replacing it drops it"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "a trigger is dropped and made again in one block, so a write at that moment runs none; where Oracle refuses the new one, or it does not compile, the old one is made again"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "Restart with from Oracle 18c on"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ROUTINES, "packages and their bodies too; a wrapped one shows no source"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "records, collections, and objects take no value, and show none; a read-only connection runs no routine, since one can turn the session's READ_ONLY off"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "DBMS_DEBUG, which Oracle deprecates and keeps; a routine is compiled for it first, and the login needs DEBUG CONNECT SESSION"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "one that does not compile is saved, as Oracle keeps it, with its errors shown"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "as Oracle records it, by object; which column a view, a trigger, or a routine uses is read from its source"),
}

func (*DB) HoldsTransactions() {}
func (*DB) OpensReadOnly()     {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func hintOf(code int) *string {
	if code == tableChanged {
		return proto.String("A table was made, truncated, or altered after this read began, or just before it. Try again.")
	}
	return nil
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) || errors.Is(err, errAnalyze) || errors.Is(err, errCommand) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	if qe := kerberos.Describe(err); qe != nil {
		return qe
	}
	var refused *network.OracleError
	if !errors.As(err, &refused) {
		return nil
	}
	code := fmt.Sprintf("ORA-%05d", refused.ErrCode)
	first, rest, _ := strings.Cut(strings.TrimSpace(refused.ErrMsg), "\n")
	return dbselectv1.QueryError_builder{
		Message:  proto.String(strings.TrimSpace(strings.TrimPrefix(first, code+":"))),
		Code:     proto.String(code),
		Severity: proto.String("ERROR"),
		Detail:   proto.String(strings.TrimSpace(rest)),
		// ORA-02292 is a delete or an update of a row that rows of another table reference.
		Referenced: proto.Bool(refused.ErrCode == 2292),
		Hint:       hintOf(refused.ErrCode),
	}.Build()
}

// unsettled are the errors that end a session, or that leave a transaction across databases in doubt.
var unsettled = []int{28, 603, 1012, 1089, 1092, 2050, 2052, 2053, 2054, 3113, 3114, 3135, 25408}

// sessionEnded reports an error that says no more of a commit than a lost connection does.
func sessionEnded(err error) bool {
	return refusedWith(err, unsettled...)
}

// refusedWith reports an error of Oracle's with one of codes.
func refusedWith(err error, codes ...int) bool {
	refused, ok := errors.AsType[*network.OracleError](err)
	return ok && slices.Contains(codes, refused.ErrCode)
}

// forbidden reports a view that the login may not see, ORA-00942, or a privilege it lacks, ORA-01031 and 26ai's
// ORA-41900.
func forbidden(err error) bool { return refusedWith(err, 942, 1031, 41900) }

// offset is where in its statement Oracle found an error, from 0, or -1: in the customer's text, where dbselect sent
// its own before it.
func offset(err error) int {
	var refused *network.OracleError
	if !errors.As(err, &refused) || refused.ErrPos() < 0 {
		return -1
	}
	var shifted *prefixed
	if errors.As(err, &shifted) {
		return max(refused.ErrPos()-shifted.by, -1)
	}
	return refused.ErrPos()
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	return dr.open(ctx, p, p.InDatabase)
}

// open opens the database p names, or the service named by service when it is not empty.
func (dr Driver) open(ctx context.Context, p engine.Params, service string) (*DB, error) {
	dsn, host, port, err := config(p, service)
	if err != nil {
		return nil, err
	}
	inner, ok := goora.NewConnector(dsn).(*goora.OracleConnector)
	if !ok {
		return nil, errors.New("go-ora's connector is not an OracleConnector")
	}
	var initiator *kerberos.Initiator
	if p.Kerberos != nil {
		if initiator, err = kerberos.New(*p.Kerberos, p.Password); err != nil {
			return nil, err
		}
		inner.WithKerberosAuth(kerberosAuth{initiator: initiator})
	}
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH)
		if err != nil {
			initiator.Close()
			return nil, err
		}
	}
	dial := configurations.DialerContext(&net.Dialer{Timeout: cmp.Or(p.ConnectTimeout, time.Minute)})
	if tunnel != nil {
		dial = tunnel
	}
	inner.Dialer(lineDialer{dial})
	c := connector{OracleConnector: inner, setup: sessionSetup(p.ReadOnly), one: p.OneConnection, refused: new(atomic.Bool)}
	d := &DB{db: sql.OpenDB(c), tunnel: tunnel, initiator: initiator, driver: dr, params: p}
	if err := readJulian(d.db); err != nil {
		d.Close()
		return nil, err
	}
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	if p.OneConnection {
		d.db.SetMaxOpenConns(1)
	}
	d.db.SetConnMaxIdleTime(idleFor)
	d.Runner = sqldb.New(d.db, c, sqldb.Kit{
		Dialect:       dialect,
		Syntax:        sqlsplit.Oracle,
		Column:        column,
		Affected:      func(context.Context, *sql.Conn, string) (int64, error) { return 0, nil },
		ExecVerbs:     []string{"INSERT", "UPDATE", "DELETE", "MERGE"},
		Transaction:   transaction,
		Describe:      describe,
		Commits:       commits,
		Ended:         sessionEnded,
		Offset:        offset,
		MaxParams:     maxParams,
		OneConnection: p.OneConnection,
		Savepoints: &sqldb.Savepoints{
			Set:        "SAVEPOINT %s",
			RollbackTo: "ROLLBACK TO SAVEPOINT %s",
		},
		Begin:          "SET TRANSACTION READ WRITE",
		Format:         format,
		Inexact:        d.inexact,
		Keeps:          d.keeps,
		OpenConsole:    holdTransactions,
		CommitsOnClose: true,
		DefaultRow:     d.defaultRow,
		Explain:        d.explain,
		Binder:         d.binder(),
		BoundArgs:      boundArgs,
		Typed:          d.typed,
		RowKey:         d.rowKey,
		Cascade:        d.cascader,
		Answer:         answer,
	})

	var version, database, schema, user, charset string
	var domain sql.NullString
	err = d.db.QueryRowContext(ctx, infoSQL).Scan(&version, &database, &schema, &user, &domain, &d.name, &d.text.comp, &d.text.sort, &charset)
	if err != nil {
		d.Close()
		return nil, err
	}
	d.domain = domain.String
	first, _, _ := strings.Cut(version, ".")
	d.major, _ = strconv.Atoi(first)
	d.narrow = charset != "AL32UTF8" && charset != "UTF8"
	if named := release(version); named != "" {
		version = named + " (" + version + ")"
	}
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_ORACLE,
		ServerVersion: version,
		Database:      database,
		DefaultSchema: schema,
		Username:      user,
		Host:          host,
		Port:          port,
		ReadOnly:      p.ReadOnly,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// infoSQL describes the session.
const infoSQL = `
SELECT (SELECT version_full FROM sys.product_component_version FETCH FIRST 1 ROWS ONLY),
       SYS_CONTEXT('USERENV', 'CON_NAME'), SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA'), USER,
       SYS_CONTEXT('USERENV', 'DB_DOMAIN'), SYS_CONTEXT('USERENV', 'DB_NAME'),
       (SELECT value FROM sys.nls_session_parameters WHERE parameter = 'NLS_COMP'),
       (SELECT value FROM sys.nls_session_parameters WHERE parameter = 'NLS_SORT'),
       (SELECT value FROM sys.nls_database_parameters WHERE parameter = 'NLS_CHARACTERSET')
FROM sys.dual`

// release names a version as Oracle markets it: 23.26 and later are 26ai.
func release(full string) string {
	parts := strings.Split(full, ".")
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return ""
	}
	minor := 0
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}
	switch {
	case major == 23 && minor >= 26:
		return "26ai"
	case major == 23:
		return "23ai"
	case major >= 12:
		return strconv.Itoa(major) + "c"
	}
	return ""
}

// sessionSetup is what each connection runs as it opens, in one round trip: text in ISO formats, which values
// sent as text are read back by, and the read-only session where it is asked for.
func sessionSetup(readOnly bool) string {
	statements := []string{
		"ALTER SESSION SET NLS_CALENDAR = 'GREGORIAN'",
		"ALTER SESSION SET NLS_DATE_FORMAT = 'YYYY-MM-DD HH24:MI:SS'",
		"ALTER SESSION SET NLS_TIMESTAMP_FORMAT = 'YYYY-MM-DD HH24:MI:SS.FF'",
		"ALTER SESSION SET NLS_TIMESTAMP_TZ_FORMAT = 'YYYY-MM-DD HH24:MI:SS.FF TZR'",
		"ALTER SESSION SET NLS_NUMERIC_CHARACTERS = '.,'",
	}
	if readOnly {
		statements = append(statements, "ALTER SESSION SET READ_ONLY = TRUE")
	}
	var b strings.Builder
	b.WriteString("BEGIN\n")
	for _, s := range statements {
		b.WriteString("  EXECUTE IMMEDIATE " + engine.Literal(s) + ";\n")
	}
	b.WriteString(refusesPlanted + "END;")
	return b.String()
}

// connector opens go-ora's connections and sets each one's session up.
type connector struct {
	*goora.OracleConnector
	setup string
	// one is a pool of one connection, which is the consoles' too.
	one bool
	// refused is a login that may not stop another session's statement.
	refused *atomic.Bool
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	conn := &watched{connector: c, kept: c.one || sqldb.ForConsole(ctx)}
	opened, err := c.OracleConnector.Connect(context.WithValue(ctx, lineKey{}, &conn.line))
	if err != nil {
		return nil, err
	}
	var ok bool
	if conn.Connection, ok = opened.(*goora.Connection); !ok {
		_ = opened.Close()
		return nil, fmt.Errorf("go-ora's connection is a %T", opened)
	}
	if _, err := conn.ExecContext(ctx, c.setup, nil); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Address is the server p names: a TNS descriptor's first.
func (Driver) Address(p engine.Params) (string, error) {
	_, host, port, err := config(p, "")
	if err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

// OnlyReads and Reopen: CAPABILITY_RUN_ON_MANY. A WITH that defines a function runs a program, and EXPLAIN PLAN
// fills a table and returns no rows.
func (*DB) OnlyReads(sql string) bool {
	lead, _ := sqlsplit.CutLead(sql, sqlsplit.Oracle, "WITH", "EXPLAIN", "FUNCTION", "PROCEDURE")
	program := len(lead) > 1 || len(lead) == 1 && lead[0] == "EXPLAIN"
	return !program && engine.OnlyReads(sql, sqlsplit.Oracle)
}

func (d *DB) Reopen(database string) engine.Params {
	params := d.params
	if database != "" && database != d.info.Database {
		params.InDatabase = d.service(database)
	}
	return params
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	_ = d.db.Close()
	d.initiator.Close()
	d.tunnel.Close()
}

// config turns the fields, or an oracle:// URL in go-ora's own terms, into go-ora's URL, with the host and port
// it names. service replaces the URL's service where it is not empty.
func config(p engine.Params, service string) (string, string, uint16, error) {
	var u *url.URL
	if p.URL != "" {
		var err error
		if u, err = url.Parse(p.URL); err != nil || !strings.EqualFold(u.Scheme, "oracle") {
			return "", "", 0, fmt.Errorf("%w: an Oracle URL is oracle://user:password@host:port/service", errSettings)
		}
	} else {
		var err error
		if u, err = fieldsURL(p); err != nil {
			return "", "", 0, err
		}
	}
	query := u.Query()
	descriptor := connStr(query)
	if u.Hostname() == "" && descriptor == "" {
		return "", "", 0, engine.ErrNoTarget
	}
	if service != "" {
		if descriptor != "" {
			descriptor = tnsnames.WithService(descriptor, service)
			query.Set("connStr", descriptor)
		} else {
			u.Path = "/" + service
		}
	}
	if p.Kerberos == nil && asksKerberos(query) {
		return "", "", 0, fmt.Errorf("%w: a URL's AUTH TYPE=KERBEROS has no Kerberos settings: choose Kerberos as the sign-in in the connection's fields", errSettings)
	}
	if p.Kerberos != nil {
		// The server maps the principal to the user IDENTIFIED EXTERNALLY as it.
		u.User = nil
		for key := range query {
			if strings.EqualFold(strings.TrimSpace(key), "AUTH TYPE") {
				query.Del(key)
			}
		}
		query.Set("AUTH TYPE", "KERBEROS")
	}
	if p.ApplicationName != "" {
		query.Set("PROGRAM", p.ApplicationName)
	}
	if p.ConnectTimeout > 0 {
		query.Set("CONNECTION TIMEOUT", strconv.Itoa(int(p.ConnectTimeout.Seconds())))
	}
	u.RawQuery = query.Encode()
	if descriptor != "" {
		a := tnsnames.Parse("", descriptor)
		return u.String(), a.Host, a.Port, nil
	}
	port := uint16(DefaultPort)
	if n, err := strconv.ParseUint(u.Port(), 10, 16); err == nil {
		port = uint16(n)
	}
	return u.String(), u.Hostname(), port, nil
}

// fieldsURL is go-ora's URL for the fields: a host and a service, or a TNS alias's descriptor, under the TLS mode,
// and a wallet beside either.
func fieldsURL(p engine.Params) (*url.URL, error) {
	var o engine.Oracle
	if p.Oracle != nil {
		o = *p.Oracle
	}
	query := url.Values{}
	tls := true
	switch p.TLSMode {
	case "", "disable":
		tls = false
	case "require":
		query.Set("SSL", "true")
		query.Set("SSL VERIFY", "false")
	case "verify":
		query.Set("SSL", "true")
		query.Set("SSL VERIFY", "true")
	default:
		return nil, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
	}
	u := &url.URL{Scheme: "oracle", User: url.UserPassword(p.Username, p.Password)}
	switch {
	case o.TNSAlias != "":
		dir, err := tnsnames.Dir(o.TNSAdmin, o.Wallet)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errSettings, err)
		}
		a, err := tnsnames.Lookup(dir, o.TNSAlias)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errSettings, err)
		}
		switch {
		case a.TLS && !tls:
			return nil, fmt.Errorf("%w: the TNS alias %s is TCPS: choose the TLS mode verify, or require", errSettings, a.Name)
		case !a.TLS && tls:
			return nil, fmt.Errorf("%w: the TNS alias %s is TCP, not TCPS: choose the TLS mode disable", errSettings, a.Name)
		}
		// go-ora reads the server from connStr where the URL's host is empty; it splits the host from a port.
		u.Host = ":0"
		query.Set("connStr", a.Descriptor)
	case p.Host == "":
		return nil, engine.ErrNoTarget
	default:
		port := p.Port
		if port == 0 {
			port = DefaultPort
		}
		u.Host = net.JoinHostPort(p.Host, strconv.Itoa(int(port)))
		u.Path = "/" + p.Database
	}
	if o.Wallet != "" {
		if !tls {
			return nil, fmt.Errorf("%w: a wallet holds the certificates of TCPS: choose the TLS mode verify, or require", errSettings)
		}
		query.Set("WALLET", homedir.Expand(o.Wallet))
	}
	u.RawQuery = query.Encode()
	return u, nil
}

// connStr is a URL's connect descriptor, under go-ora's key whatever its case, or empty.
func connStr(query url.Values) string {
	for key, values := range query {
		if strings.EqualFold(key, "connStr") && len(values) > 0 && values[0] != "" {
			query.Del(key)
			query.Set("connStr", values[0])
			return values[0]
		}
	}
	return ""
}

// asksKerberos reports a URL whose AUTH TYPE is KERBEROS, as go-ora reads it: a key and a value in any case.
func asksKerberos(query url.Values) bool {
	for key, values := range query {
		if strings.EqualFold(strings.TrimSpace(key), "AUTH TYPE") && len(values) > 0 && strings.EqualFold(strings.TrimSpace(values[0]), "KERBEROS") {
			return true
		}
	}
	return false
}

// kerberosAuth signs go-ora's connections in with the connection's Kerberos initiator. The server sends its
// service and host, which name its principal, and its AP-REP is checked.
type kerberosAuth struct {
	initiator *kerberos.Initiator
}

var _ configurations.KerberosMutualAuthInterface = kerberosAuth{}

func (k kerberosAuth) AuthenticateMutual(server, service string) ([]byte, func([]byte) error, error) {
	return k.initiator.APReq(service + "/" + server)
}

// Authenticate is refused: a go-ora that calls it would not check the server's reply.
func (k kerberosAuth) Authenticate(server, service string) ([]byte, error) {
	return nil, fmt.Errorf("go-ora asked %s/%s's ticket without checking its reply: its fork's AuthenticateMutual is missing", service, server)
}

// transaction reads the session's transaction id: Oracle keeps none failed, rolling back a refused statement
// alone.
func transaction(ctx context.Context, conn *sql.Conn) (dbselectv1.TransactionState, error) {
	var id sql.NullString
	if err := conn.QueryRowContext(ctx, "SELECT SYS.DBMS_TRANSACTION.LOCAL_TRANSACTION_ID FROM sys.dual").Scan(&id); err != nil {
		return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, err
	}
	if id.Valid && id.String != "" {
		return dbselectv1.TransactionState_TRANSACTION_STATE_OPEN, nil
	}
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, nil
}

// holdTransactions turns a query tab's autocommit off, as Oracle's own tools have it: go-ora otherwise commits
// each write as it runs. Commit and Rollback are the console's statements, so it stays off.
func holdTransactions(_ context.Context, conn *sql.Conn) error {
	return conn.Raw(func(dc any) error {
		c, ok := dc.(*watched)
		if !ok {
			return fmt.Errorf("the connection is a %T", dc)
		}
		_, err := c.Begin()
		return err
	})
}

// CallConsole is a console for one call, which commits each statement as it runs.
func (d *DB) CallConsole(ctx context.Context) (engine.Console, error) {
	return d.PlainConsole(ctx)
}

const firstColumnSQL = `
SELECT column_name FROM sys.all_tab_cols
WHERE owner = :1 AND table_name = :2 AND (hidden_column = 'NO' OR user_generated = 'YES') AND virtual_column = 'NO'
ORDER BY column_id NULLS LAST, internal_column_id
FETCH FIRST 1 ROWS ONLY`

// defaultRow inserts a row of defaults by naming its first column's: Oracle has no DEFAULT VALUES.
func (d *DB) defaultRow(ctx context.Context, schema, name string) (string, error) {
	var column string
	err := d.one(ctx, firstColumnSQL, schema, name).Scan(&column)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return "", err
	}
	return "(" + quote(column) + ") VALUES (DEFAULT)", nil
}
