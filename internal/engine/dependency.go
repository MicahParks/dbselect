package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// DependencyReader is an engine that reads what uses an object and what it uses: CAPABILITY_DEPENDENCIES.
type DependencyReader interface {
	// Dependencies reads one level for one object, never a whole schema: ErrRelationNotFound or ErrRoutineNotFound
	// where there is none of its name, ErrUnsupported for a kind the engine has no list for. What the database
	// records is Evidence RECORDED, and what is found in a text NAMED. What the login could not read is in unread.
	Dependencies(ctx context.Context, q DependencyQuery) (*dbselectv1.DependencyLevel, error)
}

// DependencyQuery asks for one level.
type DependencyQuery struct {
	Object *dbselectv1.DependencyObject
	// Column is one of a table's or a view's columns, or empty for the whole.
	Column    string
	Direction dbselectv1.DependencyDirection
	// Change is what is to be done to the object, or to its column, which each dependent's effect then answers. Its
	// zero value is nothing, and no effect is set.
	Change DependencyChange
}

// DependencyChange is a drop, or a column's new type.
type DependencyChange struct {
	Drop     bool
	DataType string
}

// ViewRemaker is an engine that refuses to change the type of a column a view uses, and can drop the view and make
// it again around the change, in one transaction.
type ViewRemaker interface {
	TransactionalDDL
	// BlockingViews are the views a type change of the columns is refused for: those that use one, and those over
	// them to the end, in the order they are dropped. Only what the database records is listed.
	BlockingViews(ctx context.Context, schema, table string, columns []string) ([]*dbselectv1.BlockingView, error)
	// PlanRemake is the statements that drop views, given in the order they are dropped, and make each again as it
	// is now. One that cannot be made again whole is refused.
	PlanRemake(ctx context.Context, views []*dbselectv1.BlockingView) (*Remake, error)
}

// Remake is views dropped before a change and made again after it.
type Remake struct {
	Drop, Make []Statement
	// Applier runs the statements as ApplyDDL does, and keeps none of them unless each view is there again with all
	// it had.
	Applier DDLApplier
}

// Around is what applies a change: applier itself where no view is remade.
func (r *Remake) Around(applier DDLApplier) DDLApplier {
	if r == nil {
		return applier
	}
	return r.Applier
}

// ListDependencies is one level as DependencyReader reads it, sorted, with the object's own text where it has one.
func ListDependencies(ctx context.Context, db DB, q DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	reader, ok := db.(DependencyReader)
	if !ok {
		return nil, unsupported("listing dependencies")
	}
	level, err := reader.Dependencies(ctx, q)
	if err != nil {
		return nil, err
	}
	tidy(level, q.Object)
	switch q.Object.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW:
		r, err := db.Relation(ctx, q.Object.GetSchema(), q.Object.GetName())
		if err != nil {
			return textUnread(ctx, level, err)
		}
		if level.SetSource(cmp.Or(r.GetViewQuery(), r.GetDefinition())); level.GetSource() == "" {
			level.SetSourceUnreadable("the database shows this login no text of the view")
		}
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION, dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE, dbselectv1.DependencyKind_DEPENDENCY_KIND_PACKAGE:
		routines, ok := db.(RoutineReader)
		if !ok {
			break
		}
		r, err := routines.Routine(ctx, q.Object.GetSchema(), cmp.Or(q.Object.GetId(), q.Object.GetName()))
		if err != nil {
			return textUnread(ctx, level, err)
		}
		source := r.GetSource()
		if r.GetBody() != "" {
			source = strings.TrimRight(source, "\n") + "\n\n" + r.GetBody()
		}
		level.SetSource(source)
		if source == "" {
			level.SetSourceUnreadable(cmp.Or(r.GetUnreadable(), "the database shows this login no source"))
		}
	}
	return level, nil
}

