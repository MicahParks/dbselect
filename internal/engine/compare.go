package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// ErrSchemaNotFound is a schema the database's catalog does not list.
var ErrSchemaNotFound = errors.New("schema not found")

// SchemaSnapshot is one schema's tables, views, and sequences as a compare reads them.
type SchemaSnapshot struct {
	Schema    string
	Relations []*dbselectv1.RelationDetails
	Sequences []*dbselectv1.SequenceDetails
	Enums     []*dbselectv1.EnumType
	// Routines are its functions, procedures, and packages, read by ReadCompared alone.
	Routines []*dbselectv1.RoutineDetails
	// Live reports that ReadWhole read it from its database: text it lacks is text the login may not read.
	Live bool
}

// Comparison is what a compare must know of an engine beyond its catalog: SchemaComparer's.
type Comparison struct {
	// IndexMethod is the method Relation reads for an index the editor makes; an index of another is made by hand.
	IndexMethod string
	// Identity is the clause after a new column's type that makes the identity Relation reads, empty where the
	// type and the key make it alone; false where the app does not make it.
	Identity func(identity string) (string, bool)
	// Generated reports a name the database gave a key itself: a compare renames nothing to one, and adds a key
	// it names unnamed.
	Generated func(name string) bool
	// KeysIndex is an engine that makes an index of a foreign key's name with it, where no other would do.
	KeysIndex bool
	// OneIndex is an engine whose table has one index of the same columns, so a unique one on a key's goes with the key
	// whatever its name.
	OneIndex bool
	// Whole is an engine whose PlanAlter reads a table as it stands, so PlanSchema plans each table's changes in
	// one call, after the views and triggers that name it change: SQLite's, which makes a table again.
	Whole bool
	// ColumnClause is the clause after a new column's type that makes what the column has beyond it, and false where
	// the app does not make it. Nil makes nothing.
	ColumnClause func(beyond string) (string, bool)
	// Invisible is the clause after a column's type that leaves it out of a SELECT *. Empty makes none.
	Invisible string
	// Lasting is what a column has beyond it without what its rows move, by which two columns are compared. Nil is all of
	// it.
	Lasting func(beyond string) string
	// Clauses is a constraint's clause with those beyond it, and false where the app does not write one of them. An index's
	// follow its columns, and the clause is empty. Nil writes none.
	Clauses func(clause, beyond string) (string, bool)
	// Options are those of a table's options that a new one is made with, and those it is made without. Nil makes none.
	Options func(options string) (made, left string)
	// Fixed is why the app neither makes nor drops a table of such options, empty where it does. Nil is always empty.
	Fixed func(options string) string
	// ViewDefaults is an engine whose view has a default of its own for a column.
	ViewDefaults bool
	// TheirComments is an engine whose view's column says its table's comment, and has none of its own.
	TheirComments bool
	// Syntax divides the SQL of a default, a check, a view, a trigger, or a routine.
	Syntax sqlsplit.Syntax
	// Filed is the text of a view, a trigger, or a routine as a migration file has it, where a line of its code is one that
	// the database's own client takes for its own. Nil is the text as it is.
	Filed func(text string) string
	// Routines is nil on an engine whose routines are not compared.
	Routines *RoutineComparison
	// Reread turns a schema in its Printer's words into what the target's sessions read. Nil is one that needs none.
	Reread func(s *SchemaSnapshot)
}

// Printer is an engine whose sessions may read the text of a schema otherwise than another server of its kind does.
type Printer interface {
	// Printed turns a schema that Relation read into the words that every server of the engine's has for it.
	Printed(s *SchemaSnapshot)
}

func printed(db DB, s *SchemaSnapshot) {
	if p, ok := db.(Printer); ok {
		p.Printed(s)
	}
}

// readers is how many relations and sequences ReadSchema reads at once.
const readers = 4

// ReadSchema reads schema's tables, views, and sequences, readers at a time. One that goes before it is read is
// left out.
func ReadSchema(ctx context.Context, db DB, schema string) (*SchemaSnapshot, error) {
	_, snapshot, err := ReadWhole(ctx, db, schema)
	return snapshot, err
}

// ReadWhole is a schema as the catalog lists it, and all that ReadSchema reads of it.
func ReadWhole(ctx context.Context, db DB, schema string) (*dbselectv1.Schema, *SchemaSnapshot, error) {
	listed, err := listedSchema(ctx, db, schema)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := ReadListed(ctx, db, listed, func(_ string, err error) error { return err })
	return listed, snapshot, err
}

func listedSchema(ctx context.Context, db DB, name string) (*dbselectv1.Schema, error) {
	schemas, err := db.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	listed, ok := firstOf(schemas, named[*dbselectv1.Schema](name))
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSchemaNotFound, name)
	}
	return listed, nil
}

