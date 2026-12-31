// Package schemadoc writes schemas' documentation as one HTML page or one Markdown file: their structure and never
// a row, with no host, login, or connection name. The same schemas give the same bytes, so a file kept in version
// control changes only where they do.
package schemadoc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// drawAll is the most tables one diagram draws: past it a picture of them all is not readable.
const drawAll = 60

// ErrPart marks a choice of schemas and tables no document can be made of; the error's text says why.
var ErrPart = errors.New("the choice of schemas is not valid")

type partError string

func (e partError) Error() string { return string(e) }

func (partError) Is(target error) bool { return target == ErrPart }

// Database is a database whose schemas can be documented.
type Database interface {
	engine.DB
	engine.SchemaDocumenter
}

// Document is schemas as both writers read them.
type Document struct {
	Engine  string
	Schemas []*Schema
	// LeftOut is what the file does not say, each with its count.
	LeftOut []LeftOut
	// Refused counts the objects the database did not let the login read.
	Refused int
}

type Schema struct {
	Name, ID  string
	Tables    []*Relation
	Views     []*Relation
	Sequences []*dbselectv1.SequenceDetails
	Enums     []*dbselectv1.EnumType
	Routines  []*dbselectv1.Routine
	Packages  []*dbselectv1.Package

	// diagram is the schema's tables documented and the keys among them and out of the schema.
	diagram *dbselectv1.SchemaDiagram
	plan    *dbselectv1.DiagramPlan
}

type Relation struct {
	Schema, Name, ID string
	Kind             string
	Comment          string
	PartitionKey     string
	Columns          []Column
	Constraints      []Constraint
	ForeignKeys      []ForeignKey
	ReferencedBy     []Reference
	Indexes          []Index
	Triggers         []*dbselectv1.Trigger
	View             bool
	// Query is a view's query, or the statement that makes it where the engine keeps no query alone.
	Query string
}

type Column struct {
	Name, Type string
	Labels     []string
	Nullable   bool
	PrimaryKey bool
	// References are the tables the column's foreign keys reach.
	References []Link
	// Default is its default, or a generated column's expression where Generated; Identity is the engine's word.
	Default, Identity, Comment string
	Generated                  bool
}

// Link names a relation, and its place in the document where it has one.
type Link struct{ Text, ID string }

type Constraint struct {
	Name, Kind string
	Columns    []string
	// Text is a check's condition, or a key's definition where its columns are not all of it.
	Text string
}

type ForeignKey struct {
	Name     string
	Columns  []string
	To       Link
	Referred []string
	// Rules are what follows the referenced columns: ON DELETE CASCADE.
	Rules string
}

// Reference is another table's foreign key to a relation.
type Reference struct {
	From     Link
	Name     string
	Columns  []string
	Referred []string
}

type Index struct {
	Name    string
	Columns []string
	Unique  bool
	Primary bool
	Method  string
	// Definition is set where the index is more than its columns: a condition, an expression, an order.
	Definition string
}

type LeftOut struct {
	Count int
	What  string
	// Names are the objects counted, where a reader could look for them.
	Names []string
}

// table is a relation by its schema and name.
type table struct{ schema, name string }

// Read reads the parts of db whole: each relation, each sequence, and each schema's keys. progress is told how many
// relations and sequences are read of how many, one call at a time; an error of its own ends the read. A relation the
// database refuses to show is counted and left out.
func Read(ctx context.Context, db Database, engineName string, parts []*dbselectv1.SchemaDocumentPart, progress func(read, total int) error) (*Document, error) {
	listed, err := db.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	chosen, err := choose(listed, parts)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, s := range chosen {
		total += len(s.GetRelations()) + len(s.GetSequences())
	}
	doc := &Document{Engine: engineName}
	r := &reader{doc: doc, db: db, ids: map[table]string{}, folded: map[table][]table{}, incoming: map[table][]incoming{}}
	var mu sync.Mutex
	read := 0
	snapshots := make([]*engine.SchemaSnapshot, len(chosen))
	for i, s := range chosen {
		snapshots[i], err = engine.ReadListed(ctx, db, s, func(name string, err error) error {
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if ctx.Err() != nil || db.Describe(err) == nil {
					return err
				}
				r.refused = append(r.refused, s.GetName()+"."+name)
			}
			read++
			return progress(read, total)
		})
		if err != nil {
			return nil, err
		}
	}
	for i, s := range chosen {
		for _, rel := range snapshots[i].Relations {
			if rel.GetUnreadable() != "" {
				r.unread = append(r.unread, s.GetName()+"."+rel.GetName())
			}
			r.place(table{s.GetName(), rel.GetName()})
		}
	}
	if err := r.keys(ctx, listed, chosen); err != nil {
		return nil, err
	}
	for i, s := range chosen {
		plan := parts[slices.IndexFunc(parts, func(p *dbselectv1.SchemaDocumentPart) bool { return p.GetSchema() == s.GetName() })].GetDiagram()
		doc.Schemas = append(doc.Schemas, r.schema(s, snapshots[i], plan))
	}
	r.count()
	return doc, nil
}

