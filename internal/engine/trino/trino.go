// Package trino is the Trino engine, on trino-go-client through database/sql: HTTP or HTTPS to the coordinator.
package trino

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trinodb/trino-go-client/trino"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/homedir"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	DefaultPort = 8080
	TLSPort     = 8443
	idleFor     = 5 * time.Minute
	// naiveZone is the zone the driver reads a date, a time, and a timestamp without one in: only its clock is
	// shown, and UTC has no hour a clock cannot show.
	naiveZone = "UTC"
	// systemCatalog is the catalog every Trino server has, of its own tables.
	systemCatalog = "system"
)

// TLSModes are the values tlsMode takes: HTTP, HTTPS without verifying the certificate, HTTPS verifying its chain
// alone, and HTTPS verifying its chain and its name.
var TLSModes = []string{"disable", "require", "verify-ca", "verify"}

var verifications = map[string]string{
	"require":   trino.SSLVerificationNone,
	"verify-ca": trino.SSLVerificationCA,
	"verify":    trino.SSLVerificationFull,
}

var errSettings = errors.New("the connection settings are not valid")

var dialect = engine.Dialect{
	Quote:   quote,
	Param:   func(int) string { return "?" },
	Text:    func(expr string) string { return "lower(CAST(" + expr + " AS varchar))" },
	Like:    "LIKE",
	Pattern: func(param string) string { return "lower(" + param + ")" },
	Day:     func(param string) string { return "CAST(" + param + " AS date)" },
	NextDay: func(param string) string { return "date_add('day', 1, CAST(" + param + " AS date))" },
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

// DB is one open catalog of a Trino server: the pool for the app's own SQL, consoles beside it for the customer's,
// and the SSH tunnel they run over. It holds the runner rather than embedding it, so it has none of the runner's
// edits.
type DB struct {
	runner    *sqldb.Runner
	db        *sql.DB
	connector *connector
	client    *http.Client
	tunnel    *sshtunnel.Tunnel
	initiator *kerberos.Initiator
	driver    Driver
	info      engine.Info
	params    engine.Params
	// catalog is the catalog the connection opened, which every statement the app writes names; source is what
	// the server lists its queries under.
	catalog string
	source  string
}

var (
	_ engine.DB             = (*DB)(nil)
	_ engine.ActivityLister = (*DB)(nil)
	_ engine.QueryCanceller = (*DB)(nil)
	_ engine.DatabaseLister = (*DB)(nil)
	_ engine.TableCreator   = (*DB)(nil)
	_ engine.TableAlterer   = (*DB)(nil)
	_ engine.TableDropper   = (*DB)(nil)
)

var traits = engine.Traits{
	Engine:                   dbselectv1.Engine_ENGINE_TRINO,
	Name:                     "Trino",
	Rank:                     49,
	Versions:                 []string{"484"},
	DefaultPort:              DefaultPort,
	TLSPort:                  TLSPort,
	TLSModes:                 TLSModes,
	EditorDialect:            "Trino",
	FormatDialect:            "trino",
	ExplainAnalyze:           true,
	Kerberos:                 true,
	KerberosServicePrincipal: "trino/<host>",
	JWT:                      true,
	ClientCertificate:        true,
	Support:                  support,
}

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{traits}
}

