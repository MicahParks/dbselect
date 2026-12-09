package elasticsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// resolved is _resolve/index's answer: the open indices that are not hidden, the aliases, and the data streams.
type resolved struct {
	Indices []struct {
		Name       string   `json:"name"`
		Attributes []string `json:"attributes"`
		// DataStream is the data stream an index backs, which the catalog lists in its place.
		DataStream string `json:"data_stream"`
	} `json:"indices"`
	Aliases []struct {
		Name    string   `json:"name"`
		Indices []string `json:"indices"`
	} `json:"aliases"`
	DataStreams []struct {
		Name           string   `json:"name"`
		BackingIndices []string `json:"backing_indices"`
	} `json:"data_streams"`
}

// relation is one of the catalog's: an index, an alias, or a data stream, and the indices it reads.
type relation struct {
	name    string
	kind    dbselectv1.RelationKind
	indices []string
}

func (d *DB) resolve(ctx context.Context, pattern string) ([]relation, error) {
	var r resolved
	path := "/_resolve/index/" + url.PathEscape(pattern) + "?expand_wildcards=open"
	if _, err := d.client.do(ctx, request{method: http.MethodGet, path: path}, &r); err != nil {
		return nil, fmt.Errorf("failed to list the indices: %w", err)
	}
	var out []relation
	for _, i := range r.Indices {
		if i.DataStream != "" || slices.Contains(i.Attributes, "hidden") || strings.HasPrefix(i.Name, ".") {
			continue
		}
		out = append(out, relation{name: i.Name, kind: dbselectv1.RelationKind_RELATION_KIND_TABLE, indices: []string{i.Name}})
	}
	for _, a := range r.Aliases {
		out = append(out, relation{name: a.Name, kind: dbselectv1.RelationKind_RELATION_KIND_VIEW, indices: a.Indices})
	}
	for _, s := range r.DataStreams {
		out = append(out, relation{name: s.Name, kind: dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE, indices: s.BackingIndices})
	}
	slices.SortFunc(out, func(a, b relation) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// property is a field of a mapping: its type, an object's fields, and the fields a value is also indexed as.
type property struct {
	Type       string              `json:"type"`
	Properties map[string]property `json:"properties"`
	Fields     map[string]property `json:"fields"`
}

// mapping is one index's: its fields, and the runtime fields Elasticsearch computes at search time.
type mapping struct {
	Properties map[string]property `json:"properties"`
	Runtime    map[string]property `json:"runtime"`
}

// field is one field of a relation's mappings, by its dotted name.
type field struct {
	name string
	// typ is the mapping's type, object for an object of fields.
	typ string
	// top is a field of the document itself, not of an object.
	top bool
	// leaf is a field Elasticsearch's SQL selects: not an object, not of a nested object, not a multi-field.
	leaf bool
	// keyword is a text field's keyword multi-field, which a pattern matches in place of the analyzed text.
	keyword string
	// multi are the field's multi-fields, as the comment names them.
	multi []string
}

// fieldsOf walks a mapping in name order, which is how Elasticsearch returns it.
func fieldsOf(m mapping) []field {
	var out []field
	var walk func(prefix string, props map[string]property, top, nested bool)
	walk = func(prefix string, props map[string]property, top, nested bool) {
		names := make([]string, 0, len(props))
		for name := range props {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			p := props[name]
			f := field{name: prefix + name, typ: p.Type, top: top}
			if f.typ == "" {
				f.typ = "object"
			}
			inside := nested || f.typ == "nested"
			f.leaf = !inside && f.typ != "object"
			subs := make([]string, 0, len(p.Fields))
			for sub := range p.Fields {
				subs = append(subs, sub)
			}
			slices.Sort(subs)
			for _, sub := range subs {
				t := p.Fields[sub].Type
				f.multi = append(f.multi, sub+" ("+t+")")
				if t == "keyword" && f.keyword == "" {
					f.keyword = f.name + "." + sub
				}
			}
			out = append(out, f)
			if len(p.Properties) > 0 {
				walk(f.name+".", p.Properties, false, inside)
			}
		}
	}
	walk("", m.Properties, true, false)
	walk("", m.Runtime, true, false)
	return out
}

// merged is the fields of a relation's indices, the first index's type kept where two differ.
func merged(mappings []mapping) []field {
	var out []field
	seen := map[string]bool{}
	for _, m := range mappings {
		for _, f := range fieldsOf(m) {
			if !seen[f.name] {
				seen[f.name] = true
				out = append(out, f)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b field) int { return strings.Compare(a.name, b.name) })
	return out
}

// mappings reads the mappings of the indices a pattern names, by index, and each one's JSON as the server wrote
// it.
func (d *DB) mappings(ctx context.Context, pattern string) (map[string]mapping, map[string]json.RawMessage, error) {
	var answer map[string]struct {
		Mappings json.RawMessage `json:"mappings"`
	}
	path := "/" + url.PathEscape(pattern) + "/_mapping?expand_wildcards=open"
	if pattern == "" {
		path = "/_mapping"
	}
	if _, err := d.client.do(ctx, request{method: http.MethodGet, path: path}, &answer); err != nil {
		return nil, nil, err
	}
	out := make(map[string]mapping, len(answer))
	raw := make(map[string]json.RawMessage, len(answer))
	for index, a := range answer {
		var m mapping
		if err := json.Unmarshal(a.Mappings, &m); err != nil {
			return nil, nil, fmt.Errorf("failed to read the mapping of %s: %w", index, err)
		}
		out[index], raw[index] = m, a.Mappings
	}
	return out, raw, nil
}

// openSearchTypes are the mapping's types OpenSearch's SQL reads: a field of another, unsigned_long among them, is
// left out of its SELECT *.
var openSearchTypes = map[string]bool{
	"text": true, "keyword": true, "ip": true, "geo_point": true, "binary": true, "date": true, "date_nanos": true,
	"object": true, "nested": true, "byte": true, "short": true, "integer": true, "long": true, "half_float": true,
	"float": true, "scaled_float": true, "double": true, "boolean": true,
}

// columns are what a browse of the relation shows, as each SQL's SELECT * does: on Elasticsearch the fields its SQL
// selects, an object's by their dotted names; on OpenSearch the document's own fields of a type it reads, an object
// a JSON value.
func (d *DB) columns(fields []field) []field {
	var out []field
	for _, f := range fields {
		if d.openSearch() && f.top && openSearchTypes[f.typ] || !d.openSearch() && f.leaf {
			out = append(out, f)
		}
	}
	return out
}

func names(fields []field) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = f.name
	}
	return out
}

// Catalog is the cluster as one schema, named for it, of its open indices that are not hidden, its aliases, and
// its data streams. Hidden and system indices are left out even with includeSystem: neither SQL lists them.
func (d *DB) Catalog(ctx context.Context, _ bool) ([]*dbselectv1.Schema, error) {
	rels, err := d.resolve(ctx, "*")
	if err != nil {
		return nil, err
	}
	all, _, err := d.mappings(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("failed to read the mappings: %w", err)
	}
	out := make([]*dbselectv1.Relation, 0, len(rels))
	for _, r := range rels {
		ms := make([]mapping, 0, len(r.indices))
		for _, index := range r.indices {
			if m, ok := all[index]; ok {
				ms = append(ms, m)
			}
		}
		out = append(out, dbselectv1.Relation_builder{
			Name:          proto.String(r.name),
			Kind:          r.kind.Enum(),
			EstimatedRows: proto.Float64(-1),
			Columns:       names(d.columns(merged(ms))),
		}.Build())
	}
	return []*dbselectv1.Schema{dbselectv1.Schema_builder{
		Name:      proto.String(d.info.DefaultSchema),
		Relations: out,
	}.Build()}, nil
}

// found is a relation of the catalog by its name, ErrRelationNotFound where the schema is not the cluster's or no
// index, alias, or data stream has the name.
func (d *DB) found(ctx context.Context, schema, name string) (relation, []field, map[string]json.RawMessage, error) {
	if schema != d.info.DefaultSchema || name == "" || strings.ContainsAny(name, "*,") {
		return relation{}, nil, nil, engine.ErrRelationNotFound
	}
	rels, err := d.resolve(ctx, name)
	var refused *httpError
	if errors.As(err, &refused) && refused.status == http.StatusNotFound {
		return relation{}, nil, nil, engine.ErrRelationNotFound
	}
	if err != nil {
		return relation{}, nil, nil, err
	}
	i := slices.IndexFunc(rels, func(r relation) bool { return r.name == name })
	if i < 0 {
		return relation{}, nil, nil, engine.ErrRelationNotFound
	}
	all, raw, err := d.mappings(ctx, name)
	if err != nil {
		return relation{}, nil, nil, err
	}
	ms := make([]mapping, 0, len(rels[i].indices))
	for _, index := range rels[i].indices {
		if m, ok := all[index]; ok {
			ms = append(ms, m)
		}
	}
	return rels[i], merged(ms), raw, nil
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	rel, fields, raw, err := d.found(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	cols := d.columns(fields)
	details := make([]*dbselectv1.ColumnDetails, len(cols))
	for i, f := range cols {
		c := dbselectv1.ColumnDetails_builder{
			Name:     proto.String(f.name),
			Ordinal:  proto.Uint32(uint32(i + 1)),
			DataType: proto.String(f.typ),
			Category: categoryOf(f.typ).Enum(),
			Nullable: proto.Bool(true),
		}
		if len(f.multi) > 0 {
			c.Comment = proto.String("also indexed as " + strings.Join(f.multi, ", "))
		}
		details[i] = c.Build()
	}
	return dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          rel.kind.Enum(),
		EstimatedRows: proto.Float64(-1),
		Columns:       details,
		Definition:    proto.String(definition(rel, raw)),
	}.Build(), nil
}

// definition is the REST request that makes the relation, as Kibana's and OpenSearch Dashboards' consoles take it:
// an index's mapping, an alias's indices, a data stream's name, which its index template's mapping follows.
func definition(rel relation, raw map[string]json.RawMessage) string {
	switch rel.kind {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		actions := make([]map[string]map[string]string, len(rel.indices))
		for i, index := range rel.indices {
			actions[i] = map[string]map[string]string{"add": {"index": index, "alias": rel.name}}
		}
		b, _ := json.MarshalIndent(map[string]any{"actions": actions}, "", "  ")
		return "POST /_aliases\n" + string(b)
	case dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE:
		return "PUT /_data_stream/" + rel.name
	}
	m, ok := raw[rel.name]
	if !ok {
		return ""
	}
	var b bytes.Buffer
	if err := json.Indent(&b, []byte(`{"mappings":`+string(m)+`}`), "", "  "); err != nil {
		return ""
	}
	return "PUT /" + rel.name + "\n" + b.String()
}
