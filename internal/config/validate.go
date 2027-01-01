package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/nativetool"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// minMCPToken holds a token written by hand to what a client cannot guess.
const minMCPToken = 32

// traits are every engine's, for a server's default port and the values its tlsMode takes.
var traits = drivers.All(nil)

func (c *Config) validate() error {
	if err := validateVersion(c.Version); err != nil {
		return err
	}
	if _, _, err := net.SplitHostPort(c.MCPListenAddr); err != nil {
		return fmt.Errorf("mcpListenAddr %q is not a host and a port, such as localhost:7432", c.MCPListenAddr)
	}
	if !IsLoopback(c.MCPListenAddr) {
		return fmt.Errorf("mcpListenAddr %q is not this machine's own: dbSelect serves localhost alone", c.MCPListenAddr)
	}
	if c.MCPToken != "" && len(c.MCPToken) < minMCPToken {
		return fmt.Errorf("mcpToken must be at least %d characters: regenerate it in dbSelect's settings, under AI clients", minMCPToken)
	}
	if err := validateTools(c.ToolPaths, c.MCPDumpFolder); err != nil {
		return err
	}
	if c.SavedFolder != "" && !filepath.IsAbs(c.SavedFolder) {
		return fmt.Errorf("savedFolder %q is not a full path", c.SavedFolder)
	}
	if c.PoolSize < 1 {
		return fmt.Errorf("poolSize must be at least 1, got %d", c.PoolSize)
	}
	if c.MaxPageSize < 1 {
		return fmt.Errorf("maxPageSize must be at least 1, got %d", c.MaxPageSize)
	}
	if c.DefaultPageSize < 1 || c.DefaultPageSize > c.MaxPageSize {
		return fmt.Errorf("defaultPageSize (%d) must be between 1 and maxPageSize (%d)", c.DefaultPageSize, c.MaxPageSize)
	}
	if c.MaxQueryRows < 1 {
		return fmt.Errorf("maxQueryRows must be at least 1, got %d", c.MaxQueryRows)
	}
	for _, d := range []struct {
		key   string
		value Duration
	}{
		{"sessionIdleTimeout", c.SessionIdleTimeout},
		{"sessionSweepInterval", c.SessionSweepInterval},
		{"connectTimeout", c.ConnectTimeout},
		{"queryTimeout", c.QueryTimeout},
		{"transactionIdleTimeout", c.TransactionIdleTimeout},
		{"shutdownTimeout", c.ShutdownTimeout},
	} {
		if d.value <= 0 {
			return fmt.Errorf("%s must be more than zero, got %s", d.key, d.value)
		}
	}
	if err := validateConnections(c.Connections); err != nil {
		return err
	}
	if err := c.License.validate(); err != nil {
		return err
	}
	if err := c.Reporting.validate(); err != nil {
		return err
	}
	if err := validateCharts(c.Charts, c.Connections); err != nil {
		return err
	}
	if err := validateDashboards(c.Dashboards, c.Connections, c.Charts); err != nil {
		return err
	}
	if err := validateSavedQueries(c.SavedQueries, c.Connections); err != nil {
		return err
	}
	if err := validateSnippets(c.Snippets, c.SnippetsOff); err != nil {
		return err
	}
	return validateDatabaseLists(c.DatabaseLists)
}

// validateTools checks that each tool path names a tool a dump or a restore runs by its full path, and that the MCP
// dump folder, where set, is a full path: a relative one would be the app's working directory's.
func validateTools(paths map[string]string, folder string) error {
	for _, name := range slices.Sorted(maps.Keys(paths)) {
		switch path := paths[name]; {
		case !nativetool.Known(name):
			return fmt.Errorf("toolPaths names %q, which is none of the tools dbSelect runs: %s", name, strings.Join(nativetool.Names(), ", "))
		case !filepath.IsAbs(path):
			return fmt.Errorf("toolPaths %s is %q, which is not a full path", name, path)
		}
	}
	if folder != "" && !filepath.IsAbs(folder) {
		return fmt.Errorf("mcpDumpFolder %q is not a full path", folder)
	}
	return nil
}

