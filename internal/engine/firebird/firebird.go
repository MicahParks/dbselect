// Package firebird is the Firebird engine, on nakagami/firebirdsql through database/sql.
package firebird

import (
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

	"github.com/nakagami/firebirdsql"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	DefaultPort = 3050
	idleFor     = 5 * time.Minute
	// idleConns is database/sql's own count of idle connections kept, which ApplyDDL puts back after closing them.
	idleConns = 2
	// maxParams bounds an import's statement: Firebird takes a statement of 64 KB of message, and each row of a
	// UNION ALL is a SELECT of its own.
	maxParams = 1000
	// publicSchema holds a database's own objects, systemSchema Firebird's: Firebird 5 has no schemas, and these are
	// the names Firebird 6 gives the two.
	publicSchema = "PUBLIC"
	systemSchema = "SYSTEM"
)

// TLSModes are the driver's wire-encryption policies: Firebird has no TLS, and encrypts the wire with a key the
// login derives, with no certificate. Empty is enabled, the driver's default: encrypted where the server offers it.
var TLSModes = []string{"enabled", "required", "disabled"}

var errSettings = errors.New("the connection settings are not valid")

var dialect = engine.Dialect{
	Quote: quote,
	Param: func(int) string { return "?" },
	// UNICODE_CI ignores case, whatever the column's collation; a BLOB holds any length of text.
	Text: func(expr string) string {
		return "CAST(" + expr + " AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8) COLLATE UNICODE_CI"
	},
	Like:        "LIKE",
	Day:         func(param string) string { return "CAST(" + param + " AS DATE)" },
	NextDay:     func(param string) string { return "DATEADD(1 DAY TO CAST(" + param + " AS DATE))" },
	EmptyInsert: "DEFAULT VALUES",
}

// quote quotes a name. Firebird 5 has no schemas, so a schema before it is dropped: the catalog's PUBLIC and
// SYSTEM are where the app files a database's objects.
func quote(parts ...string) string {
	if len(parts) > 1 {
		parts = parts[len(parts)-1:]
	}
	return `"` + strings.ReplaceAll(parts[0], `"`, `""`) + `"`
}

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open database: the pool for the app's own SQL, consoles beside it for the customer's, and the SSH
// tunnel they run over.
type DB struct {
	runner *sqldb.Runner
	db     *sql.DB
	tunnel *sshtunnel.Tunnel
	open   *sqldb.IDs[int64]
	info   engine.Info
	// major is the server's version, which decides what of the catalog it has: Firebird 5's index conditions.
	major int
}

var _ engine.DB = (*DB)(nil)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:         dbselectv1.Engine_ENGINE_FIREBIRD,
		Name:           "Firebird",
		Rank:           33,
		Versions:       []string{"5.0"},
		DefaultPort:    DefaultPort,
		TLSModes:       TLSModes,
		TLSNote:        "Firebird's wire encryption, keyed by the login: no certificate",
		EditorDialect:  "Firebird",
		ExplainAnalyze: true,
		Support:        support,
		Dump:           dumpTraits,
	}}
}

var support = []engine.Support{
	engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "Firebird's plan has no estimates or costs, and ANALYZE reports the statement's time and rows alone"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "Firebird lists no database its server holds"),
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
	engine.None(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, "Firebird cannot rename a table"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "a read-only transaction, in which a sequence's NEXT VALUE FOR and GEN_ID still advance it, and RDB$PROFILER still writes its tables"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, "the first 100 tables by name, read a table at a time"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DATA_COMPARE),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_CONVERT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_TEST_DATA),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_INDEX_REPORT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
	engine.Partial(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, "gbak backs up a whole database, and a restore makes a new database of it, leaving the open one as it is"),
	engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "Firebird holds a transaction read-only, never a session"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "Firebird's monitoring tables do not say which attachment a waiting one waits for"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ROUTINES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES),
	engine.None(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "the server has no debugger"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DEPENDENCIES),
}

func (*DB) HoldsTransactions() {}

