package firebird

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

var _ engine.DumpRestorer = (*DB)(nil)

// dumpTraits are gbak's backup, of a whole database, which a restore makes into a new database: gbak cannot
// replace a database a connection holds, and the open one always is.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("fbk"), Label: proto.String("Backup (gbak)"), Extension: proto.String(".fbk")}.Build(),
	},
	RestoreNewDatabase: proto.Bool(true),
	WholeContent:       proto.Bool(true),
}.Build()

func (*DB) ToolNames() []string {
	return []string{"gbak"}
}

// SSHTunnel is the login the database is reached through, nil without one: a tool's run forwards a port over it.
func (d *DB) SSHTunnel() *sshtunnel.Tunnel {
	return d.tunnel
}

// PlanDump runs gbak's backup, which reads the whole database over the network and writes it on its standard
// output.
func (*DB) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	if c := d.GetContent(); c != dbselectv1.DumpContent_DUMP_CONTENT_UNSPECIFIED && c != dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_AND_DATA {
		return engine.Invocation{}, errors.New("gbak backs up a database's metadata and data together: dump both")
	}
	server, database, env, err := toolConnection(t)
	if err != nil {
		return engine.Invocation{}, err
	}
	args, err := engine.ExtraArguments([]string{"-backup_database", "-verify"}, d.GetExtraArguments())
	if err != nil {
		return engine.Invocation{}, err
	}
	return engine.Invocation{Tool: "gbak", Args: append(args, server+database, "stdout"), Env: env, Stdout: true}, nil
}

// PlanRestore runs gbak's restore from its standard input into a new database on the connection's server, at the
// request's target, and leaves the open database as it is. gbak refuses a target that exists, and is never told
// to replace one.
func (*DB) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	target := strings.TrimSpace(r.GetTargetDatabase())
	switch {
	case target == "":
		return engine.Invocation{}, errors.New("gbak restores into a new database: name its path or alias on the server")
	case strings.ContainsAny(target, "\r\n\x00"):
		return engine.Invocation{}, errors.New("the new database's path holds a line break")
	}
	server, database, env, err := toolConnection(t)
	if err != nil {
		return engine.Invocation{}, err
	}
	if target == database {
		return engine.Invocation{}, fmt.Errorf("%s is the open database, which a restore leaves as it is: name a new one", database)
	}
	args, err := engine.ExtraArguments([]string{"-create_database", "-verify"}, r.GetExtraArguments())
	if err != nil {
		return engine.Invocation{}, err
	}
	for _, a := range args {
		if a := strings.ToLower(a); strings.HasPrefix(a, "-rep") || len(a) > 0 && strings.HasPrefix("overwrite", a) {
			return engine.Invocation{}, fmt.Errorf("a restore makes a new database and replaces none: leave %s out of the extra arguments", a)
		}
	}
	return engine.Invocation{Tool: "gbak", Args: append(args, "stdin", server+target), Env: env, Stdin: true}, nil
}

// toolConnection is how gbak reaches the saved connection's server, host/port: before a database, the forwarded
// port's through an SSH tunnel, with the login in ISC_USER and ISC_PASSWORD, and the connection's database. gbak
// takes its wire encryption from the client's firebird.conf, whose default is enabled, so a connection set to
// required or disabled is refused.
func toolConnection(t engine.ToolTarget) (string, string, []string, error) {
	raw, host, port, err := config(t.Params)
	if err != nil {
		return "", "", nil, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	if crypt := u.Query().Get("wire_crypt"); crypt != "" && crypt != "enabled" {
		return "", "", nil, fmt.Errorf("gbak takes its wire encryption from its client's firebird.conf, not the connection's %s: choose the TLS mode enabled, its default", crypt)
	}
	path := databasePath(u.Path)
	if strings.ContainsAny(path, "\r\n") {
		return "", "", nil, errors.New("the database's path holds a line break")
	}
	addr := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if t.Params.SSH != nil {
		addr = t.Addr
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", nil, err
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	var env []string
	if user := u.User.Username(); user != "" {
		env = append(env, "ISC_USER="+user)
	}
	if password, ok := u.User.Password(); ok {
		env = append(env, "ISC_PASSWORD="+password)
	}
	return host + "/" + portText + ":", path, env, nil
}

// databasePath is a URL's path as the driver reads a database from it: an alias without its slash, a file's
// path as it is, a Windows path without the slash before its drive.
func databasePath(path string) string {
	if len(path) > 1 && !strings.ContainsRune(path[1:], '/') {
		return path[1:]
	}
	if len(path) > 2 && strings.ContainsRune(path[2:], ':') {
		return path[1:]
	}
	return path
}
