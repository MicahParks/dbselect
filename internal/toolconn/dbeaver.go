package toolconn

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	dbeaverJumps = 5
	// dbeaverInternal begins the names of what DBeaver keeps for itself among a connection's provider properties.
	dbeaverInternal = "@dbeaver-"
	dbeaverMaster   = "The DBeaver project is protected by a master password, so none of its passwords were read."
	dbeaverSealed   = "DBeaver's saved passwords could not be read, so none were."
)

var (
	errDBeaver       = errors.New("the file is not the data-sources.json DBeaver writes")
	errDBeaverLocked = errors.New("the DBeaver project is protected by a master password, so its connections cannot be read")
)

// dbeaverKey is the key every DBeaver without a master password encrypts its credentials file with: it is in
// DBeaver's own source, and keeps nothing from a program that runs as the customer.
var dbeaverKey = []byte{0xba, 0xbb, 0x4a, 0x9f, 0x77, 0x4a, 0xb8, 0x53, 0xc9, 0x6c, 0x2d, 0x65, 0x3d, 0xfe, 0x54, 0x4a}

// dbeaverDrivers are the drivers of DBeaver whose databases dbSelect connects to, by provider and driver. Several of
// its drivers for other databases use PostgreSQL's or MySQL's URL, so a driver it lists here alone is taken.
var dbeaverDrivers = map[string]string{
	"postgresql:postgres-jdbc":           "postgresql",
	"postgresql:postgresql":              "postgresql",
	"postgresql:postgres-timescale-jdbc": "postgresql",
	"postgresql:postgres-cockroach-jdbc": "cockroachdb",
	"generic:postgresql_generic":         "postgresql",
	"mysql:mysql3":                       "mysql",
	"mysql:mysql5":                       "mysql",
	"mysql:mysql8":                       "mysql",
	"generic:mysql3":                     "mysql",
	"mysql:mariadb":                      "mariadb",
	"sqlite:sqlite_jdbc":                 "sqlite",
	"generic:sqlite_jdbc":                "sqlite",
	"sqlserver:microsoft":                "sqlserver",
	"sqlserver:azure":                    "sqlserver",
	"sqlserver:jtds":                     "sqlserver",
	"mssql:mssql_jdbc_jtds":              "sqlserver",
	"mssql:mssql_jdbc_ms":                "sqlserver",
	"mssql:mssql_jdbc_ms_new":            "sqlserver",
	"mssql:mssql_jdbc_azure":             "sqlserver",
	"mssql:mssql_jdbc_legacy":            "sqlserver",
	"mssql:mssql_jtds_legacy":            "sqlserver",
	"oracle:oracle_thin":                 "oracle",
	"clickhouse:yandex_clickhouse":       "clickhouse",
	"clickhouse:com_clickhouse":          "clickhouse",
	"generic:yandex_clickhouse":          "clickhouse",
	"generic:trino_jdbc":                 "trino",
	"generic:opensearch":                 "opensearch",
	"jaybird:jaybird":                    "firebird",
	"generic:firebird_jaybird":           "firebird",
	"elasticsearch:elastic_search_jdbc":  "elasticsearch",
}

// dbeaverURLs are the engines taken by the URL alone, where DBeaver's paid editions name a driver its source does
// not: no other database's driver uses their URLs.
var dbeaverURLs = []string{"mongodb", "redis", "clickhouse", "trino", "elasticsearch", "opensearch"}

// dbeaverShown are provider properties of how DBeaver shows a database, which change nothing of the connection.
var dbeaverShown = []string{"show-all-databases-azure", "show-database-statistics", "read-keys-with-columns",
	"replace-legacy-timezone", "postgresql.dd.plain.string", "postgresql.dd.tag.string", "cache-meta-data"}

// object is a JSON object of a tool's, whose values are read as the kind asked for and are empty as any other.
type object map[string]any

func (o object) object(name string) object {
	inner, _ := o[name].(map[string]any)
	return inner
}

func (o object) text(name string) string { return strings.TrimSpace(scalar(o[name])) }

func (o object) options() options {
	out := make(options, 0, len(o))
	for name, value := range o {
		out = append(out, option{name: name, value: scalar(value)})
	}
	slices.SortFunc(out, func(a, b option) int { return strings.Compare(a.name, b.name) })
	return out
}

// dbeaverCredentials are the usernames and passwords of a project, by connection and then by what they are for.
type dbeaverCredentials map[string]map[string]map[string]string

