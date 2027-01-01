package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/secret"
)

const (
	EnvPath          = "DBSELECT_CONFIG"
	keyConnections   = "connections"
	keyLicense       = "license"
	keyCharts        = "charts"
	keyDashboards    = "dashboards"
	keySavedQueries  = "savedQueries"
	keySnippets      = "snippets"
	keyDatabaseLists = "databaseLists"
	keyMCPToken      = "mcpToken"
	keyReporting     = "reporting"
	keySavedFolder   = "savedFolder"
)

// guardedKeys are the settings that run a program, let an AI client in, or stop a question: an import says what each of
// them would be before it is taken.
var guardedKeys = []string{"toolPaths", "mcpEnabled", "mcpListenAddr", "mcpAuth", "mcpDumpFolder", "confirmNoWhere"}

// ErrInvalid marks a config the rules refuse. Its text names the key and the problem, for whoever wrote it.
var ErrInvalid = errors.New("the config is not valid")

type invalidError struct{ error }

func (invalidError) Is(target error) bool { return target == ErrInvalid }

// Invalid marks err as a rule's refusal. The chart package uses it too: it keeps charts outside the file.
func Invalid(err error) error {
	if err == nil {
		return nil
	}
	return invalidError{err}
}

// DefaultPath is the file used when neither an explicit path nor EnvPath is set; its absence is not an error.
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "dbselect", "config.json")
}

// parse reads a whole config file: Default with the file's keys over it, checked against every rule.
func parse(data []byte) (Config, error) {
	cfg, err := decode(Default(), data)
	if err != nil {
		return Config{}, Invalid(err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, Invalid(err)
	}
	return cfg, nil
}

// decode lays the keys data names over base. A key base does not have is refused.
func decode(base Config, data []byte) (Config, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&base); err != nil {
		return Config{}, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("unexpected trailing content after the top-level object")
	}
	return base, nil
}

// encode writes the keys that keep accepts, in Config's order. keep is told whether a key holds its default.
func encode(cfg Config, keep func(key string, isDefault bool) bool) ([]byte, error) {
	if len(cfg.Connections) == 0 {
		cfg.Connections = nil
	}
	if len(cfg.Charts) == 0 {
		cfg.Charts = nil
	}
	if len(cfg.Dashboards) == 0 {
		cfg.Dashboards = nil
	}
	if len(cfg.SavedQueries) == 0 {
		cfg.SavedQueries = nil
	}
	if len(cfg.DatabaseLists) == 0 {
		cfg.DatabaseLists = nil
	}
	if len(cfg.Snippets) == 0 {
		cfg.Snippets = nil
	}
	if len(cfg.SnippetsOff) == 0 {
		cfg.SnippetsOff = nil
	}
	if len(cfg.ToolPaths) == 0 {
		cfg.ToolPaths = nil
	}
	values, defaults := reflect.ValueOf(cfg), reflect.ValueOf(Default())
	var compact bytes.Buffer
	compact.WriteByte('{')
	for i := range values.NumField() {
		key := values.Type().Field(i).Tag.Get("json")
		value := values.Field(i).Interface()
		if !keep(key, reflect.DeepEqual(value, defaults.Field(i).Interface())) {
			continue
		}
		if compact.Len() > 1 {
			compact.WriteByte(',')
		}
		fmt.Fprintf(&compact, "%q:", key)
		// A URL's & and a password's < stay as typed: the file is read by people.
		encoder := json.NewEncoder(&compact)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return nil, err
		}
	}
	compact.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// sparse is the file as the Store writes it: only what differs from Default.
func sparse(cfg Config) ([]byte, error) {
	return encode(cfg, func(_ string, isDefault bool) bool { return !isDefault })
}

// Export chooses what of a config an exported file carries.
type Export struct {
	// Connections names the saved connections to carry.
	Connections []string
	// Secrets keeps connection passwords, the passwords in connection URLs, AI logins' passwords, and the SSH
	// tunnel's key passphrase or password.
	Secrets bool
	// LicenseKey carries the license key alone: a free license and the Free Trial's start are each copy's own.
	LicenseKey bool
	// Settings writes every setting, a default included, so an import can lay them over another config.
	Settings bool
	// Charts keeps the saved charts and dashboards of the connections carried.
	Charts bool
	// SavedQueries keeps the saved queries of the connections carried, and those of every connection.
	SavedQueries bool
	// DatabaseLists keeps the lists of databases, each with those of the connections carried alone: a file names no
	// connection it was not asked to carry.
	DatabaseLists bool
	// Snippets keeps the customer's own snippets. The built-in ones turned off are a setting.
	Snippets bool
}