// validateConnections checks each entry and gives a server its engine's port where it names none.
func validateConnections(connections []Connection) error {
	seen := make(map[string]int, len(connections))
	for i := range connections {
		conn := &connections[i]
		if conn.Name == "" {
			return fmt.Errorf("connections[%d]: name is required", i)
		}
		if strings.ContainsFunc(conn.Name, unicode.IsControl) {
			return fmt.Errorf("connections[%d]: name %q cannot hold a control character", i, conn.Name)
		}
		if first, ok := seen[conn.Name]; ok {
			return fmt.Errorf("connections[%d]: name %q is already used by connections[%d]", i, conn.Name, first)
		}
		seen[conn.Name] = i
		if err := conn.validate(); err != nil {
			return fmt.Errorf("connection %q: %w", conn.Name, err)
		}
	}
	return nil
}

// Checked is the entry held to the file's rules for one connection, a server given its engine's port where it names
// none.
func (c Connection) Checked() (Connection, error) {
	one := []Connection{c}
	if err := validateConnections(one); err != nil {
		return Connection{}, Invalid(err)
	}
	return one[0], nil
}

func (c *Connection) validate() error {
	if names := engine.Names(); c.Engine != "" && !slices.Contains(names, c.Engine) {
		slices.Sort(names)
		return fmt.Errorf("engine %q is not one of %v", c.Engine, names)
	}
	switch {
	case c.MCP != "" && c.MCP != MCPReadOnly && c.MCP != MCPApproveWrites && c.MCP != MCPReadWrite:
		return fmt.Errorf("mcp %q is not one of [%s %s %s]", c.MCP, MCPReadOnly, MCPApproveWrites, MCPReadWrite)
	case (c.MCP == MCPApproveWrites || c.MCP == MCPReadWrite) && c.ReadOnly:
		return fmt.Errorf("mcp %q cannot be combined with readOnly: an AI client would write where no session may", c.MCP)
	}
	if c.Kind != "" && !ValidKind(c.Kind) {
		return fmt.Errorf("kind %q is not a kind: %s", c.Kind, KindRule)
	}
	if c.Color != "" && !ValidColor(c.Color) {
		return fmt.Errorf("color %q is not a color as #rrggbb, such as #d92d20", c.Color)
	}
	if c.PasswordStore != "" && c.PasswordStore != PasswordStoreKeyring {
		return fmt.Errorf("passwordStore %q is not %q", c.PasswordStore, PasswordStoreKeyring)
	}
	if len(c.PasswordCommand) == 0 {
		c.PasswordCommand = nil
	}
	c.dropEarlierSecret()
	if c.ImportedFrom != "" && !slices.Contains(ImportTools, c.ImportedFrom) {
		return fmt.Errorf("importedFrom %q is not one of %v", c.ImportedFrom, ImportTools)
	}
	if c.PasswordStore != "" || c.PasswordCommand != nil || c.inFile() {
		// A tunnel's password may still be missing: that too is asked for.
		if s, ok := c.sshSecret(); !ok || !s.password || s.value != "" || s.store != "" || s.command != nil {
			c.ImportedFrom = ""
		}
	}
	rules, _ := traits.TraitsOf(c.EngineOf())
	switch {
	case c.Pooler && !rules.Pooler:
		return fmt.Errorf("pooler does not apply to %s", cmp.Or(rules.Name, c.Engine))
	case c.Pooler && c.ReadOnly:
		return errors.New("readOnly cannot be combined with pooler: a pooler lends each transaction whichever of its server connections is free, and a read-only session is a setting of one")
	}
	if rules.File {
		return c.validateFile(rules)
	}
	if c.Files != nil {
		return errors.New(`files needs "engine": "files"`)
	}
	if err := c.validateSecret(); err != nil {
		return err
	}
	if c.MCPLogin != nil {
		if c.URL != "" {
			return errors.New("mcpLogin takes an entry of fields, not a url: give the connection its host and the rest")
		}
		if err := c.MCPLogin.validate(c.JWT || c.APIKey); err != nil {
			return fmt.Errorf("mcpLogin: %w", err)
		}
	}
	if err := c.validateOracle(); err != nil {
		return err
	}
	if err := c.validateAWS(); err != nil {
		return err
	}
	if err := c.validateSignIn(rules); err != nil {
		return err
	}
	alias := c.Oracle != nil && c.Oracle.TNSAlias != ""
	// DynamoDB's host is an endpoint, AWS's own where it is empty, and a profile signs in with no username.
	dynamo := c.EngineOf() == dbselectv1.Engine_ENGINE_DYNAMODB
	// Redis and Valkey sign in with no username as their default user, which requirepass sets alone.
	defaultUser := c.EngineOf() == dbselectv1.Engine_ENGINE_REDIS || c.EngineOf() == dbselectv1.Engine_ENGINE_VALKEY
	switch {
	case c.File != "":
		return errors.New(`file needs "engine": "sqlite" or "access"`)
	case c.URL != "" && c.Host != "":
		return errors.New("set either url or host, not both")
	case c.URL == "" && c.Host == "" && !alias && !dynamo:
		if c.EngineOf() == dbselectv1.Engine_ENGINE_ORACLE {
			return errors.New("either url, host, or oracle.tnsAlias is required")
		}
		return errors.New("either url or host is required")
	case c.URL != "" && c.Kerberos != nil:
		return errors.New("kerberos takes the fields, not a url")
	case c.URL != "" && c.Oracle != nil:
		return errors.New("oracle takes the fields, not a url: a URL names its descriptor as connStr and its wallet as WALLET")
	case c.URL != "":
		if name, set := firstSet(c.serverFields()[1:]); set {
			return fmt.Errorf("%s cannot be combined with url, put it in the url instead", name)
		}
	default:
		switch {
		case c.Database == "" && (c.EngineOf() == dbselectv1.Engine_ENGINE_POSTGRESQL || c.EngineOf() == dbselectv1.Engine_ENGINE_COCKROACHDB):
			return errors.New("database is required")
		case c.Kerberos != nil && !rules.Kerberos:
			return fmt.Errorf("kerberos does not apply to %s", cmp.Or(rules.Name, c.Engine))
		case c.Kerberos != nil && !rules.KerberosOver(c.Protocol) && rules.Protocol(c.Protocol) != nil:
			return fmt.Errorf("kerberos does not apply to %s's %s protocol: set protocol to one of %v", rules.Name, rules.Protocol(c.Protocol).GetName(), protocolNames(rules, true))
		case c.Kerberos != nil && c.Kerberos.ServicePrincipal != "" && rules.KerberosServicePrincipal == "":
			return fmt.Errorf("kerberos.servicePrincipal does not apply to %s, whose server names its own", cmp.Or(rules.Name, c.Engine))
		case c.Kerberos != nil && c.Username != "" && !rules.KerberosUsername:
			return errors.New("username does not apply to a Kerberos sign-in: the server maps the principal to its user")
		case c.Kerberos == nil && !c.JWT && c.ClientCertificate == nil && c.Username == "" && c.ImportedFrom == "" && !dynamo && !defaultUser && !rules.Anonymous:
			return errors.New("username is required")
		}
		if err := c.Kerberos.validate(); err != nil {
			return fmt.Errorf("kerberos: %w", err)
		}
		if !c.takesPassword() && (c.Password != "" || c.PasswordStore != "" || c.PasswordCommand != nil) {
			return errors.New("a Kerberos sign-in by " + c.Kerberos.Credentials + " takes no password")
		}
		if c.TLSMode != "" && !slices.Contains(rules.TLSModes, c.TLSMode) {
			return fmt.Errorf("tlsMode %q is not one of %v", c.TLSMode, rules.TLSModes)
		}
		if c.Protocol != "" && rules.Protocol(c.Protocol) == nil {
			return fmt.Errorf("protocol %q is not one of %v", c.Protocol, protocolNames(rules, false))
		}
		if c.Port == 0 && !alias && (!dynamo || c.Host != "") {
			c.Port = rules.Port(c.Protocol, c.TLSMode)
		}
	}

	return c.validateSSH()
}

