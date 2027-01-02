// Package mongodb is the MongoDB engine: a database is a schema, a collection or a view a table, and a document a
// row whose top-level fields, sampled, are its columns. Its console runs MongoDB's commands, typed in mongosh's
// shape with Extended JSON arguments (shell.go), on the official Go driver.
package mongodb

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/connstring"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const (
	DefaultPort = 27017
	// defaultDatabase is mongosh's, where neither the fields nor the URL name one.
	defaultDatabase = "test"
	// authDatabase is where a login of the fields is kept: Compass's and mongosh's default.
	authDatabase = "admin"
)

// TLSModes are the values tlsMode takes: none, TLS without verifying the certificate, and TLS verified.
var TLSModes = []string{"disable", "require", "verify"}

var errSettings = errors.New("the connection settings are not valid")

type Driver struct {
	Tunnels *sshtunnel.Tunnels
}

var _ engine.Driver = Driver{}

// DB is one open database on a standalone server: two clients of the driver's, one for the app's own operations
// and one for the consoles, each holding its own pool. A standalone server holds no transaction, so its commit
// takes one change a request. ReplicaSet is a replica set's or a sharded cluster's.
type DB struct {
	client *mongo.Client
	// consoles runs the customer's commands, apart from the app's pool: a connection holds no session state, so
	// it is the pool's size, not what a command leaves, that keeps them apart.
	consoles *mongo.Client
	tunnel   *sshtunnel.Tunnel
	tunnels  *sshtunnel.Tunnels
	params   engine.Params
	info     engine.Info
	// sharded is a connection to mongos.
	sharded bool

	runs engine.Runs[*engine.Running]

	mu      sync.Mutex
	sampled map[string]sample
	// drawn are the samples a pipeline's previews read, the newest last.
	drawn []drawn
}

// ReplicaSet is a database on a replica set or a sharded cluster, which holds transactions: a console's, a
// commit's, and an import's.
type ReplicaSet struct {
	*DB
}

var (
	_ engine.DB             = (*DB)(nil)
	_ engine.Editor         = (*DB)(nil)
	_ engine.FieldRemover   = (*DB)(nil)
	_ engine.Importer       = (*DB)(nil)
	_ engine.DatabaseLister = (*DB)(nil)
	_ engine.ActivityLister = (*DB)(nil)
	_ engine.QueryCanceller = (*DB)(nil)
	_ engine.TableDropper   = (*DB)(nil)
	_ engine.LoginScripter  = (*DB)(nil)
	_ engine.Transactional  = (*ReplicaSet)(nil)
)

func (*DB) Explains() {}

func (*DB) RemovesFields() {}

func (*ReplicaSet) HoldsTransactions() {}

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:         dbselectv1.Engine_ENGINE_MONGODB,
		Name:           "MongoDB",
		Rank:           5,
		Versions:       []string{"8.0", "9.0"},
		DefaultPort:    DefaultPort,
		TLSModes:       TLSModes,
		EditorDialect:  "MongoDB",
		ExplainAnalyze: true,
		Anonymous:      true,
		Language:       language,
		Support:        support,
		Dump:           dumpTraits,
	}}
}

// language is the console's, as an AI client is told it.
const language = `MongoDB's commands in mongosh's shape, not SQL and not JavaScript: db.<collection>.find({filter}, {projection}).sort({field: 1}).limit(n), aggregate([stages]), countDocuments({filter}), distinct("field", {filter}), insertOne({document}), updateOne({filter}, {$set: {…}}), deleteOne({filter}), db.runCommand({command}), or a command document alone; arguments are Extended JSON, mongosh's ObjectId("…"), ISODate("…"), and NumberLong(…) among them; db.getSiblingDB("name") reaches another database`

const (
	noSchema    = "a collection keeps no schema of its columns: a document holds the fields it is given"
	noKeys      = "MongoDB keys a document by its _id alone, and keeps no foreign key"
	noCheck     = "a collection's validator is its one check: change it with collMod in the console"
	replicaOnly = "on a replica set or a sharded cluster; a standalone server holds none"
)

