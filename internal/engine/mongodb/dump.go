package mongodb

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/connstring"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

var _ engine.DumpRestorer = (*DB)(nil)

// dumpTraits are mongodump's archive, plain or gzipped, and the switch the dialog offers.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("archive"), Label: proto.String("Archive (mongorestore)"), Extension: proto.String(".archive")}.Build(),
		dbselectv1.DumpFormat_builder{Id: proto.String("gzip"), Label: proto.String("Archive, gzipped"), Extension: proto.String(".archive.gz")}.Build(),
	},
	Switches: []*dbselectv1.DumpSwitch{
		dbselectv1.DumpSwitch_builder{
			Id:          proto.String("clean"),
			Label:       proto.String("Drop each collection first"),
			Description: proto.String("Each collection the archive holds is dropped, where it exists, before it is restored; without it documents are added to it, and one whose _id is taken is refused."),
			Restore:     proto.Bool(true),
		}.Build(),
	},
	Schemas: proto.Bool(true),
	Tables:  proto.Bool(true),
}.Build()

func (*DB) ToolNames() []string {
	return []string{"mongodump", "mongorestore"}
}

// SSHTunnel is the login the database is reached through, nil without one: a tool's run forwards a port over it.
func (d *DB) SSHTunnel() *sshtunnel.Tunnel {
	return d.tunnel
}

// PlanDump runs mongodump, its archive on its standard output: the connection's database, else every database;
// or one chosen database, or one collection.
func (*DB) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	if c := d.GetContent(); c != dbselectv1.DumpContent_DUMP_CONTENT_UNSPECIFIED && c != dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_AND_DATA {
		return engine.Invocation{}, errors.New("a MongoDB archive holds each collection's documents and indexes together: dump both")
	}
	inv, database, err := toolConnection(t, "mongodump")
	if err != nil {
		return inv, err
	}
	inv.Args = append(inv.Args, "--archive")
	if d.GetFormat() == "gzip" {
		inv.Args = append(inv.Args, "--gzip")
	}
	switch schemas, tables := d.GetSchemas(), d.GetTables(); {
	case len(schemas) > 1, len(tables) > 1, len(schemas) > 0 && len(tables) > 0:
		return inv, errors.New("mongodump dumps one database, or one collection, at a time")
	case len(schemas) == 1:
		inv.Args = append(inv.Args, "--db="+schemas[0])
	case len(tables) == 1:
		inv.Args = append(inv.Args, "--db="+tables[0].GetSchema(), "--collection="+tables[0].GetName())
	case database != "":
		inv.Args = append(inv.Args, "--db="+database)
	}
	inv.Args, err = engine.ExtraArguments(inv.Args, d.GetExtraArguments())
	inv.Stdout = true
	return inv, err
}

// PlanRestore runs mongorestore on an archive read from its standard input, each collection back in the database
// it was dumped from unless the extra arguments rename it (--nsFrom, --nsTo).
func (*DB) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	inv, _, err := toolConnection(t, "mongorestore")
	if err != nil {
		return inv, err
	}
	inv.Args = append(inv.Args, "--archive")
	if r.GetFormat() == "gzip" {
		inv.Args = append(inv.Args, "--gzip")
	}
	if engine.On(r.GetSwitches(), "clean") {
		inv.Args = append(inv.Args, "--drop")
	}
	inv.Args, err = engine.ExtraArguments(inv.Args, r.GetExtraArguments())
	inv.Stdin = true
	return inv, err
}

// toolConnection is how the Database Tools reach the saved connection's server: its URI, password and all, in a
// configuration file of the run's own, a URL's as it is saved and the fields' as the engine opens them, one host
// reached directly. Through an SSH tunnel the URI names the forwarded port alone. It returns the database the
// connection names, empty where it names none.
func toolConnection(t engine.ToolTarget, tool string) (engine.Invocation, string, error) {
	inv := engine.Invocation{Tool: tool}
	p := t.Params
	if p.SSH != nil && strings.HasPrefix(p.URL, connstring.SchemeMongoDBSRV+"://") {
		return inv, "", errors.New("a mongodb+srv:// URL names its servers in DNS, which the SSH tunnel does not reach: save a mongodb:// URL of one server")
	}
	uri, database, err := toolURI(p)
	if err != nil {
		return inv, "", err
	}
	if p.SSH != nil {
		if uri, err = throughTunnel(uri, t.Addr); err != nil {
			return inv, "", err
		}
	}
	inv.Files = map[string]string{"mongo.yaml": "uri: " + strconv.Quote(uri) + "\n"}
	inv.Args = []string{"--config={mongo.yaml}"}
	return inv, database, nil
}