var support = []engine.Support{
	engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "the plan's fragments as one tree, with the planner's estimates; ANALYZE runs a read alone, and its tree is read from Trino's text"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ACTIVITY, "the queries that have not ended, from system.runtime.queries: Trino holds no connection to list"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, "Trino has no foreign keys"),
	engine.Full(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "the server's catalogs"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, "a column's type and default, and dropping its NOT NULL, where the catalog's connector takes each: Trino cannot add a NOT NULL"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, "Trino has no keys"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, "Trino has no foreign keys"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, "Trino declares no checks"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "Trino has no indexes"),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_EDIT, "Trino has no keys, so no row has one to edit it by"),
	engine.None(dbselectv1.Capability_CAPABILITY_IMPORT, "most connectors write only outside a transaction, and Trino has no temporary table to hold the rows in"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, "columns alone, where the catalog's connector makes tables: Trino has no keys"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, "what the catalog's connector takes of adding, renaming, and dropping a column"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, "where the catalog's connector renames tables"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_DROP_TABLE, "where the catalog's connector drops tables"),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, "most connectors write only outside a transaction, and Trino ends one when a statement in it fails or is cancelled"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "a read-only transaction, which refuses every write to a table, a view, a schema, and a function; a server whose catalogs are managed in SQL still takes DROP CATALOG inside one"),
	engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, "logins are the server's authenticator's and reads its access control's: make the login there and give it as the AI login"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, "Trino has no foreign keys"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DATA_COMPARE),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_CONVERT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_TEST_DATA),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "Trino has no indexes"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
	engine.NoDumpTool(),
	engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "each statement in a read-only transaction of its own, which the session cannot leave; DROP CATALOG passes, as for an AI client"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "system.runtime.kill_query, another user's where the server's access control allows"),
	engine.None(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "Trino holds no connection to end: killing a query stops it"),
	engine.None(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "system.runtime.queries does not say what a query waits for"),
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

func (*DB) QueriesReadOnly() {}

func (*DB) OpensReadOnly() {}

func (*DB) Explains() {}

func (*DB) AltersColumns() {}

func (*DB) RenamesTables() {}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	// Once a ticket cache's ticket ends, the driver signs no request, and says so in gokrb5's words.
	if ended := d.initiator.Ended(); err != nil && ended != nil {
		return kerberos.Describe(ended)
	}
	return describe(err)
}

// located is the place Trino writes before the message of an error it found in the statement, which the client
// marks instead.
var located = regexp.MustCompile(`^line \d+:\d+: `)

func describe(err error) *dbselectv1.QueryError {
	if qe := kerberos.Describe(err); qe != nil {
		return qe
	}
	if errors.Is(err, errSettings) || errors.Is(err, errNotRunning) {
		return dbselectv1.QueryError_builder{Message: new(err.Error())}.Build()
	}
	var refused *trino.ErrTrino
	if errors.As(err, &refused) {
		message := refused.Message
		if refused.ErrorLocation.LineNumber > 0 {
			message = located.ReplaceAllString(message, "")
		}
		return dbselectv1.QueryError_builder{
			Message:  new(message),
			Code:     new(refused.ErrorName),
			Severity: new("ERROR"),
		}.Build()
	}
	// A sign-in the server refuses is the caller's to fix; any other answer is the server's trouble.
	var failed *trino.ErrQueryFailed
	if errors.As(err, &failed) && (failed.StatusCode == http.StatusUnauthorized || failed.StatusCode == http.StatusForbidden) {
		return dbselectv1.QueryError_builder{
			Message: new("the server refused the sign-in: " + strings.TrimSpace(failed.Reason.Error())),
			Code:    new(strconv.Itoa(failed.StatusCode)),
		}.Build()
	}
	return nil
}

// prefixed is an error Trino found in what it was sent: the customer's statement after lines of the app's own.
type prefixed struct {
	err   error
	lines int
}

func (e *prefixed) Error() string { return e.err.Error() }

func (e *prefixed) Unwrap() error { return e.err }

// at is where in its statement Trino found an error: a line and a character on it, each from 1, or zeros.
func at(err error) (int, int) {
	var refused *trino.ErrTrino
	if !errors.As(err, &refused) || refused.ErrorLocation.LineNumber < 1 {
		return 0, 0
	}
	line := refused.ErrorLocation.LineNumber
	var p *prefixed
	if errors.As(err, &p) {
		line -= p.lines
	}
	return line, refused.ErrorLocation.ColumnNumber
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	return dr.open(ctx, p, "")
}