func (*DB) QueriesReadOnly() {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

// generic are the lines of Firebird's message that say only what kind of refusal it is.
var generic = regexp.MustCompile(`^(Dynamic SQL Error|SQL error code = -?\d+|unsuccessful metadata update|At (line \d+, column \d+|block line: \d+, col: \d+))$`)

// GDS codes.
const (
	foreignKey = 335544466
)

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) || errors.Is(err, errTransactionOpen) || errors.Is(err, errOption) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	var refused *firebirdsql.FbError
	if !errors.As(err, &refused) {
		return nil
	}
	var kept []string
	for _, line := range strings.Split(strings.TrimSpace(refused.Message), "\n") {
		if line = strings.TrimSpace(line); line != "" && !generic.MatchString(line) {
			kept = append(kept, line)
		}
	}
	message := strings.Join(kept, ": ")
	if message == "" {
		message = strings.TrimSpace(refused.Message)
	}
	detail := []string{}
	if refused.SQLCode != 0 {
		detail = append(detail, "SQLCODE "+strconv.Itoa(int(refused.SQLCode)))
	}
	if len(refused.GDSCodes) > 0 {
		detail = append(detail, "GDS "+strconv.Itoa(refused.GDSCodes[len(refused.GDSCodes)-1]))
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(message),
		Code:     proto.String(refused.SQLState),
		Severity: proto.String("ERROR"),
		Detail:   proto.String(strings.Join(detail, ", ")),
		// The same code refuses a row naming a key that is not there.
		Referenced: proto.Bool(slices.Contains(refused.GDSCodes, foreignKey) && strings.Contains(refused.Message, "references are present")),
	}.Build()
}

// at is where Firebird found an error in a statement: its line and column, from 1.
var at = regexp.MustCompile(`(?m)^At line (\d+), column (\d+)$`)

// position is the line and the column where Firebird found an error in its statement, each from 1, or zeros.
func position(err error) (int, int) {
	var refused *firebirdsql.FbError
	if !errors.As(err, &refused) {
		return 0, 0
	}
	m := at.FindStringSubmatch(refused.Message)
	if m == nil {
		return 0, 0
	}
	line, _ := strconv.Atoi(m[1])
	column, _ := strconv.Atoi(m[2])
	return line, column
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if p.ReadOnly {
		return nil, fmt.Errorf("%w a read-only session", engine.ErrUnsupported)
	}
	dsn, host, port, err := config(p)
	if err != nil {
		return nil, err
	}
	var tunnel *sshtunnel.Tunnel
	dial := (&net.Dialer{Timeout: p.ConnectTimeout}).DialContext
	if p.SSH != nil {
		if tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH); err != nil {
			return nil, err
		}
		dial = tunnel.DialContext
	}
	inner, err := firebirdsql.NewConnector(dsn, firebirdsql.WithDialer(dial))
	if err != nil {
		tunnel.Close()
		return nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	open := &sqldb.IDs[int64]{}
	c := connector{Connector: inner, open: open}
	d := &DB{db: sql.OpenDB(c), tunnel: tunnel, open: open}
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	d.db.SetConnMaxIdleTime(idleFor)
	d.runner = sqldb.New(d.db, c, sqldb.Kit{
		Dialect:          dialect,
		Syntax:           sqlsplit.Firebird,
		Column:           column,
		ReadOnly:         readOnly,
		Affected:         func(context.Context, *sql.Conn, string) (int64, error) { return 0, nil },
		Transaction:      transaction,
		Describe:         describe,
		Commits:          commits,
		MaxParams:        maxParams,
		TransactionalDDL: true,
		DDLTx:            &sql.TxOptions{Isolation: sql.IsolationLevel(firebirdsql.LevelReadCommittedNoWait)},
		Begin:            "SET TRANSACTION",
		Format:           format,
		At:               position,
		ExecVerbs:        []string{"INSERT", "UPDATE", "DELETE", "MERGE"},
		Returns:          returns,
		Typed:            d.typed,
		RowKey:           d.rowKey,
		Cascade:          d.cascader,
		Explain:          d.explain,
		Binder:           d.binder(),
	})

	var version, database, user string
	var privileged bool
	err = d.db.QueryRowContext(ctx, infoSQL).Scan(&version, &database, &user, &privileged)
	if err != nil {
		// Firebird 3 has no system privileges: SYSDBA and RDB$ADMIN end other attachments.
		err = d.db.QueryRowContext(ctx, infoSQL3).Scan(&version, &database, &user, &privileged)
	}
	if err != nil {
		_ = d.db.Close()
		tunnel.Close()
		return nil, err
	}
	d.major = major(version)
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_FIREBIRD,
		ServerVersion: version,
		Database:      database,
		DefaultSchema: publicSchema,
		Username:      user,
		Host:          host,
		Port:          port,
		Privileged:    privileged,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// infoSQL describes the attachment. A login is privileged when it sees and ends other attachments.
const (
	infoSQL = `
SELECT RDB$GET_CONTEXT('SYSTEM', 'ENGINE_VERSION'), RDB$GET_CONTEXT('SYSTEM', 'DB_NAME'), CURRENT_USER,
       RDB$SYSTEM_PRIVILEGE(MONITOR_ANY_ATTACHMENT)
FROM RDB$DATABASE`
	infoSQL3 = `
SELECT RDB$GET_CONTEXT('SYSTEM', 'ENGINE_VERSION'), RDB$GET_CONTEXT('SYSTEM', 'DB_NAME'), CURRENT_USER,
       CURRENT_USER = 'SYSDBA' OR CURRENT_ROLE = 'RDB$ADMIN'
FROM RDB$DATABASE`
)

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	return d.runner.Console(ctx)
}

