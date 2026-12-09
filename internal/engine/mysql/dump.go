package mysql

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

var _ engine.DumpRestorer = (*MySQL)(nil)

// dumpTraits are mysqldump's, and mariadb-dump's, one format and the switches the dialog offers.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("sql"), Label: proto.String("SQL"), Extension: proto.String(".sql")}.Build(),
	},
	Switches: []*dbselectv1.DumpSwitch{
		dumpSwitch("single_transaction", "One consistent snapshot", "InnoDB's tables are read in one transaction, with no table locked; without it each table is locked as it is read.", false, true),
		dumpSwitch("clean", "Drop each table first", "Each table is dropped, where it exists, before it is made again.", false, true),
		dumpSwitch("routines", "Procedures, functions, and events", "Stored programs and scheduled events are dumped beside the tables and their triggers.", false, false),
		dumpSwitch("force", "Go on past errors", "A statement the server refuses is reported and the restore goes on; without it the restore stops there. Each statement commits as it runs either way.", true, false),
	},
	Schemas: proto.Bool(true),
	Tables:  proto.Bool(true),
}.Build()

func dumpSwitch(id, label, description string, restore, on bool) *dbselectv1.DumpSwitch {
	return dbselectv1.DumpSwitch_builder{Id: &id, Label: &label, Description: &description, Restore: &restore, On: &on}.Build()
}

func (m *MySQL) ToolNames() []string {
	if m.mariaDB() {
		return []string{"mariadb-dump", "mariadb"}
	}
	return []string{"mysqldump", "mysql"}
}

// SSHTunnel is the login the database is reached through, nil without one: a tool's run forwards a port over it.
func (m *MySQL) SSHTunnel() *sshtunnel.Tunnel {
	return m.tunnel
}

func (m *MySQL) mariaDB() bool {
	return m.info.Engine == dbselectv1.Engine_ENGINE_MARIADB
}

// PlanDump runs mysqldump, or mariadb-dump on MariaDB, the SQL on its standard output: the connection's database,
// chosen schemas each with its CREATE DATABASE, or one schema's chosen tables.
func (m *MySQL) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	inv, database, err := m.toolConnection(t, m.ToolNames()[0])
	if err != nil {
		return inv, err
	}
	inv.Args = append(inv.Args, "--hex-blob", "--no-tablespaces")
	on := d.GetSwitches()
	if engine.On(on, "single_transaction") {
		inv.Args = append(inv.Args, "--single-transaction")
	}
	if !engine.On(on, "clean") {
		inv.Args = append(inv.Args, "--skip-add-drop-table")
	}
	if engine.On(on, "routines") {
		inv.Args = append(inv.Args, "--routines", "--events")
	}
	switch d.GetContent() {
	case dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY:
		inv.Args = append(inv.Args, "--no-data")
	case dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY:
		inv.Args = append(inv.Args, "--no-create-info", "--skip-triggers")
	}
	if inv.Args, err = engine.ExtraArguments(inv.Args, d.GetExtraArguments()); err != nil {
		return inv, err
	}
	names, err := dumped(database, d.GetSchemas(), d.GetTables())
	if err != nil {
		return inv, err
	}
	for _, name := range names {
		if strings.HasPrefix(name, "-") {
			return inv, fmt.Errorf("%s reads a name that starts with - as an option: dump %q from the SQL editor", inv.Tool, name)
		}
	}
	if len(d.GetSchemas()) > 0 {
		inv.Args = append(inv.Args, "--databases")
	}
	inv.Args = append(inv.Args, names...)
	inv.Stdout = true
	return inv, nil
}