// textUnread is a level whose object's own text could not be read, which is no reason to keep the list back: the text of
// a view may be hidden from a login, or name a table that is gone.
func textUnread(ctx context.Context, level *dbselectv1.DependencyLevel, err error) (*dbselectv1.DependencyLevel, error) {
	if ctx.Err() != nil {
		return nil, err
	}
	level.SetSourceUnreadable(err.Error())
	return level, nil
}

// tidy sorts a level by kind and name, joins what is listed twice, and leaves out the object itself. Of two
// evidences the database's own stands, and of two effects the graver.
func tidy(level *dbselectv1.DependencyLevel, self *dbselectv1.DependencyObject) {
	at := map[string]*dbselectv1.Dependency{}
	var out []*dbselectv1.Dependency
	for _, d := range level.GetDependencies() {
		key := DependencyKey(d.GetObject())
		if key == DependencyKey(self) {
			continue
		}
		had, ok := at[key]
		if !ok {
			at[key] = d
			out = append(out, d)
			continue
		}
		for _, c := range d.GetColumns() {
			if !slices.Contains(had.GetColumns(), c) {
				had.SetColumns(append(had.GetColumns(), c))
			}
		}
		if d.GetEvidence() == dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED {
			had.SetEvidence(d.GetEvidence())
		}
		if graver(d.GetEffect(), had.GetEffect()) {
			had.SetEffect(d.GetEffect())
		}
		if had.GetNote() == "" {
			had.SetNote(d.GetNote())
		}
	}
	slices.SortStableFunc(out, func(a, b *dbselectv1.Dependency) int {
		x, y := a.GetObject(), b.GetObject()
		return cmp.Or(cmp.Compare(x.GetKind(), y.GetKind()), cmp.Compare(x.GetSchema(), y.GetSchema()), cmp.Compare(x.GetTable(), y.GetTable()), cmp.Compare(x.GetName(), y.GetName()), cmp.Compare(x.GetId(), y.GetId()))
	})
	level.SetDependencies(out)
}

// gravity is the effects from the least to the gravest.
var gravity = []dbselectv1.DependencyEffect{
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNSPECIFIED,
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNKNOWN,
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES,
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS,
	dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS,
}

func graver(a, b dbselectv1.DependencyEffect) bool {
	return slices.Index(gravity, a) > slices.Index(gravity, b)
}

// DependencyKey tells one object from every other of its database.
func DependencyKey(o *dbselectv1.DependencyObject) string {
	return strings.Join([]string{o.GetKind().String(), o.GetType(), o.GetSchema(), o.GetTable(), o.GetName(), o.GetId()}, "\x00")
}

