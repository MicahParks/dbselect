// Package mysql is the MySQL and MariaDB engine, on go-sql-driver through database/sql.
package mysql

import (
	"cmp"
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	DefaultPort  = 3306
	interruptFor = 5 * time.Second
	idleFor      = 5 * time.Minute
)

// TLSModes are the values tlsMode takes, MySQL's own in lower case. Empty is preferred, as its client's is.
var TLSModes = []string{"disabled", "preferred", "required", "verify-identity"}

var errSettings = errors.New("the connection settings are not valid")

var dialect = engine.Dialect{
	Quote:          quote,
	SaysNull:       saysNull,
	PrimaryUnnamed: true,
	Clauses:        notEnforced,
	TableOptions:   tableOptions,
	Param:          func(int) string { return "?" },
	Text:           func(expr string) string { return "CAST(" + expr + " AS CHAR)" },
	Like:           "LIKE",
	Day:            func(param string) string { return "DATE(" + param + ")" },
	NextDay:        func(param string) string { return "DATE(" + param + ") + INTERVAL 1 DAY" },
	EmptyInsert:    "() VALUES ()",
}

// saysNull reports a timestamp: with explicit_defaults_for_timestamp off, as it is before MariaDB 10.10, one that does not
// say NULL takes none.
func saysNull(dataType string) bool {
	// An attribute may follow the type.
	name, _, _ := strings.Cut(strings.ToLower(dataType), "(")
	words := strings.Fields(name)
	return len(words) > 0 && words[0] == "timestamp"
}

func quote(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = "`" + strings.ReplaceAll(p, "`", "``") + "`"
	}
	return strings.Join(quoted, ".")
}

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open server: the pool for the app's own SQL, consoles beside it for the customer's, and the SSH
// tunnel they run over.
type DB struct {
	*sqldb.Runner
	db     *sql.DB
	tunnel *sshtunnel.Tunnel
	info   engine.Info
	// syntax is how a session reads SQL as the server opens it, and itself a session in whose strings a backslash stands
	// for itself.
	syntax sqlsplit.Syntax
	itself bool
	params engine.Params
	open   *sqldb.IDs[int64]
	// several opens connections whose statements may hold several: a swap's.
	several driver.Connector
	// plan is what the planners read in the server's place: a file's.
	plan *engine.Blueprint
}

var _ engine.DB = (*DB)(nil)

// MySQL is an open MySQL or MariaDB server.
type MySQL struct{ *DB }

var (
	_ engine.ReadOnlyQuerier  = (*MySQL)(nil)
	_ engine.LoginHolder      = (*MySQL)(nil)
	_ engine.ReadOnlySessions = (*MySQL)(nil)
	_ engine.CascadeDeleter   = (*MySQL)(nil)
)

// QueriesReadOnly and OpensReadOnly: MySQL and MariaDB enforce a read-only transaction and session.
func (*MySQL) QueriesReadOnly() {}

func (*MySQL) OpensReadOnly() {}

// OnlyReads and Reopen: CAPABILITY_RUN_ON_MANY.
func (d *MySQL) OnlyReads(sql string) bool {
	return engine.OnlyReads(sql, d.syntax)
}

func (d *MySQL) Reopen(database string) engine.Params {
	params := d.params
	params.InDatabase = cmp.Or(database, d.info.Database)
	return params
}

