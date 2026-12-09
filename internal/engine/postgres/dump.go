package postgres

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

var _ engine.DumpRestorer = (*PostgreSQL)(nil)

// dumpTraits are pg_dump's formats and the switches of pg_dump, pg_restore, and psql the dialog offers.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("custom"), Label: proto.String("Custom (pg_restore)"), Extension: proto.String(".dump")}.Build(),
		dbselectv1.DumpFormat_builder{Id: proto.String("plain"), Label: proto.String("Plain SQL (psql)"), Extension: proto.String(".sql")}.Build(),
	},
	Switches: []*dbselectv1.DumpSwitch{
		dumpSwitch("clean", "Drop objects first", "A plain SQL dump drops each object before it makes it again; a custom dump takes this at restore.", false, false),
		dumpSwitch("no_owner", "Leave out owners", "A plain SQL dump sets no object's owner, so the login that restores it owns everything; a custom dump takes this at restore.", false, false),
		dumpSwitch("no_privileges", "Leave out privileges", "No GRANT or REVOKE is dumped.", false, false),
		dumpSwitch("clean", "Drop objects first", "Each object the dump holds is dropped, where it exists, before it is made again: a custom dump's alone.", true, false),
		dumpSwitch("single_transaction", "All or nothing", "The restore runs in one transaction and stops at its first error, which leaves the database as it was; without it an error is reported and the restore goes on.", true, true),
		dumpSwitch("no_owner", "Leave out owners", "No object's owner is set, so the login that restores owns everything: a custom dump's alone.", true, false),
		dumpSwitch("no_privileges", "Leave out privileges", "No GRANT or REVOKE is restored: a custom dump's alone.", true, false),
	},
	Schemas: proto.Bool(true),
	Tables:  proto.Bool(true),
}.Build()

func dumpSwitch(id, label, description string, restore, on bool) *dbselectv1.DumpSwitch {
	return dbselectv1.DumpSwitch_builder{Id: &id, Label: &label, Description: &description, Restore: &restore, On: &on}.Build()
}

func (*PostgreSQL) ToolNames() []string {
	return []string{"pg_dump", "pg_restore", "psql"}
}

// SSHTunnel is the login the database is reached through, nil without one: a tool's run forwards a port over it.
func (p *PostgreSQL) SSHTunnel() *sshtunnel.Tunnel {
	return p.tunnel
}

// PlanDump runs pg_dump, its archive or its SQL on its standard output.
func (*PostgreSQL) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	inv, err := toolConnection(t, "pg_dump")
	if err != nil {
		return inv, err
	}
	plain := d.GetFormat() == "plain"
	inv.Args = append(inv.Args, "--verbose", "--format="+cmp.Or(d.GetFormat(), "custom"))
	switch d.GetContent() {
	case dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY:
		inv.Args = append(inv.Args, "--schema-only")
	case dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY:
		inv.Args = append(inv.Args, "--data-only")
	}
	on := d.GetSwitches()
	if plain && engine.On(on, "clean") {
		inv.Args = append(inv.Args, "--clean", "--if-exists")
	}
	if plain && engine.On(on, "no_owner") {
		inv.Args = append(inv.Args, "--no-owner")
	}
	if engine.On(on, "no_privileges") {
		inv.Args = append(inv.Args, "--no-privileges")
	}
	for _, schema := range d.GetSchemas() {
		inv.Args = append(inv.Args, "--schema="+pattern(schema))
	}
	for _, table := range d.GetTables() {
		inv.Args = append(inv.Args, "--table="+pattern(table.GetSchema())+"."+pattern(table.GetName()))
	}
	if inv.Args, err = engine.ExtraArguments(inv.Args, d.GetExtraArguments()); err != nil {
		return inv, err
	}
	inv.Stdout = true
	return inv, nil
}