// dumped are the names that end mysqldump's arguments: chosen schemas, else the schema and its chosen tables,
// else the connection's database.
func dumped(database string, schemas []string, tables []*dbselectv1.TableName) ([]string, error) {
	switch {
	case len(schemas) > 0 && len(tables) > 0:
		return nil, errors.New("mysqldump dumps chosen schemas, or chosen tables of one schema, not both at once")
	case len(schemas) > 0:
		return schemas, nil
	case len(tables) > 0:
		schema := tables[0].GetSchema()
		names := []string{schema}
		for _, t := range tables {
			if t.GetSchema() != schema {
				return nil, errors.New("mysqldump dumps the tables of one schema at a time")
			}
			names = append(names, t.GetName())
		}
		return names, nil
	case database == "":
		return nil, errors.New("the connection names no database: choose the schemas to dump")
	}
	return []string{database}, nil
}

// PlanRestore runs mysql, or mariadb on MariaDB, reading the SQL from its standard input into the connection's
// database, where a dump of chosen schemas does not name its own.
func (m *MySQL) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	inv, database, err := m.toolConnection(t, m.ToolNames()[1])
	if err != nil {
		return inv, err
	}
	if engine.On(r.GetSwitches(), "force") {
		inv.Args = append(inv.Args, "--force")
	}
	if inv.Args, err = engine.ExtraArguments(inv.Args, r.GetExtraArguments()); err != nil {
		return inv, err
	}
	if database != "" {
		inv.Args = append(inv.Args, "--database="+database)
	}
	inv.Stdin = true
	return inv, nil
}

// toolConnection is how the client programs reach the saved connection's server: an option file of the run's own
// holding the password, which must be the first argument, then TCP to its host and port, the user, and the TLS
// mode in the program's own words. It returns the connection's database.
func (m *MySQL) toolConnection(t engine.ToolTarget, tool string) (engine.Invocation, string, error) {
	inv := engine.Invocation{Tool: tool}
	cfg, err := config(t.Params)
	if err != nil {
		return inv, "", err
	}
	mode, err := tlsModeOf(t.Params)
	if err != nil {
		return inv, "", err
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return inv, "", err
	}
	if t.Params.SSH != nil {
		if mode == "verify-identity" {
			return inv, "", fmt.Errorf("%s checks the server's certificate against the host it dials, which through the SSH tunnel is this machine's own port: choose the TLS mode required", tool)
		}
		if host, port, err = net.SplitHostPort(t.Addr); err != nil {
			return inv, "", fmt.Errorf("the tunnel's port %q: %w", t.Addr, err)
		}
	}
	if cfg.Passwd != "" {
		inv.Files = map[string]string{"my.cnf": "[client]\npassword=" + optionValue(cfg.Passwd) + "\n"}
		inv.Args = append(inv.Args, "--defaults-extra-file={my.cnf}")
	}
	inv.Args = append(inv.Args, "--protocol=TCP", "--host="+host, "--port="+port, "--default-character-set=utf8mb4")
	if cfg.User != "" {
		inv.Args = append(inv.Args, "--user="+cfg.User)
	}
	inv.Args = append(inv.Args, m.tlsArgs(mode)...)
	return inv, cfg.DBName, nil
}

// tlsArgs are a TLS mode in the client's words: MySQL's --ssl-mode, MariaDB's --ssl and --ssl-verify-server-cert.
func (m *MySQL) tlsArgs(mode string) []string {
	if !m.mariaDB() {
		if mode == "" {
			mode = "preferred"
		}
		return []string{"--ssl-mode=" + strings.ToUpper(strings.ReplaceAll(mode, "-", "_"))}
	}
	switch mode {
	case "disabled":
		return []string{"--skip-ssl"}
	case "required":
		return []string{"--ssl", "--skip-ssl-verify-server-cert"}
	case "verify-identity":
		return []string{"--ssl", "--ssl-verify-server-cert"}
	}
	return []string{"--skip-ssl-verify-server-cert"}
}

// tlsModeOf is the connection's TLS mode: the fields', or a URL's tls parameter.
func tlsModeOf(p engine.Params) (string, error) {
	if p.URL == "" {
		return p.TLSMode, nil
	}
	u, err := url.Parse(p.URL)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errSettings, err)
	}
	return u.Query().Get("tls"), nil
}

// optionValue quotes a value as an option file reads one back.
func optionValue(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(v) + `"`
}
