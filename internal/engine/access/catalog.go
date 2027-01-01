package access

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
)

// Catalog lists the tables, those that are linked as another database's, and the saved queries as views.
func (d *DB) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) {
	schema := dbselectv1.Schema_builder{Name: proto.String(mainSchema)}
	for _, t := range d.source.tables {
		r := dbselectv1.Relation_builder{
			Name: &t.name, Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), EstimatedRows: proto.Float64(float64(t.Declared)), Comment: proto.String(t.Comment()),
		}
		for _, c := range t.columns {
			r.Columns = append(r.Columns, c.Name)
		}
		schema.Relations = append(schema.Relations, r.Build())
	}
	for i, name := range d.source.linked {
		schema.Relations = append(schema.Relations, dbselectv1.Relation_builder{
			Name: &name, Kind: dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE.Enum(), EstimatedRows: proto.Float64(-1), Comment: proto.String(linkedTo(&d.source.file.Linked[i])),
		}.Build())
	}
	for i, name := range d.source.queries {
		schema.Relations = append(schema.Relations, dbselectv1.Relation_builder{
			Name: &name, Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), EstimatedRows: proto.Float64(-1), Comment: proto.String(queryKind(&d.source.file.Queries[i])),
		}.Build())
	}
	return []*dbselectv1.Schema{schema.Build()}, nil
}

func linkedTo(l *accessfile.Linked) string { return "Linked to " + l.Table + " in " + l.Where() }

func queryKind(q *accessfile.Query) string { return q.Kind + " query saved in Access" }

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	bare := dbselectv1.RelationDetails_builder{
		Schema: &schema, Name: &name, EstimatedRows: proto.Float64(-1), RowEdits: dbselectv1.RowEdits_ROW_EDITS_NONE.Enum(),
	}
	if schema == mainSchema {
		if i := slices.Index(d.source.linked, name); i >= 0 {
			l := &d.source.file.Linked[i]
			bare.Kind, bare.Comment = dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE.Enum(), proto.String(linkedTo(l))
			bare.Unreadable = proto.String("Its rows and its columns are in " + l.Where() + ", which dbSelect does not open. Open that file or database by itself to read them.")
			return bare.Build(), nil
		}
		if i := slices.Index(d.source.queries, name); i >= 0 {
			q := &d.source.file.Queries[i]
			bare.Kind, bare.Comment, bare.Definition = dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), proto.String(queryKind(q)), &q.SQL
			if q.Err != nil {
				bare.Unreadable = proto.String("Its SQL was not read: " + q.Err.Error() + ".")
			}
			return bare.Build(), nil
		}
	}
	t, err := d.table(schema, name)
	if err != nil {
		return nil, err
	}
	// Counting the rows says which columns of dates hold times alone.
	broken := t.Ready(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	r, err := d.DB.Relation(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r.SetRowEdits(dbselectv1.RowEdits_ROW_EDITS_NONE)
	r.SetEstimatedRows(float64(t.Declared))
	switch {
	case broken != nil:
		r.SetUnreadable("Its rows cannot be read: " + broken.Error() + ".")
	default:
		r.SetEstimatedRows(float64(t.Count()))
		r.SetUnreadable(t.Short())
	}
	for _, i := range t.Key() {
		r.SetPrimaryKey(append(r.GetPrimaryKey(), t.columns[i].Name))
	}
	for i, out := range r.GetColumns() {
		t.describe(i, out, slices.Contains(t.Key(), i))
	}
	for _, i := range t.Indexes {
		if !i.Relationship {
			r.SetIndexes(append(r.GetIndexes(), t.index(&i)))
		}
	}
	r.SetConstraints(d.source.constraints(t))
	return r, nil
}

// describe says of a column what Access does.
func (t *table) describe(i int, out *dbselectv1.ColumnDetails, key bool) {
	c := &t.Table.Columns[i]
	out.SetNullable(!c.Required && !key && c.Type != accessfile.Boolean)
	out.SetPrimaryKey(key)
	out.SetDefaultValue(c.Default)
	var notes []string
	if c.Description != "" {
		notes = append(notes, c.Description)
	}
	switch {
	case t.Times(i):
		notes = append(notes, "Times of the day alone")
	case c.Hyperlink:
		notes = append(notes, "Links: each is its text, its address, and a place in it, with # between")
	case c.Type == accessfile.Complex:
		if of := t.apart(i); of != nil {
			notes = append(notes, "Its values are in "+of.name+", by this number")
		}
	}
	out.SetComment(strings.Join(notes, ". "))
	if c.Auto {
		out.SetIdentity("by default")
	}
	if c.Calculated {
		out.SetGenerated(c.Expression)
		if c.Expression == "" {
			out.SetGenerated("calculated")
		}
	}
}

// apart is the table of a column's values.
func (t *table) apart(column int) *table {
	for _, other := range t.source.tables {
		if other.of == t && other.OfColumn == column {
			return other
		}
	}
	return nil
}

func (t *table) names(columns []accessfile.IndexColumn) []string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = t.columns[c.Column].Name
	}
	return out
}

