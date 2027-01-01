// Package redis is the Redis and Valkey engine, on go-redis over RESP3: each logical database a schema, its keys
// one table, and the console's commands one a line.
package redis

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"

	goredis "github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const DefaultPort = 6379

// TLSModes are the values tlsMode takes: none, TLS without verifying the certificate, and TLS verified.
var TLSModes = []string{"disable", "require", "verify"}

var (
	errSettings = errors.New("the connection settings are not valid")
	// errRefused is a request the engine refuses itself before Redis sees it: a filter, an edit, a command.
	errRefused = errors.New("refused")
)

// go-redis's logger writes to the process's standard error: a refusal reaches the caller, who shows it.
func init() {
	goredis.SetLogger(silent{})
}

type silent struct{}

func (silent) Printf(context.Context, string, ...any) {}

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errRefused}, args...)...)
}

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open server: a pool for each logical database the app has read, the connection's own first, all
// dialing through one SSH tunnel.
type DB struct {
	opts      goredis.Options
	tunnel    *sshtunnel.Tunnel
	info      engine.Info
	index     int
	databases int
	poolSize  int

	mu      sync.Mutex
	clients map[int]*goredis.Client
	runs    engine.Runs[*console]
}

var (
	_ engine.DB                = (*DB)(nil)
	_ engine.Editor            = (*DB)(nil)
	_ engine.TogetherEditor    = (*DB)(nil)
	_ engine.ActivityLister    = (*DB)(nil)
	_ engine.SessionTerminator = (*DB)(nil)
	_ engine.LoginScripter     = (*DB)(nil)
)

func (Driver) Traits() []engine.Traits {
	traits := func(e dbselectv1.Engine, name string, rank int, version string) engine.Traits {
		return engine.Traits{
			Engine:        e,
			Name:          name,
			Rank:          rank,
			Versions:      []string{version},
			DefaultPort:   DefaultPort,
			TLSModes:      TLSModes,
			EditorDialect: "Redis",
			Support:       support,
		}
	}
	return []engine.Traits{
		traits(dbselectv1.Engine_ENGINE_REDIS, "Redis", 7, "8.12"),
		traits(dbselectv1.Engine_ENGINE_VALKEY, "Valkey", 87, "9.2"),
	}
}

const (
	oneTable  = "a logical database's keys are one table, which a key's insert and delete change"
	noKeys    = "Redis keeps no reference between keys"
	noSession = "Redis holds no session read-only: give the connection an ACL user without @write"
)

var support = []engine.Support{
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_EXPLAIN, "Redis plans no command"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, "CLIENT LIST"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "every logical database is a schema already"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, oneTable),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "Redis indexes every key by its name"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, oneTable),
	engine.Partial(dbselectv1.Capability_CAPABILITY_EDIT, "a key's value, TTL, and name, in one MULTI/EXEC a commit; a stream is appended to in the console, and a value past 1,000 items or 1 MiB is changed there"),
	engine.None(dbselectv1.Capability_CAPABILITY_IMPORT, "keys are loaded by redis-cli --pipe"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, oneTable),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, oneTable),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, oneTable),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DROP_TABLE, oneTable),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, "MULTI queues commands until EXEC and rolls none back: type them in the console"),
	engine.None(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "Redis lets any command run that a login may: give AI clients a login of their own"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, "an ACL user of +@read and -@write"),
	engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, noSession),
	engine.None(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "Redis stops no client's command but a script's"),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "CLIENT KILL ID"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "a client waits on no other's lock: the server runs one command at a time"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, "Redis has no columns to compare"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, "Redis has no tables to compare"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CONVERT, "Redis has no tables to convert"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TEST_DATA, "Redis has no tables to fill"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, "Redis has no tables to document"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, "Redis has no tables to change"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, "its commands take no parameters, and a colon is part of a key"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_INDEX_REPORT, "Redis indexes every key by its name"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
	engine.NoDumpTool(),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "Redis keeps no comment on a key"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "Redis has no views"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "Redis has no triggers: keyspace notifications reach a client outside the database"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "Redis has no triggers"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "Redis has no sequences: INCR counts in a key"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ROUTINES, "Redis keeps its functions in libraries of Lua: FUNCTION LIST shows them"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "Redis keeps its functions in libraries of Lua: FUNCTION LIST shows them"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "Redis's own debugger steps through EVAL's scripts alone"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "Redis keeps its functions in libraries of Lua: FUNCTION LIST shows them"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "a Redis key refers to nothing else"),
}

