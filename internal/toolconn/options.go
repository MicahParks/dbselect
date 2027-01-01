package toolconn

import (
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/config"
)

// option is one setting of a connection as its tool wrote it.
type option struct{ name, value string }

// options are a connection's settings. Each that is understood is taken, and what remains is what dbSelect leaves out.
type options []option

// set adds an option, over one of the same name.
func (o *options) set(name, value string) {
	o.take(name)
	*o = append(*o, option{name: name, value: value})
}

// unless sets an option that is missing or empty.
func (o *options) unless(name, value string) {
	if said, _ := o.take(name); said != "" {
		value = said
	}
	*o = append(*o, option{name: name, value: value})
}

// take removes the option called name, however it is cased, and returns its value.
func (o *options) take(name string) (string, bool) {
	value, found := "", false
	*o = slices.DeleteFunc(*o, func(at option) bool {
		if !strings.EqualFold(at.name, name) {
			return false
		}
		value, found = at.value, true
		return true
	})
	return strings.TrimSpace(value), found
}

func (o *options) first(names ...string) string {
	first := ""
	for _, name := range names {
		if value, _ := o.take(name); first == "" {
			first = value
		}
	}
	return first
}

// secrets are the options that hold one, by a word in their names: they are dropped, named or not.
var secrets = []string{"password", "passwd", "pwd", "secret", "token", "passphrase", "apikey", "api_key", "credential", "accesskey"}

func secretName(name string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(secrets, func(word string) bool { return strings.Contains(name, word) })
}

// quiet are options that change nothing a customer would miss: a driver's own name, a timeout dbSelect sets, a value
// every tool fills in.
var quiet = []string{"applicationname", "application_name", "appname", "connectiontype", "connectiontimeout", "connecttimeout",
	"logintimeout", "commandtimeout", "groupid", "databasedisplayname", "originaldatabase", "allowpublickeyretrieval", "profilename", "id"}

// leaveOut names each option not taken as one dbSelect does not take.
func (c *Connection) leaveOut(o options) {
	for _, at := range o {
		if !slices.Contains(quiet, strings.ToLower(at.name)) && strings.TrimSpace(at.value) != "" {
			c.LeftOut = append(c.LeftOut, at.name)
		}
	}
}

// tls is how strictly a tool encrypts a connection, each above the one before it.
type tls int

const (
	// tlsUnset is a tool that says nothing: dbSelect's own default for the database, which is no weaker than what the
	// tool's driver does unasked.
	tlsUnset tls = iota
	tlsOff
	tlsPrefer
	// tlsRequire is encrypted, its certificate not verified.
	tlsRequire
	// tlsVerifyCA is a certificate verified and its host name not.
	tlsVerifyCA
	tlsVerify
	// tlsStrict is SQL Server's TDS 8, TLS before anything else.
	tlsStrict
)

// tlsModes are each engine's names for the levels, from tlsOff up. An engine without a level has the next stricter
// one, never a weaker one.
var tlsModes = map[string][]string{
	"postgresql":    {"disable", "prefer", "require", "verify-ca", "verify-full", "verify-full"},
	"cockroachdb":   {"disable", "prefer", "require", "verify-ca", "verify-full", "verify-full"},
	"mysql":         {"disabled", "preferred", "required", "verify-identity", "verify-identity", "verify-identity"},
	"mariadb":       {"disabled", "preferred", "required", "verify-identity", "verify-identity", "verify-identity"},
	"sqlserver":     {"optional", "optional", "mandatory-unverified", "mandatory", "mandatory", "strict"},
	"oracle":        {"disable", "require", "require", "verify", "verify", "verify"},
	"clickhouse":    {"disable", "require", "require", "verify", "verify", "verify"},
	"mongodb":       {"disable", "require", "require", "verify", "verify", "verify"},
	"redis":         {"disable", "require", "require", "verify", "verify", "verify"},
	"elasticsearch": {"disable", "require", "require", "verify", "verify", "verify"},
	"opensearch":    {"disable", "require", "require", "verify", "verify", "verify"},
	"trino":         {"disable", "require", "require", "verify-ca", "verify", "verify"},
}

// encrypt sets the entry's TLS mode to the engine's own name for level.
func (c *Connection) encrypt(level tls) {
	modes := tlsModes[c.Entry.Engine]
	if level == tlsUnset || modes == nil {
		return
	}
	c.Entry.TLSMode = modes[level-1]
	switch {
	case level == tlsVerifyCA && !strings.HasSuffix(c.Entry.TLSMode, "-ca"):
		c.note("Its TLS verifies the certificate and not the server's name. dbSelect verifies both.")
	case level == tlsPrefer && c.Entry.TLSMode == "require":
		c.note("Its TLS is used only where the server offers it. dbSelect requires it.")
	}
}

// levelOf reads the word a driver or a tool uses for a TLS level: PostgreSQL's sslmode, MySQL's, and MariaDB's.
func levelOf(word string) (tls, bool) {
	switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(word)), "_", "-") {
	case "disable", "disabled":
		return tlsOff, true
	case "allow", "prefer", "preferred":
		return tlsPrefer, true
	case "require", "required", "trust":
		return tlsRequire, true
	case "verify-ca":
		return tlsVerifyCA, true
	case "verify-full", "verify-identity":
		return tlsVerify, true
	}
	return tlsUnset, false
}

