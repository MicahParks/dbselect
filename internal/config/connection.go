package config

import (
	"fmt"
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
	// JSON, Workbook, and DBF are how a JSON file, an Excel workbook, and a dBASE file are.
	JSON     *JSONLayout     `json:"json,omitempty"`
	Workbook *WorkbookLayout `json:"workbook,omitempty"`
	DBF      *DBFLayout      `json:"dbf,omitempty"`
	// Backup is how a SQL Server backup is read. Its certificate's password is the entry's.
	Backup *BackupLayout `json:"backup,omitempty"`
	// Added are tables read out of the file beside its own: a workbook's range, or an array inside a JSON file.
	Added []AddedTable `json:"added,omitempty"`
}

// BackupLayout is the backup set read, zero the latest, and the files an encrypted backup is opened with.
type BackupLayout struct {
	Set         uint32 `json:"set,omitempty"`
	Certificate string `json:"certificate,omitempty"`
	PrivateKey  string `json:"privateKey,omitempty"`
}

// AddedTable is read by Sheet or by JSON, whichever its file is.
type AddedTable struct {
	Name  string       `json:"name"`
	Sheet *SheetLayout `json:"sheet,omitempty"`
	JSON  *JSONLayout  `json:"json,omitempty"`
}

type JSONLayout struct {
	// Rows is "array", "lines", "values", "inside", or "object", and Path the array's under "inside".
	Rows   string  `json:"rows,omitempty"`
	Path   *string `json:"path,omitempty"`
	Levels *uint32 `json:"levels,omitempty"`
}

type WorkbookLayout struct {
	Sheets []SheetLayout `json:"sheets"`
}

type SheetLayout struct {
	Name string `json:"name"`
	// Range is the cells read, "B3:H1204", or a name the workbook gives some.
	Range string `json:"range,omitempty"`
	// HeaderRow is the sheet's row that names the columns, zero for none, and HeaderRows how many from it on do.
	HeaderRow  *uint32 `json:"headerRow,omitempty"`
	HeaderRows *uint32 `json:"headerRows,omitempty"`
	FillMerged bool    `json:"fillMerged,omitempty"`
	// Shown puts each value as Excel shows it beside the one stored.
	Shown bool `json:"shown,omitempty"`
}

type DBFLayout struct {
	Encoding string `json:"encoding,omitempty"`
	// Deleted is "leave-out", "show", or "only".
	Deleted string `json:"deleted,omitempty"`
}

var (
	jsonRows = map[string]dbselectv1.JsonRows{
		"array": dbselectv1.JsonRows_JSON_ROWS_ARRAY, "lines": dbselectv1.JsonRows_JSON_ROWS_LINES, "values": dbselectv1.JsonRows_JSON_ROWS_VALUES,
		"inside": dbselectv1.JsonRows_JSON_ROWS_INSIDE, "object": dbselectv1.JsonRows_JSON_ROWS_OBJECT,
	}
	dbfDeleted = map[string]dbselectv1.DbfDeleted{
		"leave-out": dbselectv1.DbfDeleted_DBF_DELETED_LEAVE_OUT, "show": dbselectv1.DbfDeleted_DBF_DELETED_SHOW, "only": dbselectv1.DbfDeleted_DBF_DELETED_ONLY,
	}
)

// wordOf is what the config file calls a value.
func wordOf[V comparable](words map[string]V, value V) string {
	for word, v := range words {
		if v == value {
			return word
		}
	}
	return ""
}

func set[V any](v V, has bool) *V {
	if !has {
		return nil
	}
	return &v
}

func (f DataFile) validate() error {
	kinds := 0
	for _, has := range []bool{f.CSV != nil, f.JSON != nil, f.Workbook != nil, f.DBF != nil, f.Backup != nil} {
		if has {
			kinds++
		}
	}
	if kinds > 1 {
		return fmt.Errorf("%s is read one way, as csv, json, workbook, dbf, or backup", f.Path)
	}
	if f.Backup != nil && (f.Backup.Certificate == "") != (f.Backup.PrivateKey == "") {
		return fmt.Errorf("backup of %s needs both its certificate's path and its privateKey's", f.Path)
	}
	layouts, names := []*JSONLayout{f.JSON}, map[string]bool{}
	for _, a := range f.Added {
		name := strings.ToLower(strings.TrimSpace(a.Name))
		if name == "" || names[name] {
			return fmt.Errorf("each table added to %s has a name, and no other's", f.Path)
		}
		names[name] = true
		if (a.Sheet == nil) == (a.JSON == nil) {
			return fmt.Errorf("the table %s added to %s is read by sheet or by json", a.Name, f.Path)
		}
		layouts = append(layouts, a.JSON)
	}
	for _, l := range layouts {
		if l != nil && l.Rows != "" && jsonRows[l.Rows] == 0 {
			return fmt.Errorf("json.rows of %s is array, lines, values, inside, or object", f.Path)
		}
	}
	if f.DBF != nil && f.DBF.Deleted != "" && dbfDeleted[f.DBF.Deleted] == 0 {
		return fmt.Errorf("dbf.deleted of %s is leave-out, show, or only", f.Path)
	}
	return nil
}

