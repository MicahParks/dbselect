package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/nativetool"
)

func (s *Server) addDumpTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  toolDump,
		Title: "Dump a database to a file",
		Description: "Dump a database by its engine's own tool (pg_dump, mysqldump, mariadb-dump, sqlite3, sqlpackage, Oracle's Data Pump, mongodump, or gbak, " +
			"as installed on this machine) into a new file in the folder dbSelect's owner set for AI clients. Works only on a connection whose access is read-write or " +
			"read-write-with-approval, where the call waits until dbSelect's owner approves or refuses the dump, " +
			"and never overwrites a file: a name taken is refused. The whole database, or chosen schemas or tables where the engine's tool can. " +
			"format is one of the engine's: custom (the default) or plain for PostgreSQL, archive (the default) or gzip for MongoDB; each other engine has one. " +
			"Oracle's Data Pump writes the file on the database server, in DATA_PUMP_DIR, and returns server_file. The call ends when the dump does. " +
			"dbSelect restores no dump for AI clients.",
		Annotations: &mcp.ToolAnnotations{Title: "Dump a database to a file", DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, s.dumpDatabase)
}

type tableIn struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

type dumpDatabaseIn struct {
	Connection string    `json:"connection" jsonschema:"the name of a connection whose access is read-write or read-write-with-approval, from list_connections"`
	FileName   string    `json:"file_name" jsonschema:"the new file's name alone, with no folder: dbSelect adds the format's extension and writes it in the folder its owner set"`
	Schemas    []string  `json:"schemas,omitempty" jsonschema:"the schemas to dump, as list_tables names them; none, with no tables, is the whole database"`
	Tables     []tableIn `json:"tables,omitempty" jsonschema:"the tables to dump"`
	Content    string    `json:"content,omitempty" jsonschema:"schema_and_data, the default, schema_only, or data_only"`
	Format     string    `json:"format,omitempty" jsonschema:"one of the engine's formats; empty is its default"`
}

type dumpDatabaseOut struct {
	File       string `json:"file,omitempty" jsonschema:"the dump's full path on this machine"`
	Bytes      uint64 `json:"bytes" jsonschema:"the dump's size"`
	Command    string `json:"command" jsonschema:"the command line that ran, with no secret in it"`
	ServerFile string `json:"server_file,omitempty" jsonschema:"the dump's file on the database server, where its tool writes there: directory object:file"`
}

// contents are the content argument's values.
var contents = map[string]dbselectv1.DumpContent{
	"":                dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_AND_DATA,
	"schema_and_data": dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_AND_DATA,
	"schema_only":     dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY,
	"data_only":       dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY,
}

// dumpDatabase dumps as the AI login, where the connection names one, with no request timeout: a dump runs to its
// end or the client's cancel.
func (s *Server) dumpDatabase(ctx context.Context, req *mcp.CallToolRequest, in dumpDatabaseIn) (*mcp.CallToolResult, dumpDatabaseOut, error) {
	start := time.Now()
	out, err := s.dump(ctx, req, in)
	s.logCall(ctx, toolDump, in.Connection, start, err)
	return nil, out, err
}

func (s *Server) dump(ctx context.Context, call *mcp.CallToolRequest, in dumpDatabaseIn) (dumpDatabaseOut, error) {
	db, entry, err := s.conns.get(ctx, in.Connection, toRead)
	if err != nil {
		return dumpDatabaseOut{}, err
	}
	if entry.MCP != config.MCPReadWrite && entry.MCP != config.MCPApproveWrites {
		return dumpDatabaseOut{}, fmt.Errorf("%q is read-only for AI clients, and a dump writes a file on this machine. Its owner can set its AI access to read and write in dbSelect", entry.Name)
	}
	cfg := s.store.Config()
	if cfg.MCPDumpFolder == "" {
		return dumpDatabaseOut{}, errors.New("dbSelect's owner has set no folder for AI clients' dumps: they set one in dbSelect's settings, under AI clients")
	}
	if err := nativetool.BaseName(in.FileName); err != nil {
		return dumpDatabaseOut{}, fmt.Errorf("file_name %q is not a file's name alone: no folder, no separator, and no ..", in.FileName)
	}
	content, ok := contents[in.Content]
	if !ok {
		return dumpDatabaseOut{}, fmt.Errorf("content %q is none of schema_and_data, schema_only, and data_only", in.Content)
	}
	if _, ok := db.(engine.DumpRestorer); !ok {
		return dumpDatabaseOut{}, fmt.Errorf("dbSelect runs no dump tool for %s", engine.Name(db.Info().Engine))
	}
	traits, _ := s.conns.drivers.TraitsOf(db.Info().Engine)
	format, err := formatOf(traits, in.Format)
	if err != nil {
		return dumpDatabaseOut{}, err
	}
	name := in.FileName
	if !strings.HasSuffix(name, format.GetExtension()) {
		name += format.GetExtension()
	}
	path := filepath.Join(cfg.MCPDumpFolder, name)
	if traits.Dump.GetServerFile() {
		path = name
	}
	d := dumping{in: in, path: path, content: content, format: format, traits: traits}
	if entry.MCP == config.MCPReadWrite {
		return s.runDump(ctx, cfg, entry, db, d)
	}
	ask := approval.Request{
		Kind:      dbselectv1.ApprovalKind_APPROVAL_KIND_DUMP,
		Text:      d.words(),
		Unchanged: func() bool { return s.store.Config().MCPDumpFolder == cfg.MCPDumpFolder },
	}
	var out dumpDatabaseOut
	err = s.approved(ctx, call, toRead, db, entry, ask, func(ctx context.Context, db engine.DB, _ string) ([]approval.Outcome, error) {
		done, err := s.runDump(ctx, cfg, entry, db, d)
		out = done
		return nil, err
	})
	return out, err
}

