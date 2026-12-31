// Package toolconn reads the connections other database tools saved, as entries of dbSelect's config. It writes none
// of their files, follows no path and runs no command that one names, and says of each connection what dbSelect does
// not take. A password is read only when asked for, and only from a tool's own files.
package toolconn

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// maxFile is more than any tool's own file of connections comes to.
	maxFile = 16 << 20
	// maxConnections bounds what one file lists.
	maxConnections = 5000
	maxText        = 1024
	maxName        = 200
)

var (
	// ErrUnknown is a file that is no tool's.
	ErrUnknown = errors.New("this is not a connections file of Azure Data Studio, DBeaver, DataGrip, or TablePlus")
	errSize    = fmt.Errorf("the file is larger than %d MB, which no list of connections is", maxFile>>20)
	errCount   = fmt.Errorf("the file lists more than %d connections", maxConnections)
)

// labels are the tools' names, by what a connection's importedFrom calls them.
var labels = map[string]string{
	config.ImportAzureDataStudio: "Azure Data Studio",
	config.ImportDataGrip:        "DataGrip",
	config.ImportDBeaver:         "DBeaver",
	config.ImportTablePlus:       "TablePlus",
}

// Label is a tool's own name.
func Label(tool string) string { return labels[tool] }

// Connection is one connection a tool saved.
type Connection struct {
	// ID tells the connection from the others of its file, and changes when the file's own entry does.
	ID string
	// Entry is the connection as an import saves it. It holds a password only where Files.Passwords asked for one.
	Entry config.Connection
	// Database is the tool's own word for the database, where dbSelect has no engine for it.
	Database string
	// Folder is the tool's folder or group of the connection.
	Folder string
	// LeftOut names the settings dbSelect does not take, as the tool wrote them.
	LeftOut []string
	// Notes say what dbSelect takes in another way than the tool had it.
	Notes []string
	// Problem is why the connection cannot be imported, empty for one that can.
	Problem string

	// uuid is DataGrip's own id of a data source, which its versions copy.
	uuid string
}

// HasPassword reports a password read with the connection.
func (c Connection) HasPassword() bool { return c.Entry.Password != "" || hasURLPassword(c.Entry.URL) }

// Bare is the entry without a password, its own, its URL's, or its tunnel's.
func (c Connection) Bare() config.Connection {
	entry := c.Entry
	entry.Password = ""
	if hasURLPassword(entry.URL) {
		entry.URL, _ = engine.RedactURL(entry.URL)
	}
	if entry.SSH != nil {
		tunnel := *entry.SSH
		if tunnel.KeyFile != nil {
			tunnel.KeyFile = &config.KeyFile{Path: tunnel.KeyFile.Path}
		}
		if tunnel.Password != nil {
			tunnel.Password = &config.SSHPassword{}
		}
		entry.SSH = &tunnel
	}
	return entry
}

// Files are one tool's file of connections and the files read beside it.
type Files struct {
	// Tool is the tool whose place the files were found in, empty for a file the customer chose.
	Tool string
	Main []byte
	// Passwords asks for the passwords the files hold.
	Passwords bool
	// Local and SSH are DataGrip's dataSources.local.xml and its sshConfigs.xml files.
	Local []byte
	SSH   [][]byte
	// Project is the directory a DataGrip project's paths are relative to, empty where it is not known.
	Project string
	// Groups is TablePlus's ConnectionGroups.plist.
	Groups []byte
	// Credentials and Settings are DBeaver's credentials-config.json and project-settings.json, the first read only
	// where Passwords is set.
	Credentials []byte
	Settings    []byte
}

// Result is what a tool's files hold.
type Result struct {
	Tool        string
	Connections []Connection
	// PasswordNote is why no password was read where they were asked for.
	PasswordNote string
}

// Read is the connections of a tool's files, whose tool is told from the main file's content. An error names no value
// of the file's.
func Read(f Files) (Result, error) {
	for _, data := range append([][]byte{f.Main, f.Local, f.Groups, f.Credentials, f.Settings}, f.SSH...) {
		if len(data) > maxFile {
			return Result{}, errSize
		}
	}
	tool := f.Tool
	if tool == "" {
		tool = toolOf(f.Main)
	}
	var out Result
	var err error
	switch tool {
	case config.ImportAzureDataStudio:
		out, err = readAzureDataStudio(f)
	case config.ImportDataGrip:
		out, err = readDataGrip(f)
	case config.ImportDBeaver:
		out, err = readDBeaver(f)
	case config.ImportTablePlus:
		out, err = readTablePlus(f)
	default:
		return Result{}, ErrUnknown
	}
	if err != nil {
		return Result{Tool: tool}, err
	}
	out.Tool = tool
	if len(out.Connections) > maxConnections {
		return Result{Tool: tool}, errCount
	}
	for i := range out.Connections {
		finish(&out.Connections[i], tool, i)
	}
	return out, nil
}

// defaultDatabases are the databases every server of an engine has, where dbSelect needs one named.
var defaultDatabases = map[string]string{"postgresql": "postgres", "cockroachdb": "defaultdb"}

