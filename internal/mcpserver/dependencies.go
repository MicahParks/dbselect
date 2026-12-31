package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Server) addDependencyTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "list_dependencies",
		Title: "List what uses an object",
		Description: "List what uses a table, a view, one of their columns, or a routine, or what it uses: views, foreign keys, triggers, routines, indexes, checks, and generated columns, " +
			"one level at a time. Each entry says whether the database records it or its name only stands in the source, which can be mistaken. An empty list is never proof that nothing " +
			"uses the object: the answer says what could not be read, and code outside the database is not looked at. With if_dropped or if_type, each entry says what that change would do to it. Changes nothing.",
		Annotations: reads("List what uses an object"),
	}, s.listDependencies)
}

type listDependenciesIn struct {
	Connection string `json:"connection" jsonschema:"a connection's name, from list_connections"`
	Schema     string `json:"schema" jsonschema:"the object's schema, as list_tables names it"`
	Object     string `json:"object" jsonschema:"a table, a view, or a routine; an overloaded routine with its argument types, as in total(integer)"`
	Column     string `json:"column,omitempty" jsonschema:"only what uses this column of the table or view"`
	Direction  string `json:"direction,omitempty" jsonschema:"used_by, the default, for what uses the object, or uses for what it uses"`
	IfDropped  bool   `json:"if_dropped,omitempty" jsonschema:"say what dropping the object, or the column, would do to each entry"`
	IfType     string `json:"if_type,omitempty" jsonschema:"say what giving the column this type would do to each entry"`
}

type dependencyOut struct {
	Kind     string   `json:"kind"`
	Schema   string   `json:"schema,omitempty"`
	Table    string   `json:"table,omitempty" jsonschema:"the table a key, an index, a trigger, or a generated column is on"`
	Name     string   `json:"name"`
	Columns  []string `json:"columns,omitempty" jsonschema:"the columns it uses, where they are known"`
	Evidence string   `json:"evidence" jsonschema:"recorded by the database, or named in its source, which can be mistaken"`
	Effect   string   `json:"effect,omitempty" jsonschema:"what the change asked of would do: stops the change, goes with it, is left broken, or may break; none for one it leaves as it is"`
	Note     string   `json:"note,omitempty"`
}

type listDependenciesOut struct {
	Dependencies []dependencyOut `json:"dependencies"`
	NotRead      []string        `json:"not_read,omitempty" jsonschema:"what this login could not read, so the list may be short"`
	Note         string          `json:"note"`
}

var dependencyEffects = map[dbselectv1.DependencyEffect]string{
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS:   "stops the change",
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES:    "goes with it",
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS:  "is left broken",
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN: "may break",
}

func (s *Server) listDependencies(ctx context.Context, _ *mcp.CallToolRequest, in listDependenciesIn) (*mcp.CallToolResult, listDependenciesOut, error) {
	out := listDependenciesOut{Dependencies: []dependencyOut{}}
	err := s.call(ctx, "list_dependencies", in.Connection, func(ctx context.Context, db engine.DB, _ config.Connection) error {
		if _, ok := db.(engine.DependencyReader); !ok {
			return fmt.Errorf("dbSelect does not list dependencies on %s", engine.Name(db.Info().Engine))
		}
		q := engine.DependencyQuery{Column: in.Column, Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY}
		switch in.Direction {
		case "", "used_by":
		case "uses":
			q.Direction = dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
		default:
			return fmt.Errorf("direction is used_by or uses, not %q", in.Direction)
		}
		changes := in.IfDropped || in.IfType != ""
		switch {
		case in.IfDropped && in.IfType != "":
			return errors.New("ask with if_dropped or with if_type, not both")
		case in.IfType != "" && in.Column == "":
			return errors.New("if_type is a column's new type: name the column")
		case changes && in.Direction == "uses":
			return errors.New("a change's effect is on what uses the object: ask with direction used_by")
		case in.Column != "" && in.Direction == "uses":
			return errors.New("what an object uses is listed for the whole object: leave column out")
		}
		q.Change = engine.DependencyChange{Drop: in.IfDropped, DataType: in.IfType}
		object, err := s.dependencyObject(ctx, db, in.Schema, in.Object, in.Column)
		if err != nil {
			return err
		}
		q.Object = object
		level, err := engine.ListDependencies(ctx, db, q)
		if errors.Is(err, engine.ErrRelationNotFound) && in.Column != "" {
			return fmt.Errorf("%q has no column %q: describe_table names the ones there are", in.Object, in.Column)
		}
		if err != nil {
			return err
		}
		for _, d := range level.GetDependencies() {
			o := d.GetObject()
			entry := dependencyOut{
				Kind:     dependencyKind(o),
				Schema:   o.GetSchema(),
				Table:    o.GetTable(),
				Name:     o.GetName(),
				Columns:  d.GetColumns(),
				Evidence: "recorded",
				Effect:   dependencyEffects[d.GetEffect()],
				Note:     d.GetNote(),
			}
			if o.GetId() != "" {
				entry.Name = o.GetId()
			}
			if d.GetEvidence() == dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED {
				entry.Evidence = "named in its source"
			}
			out.Dependencies = append(out.Dependencies, entry)
		}
		out.NotRead = level.GetUnread()
		out.Note = strings.TrimSpace("Only this database was read, and no code outside it. " + level.GetNotSeen())
		if len(out.Dependencies) == 0 {
			out.Note = "None was found, which is not proof that there is none. " + out.Note
		}
		return nil
	})
	return nil, out, err
}

func dependencyKind(o *dbselectv1.DependencyObject) string {
	if o.GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER {
		return o.GetType()
	}
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(o.GetKind().String(), "DEPENDENCY_KIND_"), "_", " "))
}

// dependencyObject finds an object by its name: a table or a view, or else a routine by its name or its id.
func (s *Server) dependencyObject(ctx context.Context, db engine.DB, schema, name, column string) (*dbselectv1.DependencyObject, error) {
	relation, err := db.Relation(ctx, schema, name)
	if err == nil {
		return engine.RelationObject(relation.GetSchema(), relation.GetName(), relation.GetKind()), nil
	}
	missing := fmt.Errorf("there is no table, view, or routine %q in schema %q: list_tables names the tables and views there are", name, schema)
	if !errors.Is(err, engine.ErrRelationNotFound) && !errors.Is(err, engine.ErrSchemaNotFound) {
		return nil, err
	}
	if _, ok := db.(engine.RoutineReader); !ok || column != "" {
		return nil, missing
	}
	schemas, err := db.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	var found []*dbselectv1.DependencyObject
	var ids []string
	add := func(named, id string, kind dbselectv1.RoutineKind) {
		if id != "" && (id == name || named == name) {
			found, ids = append(found, engine.RoutineObject(schema, named, id, kind)), append(ids, id)
		}
	}
	for _, of := range schemas {
		if of.GetName() != schema {
			continue
		}
		for _, r := range of.GetRoutines() {
			add(r.GetName(), r.GetId(), r.GetKind())
		}
		for _, p := range of.GetPackages() {
			add(p.GetName(), p.GetName(), dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE)
		}
	}
	if at := slices.Index(ids, name); at >= 0 {
		return found[at], nil
	}
	switch len(found) {
	case 0:
		return nil, missing
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("schema %q has %d routines named %q: ask for one of %s", schema, len(found), name, strings.Join(ids, ", "))
}
