package toolconn

import (
	"errors"
	"strings"
)

var (
	errDataGrip      = errors.New("the file is not the dataSources.xml DataGrip writes")
	errDataGripLocal = errors.New("this is DataGrip's file of usernames alone: choose the dataSources.xml beside it")
)

// dataGripOthers are the databases whose data sources use the URL of one dbSelect connects to.
var dataGripOthers = map[string]string{"greenplum": "Greenplum", "redshift": "Amazon Redshift", "yugabyte": "YugabyteDB", "tidb": "TiDB", "singlestore": "SingleStore"}

func readDataGrip(f Files) (Result, error) {
	root, err := parseXML(f.Main)
	if err != nil {
		return Result{}, errDataGrip
	}
	local := map[string]*element{}
	if len(f.Local) > 0 {
		beside, err := parseXML(f.Local)
		if err != nil {
			return Result{}, errDataGrip
		}
		beside.each("data-source", func(e *element) { local[e.attrs["uuid"]] = e })
	}
	hosts := map[string]*element{}
	for _, data := range f.SSH {
		if saved, err := parseXML(data); err == nil {
			saved.each("sshConfig", func(e *element) { hosts[e.attrs["id"]] = e })
		}
	}
	var out Result
	urls := false
	root.each("data-source", func(e *element) {
		urls = urls || e.child("jdbc-url") != nil
		beside := local[e.attrs["uuid"]]
		if beside == nil {
			beside = &element{}
		}
		out.Connections = append(out.Connections, dataGripSource(e, beside, hosts, f))
	})
	if len(out.Connections) > 0 && !urls {
		return Result{}, errDataGripLocal
	}
	return out, nil
}

func dataGripSource(e, local *element, hosts map[string]*element, f Files) Connection {
	// Older versions, and a project's shared file, keep some of the local file's elements in the main one.
	value := func(name string) string {
		if v := local.value(name); v != "" {
			return v
		}
		return e.value(name)
	}
	section := func(name string) *element {
		if s := local.child(name); s != nil {
			return s
		}
		return e.child(name)
	}
	home := func(path string) string {
		path = strings.ReplaceAll(path, "$USER_HOME$", "~")
		if f.Project != "" {
			path = strings.ReplaceAll(path, "$PROJECT_DIR$", f.Project)
		}
		return path
	}
	var c Connection
	c.uuid = e.attrs["uuid"]
	c.Entry.Name = e.attrs["name"]
	if c.Folder = e.attrs["group"]; c.Folder == "" {
		c.Folder = e.attrs["group-name"]
	}
	raw := home(e.value("jdbc-url"))
	ref := strings.ToLower(e.value("driver-ref"))
	c.Entry.Engine = subprotocols[subprotocol(raw)]
	for word, database := range dataGripOthers {
		if strings.Contains(ref, word) {
			c.unsupported(database)
			return c
		}
	}
	switch {
	case raw == "":
		c.blocked("It has no connection URL.")
		return c
	case c.Entry.Engine == "":
		c.unsupported(dataGripName(ref, raw))
		return c
	case strings.Contains(ref, "cockroach") && c.Entry.Engine == "postgresql":
		c.Entry.Engine = "cockroachdb"
	case c.Entry.Engine == "clickhouse":
		c.Entry.Protocol = "http"
	}
	o := options{}
	if properties := e.child("driver-properties"); properties != nil {
		for _, p := range properties.children {
			if p.name == "property" && !strings.HasPrefix(p.attrs["name"], "com.intellij.") {
				o.set(p.attrs["name"], p.attrs["value"])
			}
		}
	}
	c.Entry.Username = text(value("user-name"))
	c.fromURL(raw, &o, f.Passwords)
	// Microsoft's driver encrypts and verifies unless its URL says otherwise; jTDS does not.
	if c.Entry.Engine == "sqlserver" && !strings.HasPrefix(subprotocol(raw), "jtds") {
		o.unless("encrypt", "true")
	}
	level := c.encrypted(&o)
	c.signedIn(&o)
	if ssl := section("ssl-config"); ssl != nil && truth(ssl.value("enabled")) {
		mode, known := levelOf(ssl.value("mode"))
		if !known {
			mode = tlsVerify
		}
		level = max(level, mode)
		for _, file := range []string{"ca-cert", "client-cert", "client-key"} {
			if ssl.value(file) != "" {
				c.LeftOut = append(c.LeftOut, file)
			}
		}
	}
	c.encrypt(level)
	switch how := strings.ToLower(value("auth-provider")); {
	case how == "", strings.Contains(how, "no-auth"), strings.Contains(how, "user-pass"), strings.Contains(how, "credentials"):
	case strings.Contains(how, "pgpass"):
		c.note("DataGrip takes its password from your pgpass file. dbSelect asks for it.")
	default:
		c.note("DataGrip signs in to it by its own %s. dbSelect asks for a password.", name(how))
	}
	if ssh := section("ssh-properties"); ssh != nil && (ssh.child("enabled") == nil || truth(ssh.value("enabled"))) {
		c.dataGripTunnel(ssh, hosts, home)
	}
	if init := value("init-script"); init != "" {
		c.LeftOut = append(c.LeftOut, "init-script")
	}
	c.leaveOut(o)
	return c
}

func (c *Connection) dataGripTunnel(ssh *element, hosts map[string]*element, home func(string) string) {
	if id := ssh.value("ssh-config-id"); id != "" {
		saved := hosts[id]
		if saved == nil {
			c.blocked("It goes through an SSH tunnel that DataGrip keeps in another file, sshConfigs.xml, which was not read.")
			return
		}
		t := tunnel{host: saved.attrs["host"], port: saved.attrs["port"], user: saved.attrs["username"]}
		switch strings.ToUpper(saved.attrs["authType"]) {
		case "PASSWORD":
			t.byPassword = true
		case "OPEN_SSH":
		default:
			t.key = home(saved.attrs["keyPath"])
		}
		c.through(t)
		return
	}
	first := func(names ...string) string {
		for _, name := range names {
			if v := ssh.value(name); v != "" {
				return v
			}
		}
		return ""
	}
	t := tunnel{host: first("proxy-host", "host"), port: first("proxy-port", "port"), user: first("user", "user-name")}
	if t.host == "" {
		return
	}
	if key := first("private-key-path", "key-file"); key != "" && !strings.EqualFold(first("auth-type"), "PASSWORD") {
		t.key = home(key)
	} else {
		t.byPassword = !strings.HasPrefix(strings.ToUpper(first("auth-type")), "OPEN")
	}
	c.through(t)
}

// dataGripName is a database dbSelect has no engine for, by its driver's id, else by its URL's.
func dataGripName(ref, raw string) string {
	known := map[string]string{
		"snowflake": "Snowflake", "db2": "Db2", "bigquery": "BigQuery", "cassandra": "Cassandra", "hive": "Hive", "vertica": "Vertica",
		"h2": "H2", "derby": "Derby", "hsqldb": "HSQLDB", "duckdb": "DuckDB", "exasol": "Exasol", "sybase": "Sybase",
		"databricks": "Databricks", "athena": "Amazon Athena", "couchbase": "Couchbase", "presto": "Presto", "spanner": "Spanner",
	}
	word, _, _ := strings.Cut(ref, ".")
	if word == "" || len(word) > 32 {
		word = subprotocol(raw)
	}
	for id, database := range known {
		if strings.HasPrefix(word, id) {
			return database
		}
	}
	if !plainHost(word) {
		return ""
	}
	return strings.ToUpper(word[:1]) + word[1:]
}