// toolOf tells whose file data is by what only that tool writes.
func toolOf(data []byte) string {
	head := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	switch {
	case bytes.HasPrefix(head, []byte(binaryPlist)):
		return config.ImportTablePlus
	case bytes.HasPrefix(head, []byte("<")):
		if bytes.Contains(head, []byte("<plist")) {
			return config.ImportTablePlus
		}
		if bytes.Contains(head, []byte("DataSourceManagerImpl")) || bytes.Contains(head, []byte("<data-source")) {
			return config.ImportDataGrip
		}
	case bytes.HasPrefix(head, []byte("{")), bytes.HasPrefix(head, []byte("/")):
		if bytes.Contains(head, []byte(`"datasource.connections"`)) {
			return config.ImportAzureDataStudio
		}
		var keys map[string]json.RawMessage
		if json.Unmarshal(head, &keys) == nil && (keys["connections"] != nil || keys["folders"] != nil) && keys["version"] == nil {
			return config.ImportDBeaver
		}
	}
	return ""
}

// finish holds a connection to the config's own rules and gives it its ID.
func finish(c *Connection, tool string, at int) {
	c.Entry.Name = name(c.Entry.Name)
	if c.Entry.Name == "" {
		c.Entry.Name = "Unnamed " + strconv.Itoa(at+1)
	}
	c.Folder, c.Database = name(c.Folder), name(c.Database)
	for i, option := range c.LeftOut {
		c.LeftOut[i] = name(option)
	}
	slices.Sort(c.LeftOut)
	c.LeftOut = slices.Compact(c.LeftOut)
	if c.Problem == "" {
		// A database that is a file has no password, and a Kerberos ticket is one.
		if c.Entry.File == "" && c.Entry.Kerberos == nil {
			c.Entry.ImportedFrom = tool
		}
		// A tool opens a database by a name of its own choosing where it was given none.
		if open := defaultDatabases[c.Entry.Engine]; open != "" && c.Entry.Database == "" {
			c.Entry.Database = open
			c.note("It names no database, so dbSelect opens %s.", open)
		}
		checked, err := c.Entry.Checked()
		if err != nil && c.Entry.Password != "" && c.Entry.Username == "" {
			// A password whose username the file lacks: both are asked for.
			c.Entry.Password = ""
			checked, err = c.Entry.Checked()
		}
		if err != nil {
			c.Problem = "dbSelect does not take it: " + err.Error()
		} else {
			c.Entry = checked
		}
	}
	if c.Problem != "" {
		c.Entry.Password, c.Entry.SSH = "", nil
	}
	bare := *c
	bare.Entry = c.Bare()
	bare.Entry.ImportedFrom = ""
	// Marshal cannot fail: a Connection is strings, numbers, and lists of them.
	text, _ := json.Marshal(bare)
	sum := sha256.Sum256(append(strconv.AppendInt(nil, int64(at), 10), text...))
	c.ID = hex.EncodeToString(sum[:12])
}

func (c *Connection) note(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); !slices.Contains(c.Notes, text) {
		c.Notes = append(c.Notes, text)
	}
}

// blocked marks a connection that cannot be imported, the first reason kept.
func (c *Connection) blocked(format string, args ...any) {
	if c.Problem == "" {
		c.Problem = fmt.Sprintf(format, args...)
	}
}

// unsupported marks a connection to a database dbSelect has no engine for.
func (c *Connection) unsupported(database string) {
	c.Database = name(database)
	if c.Database == "" {
		c.Database = "an unnamed database"
	}
	c.blocked("dbSelect does not connect to %s, so this one stays behind.", c.Database)
}

// text is a file's value without what a screen or a config cannot show, cut to a length no real one has.
func text(s string) string {
	return clip(s, maxText)
}

func name(s string) string {
	return clip(s, maxName)
}

func clip(s string, most int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, s))
	if runes := []rune(s); len(runes) > most {
		return string(runes[:most])
	}
	return s
}

// plainHost reports a host that is a name or an address and nothing else: one that begins with a dash, or holds a
// quote or a space, could be an option to a ProxyCommand the customer's ssh_config runs with it.
func plainHost(s string) bool {
	return plain(s, "._:%-")
}

// plainUser is plainHost's rule for an SSH user, a Windows domain's included.
func plainUser(s string) bool {
	return plain(s, `._@\+-$`)
}

func plain(s, marks string) bool {
	return s != "" && s[0] != '-' && !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(marks, r)
	})
}

// portOf reads a port, zero for none; ok is false for text that is none.
func portOf(s string) (uint32, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, true
	}
	port, err := strconv.ParseUint(s, 10, 16)
	return uint32(port), err == nil
}

func truth(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

// tunnel is an SSH tunnel as a tool describes it.
type tunnel struct {
	host, port, user string
	jump             []string
	// key is a private key's path, and byPassword a sign-in by password; neither is the agent.
	key        string
	byPassword bool
	secret     string
}

// through gives the connection its tunnel, or says why it cannot have one.
func (c *Connection) through(t tunnel) {
	host := strings.Trim(text(t.host), "[]")
	port, ok := portOf(t.port)
	user := text(t.user)
	switch {
	case host == "":
		c.blocked("It goes through an SSH tunnel whose server the file does not name.")
		return
	case !plainHost(host):
		c.blocked("Its SSH server is not a host name or an address.")
		return
	case !ok:
		c.blocked("Its SSH server's port is not a port.")
		return
	case user != "" && !plainUser(user):
		c.blocked("Its SSH username holds a character no username has.")
		return
	}
	ssh := &config.SSH{Host: host, Port: port, User: user, Jump: t.jump}
	switch {
	case t.key != "":
		ssh.KeyFile = &config.KeyFile{Path: text(t.key), Passphrase: t.secret}
	case t.byPassword:
		ssh.Password = &config.SSHPassword{Password: t.secret}
	}
	c.Entry.SSH = ssh
}