// Export writes a config file holding the chosen parts of c. A secret the keyring keeps is read from secrets and
// written as the file's own, so the file opens on a machine with another keyring or none. A password command is
// written as it is, with secrets or without, and never run: what it prints is not the file's to carry.
func (c Config) Export(ctx context.Context, choice Export, secrets secret.Store) ([]byte, error) {
	out := c
	out.Connections = nil
	for i, name := range choice.Connections {
		if slices.Contains(choice.Connections[:i], name) {
			continue
		}
		conn, ok := c.Connection(name)
		if !ok {
			return nil, Invalid(fmt.Errorf("no saved connection named %q", name))
		}
		if choice.Secrets {
			kept, err := conn.Kept(ctx, secrets)
			if err != nil {
				return nil, err
			}
			conn = kept
			conn.PasswordStore = ""
			if conn.MCPLogin != nil {
				login := *conn.MCPLogin
				login.PasswordStore = ""
				conn.MCPLogin = &login
			}
			if s, ok := conn.sshSecret(); ok {
				s.store = ""
				conn = conn.withSSHSecret(s)
			}
		} else {
			var err error
			if conn, err = conn.withoutSecrets(); err != nil {
				return nil, Invalid(fmt.Errorf("connection %q: %w", name, err))
			}
		}
		out.Connections = append(out.Connections, conn)
	}
	out.License = License{}
	if choice.LicenseKey {
		out.License.Key = c.License.Key
	}
	out.Charts = nil
	for _, chart := range c.Charts {
		if choice.Charts && slices.Contains(choice.Connections, chart.Connection) {
			out.Charts = append(out.Charts, chart)
		}
	}
	out.Dashboards = nil
	for _, d := range c.Dashboards {
		if choice.Charts && slices.Contains(choice.Connections, d.Connection) {
			out.Dashboards = append(out.Dashboards, d)
		}
	}
	out.SavedQueries = nil
	for _, q := range c.SavedQueries {
		if choice.SavedQueries && (q.Connection == "" || slices.Contains(choice.Connections, q.Connection)) {
			out.SavedQueries = append(out.SavedQueries, q)
		}
	}
	out.DatabaseLists = nil
	for _, l := range c.DatabaseLists {
		if kept, any := l.onlyOn(func(name string) bool { return slices.Contains(choice.Connections, name) }); choice.DatabaseLists && any {
			out.DatabaseLists = append(out.DatabaseLists, kept)
		}
	}
	if !choice.Snippets {
		out.Snippets = nil
	}
	return encode(out, func(key string, isDefault bool) bool {
		switch key {
		case keyVersion, keyConnections, keyCharts, keyDashboards, keySavedQueries, keySnippets, keyDatabaseLists, keyLicense:
			return !isDefault
		case keyMCPToken, keyReporting, keySavedFolder:
			return false
		}
		return choice.Settings
	})
}

// Import is a config file read to be merged into another config, not used as one.
type Import struct {
	Connections []Connection
	// Charts name connections of the file or of the config they land on: AddCharts takes the ones it can keep.
	Charts []Chart
	// Dashboards hold the file's charts: AddCharts takes them with the charts.
	Dashboards []Dashboard
	// SavedQueries name connections of the file or of the config they land on, or none: AddSavedQueries takes
	// the ones it can keep.
	SavedQueries []SavedQuery
	// DatabaseLists name connections of the file or of the config they land on: AddDatabaseLists takes what it can keep.
	DatabaseLists []DatabaseList
	Snippets      []Snippet
	// LicenseKey is the file's license key: its free license and Free Trial start are not imported.
	LicenseKey string
	// settings are the file's other keys, as written, but for its guarded ones.
	settings map[string]json.RawMessage
	guarded  map[string]json.RawMessage
}

// ParseImport reads an exported file for build, refusing one a later dbSelect wrote: that error alone is not
// ErrInvalid. Each connection is checked; the settings and the charts are checked when they are applied, against
// the config they land on.
func ParseImport(data []byte, build string) (Import, error) {
	if v := laterThan(data, build); v != "" {
		return Import{}, fmt.Errorf("the file was exported by dbSelect %s, and this is %s: import it in %s or later", v, build, v)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return Import{}, Invalid(err)
	}
	cfg, err := decode(Default(), data)
	if err != nil {
		return Import{}, Invalid(err)
	}
	if err := validateVersion(cfg.Version); err != nil {
		return Import{}, Invalid(err)
	}
	if err := validateConnections(cfg.Connections); err != nil {
		return Import{}, Invalid(err)
	}
	// The decoder reads a key whatever its case.
	named := func(keys []string, key string) bool {
		return slices.ContainsFunc(keys, func(k string) bool { return strings.EqualFold(k, key) })
	}
	guarded := map[string]json.RawMessage{}
	for _, key := range slices.Collect(maps.Keys(keys)) {
		switch {
		case named([]string{keyVersion, keyConnections, keyLicense, keyCharts, keyDashboards, keySavedQueries, keySnippets, keyDatabaseLists, keyMCPToken, keyReporting, keySavedFolder}, key):
			delete(keys, key)
		case named(guardedKeys, key):
			guarded[key] = keys[key]
			delete(keys, key)
		}
	}
	return Import{
		Connections:   cfg.Connections,
		Charts:        cfg.Charts,
		Dashboards:    cfg.Dashboards,
		SavedQueries:  cfg.SavedQueries,
		Snippets:      cfg.Snippets,
		DatabaseLists: cfg.DatabaseLists,
		LicenseKey:    cfg.License.Key,
		settings:      keys,
		guarded:       guarded,
	}, nil
}

