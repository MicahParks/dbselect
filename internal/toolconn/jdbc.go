package toolconn

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// subprotocols are the JDBC drivers whose databases dbSelect connects to, by the word after jdbc:.
var subprotocols = map[string]string{
	"postgresql": "postgresql", "mysql": "mysql", "mariadb": "mariadb", "sqlserver": "sqlserver", "jtds": "sqlserver",
	"oracle": "oracle", "sqlite": "sqlite", "clickhouse": "clickhouse", "ch": "clickhouse", "trino": "trino",
	"firebirdsql": "firebird", "firebird": "firebird", "mongodb": "mongodb", "mongodb+srv": "mongodb", "redis": "redis",
	"rediss": "redis", "es": "elasticsearch", "elasticsearch": "elasticsearch", "opensearch": "opensearch",
}

// subprotocol is the word a JDBC URL names its driver by, or a plain URL its scheme.
func subprotocol(raw string) string {
	word, _, _ := strings.Cut(trimJDBC(raw), ":")
	return strings.ToLower(word)
}

func trimJDBC(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 5 && strings.EqualFold(raw[:5], "jdbc:") {
		return raw[5:]
	}
	return raw
}

// fromURL fills the entry, whose engine is set, from a JDBC URL, and adds the URL's options to o. A password is kept
// only where passwords asks for it. A URL that names nothing dbSelect can use blocks the connection, and no word of
// the URL is repeated: it may hold a secret.
func (c *Connection) fromURL(raw string, o *options, passwords bool) {
	body := trimJDBC(raw)
	_, rest, found := strings.Cut(body, ":")
	if !found {
		c.blocked("Its connection URL cannot be read.")
		return
	}
	switch c.Entry.Engine {
	case "sqlite":
		c.sqliteURL(rest, o)
	case "sqlserver":
		c.sqlserverURL(rest, o)
	case "oracle":
		c.oracleURL(rest, o, passwords)
	case "mongodb":
		c.mongoURL(body, o, passwords)
	default:
		c.authorityURL(body, rest, o, passwords)
	}
	c.login(o, passwords)
}

// login takes the username and password a connection's options carry.
func (c *Connection) login(o *options, passwords bool) {
	if user := o.first("user", "username", "userName"); user != "" && c.Entry.Username == "" {
		c.Entry.Username = text(user)
	}
	password := o.first("password", "pwd")
	if passwords && c.Entry.Password == "" {
		c.Entry.Password = password
	}
	*o = slicesWithoutSecrets(*o)
}

func slicesWithoutSecrets(o options) options {
	kept := o[:0]
	for _, at := range o {
		if !secretName(at.name) {
			kept = append(kept, at)
		}
	}
	return kept
}

func unescape(s string) string {
	if plain, err := url.PathUnescape(s); err == nil {
		return plain
	}
	return s
}

// query adds the options of a URL's query.
func (o *options) query(raw string) {
	for pair := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == '&' }) {
		name, value, _ := strings.Cut(pair, "=")
		o.set(unescape(name), unescape(strings.ReplaceAll(value, "+", "%20")))
	}
}

// server sets the entry's host and port from host[:port], an IPv6 address in brackets.
func (c *Connection) server(at string) {
	if strings.Contains(at, ",") {
		c.blocked("It names more than one server. dbSelect connects to one: add it by hand.")
		return
	}
	host, port := at, ""
	switch {
	case strings.HasPrefix(at, "["):
		inside, after, closed := strings.Cut(at[1:], "]")
		if !closed {
			c.blocked("Its server is not a host name or an address.")
			return
		}
		host, port = inside, strings.TrimPrefix(after, ":")
	case strings.Count(at, ":") == 1:
		host, port, _ = strings.Cut(at, ":")
	}
	c.address(host, port)
}