// dropEarlierSecret takes out of the URL what an earlier version left in it beside the keyring or the command, not
// knowing it for a secret: the whole URL there has it too.
func (c *Connection) dropEarlierSecret() {
	if c.URL == "" || c.PasswordStore == "" && c.PasswordCommand == nil {
		return
	}
	if earlier, err := engine.RedactURLAsEarlier(c.URL); err != nil || earlier != c.URL {
		return
	}
	if redacted, err := engine.RedactURL(c.URL); err == nil {
		c.URL = redacted
	}
}

// validateSSH checks the SSH server an entry is reached through, or whose file it opens.
func (c *Connection) validateSSH() error {
	if c.SSH == nil {
		return nil
	}
	if c.SSH.Host == "" {
		return errors.New("ssh.host is required when ssh is set")
	}
	if slices.ContainsFunc(c.SSH.Jump, func(hop string) bool { return strings.TrimSpace(hop) == "" }) {
		return errors.New("ssh.jump holds an empty host: each element is one jump host")
	}
	if len(c.SSH.Jump) == 0 {
		c.SSH.Jump = nil
	}
	if c.SSH.KeyFile != nil && c.SSH.Password != nil {
		return errors.New("ssh.keyFile cannot be combined with ssh.password: the tunnel signs in one way")
	}
	if k := c.SSH.KeyFile; k != nil {
		if err := k.validate(); err != nil {
			return fmt.Errorf("ssh.keyFile: %w", err)
		}
	}
	if p := c.SSH.Password; p != nil {
		if len(p.PasswordCommand) == 0 {
			p.PasswordCommand = nil
		}
		if err := validatePlace("password", p.Password, p.PasswordStore, p.PasswordCommand); err != nil {
			return fmt.Errorf("ssh.password: %w", err)
		}
	}
	// Resolving now turns an unusable SSH host or route into a startup error. A key's availability is
	// deliberately not checked, since an agent or a key file may appear later. A ProxyCommand that does not take the
	// entry's names is refused at each connect instead: an entry an earlier version took must not keep the app, and
	// every other connection, from opening.
	if _, err := sshtunnel.Resolve(*c.SSH.Params()); err != nil && !errors.Is(err, sshtunnel.ErrProxyCommand) {
		return fmt.Errorf("ssh: %w", err)
	}
	return nil
}