// PlanRestore runs pg_restore on a custom dump, psql on a plain one, either read from its standard input: all or
// nothing, stopping at the first error, or going on past each.
func (*PostgreSQL) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	on := r.GetSwitches()
	if r.GetFormat() == "plain" {
		if i := slices.IndexFunc(on, func(id string) bool { return id != "single_transaction" }); i >= 0 {
			return engine.Invocation{}, fmt.Errorf("a plain SQL dump drops, owns, and grants as it was made: turn off %q to restore it", on[i])
		}
		inv, err := toolConnection(t, "psql")
		if err != nil {
			return inv, err
		}
		inv.Args = append(inv.Args, "--no-psqlrc")
		if engine.On(on, "single_transaction") {
			inv.Args = append(inv.Args, "--set=ON_ERROR_STOP=1", "--single-transaction")
		}
		if inv.Args, err = engine.ExtraArguments(inv.Args, r.GetExtraArguments()); err != nil {
			return inv, err
		}
		inv.Stdin = true
		return inv, nil
	}
	inv, err := toolConnection(t, "pg_restore")
	if err != nil {
		return inv, err
	}
	inv.Args = append(inv.Args, "--verbose")
	for _, s := range []struct{ id, arg string }{
		{"clean", "--clean"},
		{"single_transaction", "--single-transaction"},
		{"no_owner", "--no-owner"},
		{"no_privileges", "--no-privileges"},
	} {
		if engine.On(on, s.id) {
			inv.Args = append(inv.Args, s.arg)
		}
	}
	if engine.On(on, "clean") {
		inv.Args = append(inv.Args, "--if-exists")
	}
	if inv.Args, err = engine.ExtraArguments(inv.Args, r.GetExtraArguments()); err != nil {
		return inv, err
	}
	inv.Stdin = true
	return inv, nil
}

// toolConnection is how libpq's tools reach the saved connection's server: its host, port, user, and database as
// arguments, the password and the TLS settings in libpq's variables. Through an SSH tunnel the tool dials the
// forwarded port (PGHOSTADDR) and still names the server's host, which its certificate and Kerberos check.
func toolConnection(t engine.ToolTarget, tool string) (engine.Invocation, error) {
	p := t.Params
	inv := engine.Invocation{Tool: tool}
	if p.Pooler {
		return inv, fmt.Errorf("%s needs a session of its own, which a connection pooler in transaction mode does not keep: save a connection to the server itself, or to the pooler's session mode, and run it there", tool)
	}
	dsn, err := dsnOf(p)
	if err != nil {
		return inv, err
	}
	ssl, err := sslSettings(dsn)
	if err != nil {
		return inv, err
	}
	// The TLS settings are libpq's to read, files and all: the rest is parsed as pgx parses it.
	cfg, err := pgconn.ParseConfig(withoutTLS(dsn))
	if err != nil {
		return inv, fmt.Errorf("failed to parse connection parameters: %w", err)
	}
	if ssl["sslpassword"] != "" {
		return inv, fmt.Errorf("%s takes a client key's password only in its connection string, which every process on this machine could read: use a key without one", tool)
	}
	host, port := cfg.Host, strconv.Itoa(int(cfg.Port))
	if p.SSH != nil {
		if strings.HasPrefix(host, "/") {
			return inv, errors.New("a Unix socket is not reached through an SSH tunnel")
		}
		addr, local, err := net.SplitHostPort(t.Addr)
		if err != nil {
			return inv, fmt.Errorf("the tunnel's port %q: %w", t.Addr, err)
		}
		port = local
		inv.Env = append(inv.Env, "PGHOSTADDR="+addr)
	}
	user := cfg.User
	if p.Kerberos != nil {
		env, role, err := toolKerberos(*p.Kerberos, p.Username, host)
		if err != nil {
			return inv, err
		}
		inv.Env = append(inv.Env, env...)
		user = role
	} else if cfg.Password != "" {
		inv.Env = append(inv.Env, "PGPASSWORD="+cfg.Password)
	}
	inv.Args = append(inv.Args, "--no-password", "--host="+host, "--port="+port)
	if user != "" {
		inv.Args = append(inv.Args, "--username="+user)
	}
	if cfg.Database != "" {
		inv.Args = append(inv.Args, "--dbname="+dbname(cfg.Database))
	}
	for key, variable := range map[string]string{"sslmode": "PGSSLMODE", "sslrootcert": "PGSSLROOTCERT", "sslcert": "PGSSLCERT", "sslkey": "PGSSLKEY", "sslcrl": "PGSSLCRL", "sslsni": "PGSSLSNI"} {
		if v := ssl[key]; v != "" {
			inv.Env = append(inv.Env, variable+"="+v)
		}
	}
	// pgx checks verify-full against the system's CAs where no root certificate is named; libpq 16 and later do
	// so by sslrootcert=system, and a server that new takes no older tool.
	if ssl["sslmode"] == "verify-full" && ssl["sslrootcert"] == "" && engine.MajorVersion(t.ServerVersion) >= 16 {
		inv.Env = append(inv.Env, "PGSSLROOTCERT=system")
	}
	inv.Env = append(inv.Env, "PGAPPNAME=dbselect/"+tool)
	if p.ConnectTimeout > 0 {
		inv.Env = append(inv.Env, "PGCONNECT_TIMEOUT="+strconv.Itoa(max(2, int(p.ConnectTimeout.Seconds()))))
	}
	slices.Sort(inv.Env)
	return inv, nil
}

