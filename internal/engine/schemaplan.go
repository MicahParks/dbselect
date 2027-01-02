package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

type plannedKey struct{}

// planned is what the schema change PlanSchema plans makes: each new table's statements, and each new view.
type planned struct {
	schema string
	tables map[string][]Statement
	views  map[string]bool
	// dropped are the triggers and the indexes that go, by their relation and name.
	dropped map[[2]string]bool
	// replaced are the triggers that another takes the place of, likewise.
	replaced map[[2]string]bool
	// foreignKeys are the foreign keys that are added, by their names in lower case.
	foreignKeys []string
}

// PlannedForeignKeys are the names, in lower case, of the foreign keys that the schema change being planned adds.
func PlannedForeignKeys(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if p, _ := ctx.Value(plannedKey{}).(*planned); p != nil {
		for _, name := range p.foreignKeys {
			out[name] = true
		}
	}
	return out
}

// Remains reports a trigger or an index that the schema change being planned drops nowhere.
func Remains(ctx context.Context, relation, name string) bool {
	p, _ := ctx.Value(plannedKey{}).(*planned)
	return p == nil || !p.dropped[[2]string{relation, name}]
}

// Replaced reports a trigger that the schema change being planned replaces.
func Replaced(ctx context.Context, relation, name string) bool {
	p, _ := ctx.Value(plannedKey{}).(*planned)
	return p != nil && p.replaced[[2]string{relation, name}]
}

// Planned is a relation the schema change being planned makes, which the database does not have yet: a table,
// with the statements that make it, or else a view. A PlanAlter that reads the relation reads it here where the
// database has none.
func Planned(ctx context.Context, schema, name string) (made []Statement, view, ok bool) {
	p, _ := ctx.Value(plannedKey{}).(*planned)
	if p == nil || p.schema != schema {
		return nil, false, false
	}
	if made, ok := p.tables[name]; ok {
		return made, false, true
	}
	return nil, p.views[name], p.views[name]
}

// step is one change PlanSchema plans: a table's change, or another of a schema's.
type step struct {
	// index is the change's among those asked for, and place its among all of the request's, a table's each counted:
	// Statement.Change.
	index  int
	place  int
	phase  int
	table  string
	alter  *dbselectv1.TableChange
	change *dbselectv1.SchemaChange
	// declared are the keys and checks a new table is made with, on an engine that is a KeyDeclarer.
	declared []*dbselectv1.ConstraintSpec
	// one is which statement of several changes the step is of, from 1, on an engine that is a TogetherAlterer.
	one int
	// replaces is the change that a drop, and the addition added at the place by, make, and keys a step planned apart
	// from its table's columns, on an engine that is a Replacer.
	replaces *Replacement
	added    *dbselectv1.TableChange
	by       int
	keys     bool
	// also are the places of the foreign keys that change with a key.
	also []int
	// alone is a table's change planned apart from its others, for what has to come before it or after.
	alone bool
}

// KeyDeclarer is an engine that adds no key to a table that exists but by making it again, and lets a new table
// reference one that is not there yet: PlanSchema makes a new table with its keys and checks declared.
type KeyDeclarer interface {
	PlanCreateKeyed(schema, name string, table *dbselectv1.TableSpec, keys []*dbselectv1.ConstraintSpec) ([]Statement, error)
}

// PlanSchema renders a compare's changes as the statements one ApplyDDL runs, in the order they must run in
// whatever order they come: each table's changes of one phase planned together, and on a Whole engine each
// table's in one call. A rename the engine cannot make is a drop and an add, the object read from the database.
func PlanSchema(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange) ([]Statement, error) {
	return PlanSchemaAround(ctx, db, schema, changes, nil)
}

