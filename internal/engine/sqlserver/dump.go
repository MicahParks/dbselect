package sqlserver

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/microsoft/go-mssqldb/msdsn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

var _ engine.DumpRestorer = (*DB)(nil)

// dumpTraits are sqlpackage's .bacpac, which holds a database's schema and data together.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("bacpac"), Label: proto.String("BACPAC (sqlpackage)"), Extension: proto.String(".bacpac")}.Build(),
	},
	WholeContent: proto.Bool(true),
}.Build()

func (*DB) ToolNames() []string {
	return []string{"sqlpackage"}
}

// SSHTunnel is the login the database is reached through, nil without one: a tool's run forwards a port over it.
func (d *DB) SSHTunnel() *sshtunnel.Tunnel {
	return d.tunnel
}

// PlanDump runs sqlpackage's Export, which writes the .bacpac itself.
func (*DB) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	if d.GetContent() != dbselectv1.DumpContent_DUMP_CONTENT_UNSPECIFIED && d.GetContent() != dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_AND_DATA {
		return engine.Invocation{}, errors.New("a .bacpac holds the schema and the data together: dump both")
	}
	inv, err := toolConnection(t, "Source")
	if err != nil {
		return inv, err
	}
	inv.Args = append([]string{"/Action:Export"}, inv.Args...)
	inv.Args = append(inv.Args, "/TargetFile:"+d.GetPath())
	inv.Args, err = engine.ExtraArguments(inv.Args, d.GetExtraArguments())
	return inv, err
}

// PlanRestore runs sqlpackage's Import into the connection's database, which must hold no objects of its own yet.
func (*DB) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	inv, err := toolConnection(t, "Target")
	if err != nil {
		return inv, err
	}
	inv.Args = append([]string{"/Action:Import"}, inv.Args...)
	inv.Args = append(inv.Args, "/SourceFile:"+r.GetPath())
	inv.Args, err = engine.ExtraArguments(inv.Args, r.GetExtraArguments())
	return inv, err
}

// toolConnection is how sqlpackage reaches the saved connection's database, as its source or its target: the
// server, database, and login as arguments, the password in a response file of the run's own, the TLS mode in
// its words. Through an SSH tunnel it dials the forwarded port and checks the certificate for the server's name.
func toolConnection(t engine.ToolTarget, side string) (engine.Invocation, error) {
	inv := engine.Invocation{Tool: "sqlpackage"}
	p := t.Params
	if p.Kerberos != nil {
		return inv, errors.New("sqlpackage signs in here by a SQL Server login and its password, not by Kerberos")
	}
	cfg, err := config(p)
	if err != nil {
		return inv, err
	}
	switch {
	case strings.Contains(cfg.User, `\`):
		return inv, errors.New("sqlpackage signs in here by a SQL Server login and its password, not by a Windows login")
	case cfg.Database == "":
		return inv, errors.New("sqlpackage needs the database by name: name it in the connection")
	case strings.ContainsAny(cfg.Password, "\"\r\n"):
		return inv, errors.New("sqlpackage reads the password from a file of its own, where a double quote or a line break cannot be written: give the login a password without one")
	}
	server := "tcp:" + cfg.Host + "," + strconv.FormatUint(cmp.Or(cfg.Port, DefaultPort), 10)
	if cfg.Instance != "" && cfg.Port == 0 {
		server = "tcp:" + cfg.Host + `\` + cfg.Instance
	}
	certificateHost := ""
	if p.SSH != nil {
		if cfg.Instance != "" && cfg.Port == 0 {
			return inv, errors.New("a named instance is found by the SQL Server Browser, which is not reached through an SSH tunnel: name the instance's port")
		}
		host, port, err := net.SplitHostPort(t.Addr)
		if err != nil {
			return inv, fmt.Errorf("the tunnel's port %q: %w", t.Addr, err)
		}
		server = "tcp:" + host + "," + port
		certificateHost = cfg.Host
	}
	tlsArgs, err := tlsArgs(cfg, side, certificateHost)
	if err != nil {
		return inv, err
	}
	inv.Args = append(inv.Args,
		"/"+side+"ServerName:"+server,
		"/"+side+"DatabaseName:"+cfg.Database,
		"/"+side+"User:"+cfg.User,
	)
	inv.Args = append(inv.Args, tlsArgs...)
	inv.Files = map[string]string{"password.rsp": "/" + side + "Password:\"" + cfg.Password + "\"\n"}
	inv.Args = append(inv.Args, "@{password.rsp}")
	return inv, nil
}

// tlsArgs are the connection's encryption in sqlpackage's words. It checks a certificate against the system's
// store alone, so a CA file of the connection's own is refused.
func tlsArgs(cfg msdsn.Config, side, certificateHost string) ([]string, error) {
	encrypt := "Optional"
	switch cfg.Encryption {
	case msdsn.EncryptionRequired:
		encrypt = "Mandatory"
	case msdsn.EncryptionStrict:
		encrypt = "Strict"
	}
	args := []string{"/" + side + "EncryptConnection:" + encrypt}
	trust := cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify
	if cfg.Encryption != msdsn.EncryptionStrict {
		args = append(args, "/"+side+"TrustServerCertificate:"+strconv.FormatBool(trust))
	}
	if trust && cfg.Encryption != msdsn.EncryptionStrict {
		return args, nil
	}
	if cfg.TLSConfig != nil && cfg.TLSConfig.RootCAs != nil {
		return nil, errors.New("sqlpackage checks the server's certificate against the system's store alone, not a certificate the connection names: add its CA to the system's store and leave the certificate out")
	}
	if name := cfg.TLSConfig.ServerName; name != "" && name != cfg.Host {
		certificateHost = name
	}
	if certificateHost != "" {
		args = append(args, "/"+side+"HostNameInCertificate:"+certificateHost)
	}
	return args, nil
}
