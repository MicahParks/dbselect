package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/homedir"
	"github.com/MicahParks/dbselect/internal/toolconn"
)

// externalTools is each value of a connection's importedFrom key as the API carries it.
var externalTools = map[string]dbselectv1.ExternalTool{
	"":                           dbselectv1.ExternalTool_EXTERNAL_TOOL_UNSPECIFIED,
	config.ImportAzureDataStudio: dbselectv1.ExternalTool_EXTERNAL_TOOL_AZURE_DATA_STUDIO,
	config.ImportDataGrip:        dbselectv1.ExternalTool_EXTERNAL_TOOL_DATAGRIP,
	config.ImportDBeaver:         dbselectv1.ExternalTool_EXTERNAL_TOOL_DBEAVER,
	config.ImportTablePlus:       dbselectv1.ExternalTool_EXTERNAL_TOOL_TABLEPLUS,
}

func (s *ConfigService) FindToolConnections(ctx context.Context, req *dbselectv1.FindToolConnectionsRequest) (*dbselectv1.FindToolConnectionsResponse, error) {
	places, err := toolconn.ThisMachine()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "your home directory, which the tools keep their files in, is not known: "+err.Error())
	}
	b := dbselectv1.FindToolConnectionsResponse_builder{}
	for _, tool := range config.ImportTools {
		place := dbselectv1.ToolPlace_builder{Tool: externalTools[tool].Enum()}
		for _, path := range places.Usual(tool) {
			place.Paths = append(place.Paths, places.Short(path))
		}
		b.Places = append(b.Places, place.Build())
	}
	saved := s.store.Config().Connections
	earlier := map[string]toolTarget{}
	count := 0
	for _, found := range places.Look(req.GetPasswords()) {
		file := s.toolFile(found.Result, saved, earlier)
		file.Path, file.DisplayPath = proto.String(found.Path), proto.String(places.Short(found.Path))
		if found.Err != nil {
			file.Error = proto.String(found.Err.Error())
		}
		count += len(found.Connections)
		b.Files = append(b.Files, file.Build())
	}
	s.l.InfoContext(ctx, "looked for other tools' connections",
		"files", len(b.Files),
		"connections", count,
		"passwords", req.GetPasswords(),
	)
	return b.Build(), nil
}

func (s *ConfigService) ReadToolConnections(_ context.Context, req *dbselectv1.ReadToolConnectionsRequest) (*dbselectv1.ReadToolConnectionsResponse, error) {
	result, err := toolconn.Read(toolconn.Files{Main: req.GetContent(), Passwords: req.GetPasswords()})
	if err != nil {
		return nil, unreadFile(result.Tool, err)
	}
	return dbselectv1.ReadToolConnectionsResponse_builder{File: s.toolFile(result, s.store.Config().Connections, map[string]toolTarget{}).Build()}.Build(), nil
}

// unreadFile is a file that was not read, by the tool it is one of where that is known.
func unreadFile(tool string, err error) error {
	message := err.Error()
	if tool != "" {
		message = toolconn.Label(tool) + ": " + message
	}
	return connect.NewError(connect.CodeInvalidArgument, message)
}

// toolTarget is what a connection opens, and the tool that has it.
type toolTarget struct {
	name, user string
	tool       string
}

