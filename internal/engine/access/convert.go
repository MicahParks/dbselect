package access

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.ConvertSource = (*converted)(nil)

// timeAlone is the type a conversion reads a Date/Time column of times alone as, which Access has no name for.
const timeAlone = "Time of day"

// converted is the file as a conversion reads it: its tables as another database can make them, and the rest listed.
type converted struct{ *DB }

func (d *DB) ConvertSource(context.Context, string) (engine.ConvertSource, error) {
	return &converted{d}, nil
}

func (*converted) ColumnType(name string) (engine.ColumnType, engine.DataColumn, bool) {
	t, ok := typeNamed(name)
	return t, dataOf(t), ok
}

// Carry has nothing to carry: each of Access's types is one every database has.
func (*converted) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	return engine.ColumnType{}, c, "", false
}

// Folded is every column of text: Access takes no notice of case in any.
func (d *converted) Folded(context.Context, string) (map[[2]string]bool, error) {
	out := map[[2]string]bool{}
	for _, t := range d.source.tables {
		for i := range t.Table.Columns {
			if c := t.Table.Columns[i].Type; c == accessfile.ShortText || c == accessfile.LongText {
				out[[2]string{t.name, t.columns[i].Name}] = true
			}
		}
	}
	return out, nil
}

// Relation is a table without what Access does not hold its rows to, which Remains lists, and with each default in the
// SQL databases share, where it has one.
func (d *converted) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	r, err := d.DB.Relation(ctx, schema, name)
	if err != nil || r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE {
		return r, err
	}
	t, err := d.table(schema, name)
	if err != nil {
		return nil, err
	}
	loose := map[string]bool{}
	for _, l := range d.source.loose(t) {
		loose[l.GetName()] = true
	}
	r.SetIndexes(slices.DeleteFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool { return covered(r, i) != "" }))
	r.SetConstraints(slices.DeleteFunc(r.GetConstraints(), func(c *dbselectv1.Constraint) bool {
		return c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK || loose[c.GetName()]
	}))
	if t.of == nil {
		r.SetComment(t.Description)
	}
	for i, out := range r.GetColumns() {
		c := &t.Table.Columns[i]
		out.SetComment(c.Description)
		if out.GetDefaultValue() != "" {
			out.SetDefaultValue(inSQL(c.Default, c.Type))
		}
		if t.Times(i) {
			out.SetDataType(timeAlone)
		}
		if c.Type == accessfile.Complex {
			// Its number is the row's place among values kept apart, and none a new row has to bring.
			out.ClearIdentity()
		}
	}
	return r, nil
}

// covered names another index of the table on the same columns that holds rows to as much, empty where i is the first
// such: Access makes one on every column whose name ends in ID, beside the primary key's own, and Oracle takes one alone.
func covered(r *dbselectv1.RelationDetails, i *dbselectv1.Index) string {
	stands := func(i *dbselectv1.Index) int {
		switch {
		case i.GetPrimary():
			return 2
		case i.GetUnique():
			return 1
		}
		return 0
	}
	before := true
	for _, other := range r.GetIndexes() {
		if other.GetName() == i.GetName() {
			before = false
			continue
		}
		if slices.Equal(other.GetColumns(), i.GetColumns()) && (stands(other) > stands(i) || before && stands(other) == stands(i)) {
			return other.GetName()
		}
	}
	return ""
}

func (d *converted) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	out, err := d.DB.DataTable(ctx, schema, name)
	if err != nil {
		return out, err
	}
	t, err := d.table(schema, name)
	if err != nil {
		return out, err
	}
	loose := map[string]bool{}
	for _, l := range d.source.loose(t) {
		loose[l.GetName()] = true
	}
	out.ForeignKeys = slices.DeleteFunc(out.ForeignKeys, func(k engine.DataForeignKey) bool { return loose[k.Name] })
	return out, nil
}

// loose are a table's relationships that Access draws and does not hold rows to.
func (s *source) loose(t *table) []*dbselectv1.Constraint {
	var out []*dbselectv1.Constraint
	for _, c := range s.constraints(t) {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && slices.ContainsFunc(s.file.Relationships, func(r accessfile.Relationship) bool {
			return !r.Enforced && r.Name == c.GetName()
		}) {
			out = append(out, c)
		}
	}
	return out
}

