// Package elasticsearch is the Elasticsearch and OpenSearch engine: each one's SQL over its REST API, an index, an
// alias, and a data stream a table, its mapping's fields the columns. Neither SQL writes.
package elasticsearch

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const DefaultPort = 9200

// TLSModes are the values tlsMode takes: HTTP, HTTPS without verifying the certificate, and HTTPS verified.
var TLSModes = []string{"disable", "require", "verify"}

var errSettings = errors.New("the connection settings are not valid")

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open cluster: the REST client every request shares, which holds no session, and the SSH tunnel it
// dials through.
type DB struct {
	client *client
	tunnel *sshtunnel.Tunnel
	info   engine.Info
	runs   engine.Runs[*liveRun]
}

// liveRun is a console run going on: what ends it, and the statement it is on, which the activity view shows for
// its tasks.
type liveRun struct {
	cancel    context.CancelFunc
	statement atomic.Pointer[string]
}

// on is the statement the run is on, empty before its first.
func (r *liveRun) on() string {
	if statement := r.statement.Load(); statement != nil {
		return *statement
	}
	return ""
}

var (
	_ engine.DB             = (*DB)(nil)
	_ engine.TokenPager     = (*DB)(nil)
	_ engine.ActivityLister = (*DB)(nil)
	_ engine.QueryCanceller = (*DB)(nil)
)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:        dbselectv1.Engine_ENGINE_ELASTICSEARCH,
		Name:          "Elasticsearch",
		Rank:          rankElasticsearch,
		Versions:      []string{"9.5"},
		APIKey:        true,
		Anonymous:     true,
		DefaultPort:   DefaultPort,
		TLSModes:      TLSModes,
		EditorDialect: "Elasticsearch",
		// Trino's formatter lays out standard SQL, a name in double quotes, as Elasticsearch's.
		FormatDialect: "trino",
		Support:       support(dbselectv1.Engine_ENGINE_ELASTICSEARCH),
	}, {
		Engine:        dbselectv1.Engine_ENGINE_OPENSEARCH,
		Name:          "OpenSearch",
		Rank:          rankOpenSearch,
		Versions:      []string{"3.10"},
		APIKey:        true,
		Anonymous:     true,
		DefaultPort:   DefaultPort,
		TLSModes:      TLSModes,
		EditorDialect: "OpenSearch",
		// MySQL's formatter takes OpenSearch's backticks, either quote's strings, and backslash escapes.
		FormatDialect: "mysql",
		Support:       support(dbselectv1.Engine_ENGINE_OPENSEARCH),
	}}
}

// The ranks are DB-Engines' November 2026 ranking's, read on 2026-11-26.
const (
	rankElasticsearch = 12
	rankOpenSearch    = 28
)

const (
	noWrites = "its SQL cannot write: documents are written through the REST API"
	noKeys   = "an index has no keys or constraints: a document is found by its _id, which SQL does not show"
)