func (Driver) Traits() []engine.Traits {
	mysql := engine.Traits{
		Engine:         dbselectv1.Engine_ENGINE_MYSQL,
		Name:           "MySQL",
		Rank:           2,
		Versions:       []string{"8.0", "8.4"},
		DefaultPort:    DefaultPort,
		TLSModes:       TLSModes,
		EditorDialect:  "MySQL",
		FormatDialect:  "mysql",
		ExplainAnalyze: true,
		Support:        support,
		Dump:           dumpTraits,
	}
	mariadb := mysql
	mariadb.Engine = dbselectv1.Engine_ENGINE_MARIADB
	mariadb.Name = "MariaDB"
	mariadb.Rank = 13
	mariadb.Versions = []string{"10.6", "10.11", "11.4", "11.8"}
	mariadb.RequestedAs = dbselectv1.Engine_ENGINE_MYSQL
	mariadb.EditorDialect = "MariaSQL"
	mariadb.FormatDialect = "mariadb"
	// MariaDB's sequences are its own, and so is where it lists a lock's waiters.
	mariadb.Support = slices.Clone(support)
	for i, s := range mariadb.Support {
		switch s.Capability {
		case dbselectv1.Capability_CAPABILITY_ROUTINES:
			mariadb.Support[i] = engine.Full(s.Capability, "for a login that may read it: its definer, or one that may read mysql.proc")
		case dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES:
			mariadb.Support[i] = engine.Full(s.Capability, "by CREATE OR REPLACE, which keeps its grants")
		case dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS:
			mariadb.Support[i] = engine.Partial(s.Capability, "by CREATE OR REPLACE, which leaves the trigger as it was where it is refused; its definer is kept where the login may name it")
		case dbselectv1.Capability_CAPABILITY_DEPENDENCIES:
			mariadb.Support[i] = engine.Partial(s.Capability, "the server records foreign keys only; views, triggers, routines, and events are found by reading their source")
		case dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES:
			mariadb.Support[i] = engine.Full(s.Capability, "")
		case dbselectv1.Capability_CAPABILITY_LOCK_WAITS:
			mariadb.Support[i] = engine.Partial(s.Capability, "row lock waits, for a login with PROCESS; a metadata lock's wait only where the server lists those locks, by the metadata_lock_info plugin or the performance schema")
		case dbselectv1.Capability_CAPABILITY_SERVER_JOBS:
			mariadb.Support[i] = engine.Partial(s.Capability, "events, whose history is only when each last ran")
		}
	}
	return []engine.Traits{mysql, mariadb}
}

var support = []engine.Support{
	engine.Full(dbselectv1.Capability_CAPABILITY_EXPLAIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, "a table whose rows reference each other loses them deepest first, since InnoDB checks a foreign key at each row; rows in a cycle are refused"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "every database on the server is a schema of the catalog"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, "each statement that changes structure commits"),
	engine.Full(dbselectv1.Capability_CAPABILITY_EDIT, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_IMPORT, "a table whose storage engine has no transactions, as MyISAM, keeps the rows before a refused one"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "a read-only XA transaction, which no statement can end"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CONVERT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TEST_DATA, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_SERVER_JOBS, "events, whose history is only when each last ran: MySQL 8.0.22 adds the errors its error log still holds, for a login that may read it"),
	engine.None(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB, "an event runs on its schedule alone"),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "which indexes are used and the slowest queries from performance_schema, for a login that may read it"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "SET SESSION TRANSACTION READ ONLY, which the session itself can turn off"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "row and metadata lock waits from performance_schema, for a login that may read it"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "a view takes none"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "CREATE OR REPLACE VIEW with the view's algorithm, SQL SECURITY, and check option; its definer is kept where the login may name it"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "the trigger is dropped and made again while its table is locked, once a copy has shown the statement is taken; its definer is kept where the login may name it"),
	engine.None(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "a trigger cannot be disabled, only dropped"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "MySQL has no sequences"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ROUTINES, "for a login that may read it: its definer, or one with SHOW_ROUTINE"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "the server has no debugger"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "the routine is dropped and made again, once a copy has shown the source is taken; its grants are put back where the login may read and give them"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "the server records foreign keys and what each view reads; a view's columns, triggers, routines, and events are read from their source"),
}

func (*DB) HoldsTransactions() {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) || errors.Is(err, errNotHeld) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	var refused *mysql.MySQLError
	if !errors.As(err, &refused) {
		return nil
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(refused.Message),
		Code:     proto.String(string(refused.SQLState[:])),
		Severity: proto.String("ERROR"),
		Detail:   proto.String("error " + strconv.Itoa(int(refused.Number))),
		// Cannot delete or update a parent row.
		Referenced: proto.Bool(refused.Number == 1451 || refused.Number == 1217),
	}.Build()
}