func (k *Kerberos) validate() error {
	if k == nil {
		return nil
	}
	switch k.Credentials {
	case KerberosTicketCache:
	case KerberosPassword, KerberosKeytab:
		if k.Principal == "" {
			return fmt.Errorf("credentials %q need the principal", k.Credentials)
		}
	default:
		return fmt.Errorf("credentials %q is not one of [%s %s %s]", k.Credentials, KerberosTicketCache, KerberosPassword, KerberosKeytab)
	}
	switch {
	case k.Credentials == KerberosKeytab && k.Keytab == "":
		return errors.New("credentials \"keytab\" need the keytab's path")
	case k.Credentials != KerberosKeytab && k.Keytab != "":
		return errors.New("keytab applies to credentials \"keytab\" alone")
	case k.KDC != "" && k.Config != "":
		return errors.New("set either kdc or config, not both")
	}
	return nil
}

// validateAWS checks a DynamoDB entry's region and sign-in: an access key, its ID the username, or a profile; a
// host is an endpoint, without which a port and http do not apply. An empty aws is none.
func (c *Connection) validateAWS() error {
	if c.AWS != nil && *c.AWS == (AWS{}) {
		c.AWS = nil
	}
	if c.EngineOf() != dbselectv1.Engine_ENGINE_DYNAMODB {
		if c.AWS != nil {
			return fmt.Errorf("aws does not apply to %s", cmp.Or(c.Engine, "postgresql"))
		}
		return nil
	}
	switch {
	case c.URL != "" && c.AWS != nil:
		return errors.New("aws takes the fields, not a url: a dynamodb:// URL names its region and profile as ?region= and ?profile=")
	case c.URL != "":
		return nil
	case c.Database != "":
		return errors.New("database does not apply to DynamoDB: a connection opens a region, aws.region")
	case c.Username != "" && c.AWS != nil && c.AWS.Profile != "":
		return errors.New("sign in by an access key, its ID the username, or by aws.profile, not both")
	case c.Username == "" && (c.Password != "" || c.PasswordStore != "" || c.PasswordCommand != nil):
		return errors.New("the password is an access key's secret: give the key's ID as the username, or sign in by aws.profile")
	case c.Host == "" && c.Port != 0:
		return errors.New("port goes with host, an endpoint in place of the region's own")
	case c.Host == "" && c.TLSMode == "disable":
		return errors.New(`tlsMode "disable" goes with host, an endpoint such as DynamoDB Local's: AWS's own take https alone`)
	case c.Host == "" && c.SSH != nil:
		return errors.New("ssh goes with host, an endpoint such as DynamoDB Local's or a VPC endpoint's, never AWS's own")
	}
	return nil
}