func (c *Connection) address(host, port string) {
	host = strings.Trim(text(host), "[]")
	number, ok := portOf(port)
	switch {
	case strings.HasPrefix(host, "/"):
		c.blocked("It reaches its server by a Unix socket, which dbSelect does not.")
	case host == "":
		c.blocked("It names no server.")
	case !plainHost(host):
		c.blocked("Its server is not a host name or an address.")
	case !ok:
		c.blocked("Its port is not a port.")
	default:
		c.Entry.Host, c.Entry.Port = host, number
	}
}

// authorityURL reads driver://[user[:password]@]host[:port][/database][?options], the shape most drivers take, and
// the few words some put before it.
func (c *Connection) authorityURL(body, rest string, o *options, passwords bool) {
	at := strings.LastIndex(rest, "://")
	var before, after string
	switch {
	case strings.HasPrefix(rest, "//") && at < 0:
		after = rest[2:]
	case at >= 0:
		// es://https://host, clickhouse:https://host, opensearch://https://host
		before, after = strings.Trim(rest[:at], ":/"), rest[at+3:]
	case strings.HasPrefix(rest, "/"):
		after = rest
	case c.Entry.Engine == "firebird":
		// The driver's old form: host[/port]:database.
		server, database, _ := strings.Cut(rest, ":")
		host, port, _ := strings.Cut(strings.TrimPrefix(server, "//"), "/")
		database, options, _ := strings.Cut(database, "?")
		o.query(options)
		c.address(host, port)
		c.Entry.Database = text(database)
		return
	default:
		after = "/" + rest
	}
	after, options, _ := strings.Cut(after, "?")
	o.query(options)
	authority, database, _ := strings.Cut(after, "/")
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		user, password, _ := strings.Cut(authority[:i], ":")
		c.Entry.Username, authority = text(unescape(user)), authority[i+1:]
		if passwords {
			c.Entry.Password = unescape(password)
		}
	}
	switch before = strings.ToLower(before); before {
	case "":
	case "https":
		o.take("ssl")
		o.set("ssl", "true")
	case "http":
	default:
		c.blocked("It balances over several servers, or tries each in turn. dbSelect connects to one: add it by hand.")
		return
	}
	if strings.HasPrefix(strings.ToLower(body), "rediss:") {
		o.set("ssl", "true")
	}
	if authority == "" {
		authority = "localhost"
	}
	c.server(authority)
	if c.Entry.Engine != "firebird" {
		database = strings.Trim(database, "/")
	}
	c.Entry.Database = text(unescape(database))
}