// ReadListed reads the tables, views, and sequences a catalog lists for a schema, as ReadSchema does. each is told
// of every one once it is read, or of why it was not, several at a time: the error it returns ends the read, and
// one it takes leaves the object out.
func ReadListed(ctx context.Context, db DB, listed *dbselectv1.Schema, each func(name string, err error) error) (*SchemaSnapshot, error) {
	schema := listed.GetName()
	relations := make([]*dbselectv1.RelationDetails, len(listed.GetRelations()))
	sequences := make([]*dbselectv1.SequenceDetails, len(listed.GetSequences()))
	reader, readable := db.(SequenceAlterer)
	g, gctx := crash.WithContext(ctx)
	g.SetLimit(readers)
	for i, r := range listed.GetRelations() {
		g.Go(func() error {
			details, err := db.Relation(gctx, schema, r.GetName())
			switch {
			case errors.Is(err, ErrRelationNotFound):
				err = nil
			case err != nil:
				err = fmt.Errorf("failed to read %s.%s: %w", schema, r.GetName(), err)
			default:
				relations[i] = details
			}
			return each(r.GetName(), err)
		})
	}
	for i, s := range listed.GetSequences() {
		if !readable {
			sequences[i] = dbselectv1.SequenceDetails_builder{Schema: new(schema), Name: new(s.GetName()), DataType: new(s.GetDataType())}.Build()
			continue
		}
		g.Go(func() error {
			details, err := reader.Sequence(gctx, schema, s.GetName())
			switch {
			case errors.Is(err, ErrSequenceNotFound):
				err = nil
			case err != nil:
				err = fmt.Errorf("failed to read sequence %s.%s: %w", schema, s.GetName(), err)
			default:
				sequences[i] = details
			}
			return each(s.GetName(), err)
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return &SchemaSnapshot{
		Live:      true,
		Schema:    schema,
		Relations: slices.DeleteFunc(relations, func(r *dbselectv1.RelationDetails) bool { return r == nil }),
		Sequences: slices.DeleteFunc(sequences, func(s *dbselectv1.SequenceDetails) bool { return s == nil }),
		Enums:     listed.GetEnumTypes(),
	}, nil
}

// The order a schema's changes run in, which PlanSchema keeps and Compare lists differences in: what is dropped
// first, then sequences, tables, columns, the keys a Replacer changes, keys, checks, and indexes, foreign keys once the
// keys they reference are there, routines, views, comments, triggers, the drops that lose data, and last the tables'
// new names, since every change before names a table as it was. A request that changes a routine is put in order by
// byNeed after.
const (
	phaseDropForeignKeys = iota
	phaseDropViews
	phaseDropTriggers
	phaseDropKeys
	phaseSequences
	phaseCreateTables
	phaseColumns
	phaseReplace
	phaseKeys
	phaseForeignKeys
	phaseRoutines
	phaseViews
	phaseComments
	phaseTriggers
	phaseDropColumns
	phaseDropTables
	phaseDropRoutines
	phaseDropSequences
	phaseDropEnums
	phaseRenameTables
)

// tablePhase is when a table's change runs.
func tablePhase(c *dbselectv1.TableChange) int {
	switch c.WhichChange() {
	case dbselectv1.TableChange_DropConstraint_case:
		if c.GetDropConstraint().GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			return phaseDropForeignKeys
		}
		return phaseDropKeys
	case dbselectv1.TableChange_DropIndex_case:
		return phaseDropKeys
	case dbselectv1.TableChange_DropTrigger_case:
		return phaseDropTriggers
	case dbselectv1.TableChange_AddConstraint_case:
		if c.GetAddConstraint().GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			return phaseForeignKeys
		}
		return phaseKeys
	case dbselectv1.TableChange_AddIndex_case, dbselectv1.TableChange_RenameIndex_case, dbselectv1.TableChange_RenameConstraint_case:
		return phaseKeys
	case dbselectv1.TableChange_SetViewQuery_case:
		return phaseViews
	case dbselectv1.TableChange_SetComment_case, dbselectv1.TableChange_SetColumnComment_case:
		return phaseComments
	case dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_SetTriggerEnabled_case:
		return phaseTriggers
	case dbselectv1.TableChange_DropColumn_case:
		return phaseDropColumns
	case dbselectv1.TableChange_RenameTable_case:
		return phaseRenameTables
	}
	return phaseColumns
}

// schemaPhase is when a change runs: an altered table's, when its first change does.
func schemaPhase(c *dbselectv1.SchemaChange) int {
	switch c.WhichChange() {
	case dbselectv1.SchemaChange_CreateTable_case:
		return phaseCreateTables
	case dbselectv1.SchemaChange_DropTable_case:
		return phaseDropTables
	case dbselectv1.SchemaChange_AlterTable_case:
		if changes := c.GetAlterTable().GetChanges(); len(changes) > 0 {
			return tablePhase(changes[0])
		}
	case dbselectv1.SchemaChange_CreateView_case:
		return phaseViews
	case dbselectv1.SchemaChange_DropView_case:
		return phaseDropViews
	case dbselectv1.SchemaChange_CreateSequence_case, dbselectv1.SchemaChange_AlterSequence_case, dbselectv1.SchemaChange_CreateEnum_case:
		return phaseSequences
	case dbselectv1.SchemaChange_DropSequence_case:
		return phaseDropSequences
	case dbselectv1.SchemaChange_DropEnum_case:
		return phaseDropEnums
	case dbselectv1.SchemaChange_CreateRoutine_case, dbselectv1.SchemaChange_ReplaceRoutine_case:
		return phaseRoutines
	case dbselectv1.SchemaChange_DropRoutine_case:
		return phaseDropRoutines
	}
	return phaseColumns
}

// The reasons a difference is not applied.
const (
	byHandIdentity   = "an identity or generated column's change is made by hand"
	byHandGenerated  = "a generated column is made by hand"
	byHandIndex      = "an index on an expression or part of a column, a partial index, or one of a method, a collation, an operator class, or an order of NULLs other than the default is made by hand"
	byHandMaterial   = "a materialized view is made, changed, and dropped by hand"
	byHandKind       = "a table on one side and a view on the other is changed by hand"
	byHandTableKind  = "a table that is partitioned or foreign on one side alone is changed by hand"
	byHandRelation   = "a partitioned or a foreign table is made and dropped by hand"
	byHandExclusion  = "an exclusion constraint is made by hand"
	byHandSequence   = "a sequence's type is changed by hand"
	byHandOwner      = "the column that owns a sequence is changed by hand"
	byHandStart      = "a sequence's start is changed by hand"
	byHandUnread     = "it is not compared: the login may read the text of neither side"
	byHandQuery      = "this view's query is not one the app reads to replace"
	byHandIdentities = "a table with an identity column of this kind is made by hand"
	byHandClauses    = "a key, a check, or an index with a clause dbSelect does not write is made by hand"
	byHandBeyond     = "this property of a column is set by hand"
	byHandCollation  = "a column's collation or character set is changed by hand"
	byHandViewIndex  = "an index of a view is made and dropped by hand, and one to drop goes before the view's query changes"
	byHandOptions    = "a table's options are changed by hand"
	byHandInherited  = "its parent's column comes with another default or NULL, which are set by hand"
	byHandIncluding  = "a key that includes other columns is made by hand"
)

// difference is a SchemaDifference before it is built, with when it runs and, for a view, the query its order
// follows.
type difference struct {
	kind        dbselectv1.SchemaObjectKind
	object      string
	id          string
	part        string
	action      dbselectv1.DifferenceAction
	source      string
	target      string
	change      *dbselectv1.SchemaChange
	reason      string
	destructive bool
	// phase is when an unapplied difference would run; an applied one's is its change's.
	phase int
	// query is a view's: the source's where it is made or changed, the target's where it is dropped.
	query string
}

// comparer compares the source's schema, from, with the target's, to.
type comparer struct {
	c        Comparison
	from, to string
	// live reports that neither side is a file.
	live bool
	// qualified find a name qualified by the source's schema and by the target's.
	fromQualified, toQualified *regexp.Regexp
	// sources and targets are each side's relations, by name.
	sources, targets map[string]*dbselectv1.RelationDetails
	out              []difference
}

// Compare lists what the target's schema needs to be the source's, in the order the changes run, each with the
// change that makes it in the target's engine where the app can. A key, a foreign key, a check, and an index are
// matched by what they are, and one whose name alone differs is renamed; the rest of a schema's objects are
// matched by name. A name qualified by its own side's schema is read unqualified, and text is compared with its
// white space collapsed.
func Compare(source, target *SchemaSnapshot, c Comparison) []*dbselectv1.SchemaDifference {
	if c.Reread != nil {
		source, target = cloneSchema(source), cloneSchema(target)
		c.Reread(source)
		c.Reread(target)
	}
	k := &comparer{c: c, live: source.Live && target.Live, from: source.Schema, to: target.Schema, fromQualified: qualifier(source.Schema), toQualified: qualifier(target.Schema)}
	k.enums(source.Enums, target.Enums)
	k.relations(source.Relations, target.Relations)
	k.sequences(source, target)
	k.routines(source.Routines, target.Routines)
	return k.ordered()
}

// qualifier finds a name qualified by schema, in any engine's quotes, or bare in any case where schema is a plain
// name: the schema's part is the first match.
func qualifier(schema string) *regexp.Regexp {
	quoted := func(open, close string) string {
		return regexp.QuoteMeta(open + strings.ReplaceAll(schema, close, close+close) + close + ".")
	}
	alternatives := []string{quoted(`"`, `"`), quoted("`", "`"), quoted("[", "]")}
	if plainName.MatchString(schema) {
		alternatives = append(alternatives, `(?i:\b`+regexp.QuoteMeta(schema)+`\.)`)
	}
	// What comes before a bare name cannot be part of a longer one.
	return regexp.MustCompile("(^|[^\\pL\\pN_$#@.\"`\\]])(" + strings.Join(alternatives, "|") + ")")
}

// read is text as it compares: unqualified by its own side's schema, its white space collapsed outside its strings.
func (k *comparer) read(text string, source bool) string {
	re := k.toQualified
	if source {
		re = k.fromQualified
	}
	return collapseCode(k.unqualified(k.filed(text), re), k.c.Syntax)
}

// filed is text as the file of a migration has it, which the other side may have been made by.
func (k *comparer) filed(text string) string {
	if k.c.Filed == nil {
		return text
	}
	return k.c.Filed(text)
}

func (k *comparer) unqualified(text string, re *regexp.Regexp) string {
	return requalified(text, k.c.Syntax, re, func(part string) string { return re.ReplaceAllString(part, "${1}") })
}

// write is the source's text as the target runs it: a name qualified by the source's schema qualified by the
// target's, in the quotes it was.
func (k *comparer) write(text string) string {
	if k.from == k.to {
		return text
	}
	return requalified(text, k.c.Syntax, k.fromQualified, func(part string) string {
		return k.fromQualified.ReplaceAllStringFunc(part, func(match string) string {
			sub := k.fromQualified.FindStringSubmatch(match)
			return sub[1] + qualified(k.to, sub[2])
		})
	})
}

// qualified is schema as the qualification it replaces writes it: in the same quotes, else bare where it is a
// plain name.
func qualified(schema, replaced string) string {
	switch replaced[0] {
	case '`':
		return "`" + strings.ReplaceAll(schema, "`", "``") + "`."
	case '[':
		return "[" + strings.ReplaceAll(schema, "]", "]]") + "]."
	case '"':
	default:
		if plainName.MatchString(schema) {
			return schema + "."
		}
	}
	return `"` + strings.ReplaceAll(schema, `"`, `""`) + `".`
}

// collapse is text with each run of white space one space, and none at its ends.
func collapse(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// collapseCode is collapse, but for the white space in strings and in quoted names, which is theirs, and the end of a
// comment, which on one line may take in the code after it.
func collapseCode(text string, syntax sqlsplit.Syntax) string {
	commented := strings.Contains(text, "--") || strings.Contains(text, "/*") || strings.Contains(text, "#")
	if !commented && (!strings.ContainsAny(text, "'\"`[$") || !uncollapsed.MatchString(text)) {
		return collapse(text)
	}
	r := []rune(text)
	var out strings.Builder
	last := 0
	for _, t := range sqlsplit.Tokens(text, syntax) {
		before := string(r[last:t.Offset])
		out.WriteString(before)
		if strings.TrimSpace(before) != "" {
			out.WriteString(commentEnd)
		}
		for _, c := range r[t.Offset:t.End] {
			if (t.Kind == sqlsplit.Literal || t.Kind == sqlsplit.Quoted) && unicode.IsSpace(c) {
				// A rune of private use stands for it on both sides.
				c += 0xE000
			}
			out.WriteRune(c)
		}
		last = t.End
	}
	out.WriteString(string(r[last:]))
	return collapse(out.String())
}

// commentEnd is a rune of private use, as those of a string's white space are, that no white space becomes.
const commentEnd = " \uf8ff "

// uncollapsed is white space that collapse changes.
var uncollapsed = regexp.MustCompile(`[^\S ]|  `)

func (k *comparer) generated(name string) bool {
	return k.c.Generated != nil && k.c.Generated(name)
}

func (k *comparer) add(d difference) {
	if d.change != nil {
		d.phase = schemaPhase(d.change)
	}
	k.out = append(k.out, d)
}

// ordered is the differences in the order their changes run: by phase, then by object and part, a view made or
// changed after the views its query names, and one dropped before the views that name it. Each id is its own.
func (k *comparer) ordered() []*dbselectv1.SchemaDifference {
	slices.SortStableFunc(k.out, func(a, b difference) int {
		return cmp.Or(cmp.Compare(a.phase, b.phase), cmp.Compare(a.object, b.object), cmp.Compare(a.part, b.part), cmp.Compare(a.id, b.id))
	})
	for _, phase := range []int{phaseDropViews, phaseViews} {
		start := slices.IndexFunc(k.out, func(d difference) bool { return d.phase == phase })
		if start < 0 {
			continue
		}
		end := start
		for end < len(k.out) && k.out[end].phase == phase {
			end++
		}
		dependent(k.out[start:end], phase == phaseDropViews)
	}
	seen := map[string]int{}
	out := make([]*dbselectv1.SchemaDifference, len(k.out))
	for i, d := range k.out {
		id := d.id
		if n := seen[d.id]; n > 0 {
			id = fmt.Sprintf("%s#%d", d.id, n+1)
		}
		seen[d.id]++
		out[i] = dbselectv1.SchemaDifference_builder{
			Id:          new(id),
			ObjectKind:  d.kind.Enum(),
			Object:      new(d.object),
			Part:        new(d.part),
			Action:      d.action.Enum(),
			SourceText:  new(d.source),
			TargetText:  new(d.target),
			Change:      d.change,
			Reason:      new(d.reason),
			Destructive: new(d.destructive),
		}.Build()
	}
	return out
}

// dependent orders views so that each comes after the views its query names, or before them where first is set,
// and otherwise as they were. A cycle is left in the order it was.
func dependent(views []difference, first bool) {
	names := func(d difference, other difference) bool {
		return d.object != other.object && d.query != "" &&
			regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(other.object)+`\b`).MatchString(d.query)
	}
	ready := func(i int, placed []bool) bool {
		for j, other := range views {
			if !placed[j] && i != j && (!first && names(views[i], other) || first && names(other, views[i])) {
				return false
			}
		}
		return true
	}
	out := make([]difference, 0, len(views))
	placed := make([]bool, len(views))
	for len(out) < len(views) {
		next := -1
		for i := range views {
			if !placed[i] && ready(i, placed) {
				next = i
				break
			}
		}
		if next < 0 {
			next = slices.Index(placed, false)
		}
		out, placed[next] = append(out, views[next]), true
	}
	copy(views, out)
}

// isTable is a relation that holds rows of its own, against a view.
func isTable(r *dbselectv1.RelationDetails) bool {
	switch r.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW, dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		return false
	}
	return true
}

