// Package postgres is the PostgreSQL engine, on pgx's native protocol.
package postgres

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// DB is one open database: the pool for the app's own SQL, consoles beside it for the customer's, and the SSH
// tunnel they run over.
type DB struct {
	pool *asking
	// console is what each console connects with: the pool's settings, tunnel, and cancel handling.
	console *pgx.ConnConfig
	tunnels *sshtunnel.Tunnels
	tunnel  *sshtunnel.Tunnel
	// gssKey is the pool's Kerberos client's key among initiators, empty without Kerberos.
	gssKey string
	params engine.Params
	info   engine.Info
	types  typeCache
	// syntax is how a session of this login's reads SQL before it sets anything.
	syntax sqlsplit.Syntax
	// cockroach is a CockroachDB server, whose version() names it.
	cockroach bool
	// blockSize is the server's block in bytes, which a plan counts its reads in.
	blockSize float64
	// plan is what a database with no server is planned against: its pool is nil.
	plan *engine.Blueprint

	runs engine.Runs[*engine.Running]
}

var (
	_ engine.DB                = (*DB)(nil)
	_ engine.Explainer         = (*DB)(nil)
	_ engine.ActivityLister    = (*DB)(nil)
	_ engine.SessionTerminator = (*DB)(nil)
	_ engine.DatabaseLister    = (*DB)(nil)
)

// PostgreSQL is an open PostgreSQL database and Cockroach an open CockroachDB one: what each does beyond the other
// is its own.
type (
	PostgreSQL struct{ *DB }
	Cockroach  struct{ *DB }
)

var (
	_ engine.TransactionalDDL  = (*PostgreSQL)(nil)
	_ engine.CascadeDeleter    = (*PostgreSQL)(nil)
	_ engine.ForeignKeyAlterer = (*Cockroach)(nil)
)

// RollsBackDDL: PostgreSQL takes a schema change back as it does rows. CockroachDB commits the transaction before
// one (autocommit_before_ddl) and refuses one in a transaction on a table whose schema is locked, its default.
func (*PostgreSQL) RollsBackDDL() {}

// wrap is the open database as its engine: the server's version names it.
func (d *DB) wrap() engine.DB {
	if d.cockroach {
		return &Cockroach{d}
	}
	return &PostgreSQL{d}
}

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:                   dbselectv1.Engine_ENGINE_POSTGRESQL,
		Name:                     "PostgreSQL",
		Rank:                     4,
		Versions:                 []string{"14", "15", "16", "17", "18", "19"},
		Kerberos:                 true,
		KerberosUsername:         true,
		KerberosServicePrincipal: "postgres/<host>",
		Pooler:                   true,
		DefaultPort:              DefaultPort,
		TLSModes:                 TLSModes,
		EditorDialect:            "PostgreSQL",
		FormatDialect:            "postgresql",
		ExplainAnalyze:           true,
		Support:                  support,
		Dump:                     dumpTraits,
		ClientCommands:           sqlsplit.PsqlHelp,
	}, cockroachTraits()}
}

var support = []engine.Support{
	engine.Full(dbselectv1.Capability_CAPABILITY_EXPLAIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "pg_blocking_pids"),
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
	engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "a read-only transaction"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CONVERT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TEST_DATA, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_SERVER_JOBS, "pg_cron's jobs, in the one database where it is installed"),
	engine.None(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB, "pg_cron runs a job on its schedule alone"),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "the slowest queries from pg_stat_statements, a library the server must load"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "default_transaction_read_only, which the session itself can turn off"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "a view's, by CREATE OR REPLACE VIEW, which keeps its columns; a materialized view's query stays, since replacing it drops its indexes and grants"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ROUTINES, "an aggregate shows its arguments and its result, not its source"),
	engine.Full(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "a function that returns refcursors has each read; a trigger's function and an aggregate do not run alone"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "PL/pgSQL, through the extension pldbgapi, which a superuser makes in the database; records and rows are not shown, and a login debugs the routines it owns"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "a changed signature drops the function and makes it again, in one transaction that puts its owner, grants, and comment back"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "as PostgreSQL records it, by column; the body of a function written as text is read for the names in it"),
}

func (dr Driver) Open(ctx context.Context, params engine.Params) (engine.DB, error) {
	d, err := openParams(ctx, dr.Tunnels, params, params.InDatabase)
	if err != nil {
		return nil, err
	}
	return d.wrap(), nil
}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

