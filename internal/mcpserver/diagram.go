package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Server) addDiagramTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "schema_diagram",
		Title: "Write a schema's ER diagram",
		Description: "Write a schema's ER diagram as text: Mermaid's erDiagram, which GitHub, GitLab, and most Markdown viewers draw, PlantUML, or DBML, the text language of dbdiagram.io. " +
			"Each table with every column, its type, and its primary and foreign key columns marked; each foreign key a relationship, " +
			"one where a key column may be NULL optional, and a key to another schema's table ending at an entity named schema.table. " +
			"DBML holds more of the schema: defaults, indexes, checks, comments, and what a key does on delete, with what DBML cannot say listed in a comment at its top. " +
			"Name tables to write only those and the keys among them. Paste text into a document as it is.",
		Annotations: reads("Write a schema's ER diagram"),
	}, s.schemaDiagram)
}

type schemaDiagramIn struct {
	Connection string   `json:"connection" jsonschema:"the connection, from list_connections"`
	Schema     string   `json:"schema" jsonschema:"the schema, as list_tables names it"`
	Format     string   `json:"format,omitempty" jsonschema:"mermaid, the default, plantuml, or dbml"`
	Tables     []string `json:"tables,omitempty" jsonschema:"the schema's tables to write; every table where empty"`
}

type schemaDiagramOut struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty" jsonschema:"the diagram holds the schema's first tables by name alone, since this database's catalog is read a table at a time"`
}

var diagramFormats = map[string]dbselectv1.DiagramFormat{
	"":         dbselectv1.DiagramFormat_DIAGRAM_FORMAT_MERMAID,
	"mermaid":  dbselectv1.DiagramFormat_DIAGRAM_FORMAT_MERMAID,
	"plantuml": dbselectv1.DiagramFormat_DIAGRAM_FORMAT_PLANTUML,
	"dbml":     dbselectv1.DiagramFormat_DIAGRAM_FORMAT_DBML,
}

func (s *Server) schemaDiagram(ctx context.Context, _ *mcp.CallToolRequest, in schemaDiagramIn) (*mcp.CallToolResult, schemaDiagramOut, error) {
	var out schemaDiagramOut
	format, ok := diagramFormats[in.Format]
	if !ok {
		return nil, out, fmt.Errorf("format is mermaid, plantuml, or dbml, not %q", in.Format)
	}
	err := s.call(ctx, "schema_diagram", in.Connection, func(ctx context.Context, db engine.DB, _ config.Connection) error {
		diagrammer, ok := db.(engine.SchemaDiagrammer)
		if !ok {
			return fmt.Errorf("dbSelect draws no ER diagram on %s: it has no foreign keys there", engine.Name(db.Info().Engine))
		}
		if format == dbselectv1.DiagramFormat_DIAGRAM_FORMAT_DBML {
			listed, whole, err := engine.ReadWhole(ctx, db, in.Schema)
			if errors.Is(err, engine.ErrSchemaNotFound) {
				return fmt.Errorf("%q has no schema named %q: list_tables names the ones there are", in.Connection, in.Schema)
			}
			if err != nil {
				return err
			}
			out.Text, _, err = engine.DBMLText(whole, listed, in.Tables, engine.ComparisonOf(db), engine.WordsOf(db))
			return err
		}
		d, err := diagrammer.SchemaDiagram(ctx, in.Schema)
		if err != nil {
			return err
		}
		if len(d.GetTables()) == 0 {
			return fmt.Errorf("%s has no tables: list_tables names a connection's schemas", in.Schema)
		}
		text, err := engine.DiagramText(d, in.Schema, in.Tables, format)
		if err != nil {
			return err
		}
		out = schemaDiagramOut{Text: text, Truncated: d.GetTruncated()}
		return nil
	})
	return nil, out, err
}