func objectKind(r *dbselectv1.RelationDetails) dbselectv1.SchemaObjectKind {
	if isTable(r) {
		return dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_TABLE
	}
	return dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_VIEW
}

func objectID(r *dbselectv1.RelationDetails) string {
	if isTable(r) {
		return "table:" + r.GetName()
	}
	return "view:" + r.GetName()
}

// names are the keys of two maps, in order.
func names[T any](a, b map[string]T) []string {
	var out []string
	for name := range a {
		out = append(out, name)
	}
	for name := range b {
		if _, ok := a[name]; !ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func alterTable(table string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new(table), Changes: changes}.Build()}.Build()
}

func (k *comparer) relations(source, target []*dbselectv1.RelationDetails) {
	byName := func(rs []*dbselectv1.RelationDetails) map[string]*dbselectv1.RelationDetails {
		out := make(map[string]*dbselectv1.RelationDetails, len(rs))
		for _, r := range rs {
			out[r.GetName()] = r
		}
		return out
	}
	src, tgt := byName(source), byName(target)
	k.sources, k.targets = src, tgt
	for _, name := range names(src, tgt) {
		s, t := src[name], tgt[name]
		switch {
		case s != nil && (s.GetUnreadable() != "" || t.GetUnreadable() != ""):
			k.unread(s, t)
		case t == nil:
			k.added(s)
		case s == nil:
			k.dropped(t)
		case isTable(s) != isTable(t):
			k.add(difference{kind: objectKind(s), object: name, id: objectID(s), action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE,
				source: kindName(s), target: kindName(t), reason: byHandKind, phase: phaseCreateTables})
		case isTable(s):
			if s.GetKind() != t.GetKind() {
				k.add(difference{kind: objectKind(s), object: name, id: objectID(s) + "/kind", action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE,
					source: kindName(s), target: kindName(t), reason: byHandTableKind, phase: phaseCreateTables})
			}
			k.table(s, t)
		default:
			k.view(s, t)
		}
	}
}