// encrypted reads the TLS settings of engine's JDBC driver out of o, unset where it has none.
func (c *Connection) encrypted(o *options) tls {
	level := tlsUnset
	unknown := func(name string) {
		c.note("Its TLS setting, %s, is not one dbSelect knows. dbSelect verifies the server.", name)
		level = tlsVerify
	}
	yes := func(names ...string) (bool, bool) {
		value := o.first(names...)
		return truth(value), value != ""
	}
	switch c.Entry.Engine {
	case "postgresql", "cockroachdb":
		on, _ := yes("ssl")
		if mode := o.first("sslmode"); mode != "" {
			var known bool
			if level, known = levelOf(mode); !known {
				unknown("sslmode")
			}
		} else if on {
			level = tlsVerify
		}
	case "mysql", "mariadb":
		on, said := yes("useSSL", "ssl")
		required, _ := yes("requireSSL")
		verified, _ := yes("verifyServerCertificate")
		trusted, _ := yes("trustServerCertificate")
		mode := o.first("sslMode")
		var known bool
		switch {
		case mode != "":
			if level, known = levelOf(mode); !known {
				unknown("sslMode")
			}
		case on && verified:
			level = tlsVerifyCA
		case on && c.Entry.Engine == "mariadb" && !trusted:
			level = tlsVerify
		case on && (required || trusted):
			level = tlsRequire
		case on:
			level = tlsPrefer
		case said:
			level = tlsOff
		}
	case "sqlserver":
		word := strings.ToLower(o.first("encrypt", "ssl"))
		trusted, _ := yes("trustServerCertificate")
		switch word {
		case "":
			if trusted {
				level = tlsRequire
			}
		case "true", "yes", "mandatory", "authenticate":
			level = tlsVerify
			if trusted {
				level = tlsRequire
			}
		case "require":
			level = tlsRequire
		case "strict":
			level = tlsStrict
		case "false", "no", "optional", "off", "request":
			level = tlsOff
		default:
			unknown("encrypt")
		}
	case "clickhouse":
		on, said := yes("ssl")
		mode := strings.ToLower(o.first("sslmode"))
		switch {
		case on && mode == "none":
			level = tlsRequire
		case on:
			level = tlsVerify
		case said:
			level = tlsOff
		}
	case "trino":
		on, said := yes("SSL")
		how := strings.ToUpper(o.first("SSLVerification"))
		switch {
		case on && how == "NONE":
			level = tlsRequire
		case on && how == "CA":
			level = tlsVerifyCA
		case on:
			level = tlsVerify
		case said:
			level = tlsOff
		}
	case "mongodb":
		on, said := yes("tls", "ssl")
		loose, _ := yes("tlsInsecure", "tlsAllowInvalidCertificates")
		switch {
		case on && loose:
			level = tlsRequire
		case on:
			level = tlsVerify
		case said:
			level = tlsOff
		}
	case "redis":
		on, said := yes("ssl")
		verified := o.first("verifyServerCertificate")
		switch {
		case on && verified != "" && !truth(verified):
			level = tlsRequire
		case on:
			level = tlsVerify
		case said:
			level = tlsOff
		}
	case "elasticsearch", "opensearch":
		if on, said := yes("ssl", "useSSL"); on {
			level = tlsVerify
		} else if said {
			level = tlsOff
		}
	case "firebird":
		switch wire := strings.ToLower(o.first("wireCrypt")); wire {
		case "enabled", "required", "disabled":
			c.Entry.TLSMode = wire
		}
	}
	return level
}

// signedIn reads SQL Server's ways to sign in that are not a login, out of o.
func (c *Connection) signedIn(o *options) {
	if c.Entry.Engine != "sqlserver" {
		return
	}
	domain := o.first("domain")
	scheme := strings.ToLower(o.first("authenticationScheme"))
	switch how := o.first("authentication"); strings.ToLower(how) {
	case "", "notspecified", "sqlpassword":
	default:
		c.entra()
		return
	}
	if !truth(o.first("integratedSecurity")) {
		if domain != "" && c.Entry.Username != "" {
			c.Entry.Username = domain + `\` + c.Entry.Username
		}
		return
	}
	if scheme == "ntlm" {
		if domain != "" && c.Entry.Username != "" {
			c.Entry.Username = domain + `\` + c.Entry.Username
		}
		return
	}
	c.windows()
}

// windows signs in as the Windows account, which dbSelect does by a Kerberos ticket.
func (c *Connection) windows() {
	c.Entry.Username, c.Entry.Password = "", ""
	c.Entry.Kerberos = &config.Kerberos{Credentials: config.KerberosTicketCache}
	c.note("It signs in with your Windows account. dbSelect does that with a Kerberos ticket, which kinit gets.")
}

func (c *Connection) entra() {
	c.blocked("It signs in with Microsoft Entra, which dbSelect does not do.")
}
