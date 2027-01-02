package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// wideCatalog is how many tables list_tables names the columns of when it was asked for every schema.
const wideCatalog = 200

// The tools that may wait for a person's approval.
const (
	toolExecute = "execute"
	toolDump    = "dump_database"
)

var access = map[string]string{
	config.MCPReadOnly:      "read-only",
	config.MCPApproveWrites: "read-write-with-approval",
	config.MCPReadWrite:     "read-write",
}

var relationKinds = map[dbselectv1.RelationKind]string{
	dbselectv1.RelationKind_RELATION_KIND_TABLE:             "table",
	dbselectv1.RelationKind_RELATION_KIND_VIEW:              "view",
	dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW: "materialized view",
	dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:     "foreign table",
	dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE: "partitioned table",
}

func (s *Server) addTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_connections",
		Title:       "List connections",
		Description: "List the database connections dbSelect's owner turned on for AI access: each one's name, engine (postgresql, mysql, mongodb, and the others dbSelect speaks), access level, and the language query and execute take where it is not SQL. The other tools take a name from this list.",
		Annotations: reads("List connections"),
	}, s.listConnections)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_tables",
		Title:       "List tables",
		Description: "List a connection's schemas with their tables and views: kind, estimated row count, and column names. Does not give column types, keys, or indexes; describe_table does.",
		Annotations: reads("List tables"),
	}, s.listTables)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "describe_table",
		Title:       "Describe a table",
		Description: "Describe one table or view: its columns with types, defaults, and comments, its primary key, foreign keys, and indexes, and a view's definition.",
		Annotations: reads("Describe a table"),
	}, s.describeTable)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "query",
		Title:       "Run a read-only query",
		Description: "Run one SQL statement that reads, or on a connection whose list_connections entry names its language one statement of it, and return its rows. The database refuses a statement that writes, on any connection. Returns up to max_rows rows (100 by default) and says when there were more. To change data, use execute.",
		Annotations: reads("Run a read-only query"),
	}, s.query)
	mcp.AddTool(server, &mcp.Tool{
		Name:        toolExecute,
		Title:       "Run statements that write",
		Description: "Run one or more SQL statements, or statements of the language list_connections names, that may change data or structure, in order, and return each one's outcome. Works only on a connection whose access is read-write or read-write-with-approval. With approval, dbSelect shows its owner the whole SQL and the call waits, for minutes at most, until they approve it, refuse it, or it expires; the answer says which, and only an approval runs it, once. A statement that fails stops the ones after it; the ones before it stay done unless the SQL opened a transaction. To read, use query.",
		Annotations: &mcp.ToolAnnotations{Title: "Run statements that write", DestructiveHint: new(true), OpenWorldHint: new(false)},
	}, s.execute)
}

func reads(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: new(false)}
}

type connectionOut struct {
	Name     string `json:"name"`
	Engine   string `json:"engine"`
	Database string `json:"database,omitempty"`
	Access   string `json:"access" jsonschema:"read-only; read-write when execute may change it; read-write-with-approval when each execute waits for dbSelect's owner to approve it"`
	Language string `json:"language,omitempty" jsonschema:"what query and execute take on this connection where it is not SQL"`
}

type listConnectionsOut struct {
	Connections []connectionOut `json:"connections"`
	Note        string          `json:"note,omitempty"`
}

func (s *Server) listConnections(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, listConnectionsOut, error) {
	out := listConnectionsOut{Connections: []connectionOut{}}
	for _, entry := range s.store.Config().Connections {
		if entry.MCP == "" {
			continue
		}
		database := entry.Database
		for i, file := range entry.Files {
			if i > 0 {
				database += ", "
			}
			database += filepath.Base(file.Path)
		}
		if entry.File != "" {
			database = filepath.Base(entry.File)
		}
		traits, _ := s.conns.drivers.TraitsOf(entry.EngineOf())
		out.Connections = append(out.Connections, connectionOut{
			Name:     entry.Name,
			Engine:   engine.Name(entry.EngineOf()),
			Database: database,
			Access:   access[entry.MCP],
			Language: traits.Language,
		})
	}
	if len(out.Connections) == 0 {
		out.Note = "No connection is turned on for AI access. In dbSelect, the owner edits a saved connection and sets its AI access to read-only, approve each write, or read and write."
	}
	return nil, out, nil
}