func kindName(r *dbselectv1.RelationDetails) string {
	switch r.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		return "view"
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		return "materialized view"
	case dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE:
		return "partitioned table"
	case dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
		return "foreign table"
	}
	return "table"
}

// summary is a table's columns and their types, as a difference shows the table.
func summary(r *dbselectv1.RelationDetails) string {
	parts := make([]string, len(r.GetColumns()))
	for i, c := range r.GetColumns() {
		parts[i] = c.GetName() + " " + c.GetDataType()
	}
	return strings.Join(parts, ", ")
}

// added is a relation the target lacks: a table made with its keys, checks, indexes, comments, and triggers, or a
// view.
func (k *comparer) added(s *dbselectv1.RelationDetails) {
	add := dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD
	d := difference{kind: objectKind(s), object: s.GetName(), id: objectID(s), action: add}
	switch s.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		d.source, d.query = s.GetViewQuery(), s.GetViewQuery()
		if strings.TrimSpace(s.GetViewQuery()) == "" {
			d.source, d.reason, d.phase = s.GetDefinition(), byHandQuery, phaseViews
			k.add(d)
			return
		}
		d.change = dbselectv1.SchemaChange_builder{CreateView: dbselectv1.NewView_builder{
			Name: new(s.GetName()), Query: new(k.write(s.GetViewQuery())), Columns: s.GetViewColumns(), Options: new(s.GetOptions()),
		}.Build()}.Build()
		k.add(d)
		k.comment(s, nil)
		k.viewParts(s, dbselectv1.RelationDetails_builder{Kind: s.GetKind().Enum()}.Build())
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		d.source, d.reason, d.phase = s.GetDefinition(), byHandMaterial, phaseViews
		k.add(d)
	case dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE, dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
		d.source, d.reason, d.phase = summary(s), byHandRelation, phaseCreateTables
		k.add(d)
	default:
		if d.reason = k.fixed(s); d.reason != "" {
			d.source, d.phase = strings.TrimSpace(summary(s)+" "+s.GetOptions()), phaseCreateTables
			k.add(d)
			return
		}
		k.newTable(s, d)
	}
}

func (k *comparer) fixed(r *dbselectv1.RelationDetails) string {
	if k.c.Fixed == nil {
		return ""
	}
	return k.c.Fixed(r.GetOptions())
}