// refusedWith reports the server's refusal by one of the numbers.
func refusedWith(err error, numbers ...uint16) bool {
	refused, ok := errors.AsType[*mysql.MySQLError](err)
	return ok && slices.Contains(numbers, refused.Number)
}

// sessionEnded reports an error that says no more of a commit than a lost connection does: the server's as it shuts down or
// ends the session, and a proxy's that lost the server. MaxScale gives the server's number for an ended session,
// ProxySQL the clients' own, from 2000, or one from 9000, and Vitess 1105 for whatever it has no number for. TiDB says by
// 8501 that it does not know, and by 9007 that another's write took the commit back.
func sessionEnded(err error) bool {
	const shutdown, unknown, killed, undetermined, conflict = 1053, 1105, 1927, 8501, 9007
	refused, ok := errors.AsType[*mysql.MySQLError](err)
	if !ok || refused.Number == conflict {
		return false
	}
	return slices.Contains([]uint16{shutdown, unknown, killed, undetermined}, refused.Number) ||
		refused.Number >= 2000 && refused.Number < 3000 || refused.Number >= 9000 && refused.Number < 10000
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if p.ReadOnly {
		return dr.open(ctx, p, "SET SESSION TRANSACTION READ ONLY")
	}
	return dr.open(ctx, p)
}

// open runs setup on each connection it makes.
func (dr Driver) open(ctx context.Context, p engine.Params, setup ...string) (engine.DB, error) {
	cfg, err := config(p)
	if err != nil {
		return nil, err
	}
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH)
		if err != nil {
			return nil, err
		}
		cfg.DialFunc = tunnel.DialContext
	}
	inner, err := mysql.NewConnector(cfg)
	if err != nil {
		tunnel.Close()
		return nil, fmt.Errorf("%w: %w", errSettings, err)
	}

	source := connector{Connector: inner, setup: setup, open: &sqldb.IDs[int64]{}}
	many := cfg.Clone()
	many.MultiStatements = true
	several, err := mysql.NewConnector(many)
	if err != nil {
		tunnel.Close()
		return nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	d := &DB{db: sql.OpenDB(source), tunnel: tunnel, params: p, open: source.open}
	d.several = connector{Connector: several, setup: setup, open: source.open}
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	if p.OneConnection {
		d.db.SetMaxOpenConns(1)
	}
	d.db.SetConnMaxIdleTime(idleFor)

	var version, mode string
	var database, user sql.NullString
	var privileged bool
	if err := d.db.QueryRowContext(ctx, infoSQL).Scan(&version, &database, &user, &privileged, &mode); err != nil {
		_ = d.db.Close()
		tunnel.Close()
		if p.ReadOnly {
			err = refusedReading(err)
		}
		return nil, err
	}
	if p.ReadOnly {
		if err := holdsReading(ctx, d.db); err != nil {
			_ = d.db.Close()
			tunnel.Close()
			return nil, err
		}
	}
	d.syntax = syntaxOfMode(mode)
	d.itself = !d.syntax.BackslashEscapes
	host, port, _ := net.SplitHostPort(cfg.Addr)
	portNumber, _ := strconv.ParseUint(port, 10, 16)
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_MYSQL,
		ServerVersion: version,
		Database:      database.String,
		DefaultSchema: database.String,
		Username:      user.String,
		Host:          host,
		Port:          uint16(portNumber),
		ReadOnly:      p.ReadOnly,
		Privileged:    privileged,
	}
	if name, _, found := strings.Cut(version, "-MariaDB"); found {
		d.info.Engine = dbselectv1.Engine_ENGINE_MARIADB
		d.info.ServerVersion = name
	}
	if i := strings.LastIndex(user.String, "@"); i >= 0 {
		d.info.Username = user.String[:i]
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	mariadb, looked := d.mariaDB(), &looked{}
	d.Runner = sqldb.New(d.db, source, sqldb.Kit{
		Dialect:       dialect,
		Syntax:        d.syntax,
		SyntaxOf:      syntaxOf,
		Drains:        true,
		Column:        column,
		ReadOnly:      readOnly(p.ReadOnly, mariadb, false, looked),
		Vouched:       readOnly(p.ReadOnly, mariadb, true, looked),
		OneConnection: p.OneConnection,
		Affected:      affected,
		Transaction:   transaction,
		Describe:      describe,
		Commits:       commits,
		Ended:         sessionEnded,
		Unmade:        unmade,
		Empty:         empty,
		SaveSession:   saveModes,
		// The protocol counts a prepared statement's parameters in two bytes.
		MaxParams: 65535,
		Explain:   d.explain,
		PlanOf:    d.planOf,
		Binder:    binder,
		Prepares:  true,
		Typed:     d.typed,
		RowKey:    d.rowKey,
		Cascade:   d.cascader,
		Session: []string{
			saveModes,
			"SET SESSION sql_mode = CONCAT(@@SESSION.sql_mode, '," + dataModes + "')",
		},
		Restore: []string{restoreModes},
		Keeps:   d.keeps,
		Inexact: inexact,
	})
	return d.wrap(), nil
}