var support = []engine.Support{
	engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "the winning plan, with each stage's documents and time under ANALYZE (executionStats); MongoDB keeps no estimates"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ACTIVITY, "the operations running, from $currentOp, in place of sessions"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, noKeys),
	engine.Full(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, ""),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, noSchema),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, noKeys),
	engine.None(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, noCheck),
	engine.None(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "an index is made by createIndex in the console"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, "a collection's changes are one command each"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_EDIT, "by _id, a field set or unset as the field's type; in one transaction "+replicaOnly+", so there each change is a commit of its own"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_IMPORT, "inserted as each part arrives, so other clients see it before the end; a refused import deletes the documents it inserted"),
	engine.None(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, "a collection is made by its first insert, or by createCollection in the console"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, noSchema),
	engine.None(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, "a collection is renamed by renameCollection in the console"),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, replicaOnly),
	engine.None(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "MongoDB has no read-only session or command: give AI clients a login with the read role"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, "createUser with the read role on each database"),
	engine.None(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "MongoDB has no read-only session: a login's roles decide what it writes"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, "killOp"),
	engine.None(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, "MongoDB ends no other client's connection"),
	engine.None(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "$currentOp says an operation waits for a lock, not which operation holds it"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, noKeys),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, "a collection has no columns to compare"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, "a collection has no columns to compare"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CONVERT, "a collection has no columns to make elsewhere"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_TEST_DATA, "a collection has no columns to make values for"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, "a collection declares no fields, so a document would describe a sample of its rows"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, "a collection has no structure to change"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, "its commands are documents, whose keys end in a colon"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_INDEX_REPORT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
	engine.Full(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, ""),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "MongoDB keeps no comment on a collection or a field"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "MongoDB has no triggers: a change stream reaches a program outside the database"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "MongoDB has no triggers"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, "MongoDB has no sequences"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ROUTINES, "MongoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, "MongoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "MongoDB has no stored procedures"),
	engine.NotApplicable(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, "MongoDB has no stored procedures"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DEPENDENCIES),
}

// target is what a connection opens, with the database its console starts in.
type target struct {
	options  *options.ClientOptions
	database string
	host     string
	port     uint16
	username string
}

// targetOf reads the fields, or a mongodb:// or mongodb+srv:// URL, as the driver's options.
func targetOf(p engine.Params) (target, error) {
	opts := options.Client()
	t := target{options: opts}
	if p.URL != "" {
		cs, err := connstring.ParseAndValidate(p.URL)
		if err != nil {
			return t, fmt.Errorf("%w: %v", errSettings, err)
		}
		opts.ApplyURI(p.URL)
		t.database = cs.Database
		t.username = cs.Username
		if len(cs.Hosts) > 0 {
			host, port, err := net.SplitHostPort(cs.Hosts[0])
			if err != nil {
				host = cs.Hosts[0]
			}
			t.host = host
			if n, err := strconv.ParseUint(port, 10, 16); err == nil {
				t.port = uint16(n)
			}
		}
	} else {
		if p.Host == "" {
			return t, engine.ErrNoTarget
		}
		port := p.Port
		if port == 0 {
			port = DefaultPort
		}
		t.host, t.port, t.database, t.username = p.Host, uint16(port), p.Database, p.Username
		// One host is reached alone, as mongosh does, so a replica set's members need not resolve here.
		opts.SetHosts([]string{net.JoinHostPort(p.Host, strconv.Itoa(int(port)))}).SetDirect(true)
		if p.Username != "" {
			opts.SetAuth(options.Credential{Username: p.Username, Password: p.Password, AuthSource: authDatabase})
		}
		switch p.TLSMode {
		case "", "disable":
		case "require":
			opts.SetTLSConfig(&tls.Config{InsecureSkipVerify: true})
		case "verify":
			opts.SetTLSConfig(&tls.Config{ServerName: p.Host})
		default:
			return t, fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
		}
	}
	if t.database == "" {
		t.database = defaultDatabase
	}
	// The offline rule: a certificate without a stapled response is not checked with its CA's OCSP responder, a
	// host the customer did not name. The driver refuses that beside a URL's tlsDisableCertificateRevocationCheck,
	// which checks no staple either when true and is the driver's default when false.
	if off := opts.DisableCertificateRevocationCheck; off == nil || !*off {
		opts.DisableCertificateRevocationCheck = nil
		opts.SetDisableOCSPEndpointCheck(true)
	}
	if p.ApplicationName != "" {
		opts.SetAppName(p.ApplicationName)
	}
	if p.ConnectTimeout > 0 {
		opts.SetConnectTimeout(p.ConnectTimeout).SetServerSelectionTimeout(p.ConnectTimeout)
	}
	return t, nil
}

