package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Server) addCompareTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "compare_schemas",
		Title: "Compare two schemas",
		Description: "Compare two schemas of one engine, of one connection or of two, and list what the target lacks, has more of, or has otherwise than the source: " +
			"tables with their columns, keys, foreign keys, checks, indexes, comments, and triggers, views, sequences, and functions, procedures, and packages with " +
			"their source. Each difference says whether dbSelect can " +
			"apply it, and why not. statements are the DDL that would make the target the source, in the order it would run. Applies nothing: " +
			"execute runs statements on a read-write connection.",
		Annotations: reads("Compare two schemas"),
	}, s.compareSchemas)
}

type compareSchemasIn struct {
	SourceConnection string `json:"source_connection" jsonschema:"the connection of the schema to match, from list_connections"`
	SourceSchema     string `json:"source_schema" jsonschema:"that schema, as list_tables names it"`
	TargetConnection string `json:"target_connection" jsonschema:"the connection of the schema the statements would change: the source's own for two schemas of one database"`
	TargetSchema     string `json:"target_schema" jsonschema:"that schema"`
}

type differenceOut struct {
	ObjectKind  string `json:"object_kind" jsonschema:"table, view, sequence, function, procedure, or package"`
	Object      string `json:"object"`
	Part        string `json:"part,omitempty" jsonschema:"the column, key, index, trigger, query, or comment that differs; empty for the object itself"`
	Action      string `json:"action" jsonschema:"what the target needs: add, change, drop, or rename"`
	Source      string `json:"source,omitempty" jsonschema:"what the source has"`
	Target      string `json:"target,omitempty" jsonschema:"what the target has"`
	Applicable  bool   `json:"applicable" jsonschema:"whether statements make this difference"`
	Reason      string `json:"reason,omitempty" jsonschema:"why it is not applicable"`
	Destructive bool   `json:"destructive,omitempty" jsonschema:"a drop, or a change that may lose data"`
}

type compareSchemasOut struct {
	Differences []differenceOut `json:"differences"`
	Statements  []string        `json:"statements" jsonschema:"the DDL of every applicable difference, drops included, in the order it would run"`
	Uncompared  []uncomparedOut `json:"uncompared,omitempty" jsonschema:"the routines of either side that are not compared"`
	Warnings    []string        `json:"warnings,omitempty" jsonschema:"what the statements lose, or leave to be done"`
}

type uncomparedOut struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func (s *Server) compareSchemas(ctx context.Context, _ *mcp.CallToolRequest, in compareSchemasIn) (*mcp.CallToolResult, compareSchemasOut, error) {
	out := compareSchemasOut{Differences: []differenceOut{}, Statements: []string{}}
	err := s.call(ctx, "compare_schemas", in.SourceConnection, func(ctx context.Context, source engine.DB, _ config.Connection) error {
		target := source
		if in.TargetConnection != in.SourceConnection {
			db, _, err := s.conns.get(ctx, in.TargetConnection, toRead)
			if err != nil {
				return err
			}
			target = db
		}
		if from, to := source.Info().Engine, target.Info().Engine; from != to {
			return fmt.Errorf("compare_schemas compares two schemas of one engine, and %q is %s and %q %s", in.SourceConnection, engine.Name(from), in.TargetConnection, engine.Name(to))
		}
		comparer, ok := target.(engine.SchemaComparer)
		if !ok {
			return fmt.Errorf("dbSelect does not compare schemas on %s", engine.Name(target.Info().Engine))
		}
		var from, to *engine.SchemaSnapshot
		g, gctx := crash.WithContext(ctx)
		g.Go(func() (err error) {
			from, err = snapshot(gctx, source, in.SourceConnection, in.SourceSchema)
			return err
		})
		g.Go(func() (err error) {
			to, err = snapshot(gctx, target, in.TargetConnection, in.TargetSchema)
			return err
		})
		if err := g.Wait(); err != nil {
			return err
		}
		differences := engine.Compare(from, to, comparer.Comparison())
		stmts, unplanned := plan(ctx, target, in.TargetSchema, differences)
		for _, d := range differences {
			reason, failed := unplanned[d]
			if !failed {
				reason = d.GetReason()
			}
			out.Differences = append(out.Differences, differenceOut{
				ObjectKind:  strings.ToLower(strings.TrimPrefix(d.GetObjectKind().String(), "SCHEMA_OBJECT_KIND_")),
				Object:      d.GetObject(),
				Part:        d.GetPart(),
				Action:      strings.ToLower(strings.TrimPrefix(d.GetAction().String(), "DIFFERENCE_ACTION_")),
				Source:      d.GetSourceText(),
				Target:      d.GetTargetText(),
				Applicable:  d.HasChange() && !failed,
				Reason:      reason,
				Destructive: d.GetDestructive(),
			})
		}
		for _, r := range engine.UncomparedRoutines(from, to) {
			out.Uncompared = append(out.Uncompared, uncomparedOut{Name: r.GetName(), Reason: r.GetReason()})
		}
		out.Statements, out.Warnings = engine.Displays(stmts), append(engine.Warnings(stmts), engine.Cautions(stmts)...)
		return nil
	})
	return nil, out, err
}

// snapshot is one side of a compare.
func snapshot(ctx context.Context, db engine.DB, connection, schema string) (*engine.SchemaSnapshot, error) {
	_, s, err := engine.ReadCompared(ctx, db, schema)
	if errors.Is(err, engine.ErrSchemaNotFound) {
		return nil, fmt.Errorf("%q has no schema named %q: list_tables names the ones there are", connection, schema)
	}
	return s, err
}

// plan is the statements of every applicable difference, in the order they run. Where they cannot be planned
// together, each is added in turn, and one that cannot be planned with those before it, as SQLite's rebuild on a
// connection opened read-only, is left out with why.
func plan(ctx context.Context, db engine.DB, schema string, differences []*dbselectv1.SchemaDifference) ([]engine.Statement, map[*dbselectv1.SchemaDifference]string) {
	var changes []*dbselectv1.SchemaChange
	for _, d := range differences {
		if d.HasChange() {
			changes = append(changes, d.GetChange())
		}
	}
	unplanned := map[*dbselectv1.SchemaDifference]string{}
	if len(changes) == 0 {
		return nil, unplanned
	}
	stmts, err := engine.PlanSchema(ctx, db, schema, changes)
	if err == nil {
		return stmts, unplanned
	}
	changes = changes[:0]
	for _, d := range differences {
		if !d.HasChange() {
			continue
		}
		tried, err := engine.PlanSchema(ctx, db, schema, append(changes, d.GetChange()))
		if err != nil {
			if qe := db.Describe(err); qe != nil {
				err = errors.New(errorText(qe))
			}
			unplanned[d] = "it cannot be planned on this connection: " + err.Error()
			continue
		}
		changes, stmts = append(changes, d.GetChange()), tried
	}
	if len(changes) == 0 {
		return nil, unplanned
	}
	return stmts, unplanned
}
