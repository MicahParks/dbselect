package config

import (
	"strings"
	"unicode"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// The values of a connection's mcp key. Without the key an AI client is not offered the connection.
const (
	MCPReadOnly = "readOnly"
	// MCPApproveWrites reads as MCPReadOnly does, and puts each write to the person at the app's window.
	MCPApproveWrites = "approveWrites"
	MCPReadWrite     = "readWrite"
)

// The tools an import reads connections from, as a connection's importedFrom names them.
const (
	ImportAzureDataStudio = "azureDataStudio"
	ImportDataGrip        = "datagrip"
	ImportDBeaver         = "dbeaver"
	ImportTablePlus       = "tableplus"
)

// ImportTools are the values of a connection's importedFrom, in the order an import lists them.
var ImportTools = []string{ImportAzureDataStudio, ImportDataGrip, ImportDBeaver, ImportTablePlus}

// Connection is one saved connection. Password is plain text, so the Store writes the file for its owner alone;
// with PasswordStore the keyring keeps the secret, with PasswordCommand a command prints it, and the file holds
// none.
type Connection struct {
	Name string `json:"name"`
	// Engine is one of engine.Names. Empty means the URL's scheme decides, or PostgreSQL when there is no URL.
	Engine   string `json:"engine,omitempty"`
	URL      string `json:"url,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     uint32 `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	// PasswordStore is PasswordStoreKeyring, or empty for the file.
	PasswordStore string `json:"passwordStore,omitempty"`
	// PasswordCommand is the program and its arguments whose first line of standard output is the secret, run at
	// each open: the password, or the whole URL when the entry has one.
	PasswordCommand []string `json:"passwordCommand,omitempty"`
	TLSMode         string   `json:"tlsMode,omitempty"`
	// Protocol is one of the engine's protocols, on an engine with more than one; empty is its first.
	Protocol string `json:"protocol,omitempty"`
	// File is the path of a database that is a file, in place of a host.
	File     string `json:"file,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	// Files are data files, each opened as a table, on the engine "files".
	Files []DataFile `json:"files,omitempty"`
	// Pooler reaches the server through a connection pooler in transaction mode, on an engine that takes one.
	Pooler bool `json:"pooler,omitempty"`
	SSH    *SSH `json:"ssh,omitempty"`
	// Kerberos signs in with Kerberos in place of Username, on an engine that takes it.
	Kerberos *Kerberos `json:"kerberos,omitempty"`
	// Oracle is Oracle's TNS alias, in place of Host, Port, and Database, and its wallet.
	Oracle *Oracle `json:"oracle,omitempty"`
	// JWT signs in with the password as a JSON Web Token, on an engine that takes one.
	JWT bool `json:"jwt,omitempty"`
	// APIKey signs in with the password as an API key, on an engine that takes one.
	APIKey bool `json:"apiKey,omitempty"`
	// ClientCertificate is presented under TLS beside the sign-in, on an engine that takes one.
	ClientCertificate *ClientCertificate `json:"clientCertificate,omitempty"`
	// AWS is DynamoDB's region and profile; Host and Port are then an endpoint in place of the region's own.
	AWS *AWS `json:"aws,omitempty"`
	// MCP is MCPReadOnly, MCPApproveWrites, or MCPReadWrite.
	MCP string `json:"mcp,omitempty"`
	// MCPLogin is the login an AI client's calls sign in as, in place of the entry's own.
	MCPLogin *Login `json:"mcpLogin,omitempty"`
	// Color marks every window of the connection: "#rrggbb".
	Color string `json:"color,omitempty"`
	// Kind is a word for what the entry connects to, such as billing: a file in SavedFolder names it in place of the
	// entry's own name, and several entries may share one.
	Kind string `json:"kind,omitempty"`
	// ConfirmWrites asks before anything that may write runs on the connection from the app's window.
	ConfirmWrites bool `json:"confirmWrites,omitempty"`
	// ImportedFrom is the tool an import read the entry from, one of ImportTools, until its password is saved or
	// said to be none: the window asks at the first connect. Until then its username may be missing too.
	ImportedFrom string `json:"importedFrom,omitempty"`

	// aiLogin marks an entry ForAI made, whose own secret is its AI login's.
	aiLogin bool
}

// EngineOf is the engine the entry connects to. validate has made sure a named one is known.
func (c Connection) EngineOf() dbselectv1.Engine {
	if e, ok := engine.ByName(c.Engine); ok {
		return e
	}
	return engine.OfURL(c.URL, dbselectv1.Engine_ENGINE_UNSPECIFIED)
}

// Params is what opens the entry, under cfg's connect timeout and pool size. An entry whose secret is not in the
// file is Resolved first.
func (c Connection) Params(cfg Config) engine.Params {
	return engine.Params{
		Engine:            c.EngineOf(),
		URL:               c.URL,
		Host:              c.Host,
		Port:              c.Port,
		Database:          c.Database,
		Username:          c.Username,
		Password:          c.Password,
		TLSMode:           c.TLSMode,
		Protocol:          c.Protocol,
		File:              c.File,
		ReadOnly:          c.ReadOnly,
		Pooler:            c.Pooler,
		ConnectTimeout:    cfg.ConnectTimeout.Std(),
		PoolSize:          cfg.PoolSize,
		SSH:               c.SSH.Params(),
		Kerberos:          c.Kerberos.Params(),
		Oracle:            c.Oracle.Params(),
		JWT:               c.JWT,
		APIKey:            c.APIKey,
		ClientCertificate: c.ClientCertificate.Params(),
		AWS:               c.AWS.Params(),
		Files:             DataFilesProto(c.Files),
	}
}

// DataFile is a data file by its path, a leading ~ the home directory.
type DataFile struct {
	Path string `json:"path"`
	// CSV is how a CSV file is read; what it leaves out is detected.
	CSV *CSVLayout `json:"csv,omitempty"`
}

type CSVLayout struct {
	Delimiter *string `json:"delimiter,omitempty"`
	// Quote is empty for a file that quotes no field.
	Quote    *string `json:"quote,omitempty"`
	Header   *bool   `json:"header,omitempty"`
	Encoding *string `json:"encoding,omitempty"`
}

// DataFilesProto is the files as a connection opens them.
func DataFilesProto(files []DataFile) []*dbselectv1.DataFile {
	var out []*dbselectv1.DataFile
	for _, f := range files {
		file := dbselectv1.DataFile_builder{Path: new(f.Path)}
		if l := f.CSV; l != nil {
			file.Csv = dbselectv1.CsvLayout_builder{Delimiter: l.Delimiter, Quote: l.Quote, Header: l.Header, Encoding: l.Encoding}.Build()
		}
		out = append(out, file.Build())
	}
	return out
}

// DataFilesOf is the files of a request to save them.
func DataFilesOf(files []*dbselectv1.DataFile) []DataFile {
	var out []DataFile
	for _, f := range files {
		file := DataFile{Path: strings.TrimSpace(f.GetPath())}
		if l := f.GetCsv(); l != nil {
			layout := CSVLayout{}
			if l.HasDelimiter() {
				layout.Delimiter = new(l.GetDelimiter())
			}
			if l.HasQuote() {
				layout.Quote = new(l.GetQuote())
			}
			if l.HasHeader() {
				layout.Header = new(l.GetHeader())
			}
			if l.HasEncoding() {
				layout.Encoding = new(l.GetEncoding())
			}
			if layout != (CSVLayout{}) {
				file.CSV = &layout
			}
		}
		out = append(out, file)
	}
	return out
}

// KindRule says what a kind is, for a refusal to end with.
const KindRule = "a kind is a word such as billing, at most 40 letters, digits, spaces, hyphens, and underscores"

// ValidKind reports a kind as the config file and a saved file keep one. It has no place for a dot, a colon, a slash,
// or an at sign, so no host, URL, or login is one: a file with a kind is shared.
func ValidKind(kind string) bool {
	return kind != "" && utf8.RuneCountInString(kind) <= 40 && strings.TrimSpace(kind) == kind &&
		!strings.ContainsFunc(kind, func(r rune) bool {
			return r != ' ' && r != '-' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
		})
}

// ValidColor reports a connection's color as the file keeps one: "#rrggbb".
func ValidColor(color string) bool {
	if len(color) != 7 || color[0] != '#' {
		return false
	}
	return !strings.ContainsFunc(color[1:], func(c rune) bool {
		digit := '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
		return !digit
	})
}

func (c Config) Connection(name string) (Connection, bool) {
	for _, conn := range c.Connections {
		if conn.Name == name {
			return conn, true
		}
	}
	return Connection{}, false
}

// takesPassword reports a sign-in that a password proves: the database's, or a Kerberos principal's.
func (c Connection) takesPassword() bool {
	return c.Kerberos == nil || c.Kerberos.Credentials == KerberosPassword
}

// Login is a username and its password, kept as an entry's password is: in the file, in the keyring under
// secret.AILogin and the entry's name, or printed by a command.
type Login struct {
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	PasswordStore string `json:"passwordStore,omitempty"`
	// PasswordCommand is the program and its arguments whose first line of standard output is the password.
	PasswordCommand []string `json:"passwordCommand,omitempty"`
}

type SSH struct {
	Host string `json:"host"`
	Port uint32 `json:"port,omitempty"`
	User string `json:"user,omitempty"`
	// Jump is the hops before Host, first first, each [user@]host[:port] or a Host alias; empty takes Host's
	// ProxyJump or ProxyCommand.
	Jump []string `json:"jump,omitempty"`
	// KeyFile signs every hop in with that key alone, in place of the agent.
	KeyFile *KeyFile `json:"keyFile,omitempty"`
	// Password signs every hop in with a password alone, in place of the agent. At most one of KeyFile and Password.
	Password *SSHPassword `json:"password,omitempty"`
}

func (s *SSH) Params() *sshtunnel.Params {
	if s == nil {
		return nil
	}
	params := &sshtunnel.Params{Host: s.Host, Port: s.Port, User: s.User, Jump: s.Jump}
	if k := s.KeyFile; k != nil {
		params.Key = &sshtunnel.Key{Path: k.Path, Passphrase: k.Passphrase}
	}
	if p := s.Password; p != nil {
		params.Password = &sshtunnel.Password{Secret: p.Password}
	}
	return params
}

// KeyFile is a private key's path and its passphrase, kept as an entry's password is: in the file, in the keyring
// under secret.SSHPassphrase and the entry's name, or printed by a command.
type KeyFile struct {
	Path            string `json:"path"`
	Passphrase      string `json:"passphrase,omitempty"`
	PassphraseStore string `json:"passphraseStore,omitempty"`
	// PassphraseCommand is the program and its arguments whose first line of standard output is the passphrase.
	PassphraseCommand []string `json:"passphraseCommand,omitempty"`
}

// SSHPassword is the password every hop signs in with, kept as an entry's password is: in the file, in the keyring
// under secret.SSHPassword and the entry's name, or printed by a command.
type SSHPassword struct {
	Password      string `json:"password,omitempty"`
	PasswordStore string `json:"passwordStore,omitempty"`
	// PasswordCommand is the program and its arguments whose first line of standard output is the password.
	PasswordCommand []string `json:"passwordCommand,omitempty"`
}

// Kerberos is an entry's Kerberos sign-in. None of it is a secret: the password a principal signs in with is the
// entry's, kept as any other.
type Kerberos struct {
	// Credentials is KerberosTicketCache, KerberosPassword, or KerberosKeytab.
	Credentials string `json:"credentials"`
	// Principal is user or user@REALM; empty takes the ticket cache's.
	Principal string `json:"principal,omitempty"`
	Realm     string `json:"realm,omitempty"`
	// KDC is the realm's key distribution center, host or host:port, in place of a krb5.conf.
	KDC    string `json:"kdc,omitempty"`
	Keytab string `json:"keytab,omitempty"`
	// Config is a krb5.conf's path, KRB5_CONFIG's or /etc/krb5.conf where empty.
	Config string `json:"config,omitempty"`
	// ServicePrincipal is the server's principal in place of the one its engine derives from the host.
	ServicePrincipal string `json:"servicePrincipal,omitempty"`
}

// A Kerberos sign-in's credentials, as the config file names them.
const (
	KerberosTicketCache = "ticketCache"
	KerberosPassword    = "password"
	KerberosKeytab      = "keytab"
)

var kerberosCredentials = map[string]kerberos.Credentials{
	KerberosTicketCache: kerberos.TicketCache,
	KerberosPassword:    kerberos.Password,
	KerberosKeytab:      kerberos.Keytab,
}

func (k *Kerberos) Params() *kerberos.Params {
	if k == nil {
		return nil
	}
	return &kerberos.Params{
		Principal:        k.Principal,
		Realm:            k.Realm,
		KDC:              k.KDC,
		Credentials:      kerberosCredentials[k.Credentials],
		Keytab:           k.Keytab,
		Config:           k.Config,
		ServicePrincipal: k.ServicePrincipal,
	}
}

// Oracle is how Oracle's own clients find and trust a server. None of it is a secret: an auto-login wallet is a
// file the customer keeps.
type Oracle struct {
	// TNSAlias names an entry of the tnsnames.ora.
	TNSAlias string `json:"tnsAlias,omitempty"`
	// TNSAdmin is the tnsnames.ora's directory; empty is Wallet, else TNS_ADMIN.
	TNSAdmin string `json:"tnsAdmin,omitempty"`
	// Wallet is an auto-login wallet's directory, its cwallet.sso.
	Wallet string `json:"wallet,omitempty"`
}

func (o *Oracle) Params() *engine.Oracle {
	if o == nil {
		return nil
	}
	return &engine.Oracle{TNSAlias: o.TNSAlias, TNSAdmin: o.TNSAdmin, Wallet: o.Wallet}
}

// AWS is how a DynamoDB entry reaches its region and signs in: an access key whose ID is Username and whose secret
// is the password, else a profile. None of it is a secret. A session token is no part of it: it expires within
// hours, so Connect once alone takes one.
type AWS struct {
	// Region is empty to take the profile's.
	Region string `json:"region,omitempty"`
	// Profile names a profile of the shared config and credentials files, read where Username is empty; empty is
	// AWS_PROFILE's, else default.
	Profile string `json:"profile,omitempty"`
}

func (a *AWS) Params() *engine.AWS {
	if a == nil {
		return nil
	}
	return &engine.AWS{Region: a.Region, Profile: a.Profile}
}

// ClientCertificate is a certificate the client presents under TLS and its key, PEM files' paths. Neither is a
// secret: the key is a file the customer keeps.
type ClientCertificate struct {
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
}

func (c *ClientCertificate) Params() *engine.ClientCertificate {
	if c == nil {
		return nil
	}
	return &engine.ClientCertificate{Certificate: c.Certificate, Key: c.Key}
}