// AssessDependents is what uses each thing the changes drop or give another type, in the order given. What another
// of the changes drops or replaces is left out of every list, and so is a table the changes make. A routine that is
// dropped to be made again is listed as one dropped, and stays in the others' lists.
func AssessDependents(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange) ([]*dbselectv1.ChangeDependents, error) {
	remaker, _ := db.(ViewRemaker)
	var out []*dbselectv1.ChangeDependents
	gone := map[string]bool{}
	// The routines are read once, and only where a change drops one: a change names it by its id alone.
	var routines map[string]*dbselectv1.DependencyObject
	routine := func(id string) (*dbselectv1.DependencyObject, error) {
		reader, ok := db.(RoutineReader)
		if !ok {
			return nil, nil
		}
		if routines == nil {
			all, err := reader.Routines(ctx, schema)
			if err != nil {
				return nil, err
			}
			routines = map[string]*dbselectv1.DependencyObject{}
			for _, r := range all {
				routines[r.GetId()] = RoutineObject(schema, r.GetName(), r.GetId(), r.GetKind())
			}
		}
		return routines[id], nil
	}
	for i, c := range changes {
		add := func(part int, object *dbselectv1.DependencyObject, column, dataType string) {
			out = append(out, dbselectv1.ChangeDependents_builder{
				Change: proto.Uint32(uint32(i)), Part: proto.Uint32(uint32(part)), Object: object, Column: proto.String(column), DataType: proto.String(dataType),
			}.Build())
		}
		of := func(kind dbselectv1.DependencyKind, table, name string) *dbselectv1.DependencyObject {
			return dbselectv1.DependencyObject_builder{Kind: kind.Enum(), Schema: proto.String(schema), Table: proto.String(table), Name: proto.String(name)}.Build()
		}
		switch c.WhichChange() {
		case dbselectv1.SchemaChange_DropTable_case:
			gone[goneKey(of(dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, "", c.GetDropTable()))] = true
			add(0, of(dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, "", c.GetDropTable()), "", "")
		case dbselectv1.SchemaChange_DropView_case:
			gone[goneKey(of(dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, "", c.GetDropView()))] = true
			add(0, of(dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW, "", c.GetDropView()), "", "")
		case dbselectv1.SchemaChange_DropRoutine_case, dbselectv1.SchemaChange_ReplaceRoutine_case:
			id, remade := c.GetDropRoutine(), c.GetReplaceRoutine().GetRemake()
			if remade {
				id = c.GetReplaceRoutine().GetId()
			} else if !c.HasDropRoutine() {
				continue
			}
			object, err := routine(id)
			if err != nil {
				return nil, err
			}
			if object == nil {
				continue
			}
			if !remade {
				gone[goneKey(object)] = true
			}
			add(0, object, "", "")
		case dbselectv1.SchemaChange_AlterTable_case:
			table := c.GetAlterTable().GetName()
			whole := of(dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, "", table)
			for part, change := range c.GetAlterTable().GetChanges() {
				switch change.WhichChange() {
				case dbselectv1.TableChange_DropColumn_case:
					gone[goneKey(of(dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN, table, change.GetDropColumn()))] = true
					add(part, whole, change.GetDropColumn(), "")
				case dbselectv1.TableChange_AlterColumn_case:
					if change.GetAlterColumn().HasDataType() {
						add(part, whole, change.GetAlterColumn().GetName(), strings.TrimSpace(change.GetAlterColumn().GetDataType()))
					}
				case dbselectv1.TableChange_DropConstraint_case:
					drop := change.GetDropConstraint()
					kind := constraintDependency(drop.GetKind())
					gone[goneKey(of(kind, table, drop.GetName()))] = true
					if kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY {
						add(part, of(kind, table, drop.GetName()), "", "")
					}
				case dbselectv1.TableChange_DropIndex_case:
					index := of(dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX, table, change.GetDropIndex())
					gone[goneKey(index)] = true
					add(part, index, "", "")
				case dbselectv1.TableChange_DropTrigger_case:
					gone[goneKey(of(dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER, table, change.GetDropTrigger()))] = true
				}
			}
		}
	}
	g, gctx := crash.WithContext(ctx)
	g.SetLimit(readers)
	for _, c := range out {
		q := DependencyQuery{
			Object:    c.GetObject(),
			Column:    c.GetColumn(),
			Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY,
			Change:    DependencyChange{Drop: c.GetDataType() == "", DataType: c.GetDataType()},
		}
		g.Go(func() error {
			level, err := db.(DependencyReader).Dependencies(gctx, q)
			if errors.Is(err, ErrRelationNotFound) || errors.Is(err, ErrRoutineNotFound) || errors.Is(err, ErrUnsupported) {
				return nil
			}
			if err != nil {
				return err
			}
			tidy(level, q.Object)
			level.SetDependencies(slices.DeleteFunc(level.GetDependencies(), func(d *dbselectv1.Dependency) bool {
				o := d.GetObject()
				on := dbselectv1.DependencyObject_builder{Kind: dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE.Enum(), Schema: proto.String(o.GetSchema()), Name: proto.String(o.GetTable())}.Build()
				return gone[goneKey(o)] || o.GetTable() != "" && gone[goneKey(on)] && goneKey(q.Object) != goneKey(on)
			}))
			c.SetLevel(level)
			if remaker != nil && c.GetDataType() != "" {
				views, err := remaker.BlockingViews(gctx, c.GetObject().GetSchema(), c.GetObject().GetName(), []string{c.GetColumn()})
				if err != nil {
					return err
				}
				c.SetViews(views)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(c *dbselectv1.ChangeDependents) bool { return !c.HasLevel() }), nil
}

// goneKey is an object as the changes that drop it name it, which call a materialized view a view.
func goneKey(o *dbselectv1.DependencyObject) string {
	if o.GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW {
		return goneKey(dbselectv1.DependencyObject_builder{Kind: dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW.Enum(), Schema: proto.String(o.GetSchema()), Name: proto.String(o.GetName())}.Build())
	}
	return strings.Join([]string{o.GetKind().String(), o.GetSchema(), o.GetTable(), o.GetName(), o.GetId()}, "\x00")
}

func constraintDependency(kind dbselectv1.ConstraintKind) dbselectv1.DependencyKind {
	switch kind {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		return dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		return dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY
	}
	return dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK
}

// RelationObject names a relation as a dependency.
func RelationObject(schema, name string, kind dbselectv1.RelationKind) *dbselectv1.DependencyObject {
	k := dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE
	switch kind {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		k = dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		k = dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW
	}
	return dbselectv1.DependencyObject_builder{Kind: k.Enum(), Schema: proto.String(schema), Name: proto.String(name)}.Build()
}

// RoutineObject names a routine as a dependency, by the id RoutineReader.Routine reads it by.
func RoutineObject(schema, name, id string, kind dbselectv1.RoutineKind) *dbselectv1.DependencyObject {
	k := dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION
	switch kind {
	case dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE:
		k = dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE
	case dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE:
		k = dbselectv1.DependencyKind_DEPENDENCY_KIND_PACKAGE
	}
	return dbselectv1.DependencyObject_builder{Kind: k.Enum(), Schema: proto.String(schema), Name: proto.String(name), Id: proto.String(id)}.Build()
}

// PartObject names what is on a table: a key, a check, an index, a trigger, a generated column.
func PartObject(kind dbselectv1.DependencyKind, schema, table, name string) *dbselectv1.DependencyObject {
	return dbselectv1.DependencyObject_builder{Kind: kind.Enum(), Schema: proto.String(schema), Table: proto.String(table), Name: proto.String(name)}.Build()
}

// ForeignKeyDependent is a foreign key that points at the object asked of, columns those of the object it needs.
func ForeignKeyDependent(schema, table, name string, columns []string, source string) *dbselectv1.Dependency {
	return dbselectv1.Dependency_builder{
		Object:   PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY, schema, table, name),
		Columns:  columns,
		Evidence: dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED.Enum(),
		Source:   proto.String(source),
	}.Build()
}

// NameScan finds the names of the database's objects in SQL text, by one engine's syntax and rules of case.
type NameScan struct {
	Syntax sqlsplit.Syntax
	// Same reports a name of the text as one of the catalog's.
	Same func(n sqlsplit.Name, want string) bool
}

// Chains are text's names outside its strings and comments, each with those it is joined to by dots, keywords
// among them. A bare name a parenthesis follows is Called.
func (s NameScan) Chains(text string) [][]sqlsplit.Name {
	tokens := sqlsplit.Tokens(text, s.Syntax)
	named := func(i int) bool {
		return i < len(tokens) && (tokens[i].Kind == sqlsplit.Word || tokens[i].Kind == sqlsplit.Quoted)
	}
	mark := func(i int, text string) bool {
		return i < len(tokens) && tokens[i].Kind == sqlsplit.Mark && tokens[i].Text == text
	}
	var out [][]sqlsplit.Name
	for i := 0; i < len(tokens); i++ {
		if !named(i) {
			continue
		}
		chain := []sqlsplit.Name{tokens[i].Name(s.Syntax)}
		for mark(i+1, ".") && named(i+2) {
			i += 2
			chain = append(chain, tokens[i].Name(s.Syntax))
		}
		chain[len(chain)-1].Called = mark(i+1, "(")
		out = append(out, chain)
	}
	return out
}

// Mentions reports whether chains name an object: after its schema, or first in a chain where bare, a text whose
// unqualified names may reach the schema.
func (s NameScan) Mentions(chains [][]sqlsplit.Name, schema, name string, bare bool) bool {
	for _, chain := range chains {
		for i, n := range chain {
			if s.Same(n, name) && (i == 0 && bare || i > 0 && s.Same(chain[i-1], schema)) {
				return true
			}
		}
	}
	return false
}

// Columns are those of columns the chains name, in columns' order.
func (s NameScan) Columns(chains [][]sqlsplit.Name, columns []string) []string {
	var out []string
	for _, c := range columns {
		if slices.ContainsFunc(chains, func(chain []sqlsplit.Name) bool {
			return slices.ContainsFunc(chain, func(n sqlsplit.Name) bool { return !n.Called && s.Same(n, c) })
		}) {
			out = append(out, c)
		}
	}
	return out
}

// Text is an object's text that may name others.
type Text struct {
	Object *dbselectv1.DependencyObject
	Text   string
	// On is the table a trigger's text is on, whose columns it names with no table: On.Schema's On.Name.
	On struct{ Schema, Name string }
	// Bare reports a schema whose objects the text's unqualified names may reach.
	Bare func(schema string) bool
	// Inline puts the text in the dependency: a trigger's or an event's, which no level of its own shows.
	Inline bool
}

// NamedIn are the texts that name the object, or one of its columns where column is set: named only where its table
// is too, or where the text is a trigger's of that table. columns are the object's.
func (s NameScan) NamedIn(texts []Text, object *dbselectv1.DependencyObject, columns []string, column string) []*dbselectv1.Dependency {
	var out []*dbselectv1.Dependency
	for _, t := range texts {
		chains := s.Chains(t.Text)
		on := t.On.Schema == object.GetSchema() && t.On.Name == object.GetName()
		if !on && !s.Mentions(chains, object.GetSchema(), object.GetName(), t.Bare != nil && t.Bare(object.GetSchema())) {
			continue
		}
		named := s.Columns(chains, columns)
		if column != "" {
			if !slices.Contains(named, column) {
				continue
			}
			named = []string{column}
		}
		d := dbselectv1.Dependency_builder{Object: t.Object, Columns: named, Evidence: dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED.Enum()}.Build()
		if t.Inline {
			d.SetSource(t.Text)
		}
		out = append(out, d)
	}
	return out
}

// Uses are the relations, sequences, and routines of the catalog's schemas a text names, with the columns of each it
// names.
func (s NameScan) Uses(t Text, schemas []*dbselectv1.Schema) []*dbselectv1.Dependency {
	chains := s.Chains(t.Text)
	var out []*dbselectv1.Dependency
	add := func(object *dbselectv1.DependencyObject, columns []string) {
		out = append(out, dbselectv1.Dependency_builder{Object: object, Columns: columns, Evidence: dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED.Enum()}.Build())
	}
	for _, schema := range schemas {
		bare := t.Bare != nil && t.Bare(schema.GetName())
		for _, r := range schema.GetRelations() {
			if s.Mentions(chains, schema.GetName(), r.GetName(), bare) {
				add(RelationObject(schema.GetName(), r.GetName(), r.GetKind()), s.Columns(chains, r.GetColumns()))
			}
		}
		for _, q := range schema.GetSequences() {
			if s.Mentions(chains, schema.GetName(), q.GetName(), bare) {
				add(dbselectv1.DependencyObject_builder{Kind: dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE.Enum(), Schema: proto.String(schema.GetName()), Name: proto.String(q.GetName())}.Build(), nil)
			}
		}
		for _, r := range schema.GetRoutines() {
			if s.Mentions(chains, schema.GetName(), r.GetName(), bare) {
				add(RoutineObject(schema.GetName(), r.GetName(), r.GetId(), r.GetKind()), nil)
			}
		}
		for _, p := range schema.GetPackages() {
			if s.Mentions(chains, schema.GetName(), p.GetName(), bare) {
				add(RoutineObject(schema.GetName(), p.GetName(), p.GetName(), dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE), nil)
			}
		}
	}
	return out
}

// Parts are what is on a table and uses it, or one column of it where column is set: its keys, its own foreign keys,
// checks, indexes, triggers, and generated columns. An index that stands for a key is the key. The columns of each
// are the catalog's, or else found in its text; a trigger is NAMED for a column, since it is on the table alone.
func (s NameScan) Parts(r *dbselectv1.RelationDetails, column string) []*dbselectv1.Dependency {
	var names []string
	for _, c := range r.GetColumns() {
		names = append(names, c.GetName())
	}
	recorded, named := dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_RECORDED, dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED
	var out []*dbselectv1.Dependency
	add := func(kind dbselectv1.DependencyKind, name string, columns []string, source string, evidence dbselectv1.DependencyEvidence) {
		if column != "" && !slices.Contains(columns, column) {
			return
		}
		out = append(out, dbselectv1.Dependency_builder{
			Object:   PartObject(kind, r.GetSchema(), r.GetName(), name),
			Columns:  columns,
			Evidence: evidence.Enum(),
			Source:   proto.String(source),
		}.Build())
	}
	keys := map[string]bool{}
	for _, c := range r.GetConstraints() {
		kind := constraintDependency(c.GetKind())
		columns := c.GetColumns()
		if kind == dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK && c.GetCheck() != "" {
			columns = s.Columns(s.Chains(c.GetCheck()), names)
		}
		if kind != dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY {
			keys[c.GetName()] = true
		}
		add(kind, c.GetName(), columns, c.GetDefinition(), recorded)
	}
	for _, i := range r.GetIndexes() {
		if i.GetPrimary() || keys[i.GetName()] {
			continue
		}
		columns := s.Columns(s.Chains(strings.Join(i.GetColumns(), ", ")), names)
		for _, c := range i.GetColumns() {
			if slices.Contains(names, c) && !slices.Contains(columns, c) {
				columns = append(columns, c)
			}
		}
		// A partial index's condition and the columns it only carries stand after ON.
		if _, after, ok := sqlsplit.CutWord(i.GetDefinition(), s.Syntax, "ON"); ok {
			for _, c := range s.Columns(s.Chains(after), names) {
				if !slices.Contains(columns, c) && c != r.GetName() {
					columns = append(columns, c)
				}
			}
		}
		add(dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX, i.GetName(), columns, i.GetDefinition(), recorded)
	}
	for _, t := range r.GetTriggers() {
		evidence, columns := recorded, s.Columns(s.Chains(t.GetDefinition()), names)
		if column != "" {
			evidence = named
		}
		add(dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER, t.GetName(), columns, t.GetDefinition(), evidence)
	}
	for _, c := range r.GetColumns() {
		if c.GetGenerated() == "" {
			continue
		}
		add(dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN, c.GetName(), s.Columns(s.Chains(c.GetGenerated()), names), c.GetGenerated(), recorded)
	}
	return out
}

// ColumnsOf are a relation's columns, by name.
func ColumnsOf(r *dbselectv1.RelationDetails) []string {
	out := make([]string, len(r.GetColumns()))
	for i, c := range r.GetColumns() {
		out[i] = c.GetName()
	}
	return out
}

// Unread is the sentence for n objects whose text the login could not read: "routine", and its plural.
func Unread(login string, n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%s can't read the source of 1 %s, so what it uses is not known.", login, one)
	}
	return fmt.Sprintf("%s can't read the source of %d %s, so what they use is not known.", login, n, many)
}