type listTablesIn struct {
	Connection string `json:"connection" jsonschema:"a connection's name, from list_connections"`
	Schema     string `json:"schema,omitempty" jsonschema:"only this schema; when left out, every schema but the database's own system schemas"`
}

type tableOut struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	EstimatedRows *int64   `json:"estimated_rows,omitempty"`
	Columns       []string `json:"columns,omitempty"`
	Comment       string   `json:"comment,omitempty"`
}

type schemaOut struct {
	Name   string     `json:"name"`
	Tables []tableOut `json:"tables"`
}

type listTablesOut struct {
	Schemas []schemaOut `json:"schemas"`
	Note    string      `json:"note,omitempty"`
}

func (s *Server) listTables(ctx context.Context, _ *mcp.CallToolRequest, in listTablesIn) (*mcp.CallToolResult, listTablesOut, error) {
	out := listTablesOut{Schemas: []schemaOut{}}
	err := s.call(ctx, "list_tables", in.Connection, func(ctx context.Context, db engine.DB, _ config.Connection) error {
		schemas, err := db.Catalog(ctx, in.Schema != "")
		if err != nil {
			return err
		}
		tables := 0
		for _, schema := range schemas {
			if in.Schema == "" || schema.GetName() == in.Schema {
				tables += len(schema.GetRelations())
			}
		}
		columns := in.Schema != "" || tables <= wideCatalog
		for _, schema := range schemas {
			if in.Schema != "" && schema.GetName() != in.Schema {
				continue
			}
			named := schemaOut{Name: schema.GetName(), Tables: []tableOut{}}
			for _, relation := range schema.GetRelations() {
				table := tableOut{
					Name:          relation.GetName(),
					Kind:          relationKinds[relation.GetKind()],
					EstimatedRows: estimate(relation.GetEstimatedRows()),
					Comment:       relation.GetComment(),
				}
				if columns {
					table.Columns = relation.GetColumns()
				}
				named.Tables = append(named.Tables, table)
			}
			out.Schemas = append(out.Schemas, named)
		}
		switch {
		case in.Schema != "" && len(out.Schemas) == 0:
			return fmt.Errorf("there is no schema named %q: call list_tables without a schema to see the ones there are", in.Schema)
		case !columns:
			out.Note = fmt.Sprintf("%d tables: column names are left out. Pass a schema to get them.", tables)
		}
		return nil
	})
	return nil, out, err
}

// estimate is a planner's row estimate, which is negative for a table never analyzed.
func estimate(rows float64) *int64 {
	if rows < 0 {
		return nil
	}
	return new(int64(rows))
}

type describeTableIn struct {
	Connection string `json:"connection" jsonschema:"a connection's name, from list_connections"`
	Schema     string `json:"schema" jsonschema:"the table's schema, as list_tables names it"`
	Table      string `json:"table" jsonschema:"the name of a table or a view"`
}

type columnOut struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Nullable  bool     `json:"nullable"`
	Default   string   `json:"default,omitempty"`
	Identity  string   `json:"identity,omitempty"`
	Generated string   `json:"generated,omitempty"`
	Values    []string `json:"values,omitempty" jsonschema:"the labels an enum column takes"`
	Comment   string   `json:"comment,omitempty"`
	Invisible bool     `json:"invisible,omitempty" jsonschema:"SELECT * leaves it out"`
}

type foreignKeyOut struct {
	Columns           []string `json:"columns"`
	ReferencesSchema  string   `json:"references_schema"`
	ReferencesTable   string   `json:"references_table"`
	ReferencesColumns []string `json:"references_columns"`
}

type indexOut struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique,omitempty"`
	Include []string `json:"include,omitempty"`
}

type describeTableOut struct {
	Schema        string          `json:"schema"`
	Table         string          `json:"table"`
	Kind          string          `json:"kind"`
	Comment       string          `json:"comment,omitempty"`
	EstimatedRows *int64          `json:"estimated_rows,omitempty"`
	Columns       []columnOut     `json:"columns"`
	PrimaryKey    []string        `json:"primary_key,omitempty"`
	ForeignKeys   []foreignKeyOut `json:"foreign_keys,omitempty"`
	Indexes       []indexOut      `json:"indexes,omitempty"`
	Definition    string          `json:"definition,omitempty" jsonschema:"the statement that defines a view"`
}