// choose is the catalog's schemas that parts name, by name, each with the relations its part keeps.
func choose(listed []*dbselectv1.Schema, parts []*dbselectv1.SchemaDocumentPart) ([]*dbselectv1.Schema, error) {
	if len(parts) == 0 {
		return nil, partError("a document needs at least one schema")
	}
	seen := map[string]bool{}
	var out []*dbselectv1.Schema
	for _, p := range parts {
		if seen[p.GetSchema()] {
			return nil, partError(fmt.Sprintf("the schema %s is named twice", p.GetSchema()))
		}
		seen[p.GetSchema()] = true
		i := slices.IndexFunc(listed, func(s *dbselectv1.Schema) bool { return s.GetName() == p.GetSchema() })
		if i < 0 {
			return nil, fmt.Errorf("%w: %s", engine.ErrSchemaNotFound, p.GetSchema())
		}
		s := listed[i]
		if len(p.GetRelations()) > 0 {
			named := map[string]bool{}
			for _, name := range p.GetRelations() {
				named[name] = true
			}
			var kept []*dbselectv1.Relation
			for _, rel := range s.GetRelations() {
				if named[rel.GetName()] {
					kept = append(kept, rel)
					delete(named, rel.GetName())
				}
			}
			for _, name := range p.GetRelations() {
				if named[name] {
					return nil, partError(fmt.Sprintf("%s has no table or view %s", p.GetSchema(), name))
				}
			}
			s = dbselectv1.Schema_builder{Name: new(s.GetName()), Relations: kept}.Build()
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *dbselectv1.Schema) int { return byName(a.GetName(), b.GetName()) })
	return out, nil
}

// byName orders names as a reader looks for them, in any case, and two that differ by case alone always one way.
func byName(a, b string) int {
	return cmp.Or(cmp.Compare(strings.ToLower(a), strings.ToLower(b)), cmp.Compare(a, b))
}

// incoming is a foreign key and the table it is of.
type incoming struct {
	from table
	key  *dbselectv1.DiagramForeignKey
}

// reader makes a document of what is read.
type reader struct {
	doc *Document
	db  Database
	// ids are the relations the document holds, and folded the same by their names in lower case.
	ids    map[table]string
	folded map[table][]table
	// diagrams are the chosen schemas' keys, and incoming every key by the table it references.
	diagrams map[string]*dbselectv1.SchemaDiagram
	incoming map[table][]incoming
	refused  []string
	// unread are the tables whose expressions the login may not read.
	unread []string
	// keyless are the schemas whose keys the database refused.
	keyless []string
}

func (r *reader) place(t table) {
	r.ids[t] = anchor("t", t.schema, t.name)
	low := table{t.schema, strings.ToLower(t.name)}
	r.folded[low] = append(r.folded[low], t)
}

// resolve is the document's relation a key names, whose case a key may write another way on an engine that folds it.
func (r *reader) resolve(t table) table {
	if _, ok := r.ids[t]; ok {
		return t
	}
	if same := r.folded[table{t.schema, strings.ToLower(t.name)}]; len(same) == 1 {
		return same[0]
	}
	return t
}

// link names t as schema in reads it.
func (r *reader) link(in string, t table) Link {
	t = r.resolve(t)
	text := t.name
	if t.schema != in {
		text = t.schema + "." + t.name
	}
	return Link{Text: text, ID: r.ids[t]}
}