// newTable is a table the target lacks, made with what it holds: a generated column, an exclusion constraint, and
// an index the editor cannot make are each a difference of their own, made by hand.
func (k *comparer) newTable(s *dbselectv1.RelationDetails, d difference) {
	table := s.GetName()
	d.source = summary(s)
	spec := dbselectv1.TableSpec_builder{PrimaryKey: s.GetPrimaryKey()}.Build()
	without := s.GetOptions()
	if k.c.Options != nil && without != "" {
		var made string
		if made, without = k.c.Options(without); made != "" {
			spec.SetBeyond(made)
		}
	}
	for _, c := range s.GetColumns() {
		if c.GetGenerated() != "" {
			k.add(difference{kind: d.kind, object: table, id: d.id + "/column:" + c.GetName(), part: "column " + c.GetName(),
				action: d.action, source: columnText(c), reason: byHandGenerated, phase: phaseColumns})
			continue
		}
		clause := ""
		if c.GetIdentity() != "" {
			ok := false
			if k.c.Identity != nil {
				clause, ok = k.c.Identity(c.GetIdentity())
			}
			if !ok {
				d.reason, d.phase = byHandIdentities, phaseCreateTables
				k.add(d)
				return
			}
		}
		dataType, left := k.newType(c, clause)
		if left != "" {
			k.add(difference{kind: d.kind, object: table, id: d.id + "/column:" + c.GetName() + "/beyond", part: "column " + c.GetName(),
				action: d.action, source: left, reason: byHandBeyond, phase: phaseColumns})
		}
		spec.SetColumns(append(spec.GetColumns(), dbselectv1.ColumnSpec_builder{
			Name:         new(c.GetName()),
			DataType:     new(dataType),
			Nullable:     new(c.GetNullable()),
			DefaultValue: new(k.write(c.GetDefaultValue())),
		}.Build()))
	}
	var then []*dbselectv1.TableChange
	for _, c := range s.GetConstraints() {
		why := k.byHandKey(c)
		switch {
		case why != "":
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
				spec.SetPrimaryKey(nil)
			}
			k.add(difference{kind: d.kind, object: table, id: d.id + "/" + constraintID(c), part: constraintPart(c),
				action: d.action, source: withBeyond(c), reason: why, phase: phaseKeys})
		case c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
			// A name a database gives the key itself is given again.
			if name := c.GetName(); !k.generated(name) && name != table+"_pkey" {
				spec.SetPrimaryKeyName(name)
			}
			spec.SetPrimaryKeyBeyond(c.GetBeyond())
		default:
			then = append(then, dbselectv1.TableChange_builder{AddConstraint: k.constraintSpec(c, c.GetName())}.Build())
		}
	}
	generated := func(column string) bool {
		return slices.ContainsFunc(s.GetColumns(), func(c *dbselectv1.ColumnDetails) bool { return c.GetName() == column && c.GetGenerated() != "" })
	}
	for _, i := range k.indexes(s) {
		if spec := k.indexSpec(s, i); spec != nil && !slices.ContainsFunc(spec.GetColumns(), generated) {
			then = append(then, dbselectv1.TableChange_builder{AddIndex: spec}.Build())
			continue
		}
		k.add(difference{kind: d.kind, object: table, id: d.id + "/index:" + i.GetName(), part: "index " + i.GetName(),
			action: d.action, source: i.GetDefinition(), reason: byHandIndex, phase: phaseKeys})
	}
	if s.GetComment() != "" {
		then = append(then, dbselectv1.TableChange_builder{SetComment: new(s.GetComment())}.Build())
	}
	for _, c := range s.GetColumns() {
		if c.GetComment() != "" && c.GetGenerated() == "" {
			then = append(then, columnComment(c.GetName(), c.GetComment()))
		}
	}
	for _, t := range s.GetTriggers() {
		then = append(then, k.addTrigger(t)...)
	}
	d.change = dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{Name: new(table), Table: spec, Then: then}.Build()}.Build()
	k.add(d)
	if text := optionsText(s.GetAccessMethod(), without); text != "" {
		k.add(difference{kind: d.kind, object: table, id: d.id + "/options", part: "options", action: d.action, source: text, reason: byHandOptions, phase: phaseComments})
	}
}

// newType is a column's type as the target makes it, with the clauses after it, identity the one that makes it count, and
// what the column has beyond them that the app does not make.
func (k *comparer) newType(c *dbselectv1.ColumnDetails, identity string) (dataType, left string) {
	dataType = k.write(c.GetDataType())
	var without []string
	switch collation := c.GetCollation(); {
	case collationClause.MatchString(collation):
		dataType += " " + k.write(collation)
	case collation != "":
		without = append(without, collation)
	}
	if c.GetInvisible() {
		if k.c.Invisible != "" {
			dataType += " " + k.c.Invisible
		} else {
			without = append(without, invisible)
		}
	}
	if identity != "" {
		dataType += " " + identity
	}
	if c.GetBeyond() != "" {
		clause, ok := "", false
		if k.c.ColumnClause != nil {
			clause, ok = k.c.ColumnClause(c.GetBeyond())
		}
		if ok {
			dataType += " " + clause
		} else {
			without = append(without, c.GetBeyond())
		}
	}
	return dataType, strings.Join(without, " ")
}

// invisible is a column that a SELECT * leaves out, in words.
const invisible = "INVISIBLE"

// collationClause is a collation or a character set named after a type, and nothing else: it may be a file's.
var collationClause = regexp.MustCompile(`^(?:CHARACTER SET \w+|(?:CHARACTER SET \w+ )?COLLATE (?:\w+|"(?:[^"]|"")+")(?:\.(?:\w+|"(?:[^"]|"")+"))*)$`)

// options are what a relation is made with beside its columns, its keys, and its query, where the target's are not the
// source's.
func (k *comparer) options(s, t *dbselectv1.RelationDetails) {
	if collapse(s.GetOptions()) == collapse(t.GetOptions()) && s.GetAccessMethod() == t.GetAccessMethod() {
		return
	}
	source, target := optionsText(s.GetAccessMethod(), s.GetOptions()), optionsText(t.GetAccessMethod(), t.GetOptions())
	k.add(difference{kind: objectKind(s), object: s.GetName(), id: objectID(s) + "/options", part: "options", action: textAction(source, target),
		source: source, target: target, reason: byHandOptions, phase: phaseComments})
}

func optionsText(accessMethod, options string) string {
	if accessMethod != "" {
		options = "USING " + accessMethod + " " + options
	}
	return strings.TrimSpace(options)
}

// dropped is a relation the source lacks.
func (k *comparer) dropped(t *dbselectv1.RelationDetails) {
	d := difference{kind: objectKind(t), object: t.GetName(), id: objectID(t), action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, destructive: true}
	switch t.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		d.target, d.query = t.GetViewQuery(), t.GetViewQuery()
		d.change = dbselectv1.SchemaChange_builder{DropView: new(t.GetName())}.Build()
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		d.target, d.reason, d.phase = t.GetDefinition(), byHandMaterial, phaseDropViews
	case dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE, dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
		// Its drop takes its partitions, which may be tables that the source has.
		d.target, d.reason, d.phase = summary(t), byHandRelation, phaseDropTables
	default:
		d.target = summary(t)
		if d.reason = k.fixed(t); d.reason != "" {
			d.phase = phaseDropTables
			break
		}
		d.change = dbselectv1.SchemaChange_builder{DropTable: new(t.GetName())}.Build()
	}
	k.add(d)
}

