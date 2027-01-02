// Package clickhouse is the ClickHouse engine, on clickhouse-go's native protocol through database/sql.
package clickhouse

import (
	"cmp"
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	DefaultPort = 9000
	idleFor     = 5 * time.Minute
	// maxParams bounds an import's statement: the driver writes each value into its text.
	maxParams = 65535
	// readTimeout is how long the driver waits for a packet; the server sends progress while a statement runs.
	readTimeout = 24 * time.Hour
	// lifetime keeps a console's connection past the driver's default hour, which would end a query tab's session.
	lifetime = 100 * 365 * 24 * time.Hour
)

// TLSModes are the values tlsMode takes: none, TLS without verifying the certificate, and TLS verified.
var TLSModes = []string{"disable", "require", "verify"}

// Protocols are ClickHouse's native protocol, the default, and its HTTP interface, which alone takes Kerberos.
var Protocols = []*dbselectv1.Protocol{
	dbselectv1.Protocol_builder{Name: proto.String("native"), Label: proto.String("Native"), DefaultPort: proto.Uint32(DefaultPort), TlsPort: proto.Uint32(9440)}.Build(),
	dbselectv1.Protocol_builder{Name: proto.String(protocolHTTP), Label: proto.String("HTTP"), DefaultPort: proto.Uint32(8123), TlsPort: proto.Uint32(8443), Kerberos: proto.Bool(true)}.Build(),
}

const protocolHTTP = "http"

var errSettings = errors.New("the connection settings are not valid")

var dialect = engine.Dialect{
	Quote:   quote,
	Param:   func(int) string { return "?" },
	Text:    func(expr string) string { return "toString(" + expr + ")" },
	Like:    "ILIKE",
	Day:     func(param string) string { return "toDate32(" + param + ")" },
	NextDay: func(param string) string { return "toDate32(" + param + ") + 1" },
}