func support(e dbselectv1.Engine) []engine.Support {
	readOnly := engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "the SQL endpoint, which reads alone")
	session := engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "the SQL endpoint, which reads alone")
	plan := "the executable plan's operators, each search with its index and its query DSL, without estimates or costs; no ANALYZE"
	if e == dbselectv1.Engine_ENGINE_OPENSEARCH {
		const deletes = "the SQL endpoint, which reads alone unless the cluster turns plugins.sql.delete.enabled on, off by default: then a DELETE runs"
		readOnly = engine.Partial(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, deletes)
		session = engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, deletes)
		plan = "the SQL plugin's _explain: its operators and each scan's search request, without estimates or costs; no ANALYZE"
	}
	return []engine.Support{
		engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, plan),
		engine.Partial(dbselectv1.Capability_CAPABILITY_ACTIVITY, "running searches and SQL queries alone, from the task API: a REST client keeps no session"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, noKeys),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "a cluster is one database: every index is a table"),
		engine.None(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, "a mapping's field cannot change once indexed: a reindex into a new mapping does it"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, noKeys),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, noKeys),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, noKeys),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "every field is indexed by its mapping"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, "its SQL has no DDL"),
		engine.None(dbselectv1.Capability_CAPABILITY_EDIT, noWrites),
		engine.None(dbselectv1.Capability_CAPABILITY_IMPORT, noWrites),
		engine.None(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, "an index is made through the REST API, not SQL"),
		engine.None(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, "a mapping is changed through the REST API, not SQL"),
		engine.None(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, "an index is never renamed: an alias names it again"),
		engine.None(dbselectv1.Capability_CAPABILITY_DROP_TABLE, "an index is deleted through the REST API, not SQL"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, "its SQL cannot write, so it holds no transaction"),
		readOnly,
		engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, "a role that reads alone is made in Kibana, OpenSearch Dashboards, or the security API: give its user or its API key as the AI login"),
		session,
		engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, ""),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "a REST client keeps no session: each request is one of its own"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "a search takes no lock another waits for"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, noKeys),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, "an index has no columns to change"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, "an index has no row key and no transaction a sync could write in"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CONVERT, "an index has no row key and no foreign keys to make elsewhere"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TEST_DATA, "an index has no foreign keys and no transaction to keep every row or none"),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, "an index has no structure changes to weigh"),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_INDEX_REPORT),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
		engine.NoDumpTool(),
		engine.None(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "a mapping's _meta is changed through the REST API, not SQL"),
		engine.None(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "an alias is changed through the REST API, not SQL"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "an index has no triggers: an ingest pipeline runs before a document is written"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "an index has no triggers"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "an index has no sequences"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ROUTINES, "a stored script belongs to the cluster, not to an index"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "a stored script belongs to the cluster, not to an index"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "a stored script belongs to the cluster, not to an index"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "a stored script belongs to the cluster, not to an index"),
		engine.TierTwo(dbselectv1.Capability_CAPABILITY_DEPENDENCIES),
	}
}

func (*DB) QueriesReadOnly() {}

func (*DB) OpensReadOnly() {}

func (*DB) Explains() {}

// target is where a connection goes and how it signs in: a user and a password, an API key, or no one.
type target struct {
	host     string
	port     uint16
	username string
	password string
	apiKey   bool
	tls      *tls.Config
}

func (t target) addr() string {
	return net.JoinHostPort(t.host, strconv.Itoa(int(t.port)))
}

// authorization is the Authorization header's value, empty for no sign-in.
func (t target) authorization() string {
	switch {
	case t.apiKey:
		return apiKey(t.password)
	case t.username != "" || t.password != "":
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(t.username+":"+t.password))
	}
	return ""
}

// schemes are what a URL of the engine's starts with: the REST API's own, or the app's, which names the TLS mode
// in its query.
var schemes = []string{"http", "https", "elasticsearch", "opensearch"}

