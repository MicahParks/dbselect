// Package dynamodb is the DynamoDB engine: PartiQL over AWS's API, ExecuteStatement for a statement and
// ExecuteTransaction for a commit, a region's tables as one schema's, their attributes inferred from a sample of
// their items.
package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	// DefaultPort is HTTPS's, an endpoint's where none is typed.
	DefaultPort = 443
	// apiVersion is DynamoDB's API, which is all a server says of its version.
	apiVersion = "API 2012-08-10"
)

// TLSModes are the values tlsMode takes for an endpoint: http, and https verified, the default.
var TLSModes = []string{"disable", "verify"}

// errSettings is a connection whose settings cannot reach DynamoDB; errInvalid, a value or a statement dbSelect
// refuses before sending it. Each is the caller's to fix.
var (
	errSettings = errors.New("the connection settings are not valid")
	errInvalid  = errors.New("dbSelect cannot send this to DynamoDB")
)

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one region of one account: the client every request shares, which holds no session, and the SSH tunnel
// it dials an endpoint through.
type DB struct {
	client *dynamodb.Client
	tunnel *sshtunnel.Tunnel
	target target
	info   engine.Info

	runs engine.Runs[context.CancelFunc]

	mu sync.Mutex
	// tables are what Relation and Catalog read of each table, by name, kept for the statements Plan writes and
	// the columns a console's result and completion take.
	tables map[string]*table
}

var (
	_ engine.DB             = (*DB)(nil)
	_ engine.Editor         = (*DB)(nil)
	_ engine.TogetherEditor = (*DB)(nil)
	_ engine.TokenPager     = (*DB)(nil)
	_ engine.LoginScripter  = (*DB)(nil)
)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:        dbselectv1.Engine_ENGINE_DYNAMODB,
		Name:          "DynamoDB",
		Rank:          18,
		Versions:      []string{"DynamoDB Local 3.3"},
		DefaultPort:   DefaultPort,
		TLSModes:      TLSModes,
		TLSNote:       "HTTPS, verified; disable is http, for DynamoDB Local",
		EditorDialect: "PartiQL",
		Support:       support,
	}}
}

const (
	noSession = "DynamoDB keeps no session: each statement is a request of its own"
	noSchema  = "an item's attributes have no declared type, and a table's key is fixed when it is made"
	byCLI     = "made in the AWS console or by the AWS CLI: PartiQL has no DDL"
	noKeys    = "DynamoDB has no foreign keys or checks"
)

var support = []engine.Support{
	engine.None(dbselectv1.Capability_CAPABILITY_EXPLAIN, "DynamoDB shows no plan"),
	engine.None(dbselectv1.Capability_CAPABILITY_ACTIVITY, noSession),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, noKeys),
	engine.None(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, "a connection opens one region: save one for each"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, noSchema),
	engine.None(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, noSchema),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, noKeys),
	engine.None(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "a secondary index is "+byCLI),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, "PartiQL has no DDL"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_EDIT, "by the table's key, a commit of up to 100 changes in one transaction, all or none"),
	engine.None(dbselectv1.Capability_CAPABILITY_IMPORT, "a DynamoDB transaction holds 100 changes, so no file's rows go in all or none"),
	engine.None(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, "a table is "+byCLI),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, noSchema),
	engine.None(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, "DynamoDB renames no table"),
	engine.None(dbselectv1.Capability_CAPABILITY_DROP_TABLE, "a table is dropped in the AWS console or by the AWS CLI: PartiQL has no DDL"),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, noSession),
	engine.None(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "DynamoDB has no read-only statement: give AI clients an access key whose IAM policy cannot write"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, "an IAM policy that reads the region's tables, to attach to the AI login's user"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, "DynamoDB has no foreign keys"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, "DynamoDB has no columns to compare"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, "DynamoDB reads no table in the order of its keys"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CONVERT, "DynamoDB declares only a table's keys, so there are no columns to make elsewhere"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TEST_DATA, "DynamoDB declares only a table's keys, so there are no columns to make values for"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, "DynamoDB declares only a table's keys, so its other attributes would be a sample of its rows"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, "DynamoDB has no structure changes to weigh"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_INDEX_REPORT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
	engine.NoDumpTool(),
	engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, noSession+": sign in with an access key whose IAM policy cannot write"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, noSession),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, noSession),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, noSession),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "DynamoDB keeps no comment on a table or an attribute"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "DynamoDB has no views"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "DynamoDB has no triggers: a stream reaches a Lambda function outside the database"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "DynamoDB has no triggers"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "DynamoDB has no sequences"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ROUTINES, "DynamoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "DynamoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "DynamoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "DynamoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEPENDENCIES, "a DynamoDB table refers to nothing else"),
}

func (*DB) AppliesTogether() {}

// target is where a connection goes and how it signs in.
type target struct {
	region string
	// host and port are an endpoint in place of the region's; empty is AWS's own.
	host  string
	port  uint16
	plain bool
	// keyID, secret, and sessionToken are an access key; without one, the profile signs in.
	keyID, secret, sessionToken string
	profile                     string
}