// keys reads every schema's foreign keys, so a table lists what references it from outside the document too.
func (r *reader) keys(ctx context.Context, listed, chosen []*dbselectv1.Schema) error {
	r.diagrams = map[string]*dbselectv1.SchemaDiagram{}
	documented := map[string]bool{}
	for _, s := range chosen {
		documented[s.GetName()] = true
	}
	for _, s := range listed {
		if len(s.GetRelations()) == 0 {
			continue
		}
		d, err := r.db.SchemaDiagram(ctx, s.GetName())
		if err != nil {
			if ctx.Err() != nil || r.db.Describe(err) == nil {
				return fmt.Errorf("failed to read the keys of %s: %w", s.GetName(), err)
			}
			r.keyless = append(r.keyless, s.GetName())
			continue
		}
		if documented[s.GetName()] {
			r.diagrams[s.GetName()] = d
		}
		for _, k := range d.GetForeignKeys() {
			to := table{cmp.Or(k.GetReferencedSchema(), s.GetName()), k.GetReferencedTable()}
			if !documented[to.schema] {
				continue
			}
			to = r.resolve(to)
			r.incoming[to] = append(r.incoming[to], incoming{from: table{s.GetName(), k.GetTable()}, key: k})
		}
	}
	return nil
}

func (r *reader) schema(listed *dbselectv1.Schema, snapshot *engine.SchemaSnapshot, plan *dbselectv1.DiagramPlan) *Schema {
	s := &Schema{
		Name:      listed.GetName(),
		ID:        anchor("s", listed.GetName()),
		Sequences: snapshot.Sequences,
		Enums:     slices.Clone(listed.GetEnumTypes()),
		Routines:  slices.Clone(listed.GetRoutines()),
		Packages:  slices.Clone(listed.GetPackages()),
		diagram:   r.part(listed),
		plan:      plan,
	}
	for _, rel := range snapshot.Relations {
		if one := r.relation(rel); one.View {
			s.Views = append(s.Views, one)
		} else {
			s.Tables = append(s.Tables, one)
		}
	}
	for _, list := range [][]*Relation{s.Tables, s.Views} {
		slices.SortStableFunc(list, func(a, b *Relation) int { return byName(a.Name, b.Name) })
	}
	slices.SortStableFunc(s.Sequences, func(a, b *dbselectv1.SequenceDetails) int { return byName(a.GetName(), b.GetName()) })
	slices.SortStableFunc(s.Enums, func(a, b *dbselectv1.EnumType) int { return byName(a.GetName(), b.GetName()) })
	slices.SortStableFunc(s.Routines, func(a, b *dbselectv1.Routine) int {
		return cmp.Or(byName(a.GetName(), b.GetName()), cmp.Compare(a.GetArguments(), b.GetArguments()))
	})
	slices.SortStableFunc(s.Packages, func(a, b *dbselectv1.Package) int { return byName(a.GetName(), b.GetName()) })
	return s
}

// part is the schema's diagram of the tables documented, its keys those among them and out of the schema.
func (r *reader) part(listed *dbselectv1.Schema) *dbselectv1.SchemaDiagram {
	whole := r.diagrams[listed.GetName()]
	kept := map[string]bool{}
	for _, rel := range listed.GetRelations() {
		_, kept[rel.GetName()] = r.ids[table{listed.GetName(), rel.GetName()}]
	}
	out := &dbselectv1.SchemaDiagram{}
	for _, t := range whole.GetTables() {
		if kept[t.GetName()] {
			out.SetTables(append(out.GetTables(), t))
		}
	}
	slices.SortStableFunc(out.GetTables(), func(a, b *dbselectv1.DiagramTable) int { return byName(a.GetName(), b.GetName()) })
	for _, k := range whole.GetForeignKeys() {
		if k.GetReferencedSchema() == "" {
			k.SetReferencedTable(r.resolve(table{listed.GetName(), k.GetReferencedTable()}).name)
		}
		if kept[k.GetTable()] && (k.GetReferencedSchema() != "" || kept[k.GetReferencedTable()]) {
			out.SetForeignKeys(append(out.GetForeignKeys(), k))
		}
	}
	slices.SortStableFunc(out.GetForeignKeys(), func(a, b *dbselectv1.DiagramForeignKey) int {
		return cmp.Or(byName(a.GetTable(), b.GetTable()), byName(a.GetName(), b.GetName()), slices.Compare(a.GetColumns(), b.GetColumns()))
	})
	return out
}

var relationKinds = map[dbselectv1.RelationKind]string{
	dbselectv1.RelationKind_RELATION_KIND_TABLE:             "table",
	dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE: "partitioned table",
	dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:     "foreign table",
	dbselectv1.RelationKind_RELATION_KIND_VIEW:              "view",
	dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW: "materialized view",
}

var constraintKinds = map[dbselectv1.ConstraintKind]string{
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "primary key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:      "unique",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:       "check",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:   "exclusion",
}