// toolURI is the connection's URI and the database it names: a URL as saved, or the fields', signed in to admin
// as the engine signs them in, with the offline rule's OCSP setting.
func toolURI(p engine.Params) (string, string, error) {
	if p.URL != "" {
		cs, err := connstring.ParseAndValidate(p.URL)
		if err != nil {
			return "", "", fmt.Errorf("%w: %v", errSettings, err)
		}
		uri := p.URL
		if (cs.SSL || cs.Scheme == connstring.SchemeMongoDBSRV) && !cs.SSLInsecure && !cs.SSLDisableOCSPEndpointCheckSet && !cs.SSLDisableCertificateRevocationCheckSet {
			uri = withParameter(uri, "tlsDisableOCSPEndpointCheck", "true")
		}
		// The tools refuse a --db beside a URI's own database, which signs a login in where no authSource does.
		if cs.Database != "" {
			if !cs.AuthSourceSet && cs.Username != "" {
				uri = withParameter(uri, "authSource", cs.Database)
			}
			uri = withoutDatabase(uri)
		}
		return uri, cs.Database, nil
	}
	if p.Host == "" {
		return "", "", engine.ErrNoTarget
	}
	port := p.Port
	if port == 0 {
		port = DefaultPort
	}
	u := url.URL{Scheme: "mongodb", Host: net.JoinHostPort(p.Host, strconv.Itoa(int(port))), Path: "/"}
	query := url.Values{"directConnection": {"true"}}
	if p.Username != "" {
		u.User = url.UserPassword(p.Username, p.Password)
		query.Set("authSource", authDatabase)
	}
	switch p.TLSMode {
	case "", "disable":
	case "require":
		query.Set("tls", "true")
		query.Set("tlsInsecure", "true")
	case "verify":
		query.Set("tls", "true")
		query.Set("tlsDisableOCSPEndpointCheck", "true")
	default:
		return "", "", fmt.Errorf("%w: tls mode %q is not one of %v", errSettings, p.TLSMode, TLSModes)
	}
	u.RawQuery = query.Encode()
	return u.String(), p.Database, nil
}

// throughTunnel is uri reaching the forwarded port at addr in place of its hosts, directly. A certificate is
// checked for the host dialed, which the tunnel makes this machine's own.
func throughTunnel(uri, addr string) (string, error) {
	cs, err := connstring.ParseAndValidate(uri)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSettings, err)
	}
	if cs.SSL && !cs.SSLInsecure {
		return "", errors.New("the Database Tools check the server's certificate for the host they dial, which through the SSH tunnel is this machine's own port: choose the TLS mode require")
	}
	scheme, rest, _ := strings.Cut(uri, "://")
	end := strings.IndexAny(rest, "/?")
	if end < 0 {
		end = len(rest)
	}
	userinfo := ""
	if at := strings.LastIndex(rest[:end], "@"); at >= 0 {
		userinfo = rest[:at+1]
	}
	return withParameter(scheme+"://"+userinfo+addr+rest[end:], "directConnection", "true"), nil
}

// withParameter is uri with key=value in its options, in place of the key's own.
func withParameter(uri, key, value string) string {
	base, query, _ := strings.Cut(uri, "?")
	var kept []string
	for _, kv := range strings.Split(query, "&") {
		if k, _, _ := strings.Cut(kv, "="); kv != "" && !strings.EqualFold(k, key) {
			kept = append(kept, kv)
		}
	}
	kept = append(kept, key+"="+value)
	if !strings.Contains(base[strings.Index(base, "://")+3:], "/") {
		base += "/"
	}
	return base + "?" + strings.Join(kept, "&")
}

// withoutDatabase is uri without the database its path names.
func withoutDatabase(uri string) string {
	scheme, rest, _ := strings.Cut(uri, "://")
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return uri
	}
	query := ""
	if q := strings.IndexByte(rest[slash:], '?'); q >= 0 {
		query = rest[slash+q:]
	}
	return scheme + "://" + rest[:slash] + "/" + query
}