func readDBeaver(f Files) (Result, error) {
	var out Result
	var settings object
	if len(f.Settings) > 0 && json.Unmarshal(f.Settings, &settings) != nil {
		settings = nil
	}
	if truth(settings.text("secureProject")) {
		return Result{}, errDBeaverLocked
	}
	var root object
	if json.Unmarshal(f.Main, &root) != nil {
		return Result{}, errDBeaver
	}
	var credentials dbeaverCredentials
	if f.Passwords && len(f.Credentials) > 0 {
		if truth(settings.text("useProjectPassword")) {
			out.PasswordNote = dbeaverMaster
		} else if plain, err := dbeaverDecrypt(f.Credentials); err != nil || json.Unmarshal(plain, &credentials) != nil {
			credentials, out.PasswordNote = nil, dbeaverSealed
		}
	}
	connections := root.object("connections")
	ids := make([]string, 0, len(connections))
	for id := range connections {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		left, right := connections.object(a), connections.object(b)
		return strings.Compare(left.text("folder")+"/"+left.text("name")+"/"+a, right.text("folder")+"/"+right.text("name")+"/"+b)
	})
	profiles := root.object("network-profiles")
	for _, id := range ids {
		out.Connections = append(out.Connections, dbeaverConnection(connections.object(id), profiles, id, credentials, f.Passwords))
	}
	return out, nil
}

// dbeaverDecrypt opens a credentials file: AES in CBC mode, the initialization vector before the text.
func dbeaverDecrypt(sealed []byte) ([]byte, error) {
	block, err := aes.NewCipher(dbeaverKey)
	if err != nil {
		return nil, err
	}
	if len(sealed) < 2*aes.BlockSize || len(sealed)%aes.BlockSize != 0 {
		return nil, errors.New("the credentials are cut short")
	}
	plain := make([]byte, len(sealed)-aes.BlockSize)
	cipher.NewCBCDecrypter(block, sealed[:aes.BlockSize]).CryptBlocks(plain, sealed[aes.BlockSize:])
	pad := int(plain[len(plain)-1])
	if pad == 0 || pad > aes.BlockSize {
		return nil, errors.New("the credentials are under another key")
	}
	return plain[:len(plain)-pad], nil
}

func dbeaverConnection(saved, profiles object, id string, credentials dbeaverCredentials, passwords bool) Connection {
	var c Connection
	cfg := saved.object("configuration")
	raw := cfg.text("url")
	c.Entry.Name = saved.text("name")
	c.Folder = saved.text("folder")
	provider, driver := strings.ToLower(saved.text("provider")), strings.ToLower(saved.text("driver"))
	c.Entry.Engine = dbeaverDrivers[provider+":"+driver]
	if byURL := subprotocols[subprotocol(raw)]; c.Entry.Engine == "" && slices.Contains(dbeaverURLs, byURL) {
		c.Entry.Engine = byURL
	}
	if c.Entry.Engine == "" {
		c.unsupported(dbeaverName(provider, driver))
		return c
	}
	c.Entry.Color = dbeaverColor(cfg.text("color"))
	c.Entry.ConfirmWrites = cfg.text("type") == "prod"
	c.Entry.ReadOnly = truth(saved.text("read-only"))

	o := cfg.object("properties").options()
	own := cfg.object("provider-properties")
	for _, at := range own.options() {
		if !strings.HasPrefix(at.name, dbeaverInternal) && !slices.Contains(dbeaverShown, at.name) {
			o = append(o, at)
		}
	}
	if role := own.text(dbeaverInternal + "chosen-role@"); role != "" {
		c.note("DBeaver takes the role %s once it is signed in. dbSelect keeps the login's own.", name(role))
	}
	if role, _ := o.take("oracle.logon-as"); role != "" && !strings.EqualFold(role, "Normal") {
		c.note("It signs in as %s. dbSelect signs in without a role, so name a login that needs none.", name(role))
	}
	login := credentials[id]["#connection"]
	c.Entry.Username = text(login["user"])
	if c.Entry.Username == "" {
		c.Entry.Username = text(cfg.text("user"))
	}
	if passwords {
		if c.Entry.Password = login["password"]; c.Entry.Password == "" {
			c.Entry.Password, _ = cfg["password"].(string)
		}
	}
	if c.Entry.Engine == "clickhouse" {
		c.Entry.Protocol = "http"
	}
	c.dbeaverTarget(cfg, own, raw, &o, passwords)
	c.dbeaverSignIn(cfg)

	handlers, tunnelLogin := object{}, credentials[id]["network/ssh_tunnel"]
	if wanted := cfg.text("config-profile"); wanted != "" {
		profile := profiles.object(wanted)
		if profile == nil {
			c.blocked("Its network profile, %s, is not in the file.", name(wanted))
		}
		for id, handler := range profile.object("handlers") {
			handlers[id] = handler
		}
		shown := profile.text("name")
		if shown == "" {
			shown = wanted
		}
		if own := credentials["profile:"+wanted]["network/ssh_tunnel/profile/"+shown]; own != nil && !truth(cfg.object("handlers").object("ssh_tunnel").text("enabled")) {
			tunnelLogin = own
		}
	}
	for id := range cfg.object("handlers") {
		if own := cfg.object("handlers").object(id); handlers[id] == nil || truth(own.text("enabled")) {
			handlers[id] = map[string]any(own)
		}
	}
	trusted, _ := o.take("sslTrustServerCertificate")
	level := c.encrypted(&o)
	c.signedIn(&o)
	for _, id := range sortedKeys(handlers) {
		handler := handlers.object(id)
		if !truth(handler.text("enabled")) {
			continue
		}
		switch {
		case id == "ssh_tunnel":
			c.dbeaverTunnel(handler, tunnelLogin, passwords)
		case strings.Contains(id, "ssl"):
			level = max(level, c.dbeaverTLS(handler.object("properties"), truth(trusted)))
		default:
			c.LeftOut = append(c.LeftOut, id)
		}
	}
	c.encrypt(level)
	if len(cfg.object("events")) > 0 {
		c.LeftOut = append(c.LeftOut, "events")
	}
	if bootstrap := cfg.object("bootstrap"); bootstrap["initQueries"] != nil {
		c.LeftOut = append(c.LeftOut, "initQueries")
	}
	c.leaveOut(o)
	return c
}