func (i Import) HasSettings() bool {
	return len(i.settings) > 0
}

// ApplySettings lays the settings the file names over c and leaves the rest of c alone, its guarded ones with them.
func (i Import) ApplySettings(c *Config) error {
	return lay(i.settings, c)
}

// ApplyGuarded lays the file's guarded settings over c, its tool paths beside c's.
func (i Import) ApplyGuarded(c *Config) error {
	return lay(i.guarded, c)
}

func lay(keys map[string]json.RawMessage, c *Config) error {
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	base := *c
	base.ToolPaths = maps.Clone(c.ToolPaths)
	base.SnippetsOff = slices.Clone(c.SnippetsOff)
	applied, err := decode(base, data)
	if err != nil {
		return Invalid(err)
	}
	*c = applied
	return nil
}

// AddCharts saves the file's charts and dashboards whose connection c has, each in place of one with the same
// id. A dashboard's tile of a chart c then lacks is dropped.
func (i Import) AddCharts(c *Config) {
	for _, chart := range i.Charts {
		if _, ok := c.Connection(chart.Connection); !ok {
			continue
		}
		if at := slices.IndexFunc(c.Charts, func(saved Chart) bool { return saved.ID == chart.ID }); at >= 0 {
			// A file of before the note was kept says nothing new of a statement it shares.
			if chart.Author == AuthorUnknown && chart.SQL == c.Charts[at].SQL {
				chart.Author = c.Charts[at].Author
			}
			c.Charts[at] = chart
		} else {
			c.Charts = append(c.Charts, chart)
		}
	}
	for _, d := range i.Dashboards {
		if _, ok := c.Connection(d.Connection); !ok {
			continue
		}
		d.Tiles = slices.DeleteFunc(slices.Clone(d.Tiles), func(t Tile) bool {
			return !slices.ContainsFunc(c.Charts, func(saved Chart) bool { return saved.ID == t.Chart && saved.Connection == d.Connection })
		})
		if at := slices.IndexFunc(c.Dashboards, func(saved Dashboard) bool { return saved.ID == d.ID }); at >= 0 {
			c.Dashboards[at] = d
		} else {
			c.Dashboards = append(c.Dashboards, d)
		}
	}
}

// AddSavedQueries saves the file's saved queries whose connection c has, and those of every connection, each in
// place of one with the same id.
func (i Import) AddSavedQueries(c *Config) {
	for _, q := range i.SavedQueries {
		if _, ok := c.Connection(q.Connection); q.Connection != "" && !ok {
			continue
		}
		if at := slices.IndexFunc(c.SavedQueries, func(saved SavedQuery) bool { return saved.ID == q.ID }); at >= 0 {
			c.SavedQueries[at] = q
		} else {
			c.SavedQueries = append(c.SavedQueries, q)
		}
	}
}

// AddDatabaseLists saves the file's lists of databases, each with those whose connection c has, in place of one with the
// same id. One left with none is not saved.
func (i Import) AddDatabaseLists(c *Config) {
	for _, l := range i.DatabaseLists {
		kept, any := l.onlyOn(func(name string) bool { _, ok := c.Connection(name); return ok })
		if !any {
			continue
		}
		if at := slices.IndexFunc(c.DatabaseLists, func(saved DatabaseList) bool { return saved.ID == l.ID }); at >= 0 {
			c.DatabaseLists[at] = kept
		} else {
			c.DatabaseLists = append(c.DatabaseLists, kept)
		}
	}
}

// AddSnippets saves the file's snippets, each in place of those with its id or its letters.
func (i Import) AddSnippets(c *Config) {
	for _, s := range i.Snippets {
		same := func(saved Snippet) bool { return saved.ID == s.ID || strings.EqualFold(saved.Letters, s.Letters) }
		at := slices.IndexFunc(c.Snippets, same)
		c.Snippets = slices.DeleteFunc(c.Snippets, same)
		if at < 0 {
			at = len(c.Snippets)
		}
		c.Snippets = slices.Insert(c.Snippets, at, s)
	}
}

// withoutSecrets is the entry with no password, in its field or in its URL, no SSH key passphrase or SSH password,
// and no word of a keyring another machine does not have. Its commands stay: they are no secret.
func (c Connection) withoutSecrets() (Connection, error) {
	c.Password = ""
	c.PasswordStore = ""
	if l := c.MCPLogin; l != nil {
		c.MCPLogin = &Login{Username: l.Username, PasswordCommand: l.PasswordCommand}
	}
	if s, ok := c.sshSecret(); ok {
		c = c.withSSHSecret(sshSecret{command: s.command, password: s.password})
	}
	if c.URL != "" {
		redacted, err := engine.RedactURL(c.URL)
		if err == nil && hidesSecret(c.URL) {
			err = engine.ErrUnreadableURL
		}
		if err != nil {
			return Connection{}, err
		}
		c.URL = redacted
	}
	return c, nil
}
