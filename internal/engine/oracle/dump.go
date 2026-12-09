package oracle

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
	"github.com/MicahParks/dbselect/internal/tnsnames"
)

var _ engine.DumpRestorer = (*DB)(nil)

// dumpDirectory is the directory object Data Pump writes and reads its file in, on the server.
const dumpDirectory = "DATA_PUMP_DIR"

// dumpTraits are Data Pump's file, which stays in the server's DATA_PUMP_DIR, and the switch the dialog offers.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("datapump"), Label: proto.String("Data Pump, on the server"), Extension: proto.String(".dmp")}.Build(),
	},
	Switches: []*dbselectv1.DumpSwitch{
		dbselectv1.DumpSwitch_builder{
			Id:          proto.String("clean"),
			Label:       proto.String("Replace tables that exist"),
			Description: proto.String("A table the dump holds that exists already is dropped and made again from the dump; without it the table is left as it is."),
			Restore:     proto.Bool(true),
		}.Build(),
	},
	Schemas:    proto.Bool(true),
	Tables:     proto.Bool(true),
	ServerFile: proto.Bool(true),
}.Build()

func (*DB) ToolNames() []string {
	return []string{"expdp", "impdp"}
}

// SSHTunnel is the login the database is reached through, nil without one: a tool's run forwards a port over it.
func (d *DB) SSHTunnel() *sshtunnel.Tunnel {
	return d.tunnel
}

// fileName is what Data Pump takes as a file's name in its directory unquoted.
var fileName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// PlanDump runs expdp, which writes the dump in the server's DATA_PUMP_DIR: the login's own schema, chosen
// schemas, or chosen tables.
func (*DB) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	if err := checkNames(d); err != nil {
		return engine.Invocation{}, err
	}
	lines, env, err := dataPumpLines(t, d.GetPath(), ".log")
	if err != nil {
		return engine.Invocation{}, err
	}
	switch d.GetContent() {
	case dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY:
		lines = append(lines, "CONTENT=METADATA_ONLY")
	case dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY:
		lines = append(lines, "CONTENT=DATA_ONLY")
	}
	reuse := "NO"
	if d.GetOverwrite() {
		reuse = "YES"
	}
	lines = append(lines, "REUSE_DUMPFILES="+reuse)
	switch {
	case len(d.GetSchemas()) > 0 && len(d.GetTables()) > 0:
		return engine.Invocation{}, errors.New("Data Pump exports chosen schemas or chosen tables, not both at once")
	case len(d.GetSchemas()) > 0:
		names := make([]string, len(d.GetSchemas()))
		for i, s := range d.GetSchemas() {
			names[i] = "'" + quoteName(s) + "'"
		}
		lines = append(lines, "SCHEMAS="+strings.Join(names, ","))
	case len(d.GetTables()) > 0:
		names := make([]string, len(d.GetTables()))
		for i, t := range d.GetTables() {
			names[i] = "'" + quoteName(t.GetSchema()) + "." + quoteName(t.GetName()) + "'"
		}
		lines = append(lines, "TABLES="+strings.Join(names, ","))
	}
	return dataPump("expdp", lines, env, d.GetPath(), d.GetExtraArguments())
}

// PlanRestore runs impdp on a dump in the server's DATA_PUMP_DIR, into the schemas it was exported from unless
// the extra arguments remap them.
func (*DB) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	lines, env, err := dataPumpLines(t, r.GetPath(), ".import.log")
	if err != nil {
		return engine.Invocation{}, err
	}
	if engine.On(r.GetSwitches(), "clean") {
		lines = append(lines, "TABLE_EXISTS_ACTION=REPLACE")
	}
	return dataPump("impdp", lines, env, r.GetPath(), r.GetExtraArguments())
}

func dataPump(tool string, lines, env []string, file, extra string) (engine.Invocation, error) {
	args, err := engine.ExtraArguments([]string{"parfile={datapump.par}"}, extra)
	if err != nil {
		return engine.Invocation{}, err
	}
	return engine.Invocation{
		Tool:       tool,
		Args:       args,
		Env:        env,
		Files:      map[string]string{"datapump.par": strings.Join(lines, "\n") + "\n"},
		ServerFile: dumpDirectory + ":" + file,
	}, nil
}