func (s *Server) describeTable(ctx context.Context, _ *mcp.CallToolRequest, in describeTableIn) (*mcp.CallToolResult, describeTableOut, error) {
	var out describeTableOut
	err := s.call(ctx, "describe_table", in.Connection, func(ctx context.Context, db engine.DB, _ config.Connection) error {
		relation, err := db.Relation(ctx, in.Schema, in.Table)
		if errors.Is(err, engine.ErrRelationNotFound) {
			return fmt.Errorf("there is no table or view %q in schema %q: list_tables names the ones there are", in.Table, in.Schema)
		}
		if err != nil {
			return err
		}
		out = describeTableOut{
			Schema:        relation.GetSchema(),
			Table:         relation.GetName(),
			Kind:          relationKinds[relation.GetKind()],
			Comment:       relation.GetComment(),
			EstimatedRows: estimate(relation.GetEstimatedRows()),
			Columns:       []columnOut{},
			PrimaryKey:    relation.GetPrimaryKey(),
		}
		for _, c := range relation.GetColumns() {
			out.Columns = append(out.Columns, columnOut{
				Name:      c.GetName(),
				Type:      c.GetDataType(),
				Nullable:  c.GetNullable(),
				Default:   c.GetDefaultValue(),
				Identity:  c.GetIdentity(),
				Generated: c.GetGenerated(),
				Values:    c.GetEnumLabels(),
				Comment:   c.GetComment(),
				Invisible: c.GetInvisible(),
			})
		}
		for _, constraint := range relation.GetConstraints() {
			if constraint.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
				out.ForeignKeys = append(out.ForeignKeys, foreignKeyOut{
					Columns:           constraint.GetColumns(),
					ReferencesSchema:  constraint.GetReferencedSchema(),
					ReferencesTable:   constraint.GetReferencedTable(),
					ReferencesColumns: constraint.GetReferencedColumns(),
				})
			}
		}
		for _, index := range relation.GetIndexes() {
			if !index.GetPrimary() {
				out.Indexes = append(out.Indexes, indexOut{Name: index.GetName(), Columns: index.GetColumns(), Unique: index.GetUnique(), Include: index.GetInclude()})
			}
		}
		switch relation.GetKind() {
		case dbselectv1.RelationKind_RELATION_KIND_VIEW, dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
			out.Definition = relation.GetDefinition()
		}
		return nil
	})
	return nil, out, err
}

type queryIn struct {
	Connection string `json:"connection" jsonschema:"a connection's name, from list_connections"`
	SQL        string `json:"sql" jsonschema:"one statement, in the connection's dialect"`
	MaxRows    int    `json:"max_rows,omitempty" jsonschema:"the most rows to return: 100 when left out, and never more than dbSelect's own row limit"`
}

func (s *Server) query(ctx context.Context, _ *mcp.CallToolRequest, in queryIn) (*mcp.CallToolResult, resultsOut, error) {
	out := resultsOut{Results: []*result{}}
	err := s.call(ctx, "query", in.Connection, func(ctx context.Context, db engine.DB, entry config.Connection) error {
		params := engine.ExecParams{SQL: in.SQL, MaxRows: in.MaxRows, ReadOnly: true}
		if entry.MCP == config.MCPApproveWrites && !s.refusesWrites(db) {
			return errors.New("this database cannot refuse every write in a statement that reads, so query does not run here: execute reads it too, once dbSelect's owner approves the statement")
		}
		if !engine.Has(db, dbselectv1.Capability_CAPABILITY_AI_READ_ONLY) {
			// The connection's AI login, which its owner made unable to write, is the guard: one statement runs.
			if entry.MCP != config.MCPReadOnly || entry.MCPLogin == nil {
				return errors.New("this database cannot run a statement read-only, so query does not run here: execute reads it too")
			}
			params = engine.ExecParams{SQL: in.SQL, MaxRows: in.MaxRows, Single: true}
		}
		results, err := s.run(ctx, db, params, "Raise max_rows, or narrow the query.")
		if errors.Is(err, engine.ErrManyStatements) {
			hint := "send each in a call of its own"
			if entry.MCP != config.MCPReadOnly {
				hint += ", or use execute"
			}
			return fmt.Errorf("query runs one statement, and this SQL holds more: %s", hint)
		}
		if unheld := new(engine.NotHeldError); errors.As(err, &unheld) && entry.MCP != config.MCPReadOnly {
			hint := "execute reads it too"
			if entry.MCP == config.MCPApproveWrites {
				hint += ", once dbSelect's owner approves the statement"
			}
			return fmt.Errorf("%w. %s", unheld, hint)
		}
		if err != nil {
			return err
		}
		if last := results[len(results)-1]; last.Error != "" {
			return errors.New(last.Error)
		}
		out.Results = results
		return nil
	})
	return nil, out, err
}