func (dr Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if p.ReadOnly {
		return nil, fmt.Errorf("%w a read-only session", engine.ErrUnsupported)
	}
	if p.Kerberos != nil || p.JWT || p.ClientCertificate != nil {
		return nil, fmt.Errorf("%w: MongoDB signs in with a username and a password", errSettings)
	}
	t, err := targetOf(p)
	if err != nil {
		return nil, err
	}
	return connect(ctx, t, p, dr.Tunnels)
}

// connect opens a target, through the connection's SSH tunnel where it has one.
func connect(ctx context.Context, t target, p engine.Params, tunnels *sshtunnel.Tunnels) (engine.DB, error) {
	var tunnel *sshtunnel.Tunnel
	if p.SSH != nil {
		var err error
		if tunnel, err = tunnels.Acquire(ctx, *p.SSH); err != nil {
			return nil, err
		}
		t.options.SetDialer(tunnel)
	}
	db, err := open(ctx, t, p, tunnel, tunnels)
	if err != nil {
		tunnel.Close()
		return nil, err
	}
	return db, nil
}

// open connects both clients and reads the server: its version, and whether it holds transactions.
func open(ctx context.Context, t target, p engine.Params, tunnel *sshtunnel.Tunnel, tunnels *sshtunnel.Tunnels) (engine.DB, error) {
	if p.PoolSize > 0 {
		t.options.SetMaxPoolSize(uint64(p.PoolSize))
	}
	client, err := mongo.Connect(t.options)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSettings, err)
	}
	consoles, err := mongo.Connect(options.MergeClientOptions(t.options, options.Client().SetMaxPoolSize(0)))
	if err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("%w: %v", errSettings, err)
	}
	d := &DB{client: client, consoles: consoles, tunnel: tunnel, tunnels: tunnels, params: p, sampled: map[string]sample{}}
	if p.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.ConnectTimeout)
		defer cancel()
	}
	var hello struct {
		SetName string `bson:"setName"`
		Msg     string `bson:"msg"`
	}
	if err := client.Database(authDatabase).RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		d.disconnect()
		return nil, err
	}
	// A login that cannot reach the database fails here, where the form can say so.
	if err := client.Database(t.database).RunCommand(ctx, bson.D{{Key: "ping", Value: 1}}).Err(); err != nil {
		d.disconnect()
		return nil, err
	}
	var build struct {
		Version string `bson:"version"`
	}
	if err := client.Database(authDatabase).RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&build); err != nil {
		d.disconnect()
		return nil, err
	}
	d.info = engine.Info{
		Engine:        dbselectv1.Engine_ENGINE_MONGODB,
		ServerVersion: build.Version,
		Database:      t.database,
		DefaultSchema: t.database,
		Username:      t.username,
		Host:          t.host,
		Port:          t.port,
	}
	if p.SSH != nil {
		d.info.SSHHost = p.SSH.Host
	}
	d.sharded = hello.Msg == "isdbgrid"
	if hello.SetName != "" || d.sharded {
		return &ReplicaSet{DB: d}, nil
	}
	return d, nil
}

func (d *DB) Info() engine.Info {
	return d.info
}

func (d *DB) disconnect() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = d.client.Disconnect(ctx)
	_ = d.consoles.Disconnect(ctx)
}

func (d *DB) Close() {
	d.disconnect()
	d.tunnel.Close()
}

func (Driver) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

func (d *DB) Describe(err error) *dbselectv1.QueryError {
	return describe(err)
}