// dataPumpLines are a parameter file's sign-in, directory, dump file, and log file, named as the dump with log in
// place of its extension, and the variables the tool finds a TNS alias by.
func dataPumpLines(t engine.ToolTarget, file, log string) ([]string, []string, error) {
	if !fileName.MatchString(file) || strings.Contains(file, "..") {
		return nil, nil, fmt.Errorf("Data Pump's file in %s is named by letters, digits, _, -, and . alone, not %q", dumpDirectory, file)
	}
	user, password, identifier, env, err := connectIdentifier(t)
	if err != nil {
		return nil, nil, err
	}
	if strings.ContainsAny(password, "'\"\r\n") || strings.ContainsAny(user, "'\"/@\r\n") {
		return nil, nil, errors.New("Data Pump reads the sign-in from its parameter file, where a quote or a line break in the login or its password cannot be written: give the login a password without one")
	}
	userID := user
	if password != "" {
		userID += `/"` + password + `"`
	}
	return []string{
		"USERID='" + userID + "@" + identifier + "'",
		"DIRECTORY=" + dumpDirectory,
		"DUMPFILE=" + file,
		"LOGFILE=" + strings.TrimSuffix(file, filepath.Ext(file)) + log,
	}, env, nil
}

// connectIdentifier is how Data Pump reaches the saved connection's database: its host, port, and service in Easy
// Connect, the forwarded port's through an SSH tunnel, or its TNS alias, found by TNS_ADMIN.
func connectIdentifier(t engine.ToolTarget) (string, string, string, []string, error) {
	p := t.Params
	var o engine.Oracle
	if p.Oracle != nil {
		o = *p.Oracle
	}
	switch {
	case p.Kerberos != nil:
		return "", "", "", nil, errors.New("Data Pump signs in here by a login and its password: its own Kerberos sign-in is set up in a sqlnet.ora of its own")
	case o.Wallet != "":
		return "", "", "", nil, errors.New("Data Pump reads a wallet by the sqlnet.ora of its own client, not the connection's: save a connection without the wallet, over TCP, to dump")
	}
	raw, host, port, err := config(p, "")
	if err != nil {
		return "", "", "", nil, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", nil, fmt.Errorf("%w: %w", errSettings, err)
	}
	query := u.Query()
	for key, values := range query {
		if strings.EqualFold(strings.TrimSpace(key), "SSL") && len(values) > 0 && strings.EqualFold(values[0], "true") {
			return "", "", "", nil, errors.New("Data Pump checks TCPS's certificates against a wallet of its own client: dump over a connection that does not use TLS")
		}
	}
	user := u.User.Username()
	password, _ := u.User.Password()
	service := strings.TrimPrefix(u.Path, "/")
	if o.TNSAlias != "" && p.SSH == nil {
		dir, err := tnsnames.Dir(o.TNSAdmin, o.Wallet)
		if err != nil {
			return "", "", "", nil, fmt.Errorf("%w: %w", errSettings, err)
		}
		return user, password, o.TNSAlias, []string{"TNS_ADMIN=" + dir}, nil
	}
	if descriptor := connStr(query); descriptor != "" {
		service = tnsnames.Parse("", descriptor).Service
	}
	addr := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if p.SSH != nil {
		addr = t.Addr
	}
	if service == "" {
		return "", "", "", nil, errors.New("Data Pump needs the database's service name: name it in the connection")
	}
	return user, password, "//" + addr + "/" + service, nil, nil
}

// quoteName is a name as Data Pump takes it exactly, in double quotes, inside the single quotes it is listed in.
func quoteName(name string) string {
	return `"` + name + `"`
}

// checkNames refuses a name the parameter file's quotes cannot hold.
func checkNames(d *dbselectv1.DumpDatabaseRequest) error {
	names := d.GetSchemas()
	for _, t := range d.GetTables() {
		names = append(names, t.GetSchema(), t.GetName())
	}
	for _, name := range names {
		if strings.ContainsAny(name, "'\"\r\n") {
			return fmt.Errorf("Data Pump's parameter file cannot name %q, which holds a quote or a line break: dump it from the SQL editor", name)
		}
	}
	return nil
}