// PlanSchemaAround is PlanSchema with the remade views dropped right before the first table's columns that take a new
// type, and made again right after the last's.
func PlanSchemaAround(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange, remake *Remake) ([]Statement, error) {
	comparer, ok := db.(SchemaComparer)
	if !ok {
		return nil, unsupported("comparing schemas")
	}
	if len(changes) == 0 {
		return nil, errors.New("nothing to change")
	}
	comparison := comparer.Comparison()
	whole := comparison.Whole
	declarer, declares := db.(KeyDeclarer)
	steps, err := stepsOf(changes, whole, declares)
	if err != nil {
		return nil, err
	}
	if steps, err = renamed(ctx, db, comparer, schema, steps); err != nil {
		return nil, err
	}
	if !whole {
		if steps, err = dropped(ctx, db, schema, steps); err != nil {
			return nil, err
		}
	}
	joiner, joins := db.(TogetherAlterer)
	if joins {
		if steps, err = together(ctx, db, joiner, schema, steps); err != nil {
			return nil, err
		}
	}
	var alters []*dbselectv1.TableChange
	for _, s := range steps {
		if s.alter != nil {
			alters = append(alters, s.alter)
		}
	}
	if err := Refused(db, alters); err != nil {
		return nil, err
	}
	replacer, replaces := db.(Replacer)
	var gaps []gap
	if replaces {
		if steps, gaps, err = replacing(ctx, db, comparison, schema, steps); err != nil {
			return nil, err
		}
	}
	inOrder(steps, whole)
	routines, err := plansOf(ctx, db, comparison.Routines, schema, changes)
	if err != nil {
		return nil, err
	}
	var early map[int]bool
	if routines != nil {
		steps, early = routines.byNeed(steps)
	}

	made := &planned{schema: schema, tables: map[string][]Statement{}, views: map[string]bool{}, dropped: map[[2]string]bool{}, replaced: map[[2]string]bool{}}
	for _, s := range steps {
		if name := cmp.Or(s.alter.GetDropTrigger(), s.alter.GetDropIndex()); name != "" {
			made.dropped[[2]string{s.table, name}] = true
		}
		if name := s.alter.GetReplaceTrigger().GetName(); name != "" {
			made.replaced[[2]string{s.table, name}] = true
		}
		if add := s.alter.GetAddConstraint(); add.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			made.foreignKeys = append(made.foreignKeys, strings.ToLower(add.GetName()))
		}
		switch s.change.WhichChange() {
		case dbselectv1.SchemaChange_CreateTable_case:
			create := s.change.GetCreateTable()
			var stmts []Statement
			if declares {
				stmts, err = declarer.PlanCreateKeyed(schema, create.GetName(), create.GetTable(), s.declared)
			} else {
				stmts, err = comparer.PlanCreate(schema, create.GetName(), create.GetTable())
			}
			if err != nil {
				return nil, fmt.Errorf("table %s: %w", create.GetName(), err)
			}
			made.tables[create.GetName()] = stmts
		case dbselectv1.SchemaChange_CreateView_case:
			made.views[s.change.GetCreateView().GetName()] = true
		}
	}
	ctx = context.WithValue(ctx, plannedKey{}, made)

	var out, last []Statement
	// retypes are the groups that give a column a new type, which the remade views stand aside for.
	retypes := map[string]bool{}
	for _, s := range steps {
		if remake != nil && retypesColumn(s.alter) {
			retypes[groupOf(s, whole)] = true
		}
	}
	aside, lastRetyped := false, 0
	done := map[string]bool{}
	begun := false
	for i, s := range steps {
		if s.replaces != nil {
			stmts, err := planReplaced(ctx, replacer, schema, s)
			if err != nil {
				return nil, err
			}
			out = append(out, stmts...)
			continue
		}
		if s.alter == nil {
			var stmts []Statement
			if change := changedRoutine(s.change); change != nil || s.change.HasDropRoutine() {
				stmts, err = routines.plan(ctx, s.change)
				if before := comparison.Routines.Before; before != "" && change != nil && !begun {
					stmts, begun = append([]Statement{DDL(before)}, stmts...), true
				}
				if early[s.place] && comparison.Routines.Compiles != nil {
					again := DDL(comparison.Routines.Compiles(schema, change))
					again.Change = s.place
					last = append(last, again)
				}
			} else {
				stmts, err = planOne(ctx, db, comparer, schema, s.change, made)
			}
			if err != nil {
				return nil, err
			}
			for _, st := range stmts {
				st.Change = s.place
				out = append(out, st)
			}
			continue
		}
		group := groupOf(s, whole)
		if done[group] {
			continue
		}
		done[group] = true
		var together []*dbselectv1.TableChange
		var at []int
		for _, other := range steps[i:] {
			if other.alter != nil && groupOf(other, whole) == group {
				together = append(together, other.alter)
				at = append(at, other.place)
			}
		}
		var stmts []Statement
		if s.one != 0 {
			stmts, err = joiner.PlanTogether(ctx, schema, s.table, together)
			for i := range stmts {
				for n := range together {
					stmts[i].Also = append(stmts[i].Also, n)
				}
			}
		} else {
			stmts, err = comparer.PlanAlter(ctx, schema, s.table, together)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.table, err)
		}
		if retypes[group] && !aside {
			aside = true
			out = append(out, changing(remake.Drop, at[slices.IndexFunc(together, retypesColumn)])...)
		}
		for j, c := range together {
			if retypesColumn(c) {
				lastRetyped = at[j]
			}
		}
		for _, st := range stmts {
			st.Change = at[st.Change]
			for n, also := range st.Also {
				st.Also[n] = at[also]
			}
			out = append(out, st)
		}
		if delete(retypes, group); aside && len(retypes) == 0 {
			aside = false
			out = append(out, changing(remake.Make, lastRetyped)...)
		}
	}
	for _, g := range gaps {
		apart(out, g.drop, g.add, replacer.Owes(schema, g.table, g.replaces))
	}
	out = append(append(out, owning(db, schema, changes)...), last...)
	for i := range out {
		// A snapshot's or another database's text may hold a second statement that the app does not see.
		out[i].Alone = true
	}
	return inSession(ctx, db, out)
}