func (k *comparer) view(s, t *dbselectv1.RelationDetails) {
	d := difference{kind: dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_VIEW, object: s.GetName(), id: objectID(s) + "/query", part: "query",
		action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE}
	switch {
	case s.GetKind() != t.GetKind():
		d.source, d.target, d.reason, d.phase = kindName(s), kindName(t), byHandMaterial, phaseViews
		k.add(d)
	case k.live && s.GetViewQuery()+s.GetDefinition() == "" && t.GetViewQuery()+t.GetDefinition() == "":
		d.reason, d.phase = byHandUnread, phaseViews
		k.add(d)
	case s.GetViewQuery() == "" || t.GetViewQuery() == "":
		if k.read(s.GetDefinition(), true) != k.read(t.GetDefinition(), false) {
			reason := byHandQuery
			if s.GetKind() == dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW {
				reason = byHandMaterial
			}
			d.source, d.target, d.reason, d.phase = s.GetDefinition(), t.GetDefinition(), reason, phaseViews
			k.add(d)
		}
	case !slices.Equal(s.GetViewColumns(), t.GetViewColumns()) || collapse(s.GetOptions()) != collapse(t.GetOptions()):
		d.source, d.target, d.query = headed(s), headed(t), s.GetViewQuery()
		change := dbselectv1.TableChange_builder{
			SetViewQuery: new(k.write(s.GetViewQuery())),
			ViewHead:     dbselectv1.ViewHead_builder{Columns: s.GetViewColumns(), Options: new(s.GetOptions())}.Build(),
		}
		d.change = alterTable(s.GetName(), change.Build())
		k.add(d)
	case k.read(s.GetViewQuery(), true) != k.read(t.GetViewQuery(), false):
		d.source, d.target, d.query = s.GetViewQuery(), t.GetViewQuery(), s.GetViewQuery()
		d.change = alterTable(s.GetName(), dbselectv1.TableChange_builder{SetViewQuery: new(k.write(s.GetViewQuery()))}.Build())
		k.add(d)
	}
	if s.GetKind() == t.GetKind() && s.GetViewQuery() == "" {
		k.options(s, t)
	}
	k.comment(s, t)
	if s.GetKind() == t.GetKind() {
		k.viewParts(s, t)
	}
}

// viewParts are what a view has beside its query: its columns' comments and defaults, its triggers, and its indexes, which
// are made by hand. A view the target lacks is t with none.
func (k *comparer) viewParts(s, t *dbselectv1.RelationDetails) {
	for _, c := range s.GetColumns() {
		to := ColumnOf(t, c.GetName())
		if to == nil && len(t.GetColumns()) > 0 && s.GetKind() == dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW {
			continue
		}
		if !k.c.TheirComments {
			k.columnComment(s, c, to)
		}
		if !k.c.ViewDefaults || k.read(c.GetDefaultValue(), true) == k.read(to.GetDefaultValue(), false) {
			continue
		}
		k.add(difference{kind: objectKind(s), object: s.GetName(), id: objectID(s) + "/column:" + c.GetName(), part: "column " + c.GetName(),
			action: textAction(c.GetDefaultValue(), to.GetDefaultValue()), source: c.GetDefaultValue(), target: to.GetDefaultValue(),
			change: alterTable(s.GetName(), viewDefault(c.GetName(), k.write(c.GetDefaultValue())))})
	}
	k.triggers(s, t)
	if s.GetKind() == dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW && k.read(s.GetDefinition(), true) != k.read(t.GetDefinition(), false) {
		// It is made again whole, by hand.
		return
	}
	si, ti := s.GetIndexes(), t.GetIndexes()
	_, renamed, changed, added, dropped := matched(si, ti, k.indexKey, (*dbselectv1.Index).GetName)
	index := func(action dbselectv1.DifferenceAction, i, old *dbselectv1.Index) {
		name := cmp.Or(i.GetName(), old.GetName())
		k.add(difference{kind: objectKind(s), object: s.GetName(), id: objectID(s) + "/index:" + name, part: "index " + name,
			action: action, source: i.GetDefinition(), target: old.GetDefinition(), reason: byHandViewIndex, phase: phaseKeys})
	}
	for _, p := range slices.Concat(renamed, changed) {
		index(dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, si[p[0]], ti[p[1]])
	}
	for _, n := range added {
		index(dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, si[n], nil)
	}
	for _, n := range dropped {
		index(dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, nil, ti[n])
	}
}

func viewDefault(column, value string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(column), DefaultValue: new(value)}.Build()}.Build()
}

// headed is a view's query after what the view has beside it.
func headed(r *dbselectv1.RelationDetails) string {
	head := r.GetOptions()
	if names := r.GetViewColumns(); len(names) > 0 {
		head = strings.TrimSpace("(" + strings.Join(names, ", ") + ") " + head)
	}
	if head == "" {
		return r.GetViewQuery()
	}
	return head + " AS\n" + r.GetViewQuery()
}

// comment is a relation's comment where the target's is not the source's: t is nil for a relation the target
// lacks, whose comment is set once it is made.
func (k *comparer) comment(s, t *dbselectv1.RelationDetails) {
	if s.GetComment() == t.GetComment() {
		return
	}
	k.add(difference{
		kind: objectKind(s), object: s.GetName(), id: objectID(s) + "/comment", part: "comment",
		action: textAction(s.GetComment(), t.GetComment()), source: s.GetComment(), target: t.GetComment(),
		destructive: s.GetComment() == "",
		change:      alterTable(s.GetName(), dbselectv1.TableChange_builder{SetComment: new(s.GetComment())}.Build()),
	})
}

// textAction is an add where only the source has text, a drop where only the target does, else a change.
func textAction(source, target string) dbselectv1.DifferenceAction {
	switch {
	case target == "":
		return dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD
	case source == "":
		return dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP
	}
	return dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE
}

func columnComment(column, comment string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: new(column), Comment: new(comment)}.Build()}.Build()
}