// toolFile is a file's connections beside those already saved and those of the files before it, which earlier holds
// by what they open.
func (s *ConfigService) toolFile(r toolconn.Result, saved []config.Connection, earlier map[string]toolTarget) dbselectv1.ToolFile_builder {
	b := dbselectv1.ToolFile_builder{Tool: externalTools[r.Tool].Enum(), PasswordNote: proto.String(r.PasswordNote)}
	for _, c := range r.Connections {
		s.supported(&c)
		entry := c.Bare()
		out := dbselectv1.ToolConnection_builder{
			Id:          proto.String(c.ID),
			Connection:  savedProto(entry, false),
			Database:    proto.String(c.Database),
			Folder:      proto.String(c.Folder),
			LeftOut:     c.LeftOut,
			Notes:       c.Notes,
			Problem:     proto.String(c.Problem),
			HasPassword: proto.Bool(c.HasPassword()),
			SaveName:    proto.String(freeName(entry.Name, r.Tool, func(name string) bool { return savedIndex(saved, name) >= 0 })),
		}
		if at := opens(entry); at != "" && c.Problem == "" {
			for _, has := range saved {
				// One of the same name is the one meant, whichever is saved first.
				if opens(has) == at && sameUser(loginOf(has), loginOf(entry)) && (out.SavedAs == nil || has.Name == entry.Name) {
					out.SavedAs = proto.String(has.Name)
				}
			}
			if first, ok := earlier[at]; ok && first.tool != r.Tool && sameUser(first.user, loginOf(entry)) {
				out.AlsoIn = externalTools[first.tool].Enum()
			} else if !ok {
				earlier[at] = toolTarget{name: entry.Name, user: loginOf(entry), tool: r.Tool}
			}
		}
		b.Connections = append(b.Connections, out.Build())
	}
	return b
}

// supported leaves out of a connection what its engine cannot do here.
func (s *ConfigService) supported(c *toolconn.Connection) {
	if c.Problem == "" && c.Entry.ReadOnly && !s.drivers.Supports(c.Entry.EngineOf(), dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION) {
		c.Entry.ReadOnly = false
		c.LeftOut = append(c.LeftOut, "read-only")
	}
	if c.Problem == "" {
		if err := s.engineRules(c.Entry); err != nil {
			c.Problem = "dbSelect does not take it: " + connectMessage(err)
		}
	}
}

func connectMessage(err error) string {
	if cerr, ok := errors.AsType[*connect.Error](err); ok {
		return cerr.Message()
	}
	return err.Error()
}

// freeName is a name not taken: the tool's, else with the tool in brackets, else with a number too.
func freeName(name, tool string, taken func(string) bool) string {
	if !taken(name) {
		return name
	}
	for n := 1; ; n++ {
		suffix := " (" + toolconn.Label(tool) + ")"
		if n > 1 {
			suffix = fmt.Sprintf(" (%s %d)", toolconn.Label(tool), n)
		}
		if free := name + suffix; !taken(free) {
			return free
		}
	}
}

// opens is what an entry opens, for two to be told the same: its engine, server, and database, empty for one that
// cannot be told.
func opens(c config.Connection) string {
	at := []string{c.EngineOf().String()}
	switch {
	case c.File != "" && c.SSH != nil:
		return strings.Join(append(at, strings.ToLower(c.SSH.Host), c.File), "\x00")
	case c.File != "":
		return strings.Join(append(at, homedir.Expand(c.File)), "\x00")
	case c.Oracle != nil && c.Oracle.TNSAlias != "":
		return strings.Join(append(at, "tns", strings.ToLower(c.Oracle.TNSAlias)), "\x00")
	case c.URL != "":
		u, err := url.Parse(c.URL)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		database := strings.Trim(u.Path, "/")
		if named := u.Query().Get("database"); named != "" {
			database = named
		}
		port := u.Port()
		if port == "" {
			if n, err := (config.Connection{Name: "x", Engine: engine.Name(c.EngineOf()), Host: u.Hostname(), Database: "x", ImportedFrom: config.ImportDBeaver}).Checked(); err == nil {
				port = strconv.FormatUint(uint64(n.Port), 10)
			}
		}
		return strings.Join(append(at, strings.ToLower(u.Hostname()), port, database), "\x00")
	case c.Host == "":
		return ""
	}
	return strings.Join(append(at, strings.ToLower(c.Host), strconv.FormatUint(uint64(c.Port), 10), c.Database), "\x00")
}

func loginOf(c config.Connection) string {
	if c.URL != "" {
		if u, err := url.Parse(c.URL); err == nil && u.User != nil {
			return u.User.Username()
		}
	}
	return c.Username
}

// sameUser is two usernames alike, or one that its tool's file does not say.
func sameUser(a, b string) bool { return a == "" || b == "" || a == b }