// HoldsLogin runs the least read-only query there is, which a server that takes no XA transaction refuses the login.
func (d *DB) HoldsLogin(ctx context.Context) error {
	return engine.Run(ctx, d.wrap(), engine.ExecParams{SQL: "SELECT 1", MaxRows: 1, ReadOnly: true}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
}

// wrap is the open server as its engine: MariaDB's has its sequences.
func (d *DB) wrap() engine.DB {
	if d.mariaDB() {
		return &MariaDB{MySQL{d}}
	}
	return &MySQL{d}
}

// infoSQL describes the session. A login is privileged when it holds a global privilege that reads or writes the
// server's files or ends other sessions. Its account is read in a table of its own, since Vitess drops the connection
// at a function in a subquery's WHERE.
const infoSQL = `
SELECT VERSION(), DATABASE(), CURRENT_USER(), EXISTS (
    SELECT 1 FROM information_schema.USER_PRIVILEGES JOIN (SELECT CURRENT_USER() AS who) me
    ON GRANTEE = CONCAT('''', LEFT(who, CHAR_LENGTH(who) - CHAR_LENGTH(SUBSTRING_INDEX(who, '@', -1)) - 1), '''@''', SUBSTRING_INDEX(who, '@', -1), '''')
    WHERE PRIVILEGE_TYPE IN ('FILE', 'SUPER', 'CONNECTION_ADMIN', 'CONNECTION ADMIN')
), @@SESSION.sql_mode`

// runDatabasesSQL lists the databases the login may read, the system's own left out.
const runDatabasesSQL = `
SELECT SCHEMA_NAME, COALESCE(SCHEMA_NAME = DATABASE(), 0) FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME`

// RunDatabases are the server's databases, each a schema of the one connection and a target of its own.
func (d *MySQL) RunDatabases(ctx context.Context) ([]*dbselectv1.Database, error) {
	var out []*dbselectv1.Database
	err := d.each(ctx, runDatabasesSQL, nil, func(rows *sql.Rows) error {
		var name string
		var current bool
		if err := rows.Scan(&name, &current); err != nil {
			return err
		}
		if !isSystem(name) || current {
			out = append(out, dbselectv1.Database_builder{Name: &name, Current: &current, AllowConnections: proto.Bool(true)}.Build())
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list databases: %w", err)
	}
	return out, nil
}

// Address is the server p names.
func (Driver) Address(p engine.Params) (string, error) {
	cfg, err := config(p)
	if err != nil {
		return "", err
	}
	return cfg.Addr, nil
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) mariaDB() bool { return d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB }

// product names the server in a sentence.
func (d *DB) product() string {
	if d.mariaDB() {
		return "MariaDB"
	}
	return "MySQL"
}

func (d *DB) Close() {
	_ = d.db.Close()
	d.tunnel.Close()
}

// config turns the fields, or a mysql:// or mariadb:// URL, into the driver's settings.
func config(p engine.Params) (*mysql.Config, error) {
	cfg := mysql.NewConfig()
	host, port, tlsMode := p.Host, strconv.Itoa(int(p.Port)), p.TLSMode
	cfg.User, cfg.Passwd, cfg.DBName = p.Username, p.Password, p.Database
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errSettings, err)
		}
		host, port, tlsMode = u.Hostname(), u.Port(), u.Query().Get("tls")
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
		cfg.DBName = strings.TrimPrefix(u.Path, "/")
	}
	if host == "" {
		return nil, engine.ErrNoTarget
	}
	cfg.DBName = cmp.Or(p.InDatabase, cfg.DBName)
	if port == "" || port == "0" {
		port = strconv.Itoa(DefaultPort)
	}
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(host, port)
	cfg.Timeout = p.ConnectTimeout
	cfg.ClientFoundRows = true
	cfg.InterpolateParams = true
	if p.ApplicationName != "" {
		cfg.ConnectionAttributes = "program_name:" + p.ApplicationName
	}
	switch tlsMode {
	case "", "preferred":
		cfg.TLS = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the mode that encrypts without verifying
		cfg.AllowFallbackToPlaintext = true
	case "disabled":
	case "required":
		cfg.TLS = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the mode that encrypts without verifying
	case "verify-identity":
		cfg.TLS = &tls.Config{ServerName: host}
	default:
		return nil, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, tlsMode, TLSModes)
	}
	return cfg, nil
}