// Address is the first server params name, where they name several.
func (Driver) Address(params engine.Params) (string, error) {
	dsn, err := dsnOf(params)
	if err != nil {
		return "", err
	}
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return "", fmt.Errorf("failed to parse connection parameters: %w", err)
	}
	return net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))), nil
}

// OnlyReads and Reopen: CAPABILITY_RUN_ON_MANY.
func (d *PostgreSQL) OnlyReads(sql string) bool {
	return engine.OnlyReads(sql, d.syntax)
}

func (d *PostgreSQL) Reopen(database string) engine.Params {
	params := d.params
	params.InDatabase = cmp.Or(database, d.info.Database)
	return params
}

// Clone opens another database on the same server with the same credentials, through the same SSH login.
func (d *DB) Clone(ctx context.Context, database string) (engine.DB, error) {
	clone, err := openParams(ctx, d.tunnels, d.params, database)
	if err != nil {
		return nil, err
	}
	return clone.wrap(), nil
}

func openParams(ctx context.Context, tunnels *sshtunnel.Tunnels, params engine.Params, database string) (*DB, error) {
	dsn, err := dsnOf(params)
	if err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to parse connection parameters: %w", err)
	}
	if database != "" {
		cfg.ConnConfig.Database = database
	}
	return open(ctx, tunnels, cfg, params)
}

// dsnOf is the connection string params name: their URL, a cockroachdb:// one as libpq reads it, or the fields'.
func dsnOf(params engine.Params) (string, error) {
	dsn := params.URL
	if after, found := strings.CutPrefix(dsn, "cockroachdb://"); found {
		dsn = cockroachURL(after)
	}
	if dsn != "" {
		return dsn, nil
	}
	if params.Host == "" {
		return "", engine.ErrNoTarget
	}
	port := params.Port
	if port == 0 && params.Engine == dbselectv1.Engine_ENGINE_COCKROACHDB {
		port = CockroachDefaultPort
	}
	host := params.Host
	if port != 0 {
		host = fmt.Sprintf("%s:%d", params.Host, port)
	}
	u := url.URL{Scheme: "postgres", Host: host, Path: "/" + params.Database}
	if params.Kerberos == nil {
		u.User = url.UserPassword(params.Username, params.Password)
	}
	if params.TLSMode != "" {
		u.RawQuery = url.Values{"sslmode": []string{params.TLSMode}}.Encode()
	}
	return u.String(), nil
}