// validateOracle checks an entry's TNS alias and wallet: Oracle's alone, an alias in place of the host's fields,
// and a wallet under TLS, whose certificates it holds. An empty one is none.
func (c *Connection) validateOracle() error {
	o := c.Oracle
	if o == nil {
		return nil
	}
	o.TNSAlias, o.TNSAdmin, o.Wallet = strings.TrimSpace(o.TNSAlias), strings.TrimSpace(o.TNSAdmin), strings.TrimSpace(o.Wallet)
	switch {
	case *o == Oracle{}:
		c.Oracle = nil
		return nil
	case c.EngineOf() != dbselectv1.Engine_ENGINE_ORACLE:
		rules, _ := traits.TraitsOf(c.EngineOf())
		return fmt.Errorf("oracle does not apply to %s", cmp.Or(rules.Name, c.Engine))
	case c.URL != "":
		return nil
	case o.TNSAlias != "" && (c.Host != "" || c.Port != 0 || c.Database != ""):
		return errors.New("oracle.tnsAlias names the server: leave host, port, and database out")
	case o.TNSAlias == "" && o.TNSAdmin != "":
		return errors.New("oracle.tnsAdmin applies to oracle.tnsAlias alone")
	case o.Wallet != "" && c.TLSMode != "require" && c.TLSMode != "verify":
		return errors.New(`oracle.wallet holds the certificates of TCPS: set tlsMode "verify" or "require"`)
	}
	return nil
}