// owning gives each new sequence to the column of a new table, or the new column, that owns it in the source.
func owning(db DB, schema string, changes []*dbselectv1.SchemaChange) []Statement {
	owner, ok := db.(SequenceOwner)
	if !ok {
		return nil
	}
	type column struct{ table, name string }
	columns := map[string]column{}
	for _, c := range changes {
		for _, made := range c.GetCreateTable().GetTable().GetColumns() {
			columns[schema+"."+c.GetCreateTable().GetName()+"."+made.GetName()] = column{c.GetCreateTable().GetName(), made.GetName()}
		}
		for _, change := range c.GetAlterTable().GetChanges() {
			if change.HasAddColumn() {
				columns[schema+"."+c.GetAlterTable().GetName()+"."+change.GetAddColumn().GetName()] = column{c.GetAlterTable().GetName(), change.GetAddColumn().GetName()}
			}
		}
	}
	var out []Statement
	for i, c := range changes {
		if by, ok := columns[c.GetCreateSequence().GetSequence().GetOwnedBy()]; ok && c.HasCreateSequence() {
			st := DDL(owner.OwnSequence(schema, c.GetCreateSequence().GetName(), by.table, by.name))
			st.Change = places(changes[:i])
			out = append(out, st)
		}
	}
	return out
}

// SessionSetter is an engine whose structure changes need something of the session they run in. SetSession puts the
// statements that set it among a plan's, each with Session set: ApplyDDL puts the session back after the last.
type SessionSetter interface {
	SetSession(ctx context.Context, stmts []Statement) ([]Statement, error)
}

func inSession(ctx context.Context, db any, stmts []Statement) ([]Statement, error) {
	if setter, ok := db.(SessionSetter); ok {
		return setter.SetSession(ctx, stmts)
	}
	return stmts, nil
}

// StaysApplied is how many of a plan's first applied statements stay in the database: none where they only set the session
// or check the rows.
func StaysApplied(stmts []Statement, applied int) int {
	if slices.ContainsFunc(stmts[:applied], func(st Statement) bool { return !st.Session && !st.Checks }) {
		return applied
	}
	return 0
}