func open(ctx context.Context, tunnels *sshtunnel.Tunnels, cfg *pgxpool.Config, params engine.Params) (*DB, error) {
	if params.Pooler && params.ReadOnly {
		return nil, engine.ErrPooledReadOnly
	}
	cc := cfg.ConnConfig
	if params.Pooler {
		// A pooler in transaction mode lends each transaction whichever server connection is free: a statement
		// prepared by name on one is missing on the next, and there already for the client lent it after.
		cc.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
	cc.RuntimeParams["application_name"] = params.ApplicationName
	if params.ReadOnly {
		cc.RuntimeParams["default_transaction_read_only"] = "on"
	} else {
		delete(cc.RuntimeParams, "default_transaction_read_only")
	}
	if params.ConnectTimeout > 0 {
		cc.ConnectTimeout = params.ConnectTimeout
	}
	// A cancelled context sends a cancel request so the backend stops and the connection survives; pgx's default
	// handler closes the connection instead.
	cc.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler {
		return &canceler{conn: c, hangUpAfter: cancelFor}
	}
	if params.PoolSize > 0 {
		cfg.MaxConns = params.PoolSize
	}
	if params.OneConnection {
		cfg.MaxConns = 1
	}
	cfg.MinConns = 0
	// A browser session lives for an hour of inactivity; its idle connections should not hold server slots that long.
	cfg.MaxConnIdleTime = 5 * time.Minute

	var gssKey string
	if params.Kerberos != nil {
		initiator, err := kerberos.New(*params.Kerberos, params.Password)
		if err != nil {
			return nil, err
		}
		// The role is the principal's name without its realm, as include_realm=0 compares it, unless pg_ident.conf
		// maps the principal to another.
		user, _, _ := strings.Cut(initiator.Principal(), "@")
		cc.User = cmp.Or(params.Username, user)
		cc.Password = ""
		gssKey = register(initiator)
		// The saved host, not a tunnel's local end, names the server.
		cc.KerberosSpn = spnKeyed(gssKey, cmp.Or(params.Kerberos.ServicePrincipal, "postgres/"+params.Host))
	}

	var tunnel *sshtunnel.Tunnel
	if params.SSH != nil {
		var err error
		tunnel, err = tunnels.Acquire(ctx, *params.SSH)
		if err != nil {
			unregister(gssKey)
			return nil, err
		}
		cc.DialFunc = tunnel.DialContext
		// The database host is resolved by the SSH server, where it is often a private name.
		cc.LookupFunc = func(_ context.Context, host string) ([]string, error) {
			return []string{host}, nil
		}
	}

	console := cc.Copy()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		tunnel.Close()
		unregister(gssKey)
		return nil, fmt.Errorf("failed to create connection pool: %w", err)
	}
	d := &DB{console: console, tunnels: tunnels, tunnel: tunnel, gssKey: gssKey, params: params}
	d.pool = &asking{pool, d}
	if err := pool.AcquireFunc(ctx, func(conn *pgxpool.Conn) error {
		d.syntax = syntaxOf(conn.Conn().PgConn())
		return conn.Ping(ctx)
	}); err != nil {
		d.Close()
		return nil, err
	}
	info := engine.Info{
		Engine:   dbselectv1.Engine_ENGINE_POSTGRESQL,
		Host:     cc.Host,
		Port:     cc.Port,
		ReadOnly: params.ReadOnly,
	}
	if params.SSH != nil {
		info.SSHHost = params.SSH.Host
	}
	var version string
	err = pool.QueryRow(ctx, infoSQL).Scan(&info.Database, &info.DefaultSchema, &info.Username, &info.ServerVersion, &info.Privileged, &version, &d.blockSize)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("failed to fetch connection info: %w", err)
	}
	if release, ok := cockroachServerVersion(version); ok {
		if params.Pooler {
			d.Close()
			return nil, errPooledCockroach
		}
		d.cockroach = true
		info.Engine = dbselectv1.Engine_ENGINE_COCKROACHDB
		info.ServerVersion = release
		var cancels bool
		if err := pool.QueryRow(ctx, cockroachCancelsSQL).Scan(&cancels); err != nil {
			d.Close()
			return nil, fmt.Errorf("failed to fetch connection info: %w", err)
		}
		info.Privileged = info.Privileged || cancels
	}
	d.info = info
	return d, nil
}

// errPooledCockroach is a connection through a pooler that reached CockroachDB, whose pool's transactions set what
// a pooler would lend to other clients.
var errPooledCockroach = fmt.Errorf("%w a connection through a pooler: this server is CockroachDB, and Through a connection pooler is PostgreSQL's alone; turn it off to connect", engine.ErrUnsupported)

// infoSQL describes the session, and version() tells CockroachDB, whose server_version is the PostgreSQL it
// emulates. A login is privileged when it may
// become a superuser or holds a predefined role that reads or writes the server's files, runs its programs, or ends
// other sessions; on CockroachDB, a member of admin, or one that holds CANCELQUERY (cockroachCancelsSQL).
const infoSQL = `
SELECT pg_catalog.current_database(), COALESCE(pg_catalog.current_schema(), ''), current_user, pg_catalog.current_setting('server_version'),
       EXISTS (
           SELECT FROM pg_catalog.pg_roles r
           WHERE (r.rolsuper OR r.rolname OPERATOR(pg_catalog.=) ANY (
                   ARRAY['pg_read_server_files', 'pg_write_server_files', 'pg_execute_server_program', 'pg_signal_backend']::pg_catalog.name[]))
             AND pg_catalog.pg_has_role(current_user, r.oid, 'MEMBER')
       ),
       pg_catalog.version(),
       COALESCE(pg_catalog.current_setting('block_size', true), '0')::double precision`

func (d *DB) Info() engine.Info {
	return d.info
}

// Close releases the pool, then its claim on the SSH login and its Kerberos client.
func (d *DB) Close() {
	d.pool.Close()
	d.tunnel.Close()
	unregister(d.gssKey)
}

// Explains reports CAPABILITY_EXPLAIN: a console runs ExecParams.Explain.
func (d *DB) Explains() {}

func (*DB) QueriesReadOnly() {}

func (*DB) HoldsTransactions() {}

func (*DB) OpensReadOnly() {}