// sqlserverURL reads sqlserver://host[\instance][:port][;name=value…], and jTDS's own with /database.
func (c *Connection) sqlserverURL(rest string, o *options) {
	rest = strings.TrimPrefix(rest, "sqlserver:")
	if strings.HasPrefix(rest, "sybase:") {
		c.unsupported("Sybase")
		return
	}
	at, settings, _ := strings.Cut(strings.TrimPrefix(rest, "//"), ";")
	o.semicolons(settings)
	at, database, _ := strings.Cut(at, "/")
	if named := o.first("databaseName", "database"); database == "" {
		database = named
	}
	if host := o.first("serverName", "server"); at == "" {
		at = host
	}
	port := o.first("portNumber", "port")
	if named := o.first("instanceName", "instance"); named != "" && !strings.Contains(at, `\`) {
		host, number, _ := strings.Cut(at, ":")
		at = host + `\` + named + ":" + number
	}
	c.sqlserver(at, port)
	c.Entry.Database = text(database)
}

// sqlserver reads host[\instance] with its port after a colon or a comma, else port.
func (c *Connection) sqlserver(at, port string) {
	at = strings.TrimSpace(at)
	if rest, ok := strings.CutPrefix(strings.ToLower(at), "tcp:"); ok {
		at = at[len(at)-len(rest):]
	}
	if strings.HasPrefix(at, "(localdb)") || strings.HasPrefix(at, "np:") || strings.HasPrefix(at, "lpc:") || strings.HasPrefix(at, `\\`) {
		c.blocked("It reaches SQL Server by a named pipe or LocalDB, which dbSelect does not: it connects over TCP.")
		return
	}
	if host, number, ok := strings.Cut(at, ","); ok {
		at, port = host, number
	}
	host, instance, named := strings.Cut(at, `\`)
	if named {
		if name, number, ok := strings.Cut(instance, ":"); ok {
			instance = name
			if number != "" {
				port = number
			}
		}
	} else if name, number, ok := strings.Cut(host, ":"); ok && !strings.Contains(number, ":") {
		host, port = name, number
	}
	host = strings.TrimSpace(host)
	switch host {
	case ".", "(local)":
		host = "localhost"
	}
	if number, ok := portOf(port); named && ok && number == 0 {
		c.blocked("It names the instance %s and no port. Add it by hand with the instance's port.", name(instance))
		return
	}
	if named {
		c.note("It names the instance %s. dbSelect connects by the port alone.", name(instance))
	}
	c.address(host, port)
}

// semicolons adds the options of SQL Server's name=value;name={value} list.
func (o *options) semicolons(s string) {
	for s != "" {
		var name, value string
		name, s, _ = strings.Cut(s, "=")
		if strings.HasPrefix(s, "{") {
			value, s, _ = strings.Cut(s[1:], "}")
			_, s, _ = strings.Cut(s, ";")
		} else {
			value, s, _ = strings.Cut(s, ";")
		}
		if name = strings.Trim(name, "; "); name != "" {
			o.set(name, value)
		}
	}
}

func (c *Connection) sqliteURL(rest string, o *options) {
	path, query, _ := strings.Cut(rest, "?")
	o.query(query)
	c.file(path)
}

// file sets a database that is a file, by its whole path: a relative one is relative to the tool, not to dbSelect.
func (c *Connection) file(path string) {
	path = text(strings.TrimPrefix(path, "file:"))
	windows := len(path) > 2 && path[1] == ':' && (path[2] == '\\' || path[2] == '/')
	switch {
	case path == "" || strings.HasPrefix(path, ":"):
		c.blocked("Its database is in memory, not a file.")
	case strings.Contains(path, "$"):
		c.blocked("Its file is named by a variable of the tool's. Add it by hand with the file's whole path.")
	case !windows && !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "~/"):
		c.blocked("Its file, %s, is not a whole path. Add it by hand with the file's whole path.", name(path))
	default:
		c.Entry.File = path
	}
}

var (
	oracleAddress = regexp.MustCompile(`(?i)\(\s*HOST\s*=\s*([^()\s]+)\s*\)`)
	oraclePort    = regexp.MustCompile(`(?i)\(\s*PORT\s*=\s*([0-9]+)\s*\)`)
	oracleTCPS    = regexp.MustCompile(`(?i)\(\s*PROTOCOL\s*=\s*TCPS\s*\)`)
	oracleService = regexp.MustCompile(`(?i)\(\s*SERVICE_NAME\s*=\s*([^()\s]+)\s*\)`)
	oracleSID     = regexp.MustCompile(`(?i)\(\s*SID\s*=\s*([^()\s]+)\s*\)`)
)

func submatch(re *regexp.Regexp, s string) string {
	if found := re.FindStringSubmatch(s); found != nil {
		return found[1]
	}
	return ""
}

// oracleURL reads thin:[user[/password]]@ and then a descriptor, [//]host:port/service, host:port:SID, or a TNS alias.
func (c *Connection) oracleURL(rest string, o *options, passwords bool) {
	_, rest, _ = strings.Cut(rest, ":")
	login, target, found := strings.Cut(rest, "@")
	if !found {
		login, target = "", rest
	}
	if user, password, _ := strings.Cut(login, "/"); user != "" {
		c.Entry.Username = text(user)
		if passwords {
			c.Entry.Password = password
		}
	}
	target, query, _ := strings.Cut(target, "?")
	o.query(query)
	lower := strings.ToLower(target)
	switch {
	case strings.HasPrefix(target, "("):
		c.oracleDescriptor(target)
		return
	case strings.HasPrefix(lower, "ldap"):
		c.blocked("It finds its server in an LDAP directory, which dbSelect does not.")
		return
	case strings.HasPrefix(lower, "tcps://"):
		c.encrypt(tlsVerify)
		target = target[len("tcps://"):]
	case strings.HasPrefix(lower, "tcp://"):
		target = target[len("tcp://"):]
	}
	target = strings.TrimPrefix(target, "//")
	if !strings.ContainsAny(target, ":/") {
		c.oracleAlias(target, o.first("TNS_ADMIN"))
		return
	}
	server, service, slashed := strings.Cut(target, "/")
	if parts := strings.Split(server, ":"); !slashed && len(parts) == 3 {
		c.address(parts[0], parts[1])
		c.oracleSID(parts[2])
		return
	}
	service, _, _ = strings.Cut(service, ":")
	c.server(server)
	c.Entry.Database = text(service)
}

func (c *Connection) oracleAlias(alias, admin string) {
	if alias = text(alias); alias == "" {
		c.blocked("It names no server.")
		return
	}
	c.Entry.Oracle = &config.Oracle{TNSAlias: alias, TNSAdmin: text(admin)}
}

func (c *Connection) oracleSID(sid string) {
	c.Entry.Database = text(sid)
	c.note("It names its database by a SID. dbSelect asks for the service of the same name: if the server has none, enter the service's.")
}

// oracleDescriptor reads a connect descriptor that names one server.
func (c *Connection) oracleDescriptor(descriptor string) {
	if len(oracleAddress.FindAllString(descriptor, 2)) != 1 {
		c.blocked("Its connect descriptor does not name one server. Add it by hand, by a TNS alias.")
		return
	}
	c.address(submatch(oracleAddress, descriptor), submatch(oraclePort, descriptor))
	if oracleTCPS.MatchString(descriptor) {
		c.encrypt(tlsVerify)
	}
	if service := submatch(oracleService, descriptor); service != "" {
		c.Entry.Database = text(service)
	} else if sid := submatch(oracleSID, descriptor); sid != "" {
		c.oracleSID(sid)
	}
}

// mongoURL keeps the URL itself where the fields cannot say what it does: a DNS seed list, a replica set, a login
// kept in another database than admin.
func (c *Connection) mongoURL(raw string, o *options, passwords bool) {
	scheme, _, _ := strings.Cut(raw, ":")
	rest := strings.TrimPrefix(raw[len(scheme)+1:], "//")
	rest, query, _ := strings.Cut(rest, "?")
	authority, _, _ := strings.Cut(rest, "/")
	auth := options{}
	auth.query(query)
	source := auth.first("authSource")
	set := auth.first("replicaSet")
	if strings.EqualFold(scheme, "mongodb") && !strings.Contains(authority, ",") && set == "" && (source == "" || source == "admin") {
		if source == "" && strings.Contains(authority, "@") && strings.Contains(rest, "/") && !strings.HasSuffix(rest, "/") {
			c.note("Its login is kept in the database it opens. dbSelect signs in against admin.")
		}
		*o = append(*o, auth...)
		c.authorityURL(raw, "//"+rest, o, passwords)
		return
	}
	hosts := authority
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		hosts = authority[i+1:]
	}
	for host := range strings.SplitSeq(hosts, ",") {
		if at, _, _ := strings.Cut(host, ":"); !plainHost(at) {
			c.blocked("Its server is not a host name or an address.")
			return
		}
	}
	kept := strings.ToLower(scheme) + "://" + rest
	if query != "" {
		kept += "?" + query
	}
	if !passwords {
		redacted, err := engine.RedactURL(kept)
		if err != nil {
			c.blocked("Its connection URL cannot be read.")
			return
		}
		kept = redacted
	}
	c.Entry = config.Connection{Name: c.Entry.Name, URL: kept, Color: c.Entry.Color, ReadOnly: c.Entry.ReadOnly, ConfirmWrites: c.Entry.ConfirmWrites}
}