func (t *table) index(i *accessfile.Index) *dbselectv1.Index {
	var words, columns []string
	for _, c := range i.Columns {
		name := bracketed(t.columns[c.Column].Name)
		if c.Descending {
			name += " DESC"
		}
		columns = append(columns, name)
	}
	if i.Primary {
		words = append(words, "PRIMARY")
	}
	if i.IgnoresNulls {
		words = append(words, "IGNORE NULL")
	}
	if i.Required && !i.Primary {
		words = append(words, "DISALLOW NULL")
	}
	unique := ""
	if i.Unique {
		unique = "UNIQUE "
	}
	definition := "CREATE " + unique + "INDEX " + bracketed(i.Name) + " ON " + bracketed(t.name) + " (" + strings.Join(columns, ", ") + ")"
	if len(words) > 0 {
		definition += " WITH " + strings.Join(words, " ")
	}
	return dbselectv1.Index_builder{Name: &i.Name, Columns: t.names(i.Columns), Unique: &i.Unique, Primary: &i.Primary, Definition: &definition}.Build()
}

// bracketed is a name as Access's SQL has it.
func bracketed(name string) string { return "[" + name + "]" }

func bracketedAll(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = bracketed(name)
	}
	return strings.Join(out, ", ")
}

// constraints are a table's relationships to the tables it references, the rules on its values, and what ties the
// values kept apart to their rows.
func (s *source) constraints(t *table) []*dbselectv1.Constraint {
	var out []*dbselectv1.Constraint
	for i := range s.file.Relationships {
		r := &s.file.Relationships[i]
		if !strings.EqualFold(r.To, t.Table.Name) || t.of != nil {
			continue
		}
		columns, to, referenced, ok := s.related(t, r)
		if !ok {
			continue
		}
		b := dbselectv1.Constraint_builder{
			Name: &r.Name, Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: columns,
			ReferencedSchema: proto.String(mainSchema), ReferencedTable: &to.name, ReferencedColumns: referenced,
		}
		definition := "FOREIGN KEY (" + bracketedAll(columns) + ") REFERENCES " + bracketed(to.name) + " (" + bracketedAll(referenced) + ")"
		if r.CascadeDelete {
			b.OnDelete = proto.String("CASCADE")
		} else if r.SetsNull {
			b.OnDelete = proto.String("SET NULL")
		}
		if b.OnDelete != nil {
			definition += " ON DELETE " + *b.OnDelete
		}
		if r.CascadeUpdate {
			b.OnUpdate = proto.String("CASCADE")
			definition += " ON UPDATE CASCADE"
		}
		if !r.Enforced {
			definition += " (shown in Access and not enforced: rows may reference none)"
		}
		b.Definition = &definition
		out = append(out, b.Build())
	}
	if t.of != nil {
		link, number := t.columns[t.Link].Name, t.of.columns[t.OfColumn].Name
		out = append(out, dbselectv1.Constraint_builder{
			Name: proto.String(t.name + "_" + link), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{link},
			ReferencedSchema: proto.String(mainSchema), ReferencedTable: &t.of.name, ReferencedColumns: []string{number}, OnDelete: proto.String("CASCADE"),
			Definition: proto.String("FOREIGN KEY (" + bracketed(link) + ") REFERENCES " + bracketed(t.of.name) + " (" + bracketed(number) + ")"),
		}.Build())
	}
	for i := range t.Table.Columns {
		c := &t.Table.Columns[i]
		if t.apart(i) != nil {
			// Each row has a number of its own there, which its values are found by.
			name := t.columns[i].Name
			out = append(out, dbselectv1.Constraint_builder{
				Name: proto.String(t.name + "_" + name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{name},
				Definition: proto.String("UNIQUE (" + bracketed(name) + ")"),
			}.Build())
		}
		if c.Rule != "" {
			out = append(out, rule(t.columns[i].Name, []string{t.columns[i].Name}, c.Rule, c.RuleText))
		}
	}
	if t.Rule != "" {
		out = append(out, rule(t.name, nil, t.Rule, t.RuleText))
	}
	return out
}

// rule is a validation rule, in Access's own words.
func rule(name string, columns []string, text, message string) *dbselectv1.Constraint {
	definition := text
	if message != "" {
		definition += fmt.Sprintf(" (%q)", message)
	}
	return dbselectv1.Constraint_builder{
		Name: proto.String(name + " rule"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Columns: columns, Check: &text, Definition: &definition,
	}.Build()
}

// related is a relationship's columns in t, and the table and the columns they reference; false where the file names one
// that is not there, as a linked table's.
func (s *source) related(t *table, r *accessfile.Relationship) (columns []string, to *table, referenced []string, ok bool) {
	for _, other := range s.tables {
		if other.of == nil && strings.EqualFold(other.Table.Name, r.From) {
			to = other
			break
		}
	}
	if to == nil || len(r.ToColumns) == 0 || len(r.ToColumns) != len(r.FromColumns) {
		return nil, nil, nil, false
	}
	if columns, ok = t.called(r.ToColumns); !ok {
		return nil, nil, nil, false
	}
	referenced, ok = to.called(r.FromColumns)
	return columns, to, referenced, ok
}

// called are the names SQL has for the file's columns.
func (t *table) called(names []string) ([]string, bool) {
	out := make([]string, len(names))
	for i, name := range names {
		at := slices.IndexFunc(t.Table.Columns, func(c accessfile.Column) bool { return strings.EqualFold(c.Name, name) })
		if at < 0 {
			return nil, false
		}
		out[i] = t.columns[at].Name
	}
	return out, true
}