// open opens the catalog the settings name, or another where catalog names one: a clone's.
func (dr Driver) open(ctx context.Context, p engine.Params, catalog string) (engine.DB, error) {
	cfg, err := config(p)
	if err != nil {
		return nil, err
	}
	if catalog != "" {
		cfg.Catalog, cfg.Schema = catalog, ""
	}
	d := &DB{driver: dr, params: p, source: cfg.Source}
	if p.Kerberos != nil {
		if err := d.signIn(cfg); err != nil {
			d.Close()
			return nil, err
		}
	}
	if p.SSH != nil {
		if d.tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH); err != nil {
			d.Close()
			return nil, err
		}
		if d.client, err = tunneled(cfg, d.tunnel); err != nil {
			d.Close()
			return nil, err
		}
		cfg.HTTPClient = d.client
	}
	if p.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.ConnectTimeout)
		defer cancel()
	}
	if cfg.Catalog == "" {
		// A session names one catalog: the first the login sees that is not the server's own.
		if cfg.Catalog, err = firstCatalog(ctx, cfg); err != nil {
			d.Close()
			return nil, err
		}
	}
	inner, err := trino.NewConnector(cfg)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	connector := newConnector(inner)
	d.connector = connector
	d.db = sql.OpenDB(connector)
	if p.PoolSize > 0 {
		d.db.SetMaxOpenConns(int(p.PoolSize))
	}
	d.db.SetConnMaxIdleTime(idleFor)
	d.catalog = cfg.Catalog
	d.runner = sqldb.New(d.db, connector, sqldb.Kit{
		Dialect:      dialect,
		Syntax:       sqlsplit.Trino,
		Column:       resultColumn,
		ReadOnly:     readOnly,
		ReadOnlyEach: p.ReadOnly,
		Affected:     func(context.Context, *sql.Conn, string) (int64, error) { return 0, nil },
		Transaction:  transaction,
		Describe:     describe,
		// Trino holds no transaction a query tab could keep: its consoles are plain.
		NoTransactions: true,
		Explain:        d.explain,
		Format:         format,
		At:             at,
		ExecVerbs:      []string{"INSERT", "UPDATE", "DELETE", "MERGE"},
	})

	if err := d.db.PingContext(ctx); err != nil {
		d.Close()
		return nil, err
	}
	var version, user string
	var schema sql.NullString
	if err := d.db.QueryRowContext(ctx, "SELECT version(), current_user, current_schema").Scan(&version, &user, &schema); err != nil {
		d.Close()
		return nil, err
	}
	catalogs, err := catalogs(ctx, d.db)
	if err != nil {
		d.Close()
		return nil, err
	}
	if !slices.Contains(catalogs, d.catalog) {
		d.Close()
		return nil, fmt.Errorf("%w: the server has no catalog %q, or this user may not see it", errSettings, d.catalog)
	}
	server, _ := url.Parse(cfg.ServerURI)
	port, _ := strconv.ParseUint(server.Port(), 10, 16)
	if port == 0 {
		port = 80
		if server.Scheme == "https" {
			port = 443
		}
	}
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_TRINO,
		ServerVersion: version,
		Database:      d.catalog,
		DefaultSchema: schema.String,
		Username:      user,
		Host:          server.Hostname(),
		Port:          uint16(port),
		ReadOnly:      p.ReadOnly,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// catalogs are the catalogs the login sees.
func catalogs(ctx context.Context, q sqldb.Queryer) ([]string, error) {
	var out []string
	err := sqldb.Each(ctx, q, "SHOW CATALOGS", nil, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		out = append(out, name)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list catalogs: %w", err)
	}
	slices.Sort(out)
	return out, nil
}

// firstCatalog is the catalog a connection that names none opens: the first by name that is not the server's own,
// which every server has.
func firstCatalog(ctx context.Context, cfg *trino.Config) (string, error) {
	connector, err := trino.NewConnector(cfg)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errSettings, err)
	}
	db := sql.OpenDB(connector)
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		return "", err
	}
	names, err := catalogs(ctx, db)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if name != systemCatalog {
			return name, nil
		}
	}
	return systemCatalog, nil
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	if d.db != nil {
		_ = d.db.Close()
		d.connector.shut()
	}
	if d.client != nil {
		d.client.CloseIdleConnections()
	}
	d.initiator.Close()
	d.tunnel.Close()
}

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	return d.runner.Console(ctx)
}

func (d *DB) Cancel(queryID string) bool {
	return d.runner.Cancel(queryID)
}

// rel is a relation of the open catalog as a statement names it.
func (d *DB) rel(schema, name string) string {
	return quote(d.catalog, schema, name)
}