// validateSignIn checks a JWT, an API key, and a client certificate: each on an engine that takes it, of the fields
// alone, a JWT in place of Kerberos, a token or a key kept as the password, and a certificate with its key. An empty
// certificate is none.
func (c *Connection) validateSignIn(rules engine.Traits) error {
	name := cmp.Or(rules.Name, c.Engine)
	if cert := c.ClientCertificate; cert != nil {
		cert.Certificate, cert.Key = strings.TrimSpace(cert.Certificate), strings.TrimSpace(cert.Key)
		switch {
		case *cert == ClientCertificate{}:
			c.ClientCertificate = nil
		case !rules.ClientCertificate:
			return fmt.Errorf("clientCertificate does not apply to %s", name)
		case c.URL != "":
			return errors.New("clientCertificate takes the fields, not a url: put the certificate in the url instead")
		case cert.Certificate == "" || cert.Key == "":
			return errors.New("clientCertificate needs both the certificate's path and its key's")
		}
	}
	if c.APIKey {
		switch {
		case !rules.APIKey:
			return fmt.Errorf("apiKey does not apply to %s", name)
		case c.URL != "":
			return errors.New("apiKey takes the fields, not a url: put the key in the url instead")
		case c.JWT:
			return errors.New("apiKey cannot be combined with jwt: a connection signs in one way")
		case c.Username != "":
			return errors.New("username does not apply to an API key, which names its own user")
		case c.Password == "" && c.PasswordStore == "" && c.PasswordCommand == nil:
			return errors.New("apiKey needs the key, which is the password")
		}
	}
	if !c.JWT {
		return nil
	}
	switch {
	case !rules.JWT:
		return fmt.Errorf("jwt does not apply to %s", name)
	case c.URL != "":
		return errors.New("jwt takes the fields, not a url: put the token in the url instead")
	case c.Kerberos != nil:
		return errors.New("jwt cannot be combined with kerberos: a connection signs in one way")
	case c.Password == "" && c.PasswordStore == "" && c.PasswordCommand == nil:
		return errors.New("jwt needs the token, which is the password")
	}
	return nil
}

// validateSecret checks that an entry names one place for its secret: the file, the keyring, or a command.
func (c *Connection) validateSecret() error {
	if err := validateCommand("password", c.PasswordStore, c.PasswordCommand); err != nil {
		return err
	}
	if c.PasswordStore == "" && c.PasswordCommand == nil || !c.inFile() {
		return nil
	}
	keeper, holds := keeperOf("password", c.PasswordCommand)
	if c.URL != "" {
		return fmt.Errorf("url cannot hold a password with %s: %s the whole URL", keeper, holds)
	}
	return fmt.Errorf("password cannot be combined with %s: %s the password", keeper, holds)
}

// validate checks an AI login: a username, optional where its password is a JWT or an API key, and one place for its
// password.
func (l *Login) validate(optionalUser bool) error {
	if len(l.PasswordCommand) == 0 {
		l.PasswordCommand = nil
	}
	if !optionalUser && l.Username == "" {
		return errors.New("username is required")
	}
	return validatePlace("password", l.Password, l.PasswordStore, l.PasswordCommand)
}

// validate checks an SSH key file: a path, and one place for its passphrase.
func (k *KeyFile) validate() error {
	if len(k.PassphraseCommand) == 0 {
		k.PassphraseCommand = nil
	}
	if k.Path == "" {
		return errors.New("path is required")
	}
	return validatePlace("passphrase", k.Passphrase, k.PassphraseStore, k.PassphraseCommand)
}

// validatePlace checks that a secret, a password or a passphrase as word names it, has one place: the file, the
// keyring, or a command.
func validatePlace(word, value, store string, command []string) error {
	if store != "" && store != PasswordStoreKeyring {
		return fmt.Errorf("%sStore %q is not %q", word, store, PasswordStoreKeyring)
	}
	if err := validateCommand(word, store, command); err != nil {
		return err
	}
	if value != "" && (store != "" || command != nil) {
		keeper, holds := keeperOf(word, command)
		return fmt.Errorf("%s cannot be combined with %s: %s the %s", word, keeper, holds, word)
	}
	return nil
}

// validateCommand checks the command that prints a secret: a program, with no store beside it.
func validateCommand(word, store string, command []string) error {
	switch {
	case command == nil:
		return nil
	case store != "":
		return fmt.Errorf("%sCommand cannot be combined with %sStore: the command is where the %s comes from", word, word, word)
	case command[0] == "":
		return fmt.Errorf("%sCommand names no program: its first element is the program to run", word)
	case slices.ContainsFunc(command, func(arg string) bool { return strings.ContainsRune(arg, 0) }):
		return fmt.Errorf("%sCommand cannot hold a NUL character", word)
	}
	return nil
}