type executeIn struct {
	Connection string `json:"connection" jsonschema:"the name of a connection whose access is read-write or read-write-with-approval, from list_connections"`
	SQL        string `json:"sql" jsonschema:"one or more statements, in the connection's dialect"`
}

// resultsOut is what query and execute return.
type resultsOut struct {
	Results []*result `json:"results" jsonschema:"each result set of each statement that ran, in order, and a statement that returned none as one; the last carries an error when its statement was refused"`
}

func (s *Server) execute(ctx context.Context, req *mcp.CallToolRequest, in executeIn) (*mcp.CallToolResult, resultsOut, error) {
	out := resultsOut{Results: []*result{}}
	run := func(ctx context.Context, db engine.DB, sql string) error {
		more := fmt.Sprintf("execute returns at most %d rows of a result set: read the rest with query, which takes max_rows, or narrow the statement.", defaultRows)
		results, err := s.run(ctx, db, engine.ExecParams{SQL: sql}, more)
		if err != nil {
			return err
		}
		out.Results = results
		return nil
	}
	var err error
	if s.asksFirst(in.Connection) {
		start := time.Now()
		err = s.executeApproved(ctx, req, in, func(ctx context.Context, db engine.DB, sql string) ([]approval.Outcome, error) {
			err := run(ctx, db, sql)
			return outcomes(out.Results), err
		})
		s.logCall(ctx, toolExecute, in.Connection, start, err)
	} else {
		err = s.call(ctx, toolExecute, in.Connection, func(ctx context.Context, db engine.DB, entry config.Connection) error {
			if entry.MCP != config.MCPReadWrite {
				return fmt.Errorf("%q is read-only for AI clients. Its owner can set its AI access to read and write in dbSelect; query reads it", entry.Name)
			}
			return run(ctx, db, in.SQL)
		})
	}
	if err != nil || out.Results[len(out.Results)-1].Error == "" {
		return nil, out, err
	}
	// The SDK leaves the output off an error result, and the model needs what ran and the error.
	data, err := json.Marshal(out)
	if err != nil {
		return nil, out, err
	}
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: string(data)}},
		StructuredContent: json.RawMessage(data),
	}, out, nil
}

// asksFirst reports a saved connection whose writes wait for a person. The access is read again before a write runs.
func (s *Server) asksFirst(name string) bool {
	entry, ok := s.store.Config().Connection(name)
	return ok && entry.MCP == config.MCPApproveWrites
}

// executeApproved opens the connection, puts the SQL to the person, and runs what they approve. The request timeout
// bounds the run alone: a person takes longer than a database may.
func (s *Server) executeApproved(ctx context.Context, req *mcp.CallToolRequest, in executeIn, run func(ctx context.Context, db engine.DB, sql string) ([]approval.Outcome, error)) error {
	if strings.TrimSpace(in.SQL) == "" {
		return errors.New("the SQL holds no statement")
	}
	db, entry, err := s.conns.get(ctx, in.Connection, toWrite)
	if err != nil {
		return err
	}
	if entry.MCP != config.MCPApproveWrites {
		return s.unapproved(entry.Name, approval.ErrChanged)
	}
	ask := approval.Request{Kind: dbselectv1.ApprovalKind_APPROVAL_KIND_STATEMENTS, Text: in.SQL}
	return s.approved(ctx, req, toWrite, db, entry, ask, func(ctx context.Context, db engine.DB, sql string) ([]approval.Outcome, error) {
		var ran []approval.Outcome
		err := s.bounded(ctx, db, func(ctx context.Context) error {
			var err error
			ran, err = run(ctx, db, sql)
			return err
		})
		return ran, err
	})
}