func (r *reader) relation(d *dbselectv1.RelationDetails) *Relation {
	here := table{d.GetSchema(), d.GetName()}
	out := &Relation{
		Schema:       d.GetSchema(),
		Name:         d.GetName(),
		ID:           r.ids[here],
		Kind:         cmp.Or(relationKinds[d.GetKind()], "table"),
		Comment:      lines(d.GetComment()),
		PartitionKey: d.GetPartitionKey(),
		Triggers:     slices.Clone(d.GetTriggers()),
		View:         d.GetKind() == dbselectv1.RelationKind_RELATION_KIND_VIEW || d.GetKind() == dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW,
	}
	if d.GetKind() == dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE && out.PartitionKey == "" {
		out.PartitionKey = partitionKey(d.GetDefinition())
	}
	if out.View {
		out.Query = lines(d.GetViewQuery())
		// A definition that names its definer names a login.
		if out.Query == "" && !strings.Contains(strings.ToUpper(d.GetDefinition()), "DEFINER") {
			out.Query = lines(d.GetDefinition())
		}
	}
	references := map[string][]Link{}
	for _, c := range d.GetConstraints() {
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			out.Constraints = append(out.Constraints, constraint(c))
			continue
		}
		to := r.link(d.GetSchema(), table{cmp.Or(c.GetReferencedSchema(), d.GetSchema()), c.GetReferencedTable()})
		out.ForeignKeys = append(out.ForeignKeys, ForeignKey{Name: c.GetName(), Columns: c.GetColumns(), To: to, Referred: c.GetReferencedColumns(), Rules: rules(c)})
	}
	slices.SortStableFunc(out.ForeignKeys, func(a, b ForeignKey) int {
		return cmp.Or(byName(a.Name, b.Name), slices.Compare(a.Columns, b.Columns), cmp.Compare(a.To.Text, b.To.Text))
	})
	for _, k := range out.ForeignKeys {
		for _, c := range k.Columns {
			if !slices.Contains(references[c], k.To) {
				references[c] = append(references[c], k.To)
			}
		}
	}
	for _, c := range d.GetColumns() {
		column := Column{
			Name:       c.GetName(),
			Type:       c.GetDataType(),
			Nullable:   c.GetNullable(),
			PrimaryKey: c.GetPrimaryKey(),
			References: references[c.GetName()],
			Default:    lines(c.GetDefaultValue()),
			Identity:   c.GetIdentity(),
			Comment:    lines(c.GetComment()),
		}
		// MySQL's type holds its labels already.
		if !strings.Contains(c.GetDataType(), "'") {
			column.Labels = c.GetEnumLabels()
		}
		if c.GetGenerated() != "" {
			column.Default, column.Generated = lines(c.GetGenerated()), true
		}
		out.Columns = append(out.Columns, column)
	}
	for _, i := range d.GetIndexes() {
		index := Index{Name: i.GetName(), Columns: i.GetColumns(), Unique: i.GetUnique(), Primary: i.GetPrimary(), Method: i.GetMethod()}
		if !plainIndex(i) {
			index.Definition = lines(i.GetDefinition())
		}
		out.Indexes = append(out.Indexes, index)
	}
	slices.SortStableFunc(out.Indexes, func(a, b Index) int { return byName(a.Name, b.Name) })
	slices.SortStableFunc(out.Triggers, func(a, b *dbselectv1.Trigger) int { return byName(a.GetName(), b.GetName()) })

	for _, k := range r.incoming[here] {
		out.ReferencedBy = append(out.ReferencedBy, Reference{
			From:     r.link(d.GetSchema(), k.from),
			Name:     k.key.GetName(),
			Columns:  k.key.GetColumns(),
			Referred: k.key.GetReferencedColumns(),
		})
	}
	slices.SortFunc(out.ReferencedBy, func(a, b Reference) int {
		return cmp.Or(byName(a.From.Text, b.From.Text), byName(a.Name, b.Name), slices.Compare(a.Columns, b.Columns))
	})
	return out
}

func constraint(c *dbselectv1.Constraint) Constraint {
	out := Constraint{Name: c.GetName(), Kind: cmp.Or(constraintKinds[c.GetKind()], "constraint"), Columns: c.GetColumns()}
	definition := lines(c.GetDefinition())
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		out.Text = cmp.Or(lines(c.GetCheck()), definition)
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		head, _, tail, ok := parens(definition)
		if ok && (tail != "" || strings.TrimSpace(head) != "PRIMARY KEY" && strings.TrimSpace(head) != "UNIQUE") {
			out.Text = definition
		}
	default:
		out.Text = definition
	}
	return out
}