// describe is a refusal of the server's, a statement the console cannot read, or a value an edit cannot read;
// a network error or a timeout is no refusal.
func describe(err error) *dbselectv1.QueryError {
	var pe *parseError
	switch {
	case errors.As(err, &pe):
		return dbselectv1.QueryError_builder{
			Message:  proto.String(pe.msg),
			Severity: proto.String("ERROR"),
			Position: proto.Uint32(uint32(pe.at + 1)),
		}.Build()
	case errors.Is(err, errSettings), errors.Is(err, errValue), errors.Is(err, errConsole):
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	case mongo.IsNetworkError(err), mongo.IsTimeout(err), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil
	}
	var we mongo.WriteException
	if errors.As(err, &we) {
		if len(we.WriteErrors) > 0 {
			w := we.WriteErrors[0]
			return refusal(strconv.Itoa(w.Code), w.Message)
		}
		if we.WriteConcernError != nil {
			return refusal(we.WriteConcernError.Name, we.WriteConcernError.Message)
		}
	}
	var ce mongo.CommandError
	if errors.As(err, &ce) {
		return refusal(cmdCode(ce), ce.Message)
	}
	var re *replyError
	if errors.As(err, &re) {
		return refusal(re.code, re.message)
	}
	var se mongo.ServerError
	if errors.As(err, &se) {
		return refusal("", se.Error())
	}
	return nil
}

func cmdCode(ce mongo.CommandError) string {
	if ce.Name != "" {
		return ce.Name
	}
	return strconv.Itoa(int(ce.Code))
}

func refusal(code, message string) *dbselectv1.QueryError {
	return dbselectv1.QueryError_builder{
		Message:  proto.String(message),
		Code:     proto.String(code),
		Severity: proto.String("ERROR"),
	}.Build()
}

// runCommand runs a command and reads in its reply what the server refused of it, which RunCommand reports as no error.
func runCommand(ctx context.Context, db *mongo.Database, command any) (bson.Raw, error) {
	reply, err := db.RunCommand(ctx, command).Raw()
	if err == nil {
		err = replyRefusal(reply)
	}
	if err != nil {
		return nil, err
	}
	return reply, nil
}

// replyError is a write a reply refused in its writeErrors or writeConcernError.
type replyError struct {
	code    string
	message string
	// index is the refused write's place in the command's documents or statements, or -1 where the writes were made
	// and their write concern was not met.
	index int
}

func (e *replyError) Error() string {
	return e.message
}

// replyRefusal reads a write command's reply for what it refused.
func replyRefusal(reply bson.Raw) error {
	if writes, ok := reply.Lookup("writeErrors").ArrayOK(); ok {
		values, _ := writes.Values()
		if len(values) > 0 {
			w, _ := values[0].DocumentOK()
			code, _ := w.Lookup("code").AsInt64OK()
			name, _ := w.Lookup("codeName").StringValueOK()
			if name == "" {
				name = strconv.FormatInt(code, 10)
			}
			msg, _ := w.Lookup("errmsg").StringValueOK()
			index, _ := w.Lookup("index").AsInt64OK()
			return &replyError{code: name, message: msg, index: int(index)}
		}
	}
	if wc, ok := reply.Lookup("writeConcernError").DocumentOK(); ok {
		msg, _ := wc.Lookup("errmsg").StringValueOK()
		name, _ := wc.Lookup("codeName").StringValueOK()
		return &replyError{code: name, message: msg, index: -1}
	}
	return nil
}

// collectionRef is a collection as mongosh reaches it: db.<name>, else getCollection, from getSiblingDB where its
// database is not the console's.
func collectionRef(database, defaultDB, name string) string {
	db := databaseRef(database, defaultDB)
	if _, method := dbMethods[name]; method || slices.Contains(dbWords, name) || strings.HasPrefix(name, "$") || !bareKey.MatchString(name) {
		return db + ".getCollection(" + jsonString(name) + ")"
	}
	return db + "." + name
}

// databaseRef is a database as mongosh reaches it from the console's.
func databaseRef(database, defaultDB string) string {
	if database == defaultDB {
		return "db"
	}
	return "db.getSiblingDB(" + jsonString(database) + ")"
}