// refusesWrites reports a database that refuses every write in a statement run read-only. Where one writes all the
// same, as a sequence, a catalog, or a cluster's setting lets it, a read cannot be told from a write, and a person is
// asked for both.
func (s *Server) refusesWrites(db engine.DB) bool {
	return s.conns.drivers.SupportsFully(db.Info().Engine, dbselectv1.Capability_CAPABILITY_AI_READ_ONLY)
}

// outcomes are what each statement of results did, for the record: no row, and one entry a statement.
func outcomes(results []*result) []approval.Outcome {
	var out []approval.Outcome
	for _, r := range results {
		if len(out) == 0 || out[len(out)-1].Statement != r.Statement {
			out = append(out, approval.Outcome{Statement: r.Statement})
		}
		o := &out[len(out)-1]
		o.Command, o.Error = r.Command, r.Error
		o.RowsAffected += r.RowsAffected
	}
	return out
}

// run executes SQL on db within dbSelect's row limit, which is also where a statement and its count stop, and
// returns each statement's result. A statement stopped by the timeout or a lost connection is the last, with
// its error. more is what a result's note tells the client to change to see the rows past p.MaxRows.
func (s *Server) run(ctx context.Context, db engine.DB, p engine.ExecParams, more string) ([]*result, error) {
	cfg := s.store.Config()
	if p.MaxRows <= 0 {
		p.MaxRows = defaultRows
	}
	p.MaxRows = min(p.MaxRows, cfg.MaxQueryRows)
	p.CountLimit = cfg.MaxQueryRows
	collected := collector{limit: cfg.MaxQueryRows, maxRows: p.MaxRows, more: more}
	// MCP has no session, so a call runs on a console of its own: nothing it sets, locks, or leaves open is
	// there for the next.
	err := engine.Run(ctx, db, p, collected.send)
	var unheld *engine.NotHeldError
	switch {
	case errors.As(err, &unheld):
		return nil, unheld
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		err = fmt.Errorf("the SQL ran past dbSelect's request timeout of %s and was stopped. %s", cfg.QueryTimeout, setting("Request timeout", "queryTimeout"))
	case errors.Is(context.Cause(ctx), errStopped):
		err = errStopped
	case errors.Is(err, engine.ErrEmptyQuery):
		return nil, errors.New("the SQL holds no statement")
	case err != nil && len(collected.results) > 0:
		err = refusalOf(db, err)
	}
	return collected.ended(err)
}

// call opens the saved connection called name and runs fn on it, under the config's query timeout.
func (s *Server) call(ctx context.Context, tool, name string, fn func(ctx context.Context, db engine.DB, entry config.Connection) error) error {
	start := time.Now()
	db, entry, err := s.conns.get(ctx, name, toRead)
	if err == nil {
		err = s.bounded(ctx, db, func(ctx context.Context) error { return fn(ctx, db, entry) })
	}
	s.logCall(ctx, tool, name, start, err)
	return err
}

// bounded runs fn under the config's query timeout, and answers a refusal of db's in its words.
func (s *Server) bounded(ctx context.Context, db engine.DB, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.store.Config().QueryTimeout.Std())
	defer cancel()
	err := fn(ctx)
	if err != nil {
		return refusalOf(db, err)
	}
	return nil
}

// refusalOf is err in db's words where db refused, and err as it is where it did not.
func refusalOf(db engine.DB, err error) error {
	if qe := db.Describe(err); qe != nil {
		return errors.New(errorText(qe))
	}
	return err
}

// logCall logs a tool's call on a connection, from start to its answer.
func (s *Server) logCall(ctx context.Context, tool, connection string, start time.Time, err error) {
	s.l.InfoContext(ctx, "MCP tool called",
		"tool", tool,
		"connection", connection,
		"duration", time.Since(start).Round(time.Millisecond).String(),
		"failed", err != nil,
	)
}