// nameEscaper escapes a name in backticks, inside which ClickHouse reads a backslash as an escape.
var nameEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`")

func quote(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = "`" + nameEscaper.Replace(p) + "`"
	}
	return strings.Join(quoted, ".")
}

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open database: the pool for the app's own SQL, consoles beside it for the customer's, and the SSH
// tunnel they run over. It holds the runner rather than embedding it, so it has none of the runner's edits by row
// key or its cascade: its own Plan inserts alone (edit.go).
type DB struct {
	runner    *sqldb.Runner
	db        *sql.DB
	connector *connector
	tunnel    *sshtunnel.Tunnel
	initiator *kerberos.Initiator
	info      engine.Info
	params    engine.Params
	// named is the database the settings name. With none the session is in the login's default database, and the
	// login script reads every user database.
	named string
}

var (
	_ engine.DB             = (*DB)(nil)
	_ engine.ActivityLister = (*DB)(nil)
	_ engine.QueryCanceller = (*DB)(nil)
	_ engine.Importer       = (*DB)(nil)
	_ engine.Editor         = (*DB)(nil)
	_ engine.MergedCounter  = (*DB)(nil)
	_ engine.TableCreator   = (*DB)(nil)
	_ engine.TableAlterer   = (*DB)(nil)
	_ engine.TableDropper   = (*DB)(nil)
)

var traits = engine.Traits{
	Engine:         dbselectv1.Engine_ENGINE_CLICKHOUSE,
	Name:           "ClickHouse",
	Rank:           25,
	Versions:       []string{"26.8"},
	DefaultPort:    DefaultPort,
	TLSModes:       TLSModes,
	Protocols:      Protocols,
	EditorDialect:  "ClickHouse",
	FormatDialect:  "clickhouse",
	ExplainAnalyze: true,
	Support:        support,
	CreateOptions:  createOptions,
	Kerberos:       true,
	// The HTTP interface's principal, as a browser names it.
	KerberosServicePrincipal: "HTTP/<host>",
}

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{traits}
}

var support = []engine.Support{
	engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "EXPLAIN PLAN's steps and the indexes they read, without costs; ANALYZE runs a read alone, for its time and the rows it read"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ACTIVITY, "running queries alone, from system.processes: ClickHouse lists no idle connection"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, "ClickHouse has no foreign keys"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "every database is a schema already"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, "a table's primary key is fixed when it is made, and ClickHouse has no unique key"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, "ClickHouse has no foreign keys"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "ClickHouse's indexes are data-skipping indexes, which ALTER TABLE … ADD INDEX makes in the editor"),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_EDIT, "new rows alone, in one INSERT: ClickHouse keeps no key unique, so no row is found to change or delete"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_IMPORT, "the rows wait in a temporary table until Commit moves them in one INSERT … SELECT, which ClickHouse may apply in part if it fails"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, "of any table engine, a MergeTree's with its sorting key and partitions; a TTL and codecs are written in the SQL editor, and ClickHouse has no unique or foreign keys"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, "ClickHouse's transactions are experimental and off unless the server turns them on"),
	engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "the statement's readonly setting, which it cannot change, on a statement that reads"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, "ClickHouse has no foreign keys"),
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
	engine.NoDumpTool(),
	engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "readonly on every statement, which the session cannot change; INSERT INTO FUNCTION, BACKUP, and RESTORE pass it, for a login granted them"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "KILL QUERY, which needs SELECT on system.processes"),
	engine.None(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "ClickHouse cannot end a connection: KILL QUERY stops its statement"),
	engine.None(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "system.processes does not say what a query waits for"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ROUTINES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "a function of ClickHouse's is one expression"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DEPENDENCIES),
}

func (*DB) QueriesReadOnly() {}

func (*DB) OpensReadOnly() {}

func (*DB) Explains() {}

// AppliesTogether: Plan stages a commit's rows so that its last INSERT keeps all of them or none.
func (*DB) AppliesTogether() {}

func (*DB) AltersColumns() {}

func (*DB) AltersChecks() {}

func (*DB) RenamesTables() {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

// position is where a syntax error was found: ClickHouse's byte offset, from 1.
var position = regexp.MustCompile(`failed at position (\d+)`)

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) || errors.Is(err, errNotRunning) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	if qe := kerberos.Describe(err); qe != nil {
		return qe
	}
	if change, ok := errors.AsType[*changeError](err); ok {
		return dbselectv1.QueryError_builder{Message: proto.String(change.Error())}.Build()
	}
	var unread *unreadableType
	if errors.As(err, &unread) {
		return dbselectv1.QueryError_builder{Message: proto.String(unread.Error())}.Build()
	}
	var refused *clickhouse.Exception
	if !errors.As(err, &refused) {
		return nil
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(refused.Message),
		Code:     proto.String(strconv.Itoa(int(refused.Code))),
		Severity: proto.String("ERROR"),
	}.Build()
}

// offset is where in its statement a syntax error was found, a byte offset from 0, or -1: in the customer's
// statement, past a prefix the app sent before it.
func offset(err error) int {
	var refused *clickhouse.Exception
	if !errors.As(err, &refused) {
		return -1
	}
	m := position.FindStringSubmatch(refused.Message)
	if m == nil {
		return -1
	}
	n, convErr := strconv.Atoi(m[1])
	if convErr != nil {
		return -1
	}
	var p *prefixed
	if errors.As(err, &p) {
		n -= p.n
	}
	return max(n-1, -1)
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	opts, err := options(p)
	if err != nil {
		return nil, err
	}
	var initiator *kerberos.Initiator
	if p.Kerberos != nil {
		if initiator, err = kerberos.New(*p.Kerberos, p.Password); err != nil {
			return nil, err
		}
		opts.TransportFunc = signIn(initiator, cmp.Or(p.Kerberos.ServicePrincipal, "HTTP/"+p.Host))
	}
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH)
		if err != nil {
			initiator.Close()
			return nil, err
		}
		opts.DialContext = func(ctx context.Context, addr string) (net.Conn, error) {
			return tunnel.DialContext(ctx, "tcp", addr)
		}
	}
	c := newConnector(clickhouse.Connector(opts), opts.Protocol == clickhouse.HTTP, p.ReadOnly)
	d := &DB{db: sql.OpenDB(c), connector: c, tunnel: tunnel, initiator: initiator, params: p, named: opts.Auth.Database}
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	d.db.SetConnMaxIdleTime(idleFor)
	d.runner = sqldb.New(d.db, c, sqldb.Kit{
		Dialect:        dialect,
		Syntax:         sqlsplit.ClickHouse,
		Drains:         true,
		Column:         resultColumn,
		Inexact:        inexact,
		TellsText:      true,
		ReadOnly:       readOnly,
		Affected:       affected,
		Transaction:    transaction,
		Describe:       describe,
		MaxParams:      maxParams,
		NoTransactions: true,
		Explain:        d.explain,
		Binder:         binder,
		Offset:         offset,
		ExecVerbs:      []string{"INSERT"},
	})

	var version, database, user string
	if err := d.db.QueryRowContext(ctx, "SELECT version(), currentDatabase(), currentUser()").Scan(&version, &database, &user); err != nil {
		d.Close()
		return nil, err
	}
	privileged, err := d.privileged(ctx)
	if err != nil {
		d.Close()
		return nil, err
	}
	if c.http {
		c.sessionTimeout.Store(d.maxSessionTimeout(ctx))
	}
	host, port, _ := net.SplitHostPort(opts.Addr[0])
	portNumber, _ := strconv.ParseUint(port, 10, 16)
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_CLICKHOUSE,
		ServerVersion: version,
		Database:      database,
		DefaultSchema: database,
		Username:      user,
		Host:          host,
		Port:          uint16(portNumber),
		ReadOnly:      p.ReadOnly,
		Privileged:    privileged,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// powers are the grants a login holds that read-only does not hold: stopping other logins' queries, and reading
// what the server can reach beyond its databases. A table function's read is a read.
var powers = []string{"ALL", "KILL QUERY", "SOURCES", "FILE", "URL", "REMOTE", "S3", "AZURE", "HDFS", "HIVE", "MONGO",
	"MYSQL", "POSTGRES", "SQLITE", "ODBC", "JDBC", "REDIS", "KAFKA", "NATS", "RABBITMQ", "YTSAURUS", "ARROW FLIGHT",
	"BIGQUERY", "DISK"}

// privileged reads the login's grants, its roles' merged in, which any login may read of its own.
func (d *DB) privileged(ctx context.Context) (bool, error) {
	privileged := false
	err := sqldb.Each(ctx, d.db, "SHOW GRANTS FINAL", nil, func(rows *sql.Rows) error {
		var line string
		if err := rows.Scan(&line); err != nil {
			return err
		}
		granted, ok := strings.CutPrefix(line, "GRANT ")
		if !ok {
			return nil
		}
		granted, _, _ = strings.Cut(granted, " ON ")
		for _, privilege := range strings.Split(granted, ", ") {
			if slices.Contains(powers, privilege) {
				privileged = true
			}
		}
		return nil
	})
	return privileged, err
}

// invalidSessionTimeout is ClickHouse's INVALID_SESSION_TIMEOUT, whose message names max_session_timeout.
const invalidSessionTimeout = 374

var maxSessionTimeoutIs = regexp.MustCompile(`max_session_timeout: (\d+)`)

// maxSessionTimeout is the longest an HTTP session may wait between statements, in seconds, which the server names
// to any login in refusing a longer one: max_session_timeout is its config file's, which no system table lists.
// Zero, the server's default minute, where it names none.
func (d *DB) maxSessionTimeout(ctx context.Context) uint64 {
	longest := uint64(math.MaxUint32)
	ctx = context.WithValue(ctx, settingsKey{}, clickhouse.Settings{"session_timeout": longest})
	err := d.db.QueryRowContext(ctx, "SELECT 1").Scan(new(uint8))
	if err == nil {
		return longest
	}
	refused, ok := errors.AsType[*clickhouse.Exception](err)
	if !ok || refused.Code != invalidSessionTimeout {
		return 0
	}
	m := maxSessionTimeoutIs.FindStringSubmatch(refused.Message)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseUint(m[1], 10, 64)
	return n
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	_ = d.db.Close()
	d.tunnel.Close()
	d.initiator.Close()
}

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	return d.runner.Console(ctx)
}

func (d *DB) Cancel(queryID string) bool {
	return d.runner.Cancel(queryID)
}

// options turns the fields, or a clickhouse:// URL in the driver's own terms, into the driver's settings.
func options(p engine.Params) (*clickhouse.Options, error) {
	var opts *clickhouse.Options
	protocol := p.Protocol
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		if err != nil || u.Scheme != "clickhouse" {
			return nil, fmt.Errorf("%w: a ClickHouse URL is clickhouse://user:password@host:port/database", errSettings)
		}
		// The driver takes HTTP from an http or https scheme, which would not name ClickHouse: protocol=http does.
		query := u.Query()
		protocol = query.Get("protocol")
		query.Del("protocol")
		u.RawQuery = query.Encode()
		if protocol == protocolHTTP {
			u.Scheme = "http"
			if secure, err := strconv.ParseBool(cmp.Or(query.Get("secure"), strconv.FormatBool(query.Has("secure")))); err == nil && secure {
				u.Scheme = "https"
			}
		}
		if opts, err = clickhouse.ParseDSN(u.String()); err != nil {
			return nil, fmt.Errorf("%w: %w", errSettings, err)
		}
	} else {
		if p.Host == "" {
			return nil, engine.ErrNoTarget
		}
		opts = &clickhouse.Options{Auth: clickhouse.Auth{Database: p.Database, Username: p.Username, Password: p.Password}}
		if p.Kerberos != nil {
			if protocol != protocolHTTP {
				return nil, fmt.Errorf("%w: Kerberos signs in over ClickHouse's HTTP interface alone: choose the HTTP protocol", errSettings)
			}
			// The principal's password is Kerberos's, and ClickHouse maps the principal to its user.
			opts.Auth = clickhouse.Auth{Database: p.Database}
		}
		port := p.Port
		switch p.TLSMode {
		case "", "disable":
		case "require":
			opts.TLS = &tls.Config{InsecureSkipVerify: true}
		case "verify":
			opts.TLS = &tls.Config{ServerName: p.Host}
		default:
			return nil, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
		}
		if port == 0 {
			port = traits.Port(protocol, p.TLSMode)
		}
		opts.Addr = []string{net.JoinHostPort(p.Host, strconv.Itoa(int(port)))}
	}
	switch protocol {
	case "", "native":
	case protocolHTTP:
		opts.Protocol = clickhouse.HTTP
	default:
		return nil, fmt.Errorf("%w: protocol %q is not one of native and http", errSettings, protocol)
	}
	if len(opts.Addr) == 0 || opts.Addr[0] == "" {
		return nil, engine.ErrNoTarget
	}
	if p.ApplicationName != "" {
		name, version, _ := strings.Cut(p.ApplicationName, "/")
		opts.ClientInfo.Products = append(opts.ClientInfo.Products, struct{ Name, Version string }{name, version})
	}
	if p.ConnectTimeout > 0 {
		opts.DialTimeout = p.ConnectTimeout
	}
	opts.ReadTimeout = readTimeout
	opts.ConnMaxLifetime = lifetime
	opts.OrderedMaps = true
	opts.Logger = nil
	return opts, nil
}

// transaction asks the connection whether it is still there: ClickHouse holds no transaction.
func transaction(ctx context.Context, conn *sql.Conn) (dbselectv1.TransactionState, error) {
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, conn.PingContext(ctx)
}

func resultColumn(c *sql.ColumnType) *dbselectv1.ResultColumn {
	return dbselectv1.ResultColumn_builder{
		Name:     proto.String(c.Name()),
		DataType: proto.String(c.DatabaseTypeName()),
		Category: categoryOf(c.DatabaseTypeName()).Enum(),
	}.Build()
}

var systemSchemas = []string{"system", "information_schema", "INFORMATION_SCHEMA"}