func (*DB) AppliesTogether() {}

// target is where a connection goes and what it presents there.
type target struct {
	host     string
	port     uint16
	index    int
	username string
	password string
	tls      *tls.Config
}

// targetOf reads the fields, or a URL: redis://user:password@host:port/db, rediss:// under TLS, and valkey://
// and valkeys:// the same.
func targetOf(p engine.Params) (target, error) {
	t := target{host: p.Host, username: p.Username, password: p.Password}
	port, mode, database := p.Port, p.TLSMode, p.Database
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		if err != nil {
			return t, fmt.Errorf("%w: a Redis URL is redis://user:password@host:port/db", errSettings)
		}
		switch u.Scheme {
		case "redis", "valkey":
			mode = "disable"
		case "rediss", "valkeys":
			mode = "verify"
		default:
			return t, fmt.Errorf("%w: a Redis URL is redis:// or rediss://, not %s://", errSettings, u.Scheme)
		}
		if len(u.Query()) > 0 {
			return t, fmt.Errorf("%w: a Redis URL takes no parameters", errSettings)
		}
		t.host, database = u.Hostname(), strings.TrimPrefix(u.Path, "/")
		t.username = u.User.Username()
		t.password, _ = u.User.Password()
		if _, has := u.User.Password(); !has && t.username != "" {
			// redis://:password@host and redis://password@host both name the default user's password alone.
			t.username, t.password = "", t.username
		}
		port = 0
		if u.Port() != "" {
			n, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil {
				return t, fmt.Errorf("%w: the port %q is not a number", errSettings, u.Port())
			}
			port = uint32(n)
		}
	}
	if t.host == "" {
		return t, engine.ErrNoTarget
	}
	if port == 0 {
		port = DefaultPort
	}
	t.port = uint16(port)
	if database != "" {
		n, err := strconv.Atoi(database)
		if err != nil || n < 0 {
			return t, fmt.Errorf("%w: a Redis database is a number from 0, not %q", errSettings, database)
		}
		t.index = n
	}
	switch mode {
	case "", "disable":
	case "require":
		t.tls = &tls.Config{InsecureSkipVerify: true}
	case "verify":
		t.tls = &tls.Config{ServerName: t.host}
	default:
		return t, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, mode, TLSModes)
	}
	return t, nil
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if p.ReadOnly {
		return nil, fmt.Errorf("%w a read-only session: %s", engine.ErrUnsupported, noSession)
	}
	t, err := targetOf(p)
	if err != nil {
		return nil, err
	}
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		if tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH); err != nil {
			return nil, err
		}
	}
	d := &DB{
		opts:     options(t, tunnel, p),
		tunnel:   tunnel,
		index:    t.index,
		poolSize: max(int(p.PoolSize), 1),
		clients:  map[int]*goredis.Client{},
	}
	if p.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.ConnectTimeout)
		defer cancel()
	}
	c := d.client(t.index)
	server, err := c.Info(ctx, "server").Result()
	if err != nil {
		d.Close()
		return nil, err
	}
	fields := infoFields(server)
	e, version := dbselectv1.Engine_ENGINE_REDIS, fields["redis_version"]
	if v, ok := fields["valkey_version"]; ok {
		e, version = dbselectv1.Engine_ENGINE_VALKEY, v
	}
	d.databases = databases(ctx, c)
	if t.index >= d.databases {
		d.Close()
		return nil, fmt.Errorf("%w: the server has databases 0 to %d, not %d", errSettings, d.databases-1, t.index)
	}
	d.info = engine.Info{
		Engine:        e,
		ServerVersion: version,
		Database:      strconv.Itoa(t.index),
		DefaultSchema: strconv.Itoa(t.index),
		Username:      cmp.Or(t.username, "default"),
		Host:          t.host,
		Port:          t.port,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// options are every pool's and console's: RESP3, a name the activity view tells this connection's own by, and a
// dialer through the tunnel, which also speaks TLS, since go-redis's leaves TLS to a dialer of its own.
func options(t target, tunnel *sshtunnel.Tunnel, p engine.Params) goredis.Options {
	addr := net.JoinHostPort(t.host, strconv.Itoa(int(t.port)))
	dial := (&net.Dialer{}).DialContext
	if tunnel != nil {
		dial = tunnel.DialContext
	}
	return goredis.Options{
		Addr:     addr,
		Username: t.username,
		Password: t.password,
		Protocol: 3,
		// CLIENT SETNAME takes no space.
		ClientName:  strings.Map(nameRune, p.ApplicationName),
		DialTimeout: p.ConnectTimeout,
		// One dial an attempt: a refused address or certificate fails the request at once.
		DialerRetries:            1,
		ContextTimeoutEnabled:    true,
		MaintNotificationsConfig: &maintnotifications.Config{Mode: maintnotifications.ModeDisabled},
		Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil || t.tls == nil {
				return conn, err
			}
			tc := tls.Client(conn, t.tls)
			if err := tc.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return tc, nil
		},
	}
}