// config turns the fields, or a URL, into the driver's settings.
func config(p engine.Params) (*trino.Config, error) {
	var cfg *trino.Config
	if p.URL != "" {
		dsn, named, err := dsnOf(p.URL)
		if err != nil {
			return nil, err
		}
		if cfg, err = trino.ParseDSN(dsn); err != nil {
			return nil, fmt.Errorf("%w: %w", errSettings, err)
		}
		if !named {
			cfg.Source = ""
		}
	} else {
		if p.Host == "" {
			return nil, engine.ErrNoTarget
		}
		signed, certified := p.Kerberos != nil, p.ClientCertificate != nil
		switch {
		case p.JWT && signed:
			return nil, fmt.Errorf("%w: a JWT and Kerberos cannot both sign in, so choose one", errSettings)
		case p.JWT && p.Password == "":
			return nil, fmt.Errorf("%w: a JWT sign-in needs the token", errSettings)
		// Trino maps a Kerberos principal, a JWT's subject, and a certificate's name to a user where none is sent.
		case p.Username == "" && !signed && !p.JWT && (!certified || p.Password != ""):
			return nil, fmt.Errorf("%w: Trino needs a user name, which a server without sign-in takes as it is", errSettings)
		}
		server := url.URL{Scheme: "http"}
		if p.Username != "" && !signed {
			server.User = url.User(p.Username)
		}
		cfg = &trino.Config{}
		switch verification, secure := verifications[p.TLSMode]; {
		case secure:
			server.Scheme = "https"
			cfg.SSLVerification = verification
		case p.TLSMode != "" && p.TLSMode != "disable":
			return nil, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
		case signed:
			return nil, fmt.Errorf("%w: Trino takes Kerberos over TLS alone, so choose a TLS mode", errSettings)
		case p.JWT:
			return nil, fmt.Errorf("%w: Trino takes a JWT over TLS alone, so choose a TLS mode", errSettings)
		case certified:
			return nil, fmt.Errorf("%w: a client certificate is presented over TLS alone, so choose a TLS mode", errSettings)
		case p.Password != "":
			return nil, fmt.Errorf("%w: Trino takes a password over TLS alone, so choose a TLS mode", errSettings)
		}
		port := p.Port
		if port == 0 {
			port = traits.Port("", p.TLSMode)
		}
		switch {
		case p.JWT:
			cfg.AccessToken = p.Password
		// A Kerberos sign-in's password is the principal's, for the KDC.
		case p.Password != "" && !signed:
			server.User = url.UserPassword(p.Username, p.Password)
		}
		if certified {
			var err error
			if cfg.SSLClientCert, cfg.SSLClientKey, err = clientCertificate(*p.ClientCertificate); err != nil {
				return nil, err
			}
		}
		server.Host = net.JoinHostPort(p.Host, strconv.Itoa(int(port)))
		cfg.ServerURI = server.String()
		cfg.Catalog, cfg.Schema, _ = strings.Cut(p.Database, ".")
	}
	if cfg.Source == "" {
		cfg.Source = "dbselect"
		if p.ApplicationName != "" {
			cfg.Source = p.ApplicationName
		}
	}
	if cfg.NaiveTimeZone == "" {
		cfg.NaiveTimeZone = naiveZone
	}
	return cfg, nil
}

// clientCertificate reads a client certificate and its key as the driver takes them, PEM, refusing a pair that
// does not load: an encrypted key, which Go reads none of, or a key that is not the certificate's.
func clientCertificate(c engine.ClientCertificate) (string, string, error) {
	cert, err := os.ReadFile(homedir.Expand(c.Certificate))
	if err != nil {
		return "", "", fmt.Errorf("%w: failed to read the client certificate: %w", errSettings, err)
	}
	key, err := os.ReadFile(homedir.Expand(c.Key))
	if err != nil {
		return "", "", fmt.Errorf("%w: failed to read the client certificate's key: %w", errSettings, err)
	}
	if block, _ := pem.Decode(key); block != nil && (block.Type == "ENCRYPTED PRIVATE KEY" || block.Headers["Proc-Type"] != "") {
		return "", "", fmt.Errorf("%w: the client certificate's key is encrypted: write it unencrypted with openssl pkey -in %s -out <file>", errSettings, c.Key)
	}
	if _, err := tls.X509KeyPair(cert, key); err != nil {
		return "", "", fmt.Errorf("%w: the client certificate and its key: %w", errSettings, err)
	}
	return string(cert), string(key), nil
}