func (d *DB) Cancel(queryID string) bool {
	return d.runner.Cancel(queryID)
}

func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	return d.runner.Plan(ctx, schema, name, c)
}

func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	return d.runner.Apply(ctx, stmts)
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	_ = d.db.Close()
	d.tunnel.Close()
}

// config turns the fields, or a firebird:// URL in the driver's own terms, into the driver's DSN, and names the
// host and port it reaches.
func config(p engine.Params) (string, string, uint16, error) {
	raw := p.URL
	if raw == "" {
		if p.Host == "" {
			return "", "", 0, engine.ErrNoTarget
		}
		if p.Database == "" {
			return "", "", 0, fmt.Errorf("%w: a Firebird connection needs its database's path or alias", errSettings)
		}
		port := p.Port
		if port == 0 {
			port = DefaultPort
		}
		query := url.Values{}
		switch p.TLSMode {
		case "":
		case "enabled", "required", "disabled":
			query.Set("wire_crypt", p.TLSMode)
		default:
			return "", "", 0, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
		}
		u := url.URL{
			Scheme:   "firebird",
			User:     url.UserPassword(p.Username, p.Password),
			Host:     net.JoinHostPort(p.Host, strconv.Itoa(int(port))),
			Path:     "/" + strings.TrimPrefix(p.Database, "/"),
			RawQuery: query.Encode(),
		}
		if strings.HasPrefix(p.Database, "/") {
			u.Path = p.Database
		}
		raw = u.String()
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "firebird" {
		return "", "", 0, fmt.Errorf("%w: a Firebird URL is firebird://user:password@host:port/path-or-alias", errSettings)
	}
	if u.Hostname() == "" {
		return "", "", 0, engine.ErrNoTarget
	}
	port := uint16(DefaultPort)
	if u.Port() != "" {
		n, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil {
			return "", "", 0, fmt.Errorf("%w: port %q", errSettings, u.Port())
		}
		port = uint16(n)
	}
	return raw, u.Hostname(), port, nil
}

// transaction is open while the console holds one that SET TRANSACTION began. A connection that does not answer
// a ping is lost.
func transaction(ctx context.Context, c *sql.Conn) (dbselectv1.TransactionState, error) {
	state := dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	err := raw(c, func(w *conn) error {
		if err := w.Ping(ctx); err != nil {
			return err
		}
		if w.holding() {
			state = dbselectv1.TransactionState_TRANSACTION_STATE_OPEN
		}
		return nil
	})
	return state, err
}

// returns is a statement that returns rows all the same, by its RETURNING: it runs through Query.
func returns(query string) bool {
	return sqlsplit.HasWord(query, sqlsplit.Firebird, "RETURNING")
}