func (s *ConfigService) ImportToolConnections(ctx context.Context, req *dbselectv1.ImportToolConnectionsRequest) (*dbselectv1.ImportToolConnectionsResponse, error) {
	chosen, err := s.chosenTools(req)
	if err != nil {
		return nil, err
	}
	store := config.PasswordStoreKeyring
	probe, cancelProbe := context.WithTimeout(ctx, probeTimeout)
	defer cancelProbe()
	if s.secrets.Available(probe) != nil {
		store = ""
	}
	taken := map[string]bool{}
	for _, conn := range s.store.Config().Connections {
		taken[conn.Name] = true
	}
	var entries []config.Connection
	puts := map[string]string{}
	passwords := 0
	for _, c := range chosen {
		conn := c.Entry
		conn.Name = freeName(conn.Name, c.tool, func(name string) bool { return taken[name] })
		taken[conn.Name] = true
		if c.HasPassword() {
			passwords++
		}
		if store != "" {
			conn = conn.ToKeyring()
		}
		// A store with no secret to keep is none, so an entry without its password still asks for it.
		entry, put, err := stashed(conn)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		maps.Copy(puts, put)
	}
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	s.saving.Lock()
	defer s.saving.Unlock()
	cfg, err := s.save(ctx, puts, false, func() (config.Config, error) {
		return s.store.Update(func(c *config.Config) error {
			for _, entry := range entries {
				if savedIndex(c.Connections, entry.Name) >= 0 {
					return errSavedExists(entry.Name)
				}
			}
			c.Connections = append(c.Connections, entries...)
			return nil
		})
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "other tools' connections imported",
		"connections", len(entries),
		"passwords", passwords,
		"passwordStore", cmp.Or(store, "file"),
	)
	b := dbselectv1.ImportToolConnectionsResponse_builder{PasswordCount: proto.Uint32(uint32(passwords)), PasswordStore: passwordStores[store].Enum()}
	for _, entry := range entries {
		saved, _ := cfg.Connection(entry.Name)
		b.Connections = append(b.Connections, savedProto(saved, false))
	}
	return b.Build(), nil
}

type chosenTool struct {
	toolconn.Connection
	tool string
}

// chosenTools reads the files of a request again and finds the connections it chose. A path is only ever one of those
// a look finds: a request opens no other file.
func (s *ConfigService) chosenTools(req *dbselectv1.ImportToolConnectionsRequest) ([]chosenTool, error) {
	var found []toolconn.Found
	looked := false
	var out []chosenTool
	for _, selection := range req.GetSelections() {
		var result toolconn.Result
		if selection.WhichFile() == dbselectv1.ToolSelection_Content_case {
			var err error
			if result, err = toolconn.Read(toolconn.Files{Main: selection.GetContent(), Passwords: req.GetPasswords()}); err != nil {
				return nil, unreadFile(result.Tool, err)
			}
		} else {
			if !looked {
				places, err := toolconn.ThisMachine()
				if err != nil {
					return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
				}
				found, looked = places.Look(req.GetPasswords()), true
			}
			i := slices.IndexFunc(found, func(f toolconn.Found) bool { return f.Path == selection.GetPath() })
			if i < 0 || found[i].Err != nil {
				return nil, errToolChanged()
			}
			result = found[i].Result
		}
		for _, id := range selection.GetIds() {
			i := slices.IndexFunc(result.Connections, func(c toolconn.Connection) bool { return c.ID == id })
			if i < 0 {
				return nil, errToolChanged()
			}
			c := result.Connections[i]
			if s.supported(&c); c.Problem != "" {
				return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%q cannot be imported: %s", c.Entry.Name, c.Problem))
			}
			out = append(out, chosenTool{Connection: c, tool: result.Tool})
		}
	}
	if len(out) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "no connection was chosen")
	}
	return out, nil
}

func errToolChanged() error {
	return connect.NewError(connect.CodeAborted, "a tool's file changed since it was read: look again")
}