func (d *converted) Remains(ctx context.Context, _ string) ([]engine.Remainder, error) {
	s := d.source
	var out []engine.Remainder
	for _, t := range s.tables {
		for _, c := range s.loose(t) {
			out = append(out, engine.Remainder{Kind: "relationship", Name: c.GetName(), Table: t.name, Source: c.GetDefinition(),
				Why: "Access shows it and does not hold rows to it, so some may reference none"})
		}
		for _, c := range s.constraints(t) {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
				out = append(out, engine.Remainder{Kind: "validation rule", Name: c.GetName(), Table: t.name, Source: c.GetDefinition(),
					Why: "it is written in Access's own words, and rows from before it may break it"})
			}
		}
		r, err := d.DB.Relation(ctx, mainSchema, t.name)
		if err != nil {
			return nil, err
		}
		for _, i := range r.GetIndexes() {
			if other := covered(r, i); other != "" {
				out = append(out, engine.Remainder{Kind: "index", Name: i.GetName(), Table: t.name, Source: i.GetDefinition(), Why: other + " is on the same columns"})
			}
		}
		for i := range t.Table.Columns {
			c := &t.Table.Columns[i]
			if c.Default != "" && !c.Auto && c.Type != accessfile.Complex && inSQL(c.Default, c.Type) == "" {
				out = append(out, engine.Remainder{Kind: "default", Name: t.columns[i].Name, Table: t.name, Source: c.Default, Why: "it is written in Access's own words"})
			}
		}
	}
	for i := range s.file.Linked {
		l := &s.file.Linked[i]
		out = append(out, engine.Remainder{Kind: "linked table", Name: s.linked[i], Source: linkedTo(l), Why: "its rows are in " + l.Where() + ", which dbSelect does not open: convert that by itself"})
	}
	for i := range s.file.Queries {
		q := &s.file.Queries[i]
		out = append(out, engine.Remainder{Kind: "saved query", Name: s.queries[i], Source: q.SQL, Why: "dbSelect converts tables: its text, in Access's SQL, is here to make it again by hand"})
	}
	o := s.file.Objects
	for _, only := range []struct {
		n         int
		one, many string
	}{{o.Forms, "form", "forms"}, {o.Reports, "report", "reports"}, {o.Macros, "macro", "macros"}, {o.Modules, "module", "modules"}, {o.Pages, "data access page", "data access pages"}} {
		if only.n > 0 {
			kind := only.many
			if only.n == 1 {
				kind = only.one
			}
			out = append(out, engine.Remainder{Kind: kind, Name: strconv.Itoa(only.n), Why: "only Access opens them"})
		}
	}
	for _, problem := range s.file.Problems {
		out = append(out, engine.Remainder{Kind: "part of the file", Name: s.Info().Database, Why: problem})
	}
	return out, nil
}

var (
	number = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)$`)
	quoted = regexp.MustCompile(`^("([^"]|"")*"|'([^']|'')*')$`)
)

// inSQL is a default in the SQL databases share, empty for one Access alone works out.
func inSQL(text string, t accessfile.Type) string {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "="))
	word := strings.ToLower(text)
	isText := t == accessfile.ShortText || t == accessfile.LongText
	switch {
	case t == accessfile.Boolean:
		switch word {
		case "yes", "true", "on", "-1", "1":
			return "true"
		case "no", "false", "off", "0":
			return "false"
		}
		return ""
	case word == "null":
		return "NULL"
	case t == accessfile.DateTime || t == accessfile.DateTimeExtended:
		if word == "now()" {
			return "CURRENT_TIMESTAMP"
		}
		return ""
	case number.MatchString(text) && isText:
		return engine.Literal(text)
	case number.MatchString(text):
		return text
	case quoted.MatchString(text) && isText:
		mark := text[:1]
		return engine.Literal(strings.ReplaceAll(text[1:len(text)-1], mark+mark, mark))
	}
	return ""
}