// columnText is a column as a difference shows it.
func columnText(c *dbselectv1.ColumnDetails) string {
	parts := []string{c.GetDataType()}
	if c.GetCollation() != "" {
		parts = append(parts, c.GetCollation())
	}
	if c.GetInvisible() {
		parts = append(parts, invisible)
	}
	switch {
	case c.GetGenerated() != "":
		parts = append(parts, "GENERATED "+c.GetGenerated())
	case c.GetIdentity() != "":
		parts = append(parts, "IDENTITY "+c.GetIdentity())
	case c.GetDefaultValue() != "":
		parts = append(parts, "DEFAULT "+c.GetDefaultValue())
	}
	if !c.GetNullable() {
		parts = append(parts, "NOT NULL")
	}
	if c.GetBeyond() != "" {
		parts = append(parts, c.GetBeyond())
	}
	return strings.Join(parts, " ")
}

// table is a table both schemas have: its columns, comments, keys, checks, foreign keys, indexes, and triggers.
func (k *comparer) table(s, t *dbselectv1.RelationDetails) {
	s, t = k.inherited(s, t)
	table := s.GetName()
	id := objectID(s)
	kind := dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_TABLE
	targets := map[string]*dbselectv1.ColumnDetails{}
	for _, c := range t.GetColumns() {
		targets[c.GetName()] = c
	}
	for _, c := range s.GetColumns() {
		d := difference{kind: kind, object: table, id: id + "/column:" + c.GetName(), part: "column " + c.GetName()}
		tc := targets[c.GetName()]
		delete(targets, c.GetName())
		if tc != nil {
			k.column(d, c, tc)
			k.columnComment(s, c, tc)
			continue
		}
		d.action, d.source = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, columnText(c)
		if c.GetGenerated() != "" || c.GetIdentity() != "" {
			d.reason, d.phase = byHandIdentity, phaseColumns
			k.add(d)
			continue
		}
		dataType, left := k.newType(c, "")
		if left != "" {
			k.add(difference{kind: kind, object: table, id: d.id + "/beyond", part: d.part, action: d.action, source: left, reason: byHandBeyond, phase: phaseColumns})
		}
		d.change = alterTable(table, dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
			Name:         new(c.GetName()),
			DataType:     new(dataType),
			Nullable:     new(c.GetNullable()),
			DefaultValue: new(k.write(c.GetDefaultValue())),
		}.Build()}.Build())
		k.add(d)
		k.columnComment(s, c, nil)
	}
	for _, c := range t.GetColumns() {
		if _, ok := targets[c.GetName()]; !ok {
			continue
		}
		k.add(difference{kind: kind, object: table, id: id + "/column:" + c.GetName(), part: "column " + c.GetName(),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, target: columnText(c), destructive: true,
			change: alterTable(table, dbselectv1.TableChange_builder{DropColumn: new(c.GetName())}.Build())})
	}
	k.options(s, t)
	k.comment(s, t)
	k.constraints(s, t)
	k.indexDifferences(s, t)
	k.triggers(s, t)
}

// column is a column both tables have: its type, nullability, and default changed where they differ, a type's
// change destructive.
func (k *comparer) column(d difference, s, t *dbselectv1.ColumnDetails) {
	typed := k.read(s.GetDataType(), true) != k.read(t.GetDataType(), false)
	nullable := s.GetNullable() != t.GetNullable()
	defaulted := k.read(s.GetDefaultValue(), true) != k.read(t.GetDefaultValue(), false)
	special := s.GetIdentity() != t.GetIdentity() || k.read(s.GetGenerated(), true) != k.read(t.GetGenerated(), false)
	apart := func(part, source, target, reason string) {
		k.add(difference{kind: d.kind, object: d.object, id: d.id + "/" + part, part: d.part, action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE,
			source: source, target: target, reason: reason, phase: phaseColumns})
	}
	lasting := func(c *dbselectv1.ColumnDetails) string {
		if k.c.Lasting == nil {
			return collapse(c.GetBeyond())
		}
		return collapse(k.c.Lasting(c.GetBeyond()))
	}
	if lasting(s) != lasting(t) {
		apart("beyond", s.GetBeyond(), t.GetBeyond(), byHandBeyond)
	}
	// A type that holds no text leaves the old one's collation behind.
	sheds := typed && s.GetCollation() == "" && s.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	if !sheds && k.read(s.GetCollation(), true) != k.read(t.GetCollation(), false) {
		apart("collation", s.GetCollation(), t.GetCollation(), byHandCollation)
	}
	if s.GetInvisible() != t.GetInvisible() {
		text := map[bool]string{true: invisible, false: "VISIBLE"}
		seen := difference{kind: d.kind, object: d.object, id: d.id + "/invisible", part: d.part, action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE,
			source: text[s.GetInvisible()], target: text[t.GetInvisible()], reason: byHandBeyond, phase: phaseColumns}
		if k.c.Invisible != "" {
			seen.reason = ""
			seen.change = alterTable(d.object, dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(s.GetName()), Invisible: new(s.GetInvisible())}.Build()}.Build())
		}
		k.add(seen)
	}
	if !typed && !nullable && !defaulted && !special {
		return
	}
	d.action, d.source, d.target = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, columnText(s), columnText(t)
	if special || s.GetIdentity() != "" || s.GetGenerated() != "" || t.GetGenerated() != "" {
		d.reason, d.phase = byHandIdentity, phaseColumns
		k.add(d)
		return
	}
	alter := dbselectv1.AlterColumn_builder{Name: new(s.GetName())}.Build()
	if typed {
		alter.SetDataType(k.write(s.GetDataType()))
	}
	if nullable {
		alter.SetNullable(s.GetNullable())
	}
	if defaulted {
		alter.SetDefaultValue(k.write(s.GetDefaultValue()))
	}
	d.destructive = typed
	d.change = alterTable(d.object, dbselectv1.TableChange_builder{AlterColumn: alter}.Build())
	k.add(d)
}

// columnComment is the comment of a column of r where the target's differs: t is nil for a column the target lacks.
func (k *comparer) columnComment(r *dbselectv1.RelationDetails, s, t *dbselectv1.ColumnDetails) {
	if s.GetComment() == t.GetComment() {
		return
	}
	k.add(difference{
		kind: objectKind(r), object: r.GetName(), id: objectID(r) + "/comment:" + s.GetName(),
		part: "comment on column " + s.GetName(), action: textAction(s.GetComment(), t.GetComment()),
		source: s.GetComment(), target: t.GetComment(), destructive: s.GetComment() == "",
		change: alterTable(r.GetName(), columnComment(s.GetName(), s.GetComment())),
	})
}

// identities are the columns of a schema's identities, as schema.table.column: the sequence behind one is the
// column's, made with it.
func identities(s *SchemaSnapshot) map[string]bool {
	out := map[string]bool{}
	for _, r := range s.Relations {
		for _, c := range r.GetColumns() {
			if c.GetIdentity() != "" {
				out[r.GetSchema()+"."+r.GetName()+"."+c.GetName()] = true
			}
		}
	}
	return out
}