// endpoint is the URL requests go to in place of the region's, empty where they go to AWS's own.
func (t target) endpoint() string {
	if t.host == "" {
		return ""
	}
	scheme := "https"
	if t.plain {
		scheme = "http"
	}
	return scheme + "://" + net.JoinHostPort(t.host, strconv.Itoa(int(t.port)))
}

// urlKeys are what a dynamodb:// URL's query takes.
var urlKeys = []string{"region", "profile", "sessionToken", "tls"}

// targetOf reads the fields, or a URL of the app's own: dynamodb://keyID:secret@host:port?region=…&tls=disable,
// its host the endpoint and empty for AWS's.
func targetOf(p engine.Params) (target, error) {
	t := target{host: p.Host, keyID: p.Username, secret: p.Password}
	port, mode := p.Port, p.TLSMode
	if p.AWS != nil {
		t.region, t.profile, t.sessionToken = p.AWS.Region, p.AWS.Profile, p.AWS.SessionToken
	}
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		if err != nil || u.Scheme != "dynamodb" {
			return t, fmt.Errorf("%w: a DynamoDB URL is dynamodb://keyID:secret@host:port?region=…, its host an endpoint and empty for AWS's", errSettings)
		}
		if u.Path != "" && u.Path != "/" {
			return t, fmt.Errorf("%w: a DynamoDB URL names no database: its region is ?region=…", errSettings)
		}
		t.host, t.keyID = u.Hostname(), u.User.Username()
		t.secret, _ = u.User.Password()
		port = 0
		if u.Port() != "" {
			n, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil {
				return t, fmt.Errorf("%w: the port %q is not a number", errSettings, u.Port())
			}
			port = uint32(n)
		}
		query := u.Query()
		for key := range query {
			if !slices.Contains(urlKeys, key) {
				return t, fmt.Errorf("%w: a DynamoDB URL takes %s, not %q", errSettings, strings.Join(urlKeys, ", "), key)
			}
		}
		t.region, t.profile, t.sessionToken, mode = query.Get("region"), query.Get("profile"), query.Get("sessionToken"), query.Get("tls")
	}
	switch mode {
	case "", "verify":
	case "disable":
		t.plain = true
	default:
		return t, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, mode, TLSModes)
	}
	switch {
	case t.keyID != "" && t.profile != "":
		return t, fmt.Errorf("%w: sign in by an access key or by a profile, not both", errSettings)
	case t.keyID == "" && (t.secret != "" || t.sessionToken != ""):
		return t, fmt.Errorf("%w: an access key's secret and session token need its ID", errSettings)
	case t.host == "" && port != 0:
		return t, fmt.Errorf("%w: a port goes with an endpoint's host", errSettings)
	case t.host == "" && t.plain:
		return t, fmt.Errorf("%w: AWS's endpoints take https alone: tls mode disable goes with an endpoint, DynamoDB Local's", errSettings)
	}
	if port == 0 {
		port = DefaultPort
	}
	t.port = uint16(port)
	return t, nil
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if p.ReadOnly {
		return nil, fmt.Errorf("%w a read-only session: give the connection an access key whose IAM policy cannot write", engine.ErrUnsupported)
	}
	t, err := targetOf(p)
	if err != nil {
		return nil, err
	}
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		if t.host == "" {
			return nil, fmt.Errorf("%w: an SSH tunnel reaches an endpoint, DynamoDB Local's or a VPC endpoint's, never AWS's own", errSettings)
		}
		if tunnel, err = dr.Tunnels.Acquire(ctx, *p.SSH); err != nil {
			return nil, err
		}
	}
	if p.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.ConnectTimeout)
		defer cancel()
	}
	client, region, err := newClient(ctx, t, tunnel)
	if err != nil {
		tunnel.Close()
		return nil, err
	}
	d := &DB{client: client, tunnel: tunnel, target: t, tables: map[string]*table{}}
	// The key, its region, and the endpoint are proved here, where the form can say what is wrong.
	if _, err := client.ListTables(ctx, &dynamodb.ListTablesInput{Limit: new(int32(1))}); err != nil {
		d.Close()
		return nil, err
	}
	host := t.host
	if host == "" {
		host = "dynamodb." + region + ".amazonaws.com"
	}
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_DYNAMODB,
		ServerVersion: apiVersion,
		Database:      region,
		DefaultSchema: region,
		Username:      t.signedInAs(),
		Host:          host,
		Port:          t.port,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	return d, nil
}

// signedInAs is who the connection signs in as, for the header: the access key's ID, or the profile.
func (t target) signedInAs() string {
	switch {
	case t.keyID != "":
		return t.keyID
	case t.profile != "":
		return "profile " + t.profile
	}
	return "default profile"
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) Close() {
	d.tunnel.Close()
}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errSettings) || errors.Is(err, errInvalid) || errors.Is(err, errHost) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	code, message, ok := refusal(err)
	if !ok {
		return nil
	}
	return dbselectv1.QueryError_builder{
		Message:  proto.String(message),
		Code:     proto.String(code),
		Severity: proto.String("ERROR"),
	}.Build()
}