// keeperOf is the key that keeps a secret out of the file, and what it does with it.
func keeperOf(word string, command []string) (string, string) {
	if command != nil {
		return word + "Command", "the command prints"
	}
	return word + "Store", "the keyring keeps"
}

// validateFile checks an entry for an engine that opens a file or data files: a path or a URL, the SSH server that
// holds it where it is not on this machine, and nothing of a database server's.
func (c *Connection) validateFile(rules engine.Traits) error {
	switch {
	case rules.Files && (c.URL != "" || c.File != ""):
		return errors.New("data files are named by files, not by a url or a file")
	case rules.Files && len(c.Files) == 0:
		return errors.New("files is required")
	case rules.Files && slices.ContainsFunc(c.Files, func(f DataFile) bool { return f.Path == "" }):
		return errors.New("each of files needs its path")
	case rules.Files && c.SSH != nil:
		return errors.New("ssh does not apply to data files")
	case rules.Files:
		// The files are the whole of it.
		for _, f := range c.Files {
			if err := f.validate(); err != nil {
				return err
			}
		}
	case c.Files != nil:
		return errors.New(`files needs "engine": "files"`)
	case c.URL != "" && c.File != "":
		return errors.New("set either url or file, not both")
	case c.URL == "" && c.File == "":
		return errors.New("either url or file is required")
	}
	fields, secret := c.serverFields(), rules.FilePassword || c.Certified()
	if secret {
		// The file is what the password is of, or a backup's private key.
		fields = slices.DeleteFunc(fields, func(f field) bool { return f.name == "password" })
		if err := c.validateSecret(); err != nil {
			return err
		}
	}
	switch {
	case c.Certified() && c.Password == "" && c.PasswordStore == "" && c.PasswordCommand == nil:
		return errors.New("the private key's password is missing: a backup's certificate does not open it without")
	case rules.FilePassword && c.URL != "":
		return fmt.Errorf("%s is opened by its file, not by a url", rules.Name)
	case rules.FilePassword && c.SSH != nil:
		return fmt.Errorf("ssh does not apply to %s: the file is opened on this machine", rules.Name)
	}
	if name, set := firstSet(append(fields,
		field{"passwordStore", c.PasswordStore != "" && !secret},
		field{"passwordCommand", c.PasswordCommand != nil && !secret},
		field{"kerberos", c.Kerberos != nil},
		field{"oracle", c.Oracle != nil},
		field{"jwt", c.JWT},
		field{"apiKey", c.APIKey},
		field{"clientCertificate", c.ClientCertificate != nil},
		field{"aws", c.AWS != nil},
		field{"mcpLogin", c.MCPLogin != nil},
	)); set {
		return fmt.Errorf("%s does not apply to a database that is a file", name)
	}
	return c.validateSSH()
}

type field struct {
	name string
	set  bool
}

// serverFields is what names a server, the host first.
func (c *Connection) serverFields() []field {
	return []field{
		{"host", c.Host != ""},
		{"port", c.Port != 0},
		{"database", c.Database != ""},
		{"username", c.Username != ""},
		{"password", c.Password != ""},
		{"tlsMode", c.TLSMode != ""},
		{"protocol", c.Protocol != ""},
	}
}

// protocolNames are the names of t's protocols, or of those Kerberos signs in over alone.
func protocolNames(t engine.Traits, kerberosOnly bool) []string {
	names := []string{}
	for _, p := range t.Protocols {
		if !kerberosOnly || p.GetKerberos() {
			names = append(names, p.GetName())
		}
	}
	return names
}

func firstSet(fields []field) (string, bool) {
	for _, f := range fields {
		if f.set {
			return f.name, true
		}
	}
	return "", false
}