func affected(ctx context.Context, conn *sql.Conn, _ string) (int64, error) {
	var n int64
	err := conn.QueryRowContext(ctx, "SELECT ROW_COUNT()").Scan(&n)
	return n, err
}

var categories = map[string]dbselectv1.TypeCategory{
	"CHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "VARCHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"TINYTEXT": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "TEXT": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"MEDIUMTEXT": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "LONGTEXT": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"TINYINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "SMALLINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"MEDIUMINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "INT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"INTEGER": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "BIGINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"DECIMAL": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "NUMERIC": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"FLOAT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "DOUBLE": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"YEAR": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"DATE": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "DATETIME": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"TIMESTAMP": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "TIME": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"JSON": dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"ENUM": dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM, "SET": dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM,
	"BINARY": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "VARBINARY": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"TINYBLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "BLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"MEDIUMBLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "LONGBLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"BIT": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "GEOMETRY": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	// The catalog names the kind of geometry, where a result says GEOMETRY of each.
	"POINT": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "LINESTRING": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"POLYGON": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "MULTIPOINT": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"MULTILINESTRING": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "MULTIPOLYGON": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"GEOMETRYCOLLECTION": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "GEOMCOLLECTION": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"VECTOR": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
}

// categoryOf classifies a type by its name: the word before any length, with UNSIGNED set aside.
func categoryOf(typeName string) dbselectv1.TypeCategory {
	name := strings.ToUpper(typeName)
	name = strings.TrimSpace(strings.TrimPrefix(name, "UNSIGNED "))
	if i := strings.IndexAny(name, "( "); i >= 0 {
		name = name[:i]
	}
	if c, ok := categories[name]; ok {
		return c
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

func column(c *sql.ColumnType) *dbselectv1.ResultColumn {
	return engine.WithDecimalSize(dbselectv1.ResultColumn_builder{
		Name:     proto.String(c.Name()),
		DataType: proto.String(strings.ToLower(c.DatabaseTypeName())),
		Category: categoryOf(c.DatabaseTypeName()).Enum(),
	}.Build(), c)
}

var systemSchemas = []string{"information_schema", "mysql", "performance_schema", "sys"}

func isSystem(schema string) bool {
	return slices.Contains(systemSchemas, strings.ToLower(schema))
}