// enums are the schemas' enum types, matched by name.
func (k *comparer) enums(source, target []*dbselectv1.EnumType) {
	byName := func(es []*dbselectv1.EnumType) map[string]*dbselectv1.EnumType {
		out := make(map[string]*dbselectv1.EnumType, len(es))
		for _, e := range es {
			out[e.GetName()] = e
		}
		return out
	}
	src, tgt := byName(source), byName(target)
	for _, name := range names(src, tgt) {
		s, t := src[name], tgt[name]
		d := difference{kind: dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_ENUM, object: name, id: "enum:" + name,
			source: strings.Join(s.GetLabels(), ", "), target: strings.Join(t.GetLabels(), ", ")}
		switch {
		case t == nil:
			d.action = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD
			d.change = dbselectv1.SchemaChange_builder{CreateEnum: dbselectv1.NewEnum_builder{Name: new(name), Labels: s.GetLabels()}.Build()}.Build()
		case s == nil:
			d.action, d.destructive = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, true
			d.change = dbselectv1.SchemaChange_builder{DropEnum: new(name)}.Build()
		case !slices.Equal(s.GetLabels(), t.GetLabels()):
			d.action, d.reason, d.phase = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, byHandEnumValues, phaseSequences
		default:
			continue
		}
		k.add(d)
	}
}

// cacheOf is a sequence's cache, empty where it caches none.
func cacheOf(s *dbselectv1.SequenceDetails) string {
	if cache := strings.TrimSpace(s.GetCache()); cache != "1" {
		return cache
	}
	return ""
}

// sequenceText is a sequence's settings as a difference shows them.
func sequenceText(s *dbselectv1.SequenceDetails) string {
	parts := []string{}
	add := func(label, value string) {
		if value != "" {
			parts = append(parts, label+" "+value)
		}
	}
	add("AS", s.GetDataType())
	add("START WITH", s.GetStartValue())
	add("INCREMENT BY", s.GetIncrement())
	add("MINVALUE", s.GetMinValue())
	add("MAXVALUE", s.GetMaxValue())
	add("CACHE", cacheOf(s))
	if s.GetCycle() {
		parts = append(parts, "CYCLE")
	} else {
		parts = append(parts, "NO CYCLE")
	}
	return strings.Join(parts, " ")
}

// sequences are the schemas' sequences, matched by name, but for those behind an identity column, which comes
// with its table.
func (k *comparer) sequences(source, target *SchemaSnapshot) {
	byName := func(s *SchemaSnapshot) map[string]*dbselectv1.SequenceDetails {
		owned := identities(s)
		out := map[string]*dbselectv1.SequenceDetails{}
		for _, seq := range s.Sequences {
			if !owned[seq.GetOwnedBy()] {
				out[seq.GetName()] = seq
			}
		}
		return out
	}
	kind := dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_SEQUENCE
	src, tgt := byName(source), byName(target)
	for _, name := range names(src, tgt) {
		s, t := src[name], tgt[name]
		d := difference{kind: kind, object: name, id: "sequence:" + name}
		switch {
		case t == nil:
			d.action, d.source = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, sequenceText(s)
			d.change = dbselectv1.SchemaChange_builder{CreateSequence: dbselectv1.NewSequence_builder{
				Name: new(name),
				Sequence: dbselectv1.SequenceDetails_builder{
					DataType:   new(s.GetDataType()),
					StartValue: new(s.GetStartValue()),
					Increment:  new(s.GetIncrement()),
					MinValue:   new(s.GetMinValue()),
					MaxValue:   new(s.GetMaxValue()),
					Cache:      new(cacheOf(s)),
					Cycle:      new(s.GetCycle()),
					OwnedBy:    new(ownerIn(s, source.Schema, target.Schema)),
				}.Build(),
			}.Build()}.Build()
			k.add(d)
		case s == nil:
			d.action, d.target, d.destructive = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, sequenceText(t), true
			d.change = dbselectv1.SchemaChange_builder{DropSequence: new(name)}.Build()
			k.add(d)
		default:
			k.sequence(d, s, t)
			if from, to := ownerIn(s, source.Schema, target.Schema), t.GetOwnedBy(); from != to {
				k.add(difference{kind: kind, object: name, id: d.id + "/owner", part: "owner", action: textAction(from, to),
					source: from, target: to, reason: byHandOwner, phase: phaseSequences})
			}
		}
	}
}

// ownerIn is the column that owns a sequence, as it is called in another schema.
func ownerIn(s *dbselectv1.SequenceDetails, schema, to string) string {
	if column, ok := strings.CutPrefix(s.GetOwnedBy(), schema+"."); ok {
		return to + "." + column
	}
	return s.GetOwnedBy()
}

// sequence is a sequence both schemas have: what ALTER SEQUENCE sets changed where it differs, and its type and
// start each by hand.
func (k *comparer) sequence(d difference, s, t *dbselectv1.SequenceDetails) {
	d.action, d.source, d.target = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, sequenceText(s), sequenceText(t)
	if collapse(s.GetDataType()) != collapse(t.GetDataType()) {
		d.reason, d.phase = byHandSequence, phaseSequences
		k.add(d)
		return
	}
	change := &dbselectv1.SequenceChange{}
	if s.GetIncrement() != t.GetIncrement() {
		change.SetIncrement(s.GetIncrement())
	}
	if s.GetMinValue() != t.GetMinValue() {
		change.SetMinValue(s.GetMinValue())
	}
	if s.GetMaxValue() != t.GetMaxValue() {
		change.SetMaxValue(s.GetMaxValue())
	}
	if cacheOf(s) != cacheOf(t) {
		change.SetCache(cacheOf(s))
	}
	if s.GetCycle() != t.GetCycle() {
		change.SetCycle(s.GetCycle())
	}
	if !proto.Equal(change, &dbselectv1.SequenceChange{}) {
		d.change = dbselectv1.SchemaChange_builder{AlterSequence: dbselectv1.SequenceChanges_builder{Name: new(d.object), Change: change}.Build()}.Build()
		k.add(d)
	}
	if s.GetStartValue() != t.GetStartValue() {
		k.add(difference{kind: d.kind, object: d.object, id: d.id + "/start", part: "start", action: d.action,
			source: s.GetStartValue(), target: t.GetStartValue(), reason: byHandStart, phase: phaseSequences})
	}
}