// targetOf reads the fields, or a URL: http://user:password@host:9200, https://…, or
// elasticsearch://user:password@host:9200?tls=verify, and an API key as ?api_key=.
func targetOf(p engine.Params) (target, error) {
	t := target{host: p.Host, username: p.Username, password: p.Password, apiKey: p.APIKey}
	port, mode := p.Port, p.TLSMode
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		scheme := ""
		if err == nil {
			scheme = strings.ToLower(u.Scheme)
		}
		if err != nil || !slices.Contains(schemes, scheme) {
			return t, fmt.Errorf("%w: a URL is http://, https://, elasticsearch://, or opensearch://, then user:password@host:port", errSettings)
		}
		if u.Path != "" && u.Path != "/" {
			return t, fmt.Errorf("%w: a URL names the cluster alone, with no path: %q", errSettings, u.Path)
		}
		t.host = u.Hostname()
		t.username = u.User.Username()
		t.password, _ = u.User.Password()
		if u.Port() != "" {
			n, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil {
				return t, fmt.Errorf("%w: the port %q is not a number", errSettings, u.Port())
			}
			port = uint32(n)
		}
		query := u.Query()
		for key := range query {
			if key != "tls" && key != "api_key" {
				return t, fmt.Errorf("%w: the URL takes tls and api_key, not %q", errSettings, key)
			}
		}
		mode = query.Get("tls")
		if scheme == "https" && mode == "" {
			mode = "verify"
		}
		if scheme == "http" && mode != "" && mode != "disable" {
			return t, fmt.Errorf("%w: an http:// URL takes no TLS: use https://", errSettings)
		}
		if key := query.Get("api_key"); key != "" {
			if t.username != "" || t.password != "" {
				return t, fmt.Errorf("%w: a URL signs in by a user or by api_key, not both", errSettings)
			}
			t.password, t.apiKey = key, true
		}
	}
	if t.host == "" {
		return t, engine.ErrNoTarget
	}
	if t.apiKey && t.password == "" {
		return t, fmt.Errorf("%w: an API key sign-in needs the key", errSettings)
	}
	if port == 0 {
		port = DefaultPort
	}
	t.port = uint16(port)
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
	d := &DB{client: newClient(t, tunnel), tunnel: tunnel}
	if p.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.ConnectTimeout)
		defer cancel()
	}
	server, err := d.detect(ctx)
	if err != nil {
		d.Close()
		return nil, err
	}
	d.info = engine.Info{
		Engine:        server.engine,
		ServerVersion: server.version,
		Database:      server.cluster,
		DefaultSchema: server.cluster,
		Username:      t.username,
		Host:          t.host,
		Port:          t.port,
		ReadOnly:      p.ReadOnly,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// server is what Open learns of the cluster.
type server struct {
	engine  dbselectv1.Engine
	version string
	cluster string
}

// detect reads which of the two the server is, its version, and its cluster's name, from GET /, which a login
// without the cluster's monitor privilege may not read: then from a header of OpenSearch's, and from Elasticsearch's
// SQL. Its SQL endpoint is then asked a statement, so a sign-in that reads no index fails here, where the form can
// say so.
func (d *DB) detect(ctx context.Context) (server, error) {
	var root struct {
		ClusterName string `json:"cluster_name"`
		Version     struct {
			Number       string `json:"number"`
			Distribution string `json:"distribution"`
		} `json:"version"`
	}
	header, err := d.client.do(ctx, request{method: http.MethodGet, path: "/"}, &root)
	var refused *httpError
	s := server{engine: dbselectv1.Engine_ENGINE_ELASTICSEARCH, version: root.Version.Number, cluster: root.ClusterName}
	switch {
	case err == nil && root.Version.Number == "":
		return s, errNotSearch
	case err == nil && root.Version.Distribution == "opensearch":
		s.engine = dbselectv1.Engine_ENGINE_OPENSEARCH
	case err == nil:
	case errors.As(err, &refused) && refused.status == http.StatusForbidden:
		if v := header.Get("X-OpenSearch-Version"); v != "" {
			s.engine = dbselectv1.Engine_ENGINE_OPENSEARCH
			s.version, _, _ = strings.Cut(strings.TrimPrefix(v, "OpenSearch/"), " ")
		}
	default:
		return s, err
	}
	d.info.Engine = s.engine
	probe := "SELECT 1"
	if s.engine == dbselectv1.Engine_ENGINE_ELASTICSEARCH && s.cluster == "" {
		probe = "SELECT DATABASE()"
	}
	page, err := d.sql(ctx, sqlRequest{query: probe})
	if err != nil {
		return s, err
	}
	if s.cluster == "" {
		s.cluster = "elasticsearch"
		if len(page.rows) > 0 && len(page.rows[0]) > 0 && probe != "SELECT 1" {
			s.cluster = textOf(page.rows[0][0]).GetText()
		} else if s.engine == dbselectv1.Engine_ENGINE_OPENSEARCH {
			s.cluster = "opensearch"
		}
	}
	return s, nil
}

// openSearch reports a DB on OpenSearch, whose SQL is its own: another endpoint, another dialect.
func (d *DB) openSearch() bool {
	return d.info.Engine == dbselectv1.Engine_ENGINE_OPENSEARCH
}

// name is the engine as the app writes it.
func (d *DB) name() string {
	if d.openSearch() {
		return "OpenSearch"
	}
	return "Elasticsearch"
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	d.client.close()
	d.tunnel.Close()
}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) || errors.Is(err, errNotSearch) || errors.Is(err, errCursor) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	var refused *httpError
	if !errors.As(err, &refused) || !refused.refusedByCaller() {
		return nil
	}
	qe := dbselectv1.QueryError_builder{
		Message:  proto.String(refused.message),
		Code:     proto.String(refused.kind),
		Severity: proto.String("ERROR"),
	}.Build()
	if refused.detail != "" {
		qe.SetDetail(refused.detail)
	}
	if refused.kind == "" {
		qe.SetCode(strconv.Itoa(refused.status))
	}
	return qe
}