// dsnOf is a connection URL as the driver takes one, and whether it names its own source. A trino:// URL is the
// JDBC driver's without its jdbc: prefix, HTTPS where SSL=true, its other parameters the Go driver's; an http://
// or https:// URL is the Go driver's own.
func dsnOf(raw string) (string, bool, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false, fmt.Errorf("%w: a Trino URL is trino://user:password@host:port/catalog/schema", errSettings)
	}
	query := u.Query()
	named := query.Has("source")
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return raw, named, nil
	case "trino":
	default:
		return "", false, fmt.Errorf("%w: a Trino URL is trino://user:password@host:port/catalog/schema", errSettings)
	}
	u.Scheme = "http"
	if query.Has("SSL") {
		secure, err := strconv.ParseBool(query.Get("SSL"))
		if err != nil {
			return "", false, fmt.Errorf("%w: SSL is true or false", errSettings)
		}
		if secure {
			u.Scheme = "https"
		}
		query.Del("SSL")
		u.RawQuery = query.Encode()
	}
	return u.String(), named, nil
}

// tunneled is an HTTP client that dials through the SSH tunnel, verifying the server as the settings say. The
// driver takes a client in place of its own TLS settings, so those are moved into the client's.
func tunneled(cfg *trino.Config, tunnel *sshtunnel.Tunnel) (*http.Client, error) {
	if cfg.HTTPProxy != "" || cfg.SOCKSProxy != "" || cfg.CustomClientName != "" {
		return nil, fmt.Errorf("%w: a proxy and an SSH tunnel cannot both reach the server", errSettings)
	}
	tlsConfig, err := cfg.TLSConfig()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	cfg.SSLCert, cfg.SSLCertPath, cfg.SSLVerification = "", "", ""
	cfg.SSLClientCert, cfg.SSLClientCertPath, cfg.SSLClientKey, cfg.SSLClientKeyPath = "", "", "", ""
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = tunnel.DialContext
	transport.TLSClientConfig = tlsConfig
	// A redirect would carry the session's headers to another server; trino-go-client refuses one of its own.
	return &http.Client{Transport: transport, CheckRedirect: noRedirect}, nil
}

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// transaction reports none: Trino's protocol holds no connection, so a console has neither a transaction nor a
// connection to lose.
func transaction(context.Context, *sql.Conn) (dbselectv1.TransactionState, error) {
	return dbselectv1.TransactionState_TRANSACTION_STATE_NONE, nil
}

// readOnly begins a read-only transaction on conn, in which Trino refuses every write, and returns what rolls it
// back. The driver begins it: Trino refuses START TRANSACTION as a statement from a client that sends no
// transaction header, which is every statement the customer types.
func readOnly(ctx context.Context, conn *sql.Conn, _ string) (func(context.Context) error, error) {
	var tx driver.Tx
	err := conn.Raw(func(raw any) error {
		c, ok := raw.(driver.ConnBeginTx)
		if !ok {
			return fmt.Errorf("a Trino connection is a %T", raw)
		}
		var err error
		tx, err = c.BeginTx(ctx, driver.TxOptions{ReadOnly: true})
		return err
	})
	if err != nil {
		return func(context.Context) error { return nil }, err
	}
	// The driver's rollback is bounded by itself, and succeeds on a transaction Trino has already ended.
	return func(context.Context) error { return tx.Rollback() }, nil
}

// guarded runs fn on a connection of the pool: in a read-only transaction on a read-only session, where Trino
// refuses what fn writes.
func (d *DB) guarded(ctx context.Context, fn func(conn *sql.Conn) error) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if d.params.ReadOnly {
		restore, err := readOnly(ctx, conn, "")
		defer func() { _ = restore(context.WithoutCancel(ctx)) }()
		if err != nil {
			return err
		}
	}
	return fn(conn)
}