// Warnings are what a plan's statements lose, or leave to be done.
func Warnings(stmts []Statement) []string {
	var out []string
	for _, st := range stmts {
		said := st.Loses
		if st.Save != nil {
			said = slices.Concat(said, st.Save.Warnings)
		}
		for _, w := range said {
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// ApplySchema runs a plan of PlanSchema's as ApplyDDL does, and each change of a routine that has a Save by
// ApplyRoutine, whose refusal leaves the routine as it was. It returns how many statements stay applied.
func ApplySchema(ctx context.Context, db DB, applier DDLApplier, stmts []Statement) (int, error) {
	if len(stmts) == 0 {
		return applier.ApplyDDL(ctx, stmts)
	}
	for start := 0; start < len(stmts); {
		save := stmts[start].Save
		end := start + 1
		for end < len(stmts) && stmts[end].Save == save {
			end++
		}
		if save == nil {
			if applied, err := applier.ApplyDDL(ctx, stmts[start:end]); err != nil {
				return start + applied, err
			}
			start = end
			continue
		}
		alterer, ok := db.(RoutineAlterer)
		if !ok {
			return start, unsupported("changing a routine")
		}
		if err := alterer.ApplyRoutine(ctx, *save); err != nil {
			return start, err
		}
		start = end
	}
	return len(stmts), nil
}

// inOrder sorts steps into the order they run in. A Whole engine's table changes run after the views that name the
// table change, each table's in one call. A column is made invisible last, since a table has to have one that is not.
func inOrder(steps []step, whole bool) {
	position := func(s step) int {
		if whole && s.alter != nil && !s.alter.HasSetViewQuery() && !s.alter.HasRenameTable() {
			return phaseDropColumns
		}
		return s.phase
	}
	hides := func(s step) int {
		if s.alter.GetAlterColumn().GetInvisible() {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(steps, func(a, b step) int {
		return cmp.Or(cmp.Compare(position(a), position(b)), cmp.Compare(a.phase, b.phase), cmp.Compare(hides(a), hides(b)))
	})
}

// AppliedChanges are the changes of a plan of PlanSchema's that are wholly applied once its first applied
// statements are, each by its place. One the engine makes with no statement is applied.
func AppliedChanges(changes []*dbselectv1.SchemaChange, stmts []Statement, applied int) []uint32 {
	left := map[int]bool{}
	for _, st := range stmts[applied:] {
		left[st.Change] = true
		for _, place := range st.Also {
			left[place] = true
		}
	}
	var out []uint32
	for place := range places(changes) {
		if !left[place] {
			out = append(out, uint32(place))
		}
	}
	return out
}

// places counts the changes as stepsOf places them.
func places(changes []*dbselectv1.SchemaChange) int {
	n := 0
	for _, c := range changes {
		switch c.WhichChange() {
		case dbselectv1.SchemaChange_CreateTable_case:
			n += 1 + len(c.GetCreateTable().GetThen())
		case dbselectv1.SchemaChange_AlterTable_case:
			n += len(c.GetAlterTable().GetChanges())
		default:
			n++
		}
	}
	return n
}

// stepsOf is each change's steps: a new table's spec, then each of its changes, and an altered table's changes
// each apart. On a Whole engine, which makes a trigger it replaces again after the rest, a table's changes run
// after its views' and triggers', and a trigger's replacement is its drop and its addition. Where the engine
// declares a table's keys as it makes it, a new table's keys and checks are of its spec's step.
func stepsOf(changes []*dbselectv1.SchemaChange, whole, declares bool) ([]step, error) {
	var steps []step
	var index int
	place := -1
	views := map[string]bool{}
	for _, c := range changes {
		views[c.GetCreateView().GetName()] = true
		if slices.ContainsFunc(c.GetAlterTable().GetChanges(), (*dbselectv1.TableChange).HasSetViewQuery) {
			views[c.GetAlterTable().GetName()] = true
		}
	}
	alter := func(table string, c *dbselectv1.TableChange) {
		place++
		if whole && c.HasReplaceTrigger() {
			r := c.GetReplaceTrigger()
			steps = append(steps,
				step{phase: phaseDropTriggers, index: index, place: place, table: table, alter: dbselectv1.TableChange_builder{DropTrigger: new(r.GetName())}.Build()},
				step{phase: phaseTriggers, index: index, place: place, table: table, alter: dbselectv1.TableChange_builder{AddTrigger: new(r.GetDefinition())}.Build()})
			return
		}
		phase := tablePhase(c)
		if views[table] && c.HasAlterColumn() {
			// The view's query comes first, which may be what gives it the column.
			phase = phaseComments
		}
		steps = append(steps, step{phase: phase, index: index, place: place, table: table, alter: c})
	}
	for i, c := range changes {
		index = i
		switch c.WhichChange() {
		case dbselectv1.SchemaChange_CreateTable_case:
			create := c.GetCreateTable()
			if create.GetName() == "" {
				return nil, errors.New("a table to create needs a name")
			}
			place++
			made := len(steps)
			steps = append(steps, step{phase: phaseCreateTables, index: index, place: place, change: c})
			for _, then := range create.GetThen() {
				if declares && then.HasAddConstraint() {
					place++
					steps[made].declared = append(steps[made].declared, then.GetAddConstraint())
					continue
				}
				alter(create.GetName(), then)
			}
		case dbselectv1.SchemaChange_AlterTable_case:
			table := c.GetAlterTable()
			if table.GetName() == "" || len(table.GetChanges()) == 0 {
				return nil, errors.New("a table to change needs its name and what changes")
			}
			for _, change := range table.GetChanges() {
				alter(table.GetName(), change)
			}
		case dbselectv1.SchemaChange_Change_not_set_case:
			return nil, errors.New("a change is empty")
		default:
			place++
			steps = append(steps, step{phase: schemaPhase(c), index: index, place: place, change: c})
		}
	}
	return steps, nil
}

// groupOf is the table changes a step is planned with: on a Whole engine all of its table's, at the latest phase
// a table's changes run in; elsewhere its table's of one kind of phase, so a foreign key is dropped before the
// keys it references and added after them, and a column dropped after the views that name it change. A table's new
// name is planned alone, once nothing names the table as it was.
func groupOf(s step, whole bool) string {
	kind := "main"
	switch {
	case s.one != 0:
		kind = fmt.Sprint("one ", s.one)
	case s.replaces != nil:
		kind = fmt.Sprint("replaced ", s.place)
	case s.alone:
		kind = fmt.Sprint("alone ", s.place)
	case s.phase == phaseRenameTables:
		kind = "rename"
	case whole:
		kind = "whole"
	case s.phase == phaseDropForeignKeys:
		kind = "drop foreign keys"
	case s.phase <= phaseDropKeys:
		kind = "drop"
	case s.phase == phaseForeignKeys:
		kind = "foreign keys"
	case s.phase >= phaseTriggers:
		kind = "after"
	case s.keys:
		kind = "keys"
	}
	return s.table + "\x00" + kind
}

// renamed is steps with each rename the engine cannot make replaced by a drop and an add of the object as the
// database has it.
func renamed(ctx context.Context, db DB, comparer SchemaComparer, schema string, steps []step) ([]step, error) {
	relations := map[string]*dbselectv1.RelationDetails{}
	var out []step
	for _, s := range steps {
		if s.alter == nil || !s.alter.HasRenameIndex() && !s.alter.HasRenameConstraint() {
			out = append(out, s)
			continue
		}
		_, err := comparer.PlanAlter(ctx, schema, s.table, []*dbselectv1.TableChange{s.alter})
		if !errors.Is(err, ErrUnsupported) {
			out = append(out, s)
			continue
		}
		r, ok := relations[s.table]
		if !ok {
			if r, err = relationNow(ctx, db, schema, s.table); err != nil {
				return nil, err
			}
			relations[s.table] = r
		}
		replaced, err := dropAndAdd(comparer.Comparison(), r, s.alter)
		if err != nil {
			return nil, err
		}
		for _, c := range replaced {
			out = append(out, step{phase: tablePhase(c), index: s.index, place: s.place, table: s.table, alter: c})
		}
	}
	return out, nil
}

// dropAndAdd is a rename as the drop of the object r has and its addition under the new name.
func dropAndAdd(c Comparison, r *dbselectv1.RelationDetails, rename *dbselectv1.TableChange) ([]*dbselectv1.TableChange, error) {
	if rename.HasRenameIndex() {
		from := rename.GetRenameIndex()
		index, ok := firstOf(r.GetIndexes(), named[*dbselectv1.Index](from.GetName()))
		if !ok {
			return nil, fmt.Errorf("%s has no index %s", r.GetName(), from.GetName())
		}
		k := comparer{c: c}
		spec := k.indexSpec(r, index)
		if spec == nil {
			return nil, fmt.Errorf("index %s cannot be renamed here: %s", from.GetName(), byHandIndex)
		}
		spec.SetName(from.GetNewName())
		return []*dbselectv1.TableChange{
			dbselectv1.TableChange_builder{DropIndex: new(from.GetName())}.Build(),
			dbselectv1.TableChange_builder{AddIndex: spec}.Build(),
		}, nil
	}
	from := rename.GetRenameConstraint()
	constraint, ok := firstOf(r.GetConstraints(), named[*dbselectv1.Constraint](from.GetName()))
	if !ok {
		return nil, fmt.Errorf("%s has no constraint %s", r.GetName(), from.GetName())
	}
	if constraint.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION {
		return nil, fmt.Errorf("constraint %s cannot be renamed here: %s", from.GetName(), byHandExclusion)
	}
	k := comparer{c: c, from: r.GetSchema(), to: r.GetSchema()}
	if why := k.byHandKey(constraint); why != "" {
		return nil, fmt.Errorf("constraint %s cannot be renamed here: %s", from.GetName(), why)
	}
	return []*dbselectv1.TableChange{
		dropConstraint(constraint),
		dbselectv1.TableChange_builder{AddConstraint: k.constraintSpec(constraint, from.GetNewName())}.Build(),
	}, nil
}

// planOne plans a change that is not a table's.
func planOne(ctx context.Context, db DB, comparer SchemaComparer, schema string, c *dbselectv1.SchemaChange, made *planned) ([]Statement, error) {
	views, _ := db.(ViewCreator)
	creator, _ := db.(SequenceCreator)
	alterer, _ := db.(SequenceAlterer)
	var stmts []Statement
	var err error
	switch c.WhichChange() {
	case dbselectv1.SchemaChange_CreateTable_case:
		return made.tables[c.GetCreateTable().GetName()], nil
	case dbselectv1.SchemaChange_DropTable_case:
		stmts, err = comparer.PlanDrop(schema, c.GetDropTable())
	case dbselectv1.SchemaChange_CreateView_case:
		view := c.GetCreateView()
		switch {
		case views == nil:
			return nil, unsupported("creating a view")
		case view.GetName() == "" || strings.TrimSpace(view.GetQuery()) == "":
			return nil, errors.New("a view to create needs its name and its query")
		}
		stmts, err = views.PlanCreateView(schema, view)
	case dbselectv1.SchemaChange_DropView_case:
		if views == nil {
			return nil, unsupported("dropping a view")
		}
		stmts, err = views.PlanDropView(schema, c.GetDropView())
	case dbselectv1.SchemaChange_CreateSequence_case:
		sequence := c.GetCreateSequence()
		switch {
		case creator == nil:
			return nil, unsupported("creating a sequence")
		case sequence.GetName() == "":
			return nil, errors.New("a sequence to create needs a name")
		}
		stmts, err = creator.PlanCreateSequence(schema, sequence.GetName(), sequence.GetSequence())
	case dbselectv1.SchemaChange_DropSequence_case:
		if creator == nil {
			return nil, unsupported("dropping a sequence")
		}
		stmts, err = creator.PlanDropSequence(schema, c.GetDropSequence())
	case dbselectv1.SchemaChange_AlterSequence_case:
		sequence := c.GetAlterSequence()
		if alterer == nil {
			return nil, unsupported("changing a sequence")
		}
		stmts, err = alterer.PlanSequence(ctx, schema, sequence.GetName(), sequence.GetChange())
	case dbselectv1.SchemaChange_CreateEnum_case:
		enums, ok := db.(EnumCreator)
		enum := c.GetCreateEnum()
		switch {
		case !ok:
			return nil, unsupported("creating an enum type")
		case enum.GetName() == "" || len(enum.GetLabels()) == 0:
			return nil, errors.New("an enum type to create needs a name and its values")
		}
		stmts = enums.PlanCreateEnum(schema, enum.GetName(), enum.GetLabels())
	case dbselectv1.SchemaChange_DropEnum_case:
		enums, ok := db.(EnumCreator)
		if !ok {
			return nil, unsupported("dropping an enum type")
		}
		stmts = enums.PlanDropEnum(schema, c.GetDropEnum())
	}
	return stmts, err
}