func sortedKeys(o object) []string {
	keys := make([]string, 0, len(o))
	for key := range o {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// dbeaverName is a database dbSelect has no engine for, as DBeaver's own id says it.
func dbeaverName(provider, driver string) string {
	name := driver
	if name == "" {
		name = provider
	}
	for _, word := range []string{"-jdbc", "_jdbc", "jdbc_", "postgres-"} {
		name = strings.ReplaceAll(name, word, "")
	}
	name = strings.Trim(strings.NewReplacer("_", " ", "-", " ").Replace(name), " ")
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

func dbeaverColor(rgb string) string {
	parts := strings.Split(rgb, ",")
	if len(parts) != 3 {
		return ""
	}
	color := "#"
	for _, part := range parts {
		n, err := strconv.ParseUint(strings.TrimSpace(part), 10, 8)
		if err != nil {
			return ""
		}
		color += fmt.Sprintf("%02x", n)
	}
	return color
}

// dbeaverTarget reads where a connection goes: its fields, or its URL where that is what it was made of.
func (c *Connection) dbeaverTarget(cfg, own object, raw string, o *options, passwords bool) {
	host, port, database := cfg.text("host"), cfg.text("port"), cfg.text("database")
	oracle := strings.ToUpper(own.text(dbeaverInternal + "connection-type@"))
	byURL := cfg.text("configurationType") == "URL" || oracle == "CUSTOM" || (host == "" && raw != "" && oracle != "TNS")
	switch {
	case c.Entry.Engine == "sqlite" && database != "":
		c.file(database)
	case byURL:
		c.fromURL(raw, o, passwords)
		return
	case c.Entry.Engine == "sqlserver":
		c.sqlserver(host, port)
		c.Entry.Database = text(database)
	case oracle == "TNS":
		c.oracleAlias(database, own.text(dbeaverInternal+"tns-path@"))
	case c.Entry.Engine == "oracle" && strings.EqualFold(own.text(dbeaverInternal+"sid-service@"), "SID"):
		c.address(host, port)
		c.oracleSID(database)
	default:
		c.address(host, port)
		c.Entry.Database = text(database)
	}
	c.login(o, passwords)
}

func (c *Connection) dbeaverSignIn(cfg object) {
	switch model := strings.ToLower(cfg.text("auth-model")); model {
	case "", "native", "oracle_native", "sqlserver_database", "sqlserver_custom":
	case "postgres_pgpass":
		c.note("DBeaver takes its password from your pgpass file. dbSelect asks for it.")
	case "shell_command":
		c.note("DBeaver gets its password from a command, which does not come with it.")
	case "sqlserver_windows":
		c.windows()
	case "sqlserver_ntlm":
		if domain := cfg.object("auth-properties").text("domain"); domain != "" && c.Entry.Username != "" {
			c.Entry.Username = text(domain) + `\` + c.Entry.Username
		}
	case "sqlserver_ad_password", "sqlserver_ad_integrated", "sqlserver_mfa", "sqlserver_msi":
		c.entra()
	default:
		if strings.Contains(model, "kerberos") && c.Entry.Engine != "" {
			c.Entry.Username, c.Entry.Password = "", ""
			c.Entry.Kerberos = &config.Kerberos{Credentials: config.KerberosTicketCache}
			return
		}
		c.blocked("It signs in by DBeaver's %s, which dbSelect does not do.", name(model))
	}
}

// dbeaverTLS reads a TLS handler. Each database's has settings of its own, and one it does not know is verified.
func (c *Connection) dbeaverTLS(p object, trusted bool) tls {
	read := []string{"sslmode", "ssl.verify.server", "ssl.require", "ssltrustservercertificate", "ssl.mode", "ssl.method", "ssl.public.key.retrieve"}
	for _, at := range p.options() {
		if at.value != "" && at.value != "false" && !slices.Contains(read, strings.ToLower(at.name)) && !secretName(at.name) {
			c.LeftOut = append(c.LeftOut, at.name)
		}
	}
	switch c.Entry.Engine {
	case "postgresql", "cockroachdb":
		if mode := p.text("sslMode"); mode != "" {
			if level, known := levelOf(mode); known {
				return level
			}
		}
	case "mysql", "mariadb":
		switch {
		case p.text("ssl.verify.server") == "" || truth(p.text("ssl.verify.server")):
			return tlsVerifyCA
		case c.Entry.Engine == "mariadb" || truth(p.text("ssl.require")):
			return tlsRequire
		}
		return tlsPrefer
	case "sqlserver":
		if trusted || truth(p.text("sslTrustServerCertificate")) {
			return tlsRequire
		}
	case "clickhouse":
		if strings.EqualFold(p.text("ssl.mode"), "none") {
			return tlsRequire
		}
	}
	return tlsVerify
}

func (c *Connection) dbeaverTunnel(handler object, login map[string]string, passwords bool) {
	p := handler.object("properties")
	t := tunnel{host: p.text("host"), port: p.text("port"), user: login["user"]}
	if t.user == "" {
		t.user = handler.text("user")
	}
	if passwords {
		if t.secret = login["password"]; t.secret == "" {
			t.secret, _ = handler["password"].(string)
		}
	}
	if t.user == "" {
		c.note("DBeaver's file does not say its SSH username, so dbSelect uses ssh_config's, or your own. Edit the connection to name another.")
	}
	switch strings.ToUpper(p.text("authType")) {
	case "PUBLIC_KEY":
		if t.key = p.text("keyPath"); t.key == "" {
			c.LeftOut = append(c.LeftOut, "keyValue")
			c.note("DBeaver keeps its SSH key itself. Save the key to a file, and name the file in dbSelect.")
		}
	case "AGENT":
	default:
		t.byPassword = true
	}
	for i := range dbeaverJumps {
		prefix := fmt.Sprintf("jumpServer%d.", i)
		if !truth(p.text(prefix + "enabled")) {
			continue
		}
		user := login[prefix+"user"]
		if user == "" {
			user = p.text(prefix + "name")
		}
		if !c.jump(&t, user, p.text(prefix+"host"), p.text(prefix+"port")) {
			return
		}
		if kind := strings.ToUpper(p.text(prefix + "authType")); kind != "AGENT" {
			c.note("The jump host %s signs in by its own key or password in DBeaver. dbSelect uses your SSH agent and ssh_config for it.", name(p.text(prefix+"host")))
		}
	}
	for _, setting := range []string{"localHost", "localPort", "remoteHost", "remotePort"} {
		if value := p.text(setting); value != "" && value != "0" {
			c.LeftOut = append(c.LeftOut, setting)
		}
	}
	if truth(p.text("bypassHostVerification")) {
		c.note("DBeaver does not verify its SSH server's key. dbSelect does, against known_hosts.")
	}
	c.through(t)
}

// jump adds a host on the way to the tunnel's, in the form ssh's ProxyJump takes.
func (c *Connection) jump(t *tunnel, user, host, port string) bool {
	host = strings.Trim(text(host), "[]")
	number, ok := portOf(port)
	if !plainHost(host) || !ok || (user != "" && !plainUser(user)) {
		c.blocked("A jump host on its SSH tunnel's way is not one dbSelect can read.")
		return false
	}
	at := host
	if strings.Contains(host, ":") {
		at = "[" + host + "]"
	}
	if user != "" {
		at = user + "@" + at
	}
	if number != 0 {
		at += ":" + strconv.FormatUint(uint64(number), 10)
	}
	t.jump = append(t.jump, at)
	return true
}

// hasURLPassword reports a password inside an entry's URL.
func hasURLPassword(raw string) bool {
	if raw == "" {
		return false
	}
	redacted, err := engine.RedactURL(raw)
	return err != nil || redacted != raw
}