// dumping is one dump a client asked for, its arguments checked.
type dumping struct {
	in      dumpDatabaseIn
	path    string
	content dbselectv1.DumpContent
	format  *dbselectv1.DumpFormat
	traits  engine.Traits
}

// contentWords are what a dump holds, for the person who approves it.
var contentWords = map[dbselectv1.DumpContent]string{
	dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_AND_DATA: "structure and data",
	dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY:     "structure alone",
	dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY:       "data alone",
}

// words say what the dump does, for the person who approves it.
func (d dumping) words() string {
	what, where := "the whole database", "File on this machine"
	if len(d.in.Schemas)+len(d.in.Tables) > 0 {
		what = "part of the database"
	}
	if d.traits.Dump.GetServerFile() {
		where = "File on the database server"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Dump %s to a new file.\n%s: %s\nContent: %s\nFormat: %s", what, where, oneLine(d.path), contentWords[d.content], d.format.GetId())
	for _, schema := range d.in.Schemas {
		fmt.Fprintf(&b, "\nSchema: %s", oneLine(schema))
	}
	for _, t := range d.in.Tables {
		fmt.Fprintf(&b, "\nTable: %s", oneLine(strings.TrimPrefix(t.Schema+"."+t.Name, ".")))
	}
	return b.String()
}

// oneLine is a name as it is, quoted where a line break or another character that does not print would let it pass
// for more than a name.
func oneLine(name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(name)
	}
	return name
}

// runDump runs the engine's tool on db, which entry opened.
func (s *Server) runDump(ctx context.Context, cfg config.Config, entry config.Connection, db engine.DB, d dumping) (dumpDatabaseOut, error) {
	tools, ok := db.(engine.DumpRestorer)
	if !ok {
		return dumpDatabaseOut{}, fmt.Errorf("dbSelect runs no dump tool for %s", engine.Name(db.Info().Engine))
	}
	rctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout.Std())
	resolved, err := entry.ForAI().Resolved(rctx, s.conns.secrets)
	cancel()
	if err != nil {
		return dumpDatabaseOut{}, err
	}
	job := nativetool.Job{
		Params:  resolved.Params(cfg),
		Info:    db.Info(),
		Tools:   tools,
		Traits:  d.traits,
		Tunnel:  nativetool.TunnelOf(db),
		Locator: nativetool.System(cfg.ToolPaths),
		L:       s.l,
	}
	req := dbselectv1.DumpDatabaseRequest_builder{
		Path:    &d.path,
		Schemas: d.in.Schemas,
		Content: d.content.Enum(),
		Format:  proto.String(d.format.GetId()),
	}
	for _, t := range d.in.Tables {
		req.Tables = append(req.Tables, dbselectv1.TableName_builder{Schema: &t.Schema, Name: &t.Name}.Build())
	}
	done, err := job.Dump(ctx, req.Build(), func(*dbselectv1.ToolRunEvent) {})
	if err != nil {
		return dumpDatabaseOut{}, err
	}
	return dumpDatabaseOut{File: done.File, Bytes: done.Bytes, Command: done.Command, ServerFile: done.ServerFile}, nil
}

// formatOf is the engine's format by id, its default where id is empty.
func formatOf(traits engine.Traits, id string) (*dbselectv1.DumpFormat, error) {
	formats := traits.Dump.GetFormats()
	var ids []string
	for _, f := range formats {
		if f.GetId() == id || id == "" {
			return f, nil
		}
		ids = append(ids, f.GetId())
	}
	return nil, fmt.Errorf("format %q is none of %s's: %s", id, traits.Name, strings.Join(ids, ", "))
}