func nameRune(r rune) rune {
	if r <= ' ' || r > '~' {
		return '-'
	}
	return r
}

// client is the pool of the logical database index, opened the first time it is asked for.
func (d *DB) client(index int) *goredis.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.clients[index]; ok {
		return c
	}
	opts := d.opts
	opts.DB = index
	opts.PoolSize = d.poolSize
	if index != d.index {
		opts.PoolSize = min(d.poolSize, 2)
	}
	c := goredis.NewClient(&opts)
	d.clients[index] = c
	return c
}

// databases is the count of logical databases, CONFIG GET's, else Redis's default of 16 where a login may not run
// CONFIG, as an AI login may not.
func databases(ctx context.Context, c *goredis.Client) int {
	got, err := c.ConfigGet(ctx, "databases").Result()
	if n, convErr := strconv.Atoi(got["databases"]); err == nil && convErr == nil && n > 0 {
		return n
	}
	return 16
}

// infoFields reads INFO's text: name:value lines under # Section headings.
func infoFields(info string) map[string]string {
	fields := map[string]string{}
	s := bufio.NewScanner(strings.NewReader(info))
	for s.Scan() {
		if name, value, ok := strings.Cut(strings.TrimSpace(s.Text()), ":"); ok && !strings.HasPrefix(name, "#") {
			fields[name] = value
		}
	}
	return fields
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	d.mu.Lock()
	for _, c := range d.clients {
		_ = c.Close()
	}
	d.clients = map[int]*goredis.Client{}
	d.mu.Unlock()
	d.tunnel.Close()
}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

// describe is a refusal: the server's error reply, its first word its code (ERR, WRONGTYPE, NOPERM), or one the
// engine made itself.
func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	if errors.Is(err, errRefused) {
		return dbselectv1.QueryError_builder{
			Message:  proto.String(strings.TrimPrefix(err.Error(), errRefused.Error()+": ")),
			Severity: proto.String("ERROR"),
		}.Build()
	}
	var reply goredis.Error
	if !errors.As(err, &reply) || errors.Is(err, goredis.Nil) {
		return nil
	}
	message := reply.Error()
	code, rest, _ := strings.Cut(message, " ")
	if code == strings.ToUpper(code) && rest != "" {
		message = rest
	} else {
		code = ""
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(message),
		Code:     proto.String(code),
		Severity: proto.String("ERROR"),
	}.Build()
}