// rules is what a foreign key's definition says after the columns it references, and its delete action where only
// the catalog gives it.
func rules(c *dbselectv1.Constraint) string {
	_, _, tail, _ := parens(c.GetDefinition())
	if _, _, after, ok := parens(tail); ok {
		tail = after
	}
	action := c.GetOnDelete()
	if action != "" && action != "NO ACTION" && !strings.Contains(strings.ToUpper(tail), "ON DELETE") {
		tail = strings.TrimSpace("ON DELETE " + action + " " + tail)
	}
	return tail
}

// parens cuts s at its first parenthesis outside a quoted name and the one that closes it.
func parens(s string) (head, inner, tail string, ok bool) {
	depth, from := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			end := strings.IndexByte(s[i+1:], s[i])
			if end < 0 {
				return s, "", "", false
			}
			i += end + 1
		case '[':
			if end := strings.IndexByte(s[i:], ']'); end > 0 {
				i += end
			}
		case '(':
			if depth++; depth == 1 {
				from = i
			}
		case ')':
			if depth--; depth == 0 {
				return s[:from], s[from+1 : i], strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return s, "", "", false
}

var unquoted = strings.NewReplacer(`"`, "", "`", "", "[", "", "]", "", " ", "")

// plainIndex is an index its columns say all of: no expression, condition, order, or included column.
func plainIndex(i *dbselectv1.Index) bool {
	_, inner, tail, ok := parens(i.GetDefinition())
	return ok && unquoted.Replace(inner) == unquoted.Replace(strings.Join(i.GetColumns(), ",")) &&
		!strings.ContainsAny(inner, "()") && (tail == "" || strings.EqualFold(tail, "USING "+i.GetMethod()))
}

// partitionKey is the clause of a partitioned table's CREATE TABLE after its columns.
func partitionKey(definition string) string {
	_, _, tail, _ := parens(definition)
	key, _, _ := strings.Cut(tail, "\n")
	key, ok := strings.CutPrefix(strings.TrimSuffix(key, ";"), "PARTITION BY ")
	if !ok {
		return ""
	}
	return key
}

// lines is a text with its line breaks written one way, so one read on two systems gives the same bytes.
func lines(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
}

// count lists what the document leaves out.
func (r *reader) count() {
	add := func(n int, one, many string, names ...string) {
		if n > 0 {
			what := many
			if n == 1 {
				what = one
			}
			r.doc.LeftOut = append(r.doc.LeftOut, LeftOut{Count: n, What: what, Names: names})
		}
	}
	var triggers, queries, columns, relations, keys, expressions, routines int
	for _, s := range r.doc.Schemas {
		for _, rel := range slices.Concat(s.Tables, s.Views) {
			if rel.Comment == "" {
				relations++
			}
			if rel.View && rel.Query == "" {
				queries++
			}
			for _, c := range rel.Columns {
				if c.Comment == "" {
					columns++
				}
			}
			for _, t := range rel.Triggers {
				if strings.TrimSpace(t.GetDefinition()) == "" {
					triggers++
				}
			}
			keys += len(rel.ForeignKeys)
			for _, i := range rel.Indexes {
				if i.Definition == "" && slices.Contains(i.Columns, "(expression)") || strings.Contains(i.Definition, "(expression)") {
					expressions++
				}
			}
		}
		routines += len(s.Routines)
		for _, p := range s.Packages {
			routines += len(p.GetRoutines())
		}
	}
	slices.SortFunc(r.refused, byName)
	r.doc.Refused = len(r.refused)
	slices.SortFunc(r.unread, byName)
	add(len(r.unread), "table whose defaults and checks the login may not read", "tables whose defaults and checks the login may not read", r.unread...)
	add(len(r.refused), "object the database refused to show", "objects the database refused to show", r.refused...)
	add(len(r.keyless), "schema whose foreign keys the database refused to show", "schemas whose foreign keys the database refused to show", r.keyless...)
	add(queries, "view whose query the database did not give", "views whose query the database did not give")
	add(triggers, "trigger whose text the database did not give", "triggers whose text the database did not give")
	switch r.db.Info().Engine {
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_SQLITE:
		add(keys, "foreign key's ON UPDATE action, where it has one", "foreign keys' ON UPDATE actions, where they have one")
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		add(keys, "foreign key's ON UPDATE action, where it has one", "foreign keys' ON UPDATE actions, where they have one")
	}
	add(expressions, "index on an expression whose text is not read", "indexes on an expression whose text is not read")
	add(routines, "routine's source", "routines' source")
	if _, ok := r.db.(engine.CommentAlterer); ok {
		add(relations, "table or view with no comment", "tables and views with no comment")
		add(columns, "column with no comment", "columns with no comment")
	}
}