// toolKerberos carries a Kerberos sign-in to libpq: kinit's ticket cache and the krb5.conf the app reads, and the
// role, the principal's name without its realm where none is named. libpq signs in from a ticket cache alone.
func toolKerberos(k kerberos.Params, username, host string) ([]string, string, error) {
	switch {
	case k.Credentials != kerberos.TicketCache:
		return nil, "", errors.New("libpq's tools sign in to Kerberos from kinit's ticket cache alone: run kinit, and choose the ticket cache as the connection's credentials")
	case k.KDC != "":
		return nil, "", errors.New("libpq's tools read Kerberos's realms from a krb5.conf, not a KDC named in the connection: name the krb5.conf in its place")
	}
	var env []string
	if cache := os.Getenv("KRB5CCNAME"); cache != "" {
		env = append(env, "KRB5CCNAME="+cache)
	}
	if conf := cmp.Or(k.Config, os.Getenv("KRB5_CONFIG")); conf != "" {
		env = append(env, "KRB5_CONFIG="+conf)
	}
	if k.ServicePrincipal != "" {
		service, rest, _ := strings.Cut(k.ServicePrincipal, "/")
		spnHost, _, _ := strings.Cut(rest, "@")
		if service == "" || !strings.EqualFold(spnHost, host) {
			return nil, "", fmt.Errorf("libpq's tools name the server's principal <service>/%s: the connection's %s is not one", host, k.ServicePrincipal)
		}
		env = append(env, "PGKRBSRVNAME="+service)
	}
	if username != "" {
		return env, username, nil
	}
	initiator, err := kerberos.New(k, "")
	if err != nil {
		return nil, "", err
	}
	defer initiator.Close()
	role, _, _ := strings.Cut(initiator.Principal(), "@")
	return env, role, nil
}

// sslSettings are a connection string's ssl keys, from a URL's query or keyword/value text.
func sslSettings(dsn string) (map[string]string, error) {
	out := make(map[string]string)
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return nil, fmt.Errorf("failed to parse connection parameters: %w", err)
		}
		for key, values := range u.Query() {
			if strings.HasPrefix(key, "ssl") && len(values) > 0 {
				out[key] = values[0]
			}
		}
		return out, nil
	}
	pairs, err := keywords(dsn)
	if err != nil {
		return nil, err
	}
	for key, value := range pairs {
		if strings.HasPrefix(key, "ssl") {
			out[key] = value
		}
	}
	return out, nil
}

// withoutTLS is dsn with TLS turned off, so parsing it reads no certificate: a URL's ssl keys dropped, and
// keyword/value text's overridden by a later sslmode.
func withoutTLS(dsn string) string {
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		return dsn + " sslmode=disable"
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	query := u.Query()
	for key := range query {
		if strings.HasPrefix(key, "ssl") {
			query.Del(key)
		}
	}
	query.Set("sslmode", "disable")
	u.RawQuery = query.Encode()
	return u.String()
}

// keywords reads libpq's keyword/value text: key=value pairs apart by spaces, a value quoted in single quotes with
// a backslash escaping the next character.
func keywords(s string) (map[string]string, error) {
	out := make(map[string]string)
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return nil, fmt.Errorf("failed to parse connection parameters: %q has no =", s)
		}
		key := strings.TrimSpace(s[:eq])
		s = strings.TrimLeft(s[eq+1:], " \t")
		var value strings.Builder
		if strings.HasPrefix(s, "'") {
			i := 1
			for ; i < len(s) && s[i] != '\''; i++ {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				value.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, errors.New("failed to parse connection parameters: a quote is left open")
			}
			s = s[i+1:]
		} else {
			end := strings.IndexAny(s, " \t")
			if end < 0 {
				end = len(s)
			}
			value.WriteString(s[:end])
			s = s[end:]
		}
		out[key] = value.String()
	}
	return out, nil
}

// pattern quotes a name as pg_dump's patterns take one literally.
func pattern(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// dbname is a database's name as --dbname takes it: a name that would read as a connection string is one.
func dbname(name string) string {
	if !strings.Contains(name, "=") && !strings.HasPrefix(name, "postgres://") && !strings.HasPrefix(name, "postgresql://") {
		return name
	}
	return "dbname='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(name) + "'"
}