type CSVLayout struct {
	Delimiter *string `json:"delimiter,omitempty"`
	// Quote is empty for a file that quotes no field.
	Quote    *string `json:"quote,omitempty"`
	Header   *bool   `json:"header,omitempty"`
	Encoding *string `json:"encoding,omitempty"`
}

func (l JSONLayout) proto() *dbselectv1.JsonLayout {
	out := dbselectv1.JsonLayout_builder{Path: l.Path, Levels: l.Levels}
	if rows := jsonRows[l.Rows]; rows != 0 {
		out.Rows = &rows
	}
	return out.Build()
}

func jsonLayoutOf(l *dbselectv1.JsonLayout) JSONLayout {
	return JSONLayout{Rows: wordOf(jsonRows, l.GetRows()), Path: set(l.GetPath(), l.GetPath() != ""), Levels: set(l.GetLevels(), l.HasLevels())}
}

func (l SheetLayout) proto() *dbselectv1.SheetLayout {
	return dbselectv1.SheetLayout_builder{
		Name: new(l.Name), Range: set(l.Range, l.Range != ""), HeaderRow: l.HeaderRow, HeaderRows: l.HeaderRows,
		FillMerged: set(true, l.FillMerged), Shown: set(true, l.Shown),
	}.Build()
}

func sheetLayoutOf(l *dbselectv1.SheetLayout) SheetLayout {
	return SheetLayout{
		Name: l.GetName(), Range: l.GetRange(), HeaderRow: set(l.GetHeaderRow(), l.HasHeaderRow()), HeaderRows: set(l.GetHeaderRows(), l.HasHeaderRows()),
		FillMerged: l.GetFillMerged(), Shown: l.GetShown(),
	}
}

// DataFilesProto is the files as a connection opens them.
func DataFilesProto(files []DataFile) []*dbselectv1.DataFile {
	var out []*dbselectv1.DataFile
	for _, f := range files {
		file := dbselectv1.DataFile_builder{Path: new(f.Path)}
		if l := f.CSV; l != nil {
			file.Csv = dbselectv1.CsvLayout_builder{Delimiter: l.Delimiter, Quote: l.Quote, Header: l.Header, Encoding: l.Encoding}.Build()
		}
		if l := f.JSON; l != nil {
			file.Json = l.proto()
		}
		if l := f.Workbook; l != nil {
			layout := dbselectv1.WorkbookLayout_builder{}
			for _, s := range l.Sheets {
				layout.Sheets = append(layout.Sheets, s.proto())
			}
			file.Workbook = layout.Build()
		}
		if l := f.DBF; l != nil {
			layout := dbselectv1.DbfLayout_builder{Encoding: set(l.Encoding, l.Encoding != "")}
			if deleted := dbfDeleted[l.Deleted]; deleted != 0 {
				layout.Deleted = &deleted
			}
			file.Dbf = layout.Build()
		}
		if l := f.Backup; l != nil {
			file.Backup = dbselectv1.BackupLayout_builder{
				Set: set(l.Set, l.Set != 0), Certificate: set(l.Certificate, l.Certificate != ""), PrivateKey: set(l.PrivateKey, l.PrivateKey != ""),
			}.Build()
		}
		for _, a := range f.Added {
			added := dbselectv1.AddedTable_builder{Name: new(a.Name)}
			if a.Sheet != nil {
				added.Sheet = a.Sheet.proto()
			} else if a.JSON != nil {
				added.Json = a.JSON.proto()
			}
			file.Added = append(file.Added, added.Build())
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
		if l := f.GetJson(); l != nil {
			if layout := jsonLayoutOf(l); layout != (JSONLayout{}) {
				file.JSON = &layout
			}
		}
		if l := f.GetWorkbook(); len(l.GetSheets()) > 0 {
			file.Workbook = &WorkbookLayout{}
			for _, s := range l.GetSheets() {
				file.Workbook.Sheets = append(file.Workbook.Sheets, sheetLayoutOf(s))
			}
		}
		if l := f.GetDbf(); l != nil {
			layout := DBFLayout{Encoding: l.GetEncoding(), Deleted: wordOf(dbfDeleted, l.GetDeleted())}
			if layout != (DBFLayout{}) {
				file.DBF = &layout
			}
		}
		if l := f.GetBackup(); l != nil {
			layout := BackupLayout{Set: l.GetSet(), Certificate: strings.TrimSpace(l.GetCertificate()), PrivateKey: strings.TrimSpace(l.GetPrivateKey())}
			if layout != (BackupLayout{}) {
				file.Backup = &layout
			}
		}
		for _, a := range f.GetAdded() {
			added := AddedTable{Name: strings.TrimSpace(a.GetName())}
			if a.HasSheet() {
				added.Sheet = new(sheetLayoutOf(a.GetSheet()))
			} else if a.HasJson() {
				added.JSON = new(jsonLayoutOf(a.GetJson()))
			}
			file.Added = append(file.Added, added)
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

// Certified reports a backup that a certificate opens, whose private key's password is the entry's.
func (c Connection) Certified() bool {
	return len(c.Files) > 0 && c.Files[0].Backup != nil && c.Files[0].Backup.Certificate != ""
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
