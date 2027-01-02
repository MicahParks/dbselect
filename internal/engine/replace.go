package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Replacer is an engine that keeps each statement of a structure change as it runs, and takes no drop and addition in
// one. A key, a foreign key, a check, or an index that changes is one statement of PlanReplace there.
type Replacer interface {
	// PlanReplace renders a change that leaves the old one where the new one is refused, or a key's drop, New being nil.
	PlanReplace(ctx context.Context, schema, table string, r Replacement) ([]Statement, error)
	// PlanFits renders a check of a table's rows that refuses what a key or a foreign key would and changes nothing. ok is
	// false where it asks nothing of them.
	PlanFits(schema, table string, key *dbselectv1.ConstraintSpec) (st Statement, ok bool)
	// Owes is what a table lacks between the drop of r's old one and the addition of the new.
	Owes(schema, table string, r Replacement) Owed
}

// Replacement is a constraint or an index of a table, and the one that takes its place.
type Replacement struct {
	// Was is the constraint as the table has it, and Again what makes it again, its columns under the names they have by
	// then. New takes its place.
	Was        *dbselectv1.Constraint
	Again, New *dbselectv1.ConstraintSpec
	// NotNull are the columns of a primary key that goes which are not the new one's and still take no NULL, by the names
	// they have by then. The database may have them so for the key's sake alone.
	NotNull []string
	// WasIndex is the index as the table has it, and NewIndex what takes its place.
	WasIndex *dbselectv1.Index
	NewIndex *dbselectv1.IndexSpec
	// Held are the foreign keys that hold a key which changes: each goes with the old key and comes back to the new one.
	Held []HeldKey
}

// HeldKey is a foreign key of a table, as Replacement has a constraint.
type HeldKey struct {
	Table      string
	Was        *dbselectv1.Constraint
	Again, New *dbselectv1.ConstraintSpec
}

// fits reports the step that only checks a table's rows for a new key.
func (r *Replacement) fits() bool { return r.Was == nil && r.WasIndex == nil }

func isKey(kind dbselectv1.ConstraintKind) bool {
	return kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY || kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
}

// replacements pairs each drop among a table's changes with the addition that takes its place, by their indexes: the one
// of its name, a table's one primary key, the one on the same columns, and at last one of its kind that begins with the
// same column. Any other can be there before the old one goes.
func replacements(r *dbselectv1.RelationDetails, changes []*dbselectv1.TableChange) map[int]int {
	was := func(c *dbselectv1.TableChange) *dbselectv1.Constraint {
		found, _ := firstOf(r.GetConstraints(), func(k *dbselectv1.Constraint) bool {
			return c.HasDropConstraint() && k.GetName() == c.GetDropConstraint().GetName()
		})
		return found
	}
	there := func(c *dbselectv1.TableChange) bool {
		return was(c) != nil || c.HasDropIndex() && slices.ContainsFunc(r.GetIndexes(), named[*dbselectv1.Index](c.GetDropIndex()))
	}
	primary := dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
	pairs, taken := map[int]int{}, map[int]bool{}
	pair := func(alike func(drop, add *dbselectv1.TableChange) bool) {
		for i, drop := range changes {
			if _, done := pairs[i]; done || !there(drop) {
				continue
			}
			for j, add := range changes {
				if taken[j] || drop.HasDropConstraint() != add.HasAddConstraint() || drop.HasDropIndex() != add.HasAddIndex() || !alike(drop, add) {
					continue
				}
				pairs[i], taken[j] = j, true
				break
			}
		}
	}
	pair(func(drop, add *dbselectv1.TableChange) bool {
		old, _ := droppedName(drop)
		name, _ := addedName(add)
		return old == name
	})
	pair(func(drop, add *dbselectv1.TableChange) bool {
		return was(drop).GetKind() == primary && add.GetAddConstraint().GetKind() == primary
	})
	pair(func(drop, add *dbselectv1.TableChange) bool {
		if drop.HasDropIndex() {
			return slices.Equal(indexed(r, drop), addedColumns(add))
		}
		old, key := was(drop), add.GetAddConstraint()
		return (old.GetKind() == key.GetKind() || isKey(old.GetKind()) && isKey(key.GetKind())) && len(key.GetColumns()) > 0 &&
			slices.Equal(old.GetColumns(), key.GetColumns()) && old.GetReferencedTable() == key.GetReferencedTable()
	})
	pair(func(drop, add *dbselectv1.TableChange) bool {
		old, now := indexed(r, drop), addedColumns(add)
		return (drop.HasDropIndex() || was(drop).GetKind() == add.GetAddConstraint().GetKind()) && len(old) > 0 && len(now) > 0 && old[0] == now[0]
	})
	// Where one takes the columns of another that changes too, neither stands beside the other.
	columns := func(i int) []string { return indexed(r, changes[i]) }
	for changed := true; changed; {
		changed = false
		for i, j := range pairs {
			if isForeignKey(changes[j]) || len(addedColumns(changes[j])) == 0 {
				continue
			}
			for other := range pairs {
				if other != i && slices.Equal(columns(other), addedColumns(changes[j])) && !isForeignKey(changes[other]) {
					delete(pairs, i)
					delete(pairs, other)
					changed = true
					break
				}
			}
			if changed {
				break
			}
		}
	}
	return pairs
}

// replacement is a drop among a table's changes, and the addition in its place, nil where there is none. now gives a
// column of a table the name it has by then.
func replacement(c Comparison, r *dbselectv1.RelationDetails, changes []*dbselectv1.TableChange, drop, add *dbselectv1.TableChange, now func(table, column string) string) *Replacement {
	if drop.HasDropIndex() {
		index, _ := firstOf(r.GetIndexes(), named[*dbselectv1.Index](drop.GetDropIndex()))
		return &Replacement{WasIndex: index, NewIndex: add.GetAddIndex()}
	}
	was, _ := firstOf(r.GetConstraints(), named[*dbselectv1.Constraint](drop.GetDropConstraint().GetName()))
	k := comparer{c: c, from: r.GetSchema(), to: r.GetSchema()}
	again := k.constraintSpec(was, was.GetName())
	renamed := func(table string, columns []string) []string {
		out := make([]string, len(columns))
		for i, column := range columns {
			out[i] = now(table, column)
		}
		return out
	}
	again.SetColumns(renamed(r.GetName(), again.GetColumns()))
	again.SetReferencedColumns(renamed(again.GetReferencedTable(), again.GetReferencedColumns()))
	out := &Replacement{Was: was, Again: again, New: add.GetAddConstraint()}
	if was.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
		return out
	}
	for i, column := range was.GetColumns() {
		details, _ := firstOf(r.GetColumns(), named[*dbselectv1.ColumnDetails](column))
		name := again.GetColumns()[i]
		if details.GetNullable() || out.New.GetKind() == was.GetKind() && slices.Contains(out.New.GetColumns(), name) ||
			slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool {
				return c.GetDropColumn() == column || (c.GetAlterColumn().GetName() == column || c.GetAlterColumn().GetName() == name) && c.GetAlterColumn().GetNullable()
			}) {
			continue
		}
		out.NotNull = append(out.NotNull, name)
	}
	return out
}

// dropsKey reports the drop of a primary or a unique key of a table.
func dropsKey(r *dbselectv1.RelationDetails, c *dbselectv1.TableChange) bool {
	return c.HasDropConstraint() && slices.ContainsFunc(r.GetConstraints(), func(k *dbselectv1.Constraint) bool {
		return k.GetName() == c.GetDropConstraint().GetName() && isKey(k.GetKind())
	})
}

func asItIs(_, column string) string { return column }

// gap is a foreign key of a table that goes in one statement and comes back in another, by the places of the two.
type gap struct {
	table     string
	drop, add int
	replaces  Replacement
}

// replacing is steps with each constraint and index that changes as one step, which runs once the columns it is on are
// there. A foreign key that holds a key which changes goes with it where it comes back to the new key, and where it goes
// to another, before it: nothing is gone between two statements. One that goes with nothing in its place goes once the
// new ones are there. gaps are the foreign keys that can do neither.
func replacing(ctx context.Context, db DB, comparison Comparison, schema string, steps []step) ([]step, []gap, error) {
	relations := map[string]*dbselectv1.RelationDetails{}
	tables := map[string][]int{}
	var order []string
	for i, s := range steps {
		if s.alter == nil {
			continue
		}
		if _, ok := tables[s.table]; !ok {
			r, err := relationNow(ctx, db, schema, s.table)
			if err != nil && !errors.Is(err, ErrRelationNotFound) {
				return nil, nil, err
			}
			relations[s.table] = r
			order = append(order, s.table)
		}
		tables[s.table] = append(tables[s.table], i)
	}
	now := func(table, column string) string {
		for _, i := range tables[table] {
			if rename := steps[i].alter.GetRenameColumn(); rename.GetName() == column && rename.GetNewName() != "" {
				return rename.GetNewName()
			}
		}
		return column
	}
	gone, last := map[int]bool{}, map[int]bool{}
	held, also := map[int][]HeldKey{}, map[int][]int{}
	var checks, holds []step
	var gaps []gap
	// first are the steps that one waits for.
	first := map[int][]int{}
	pairs, alters := map[string]map[int]int{}, map[string][]*dbselectv1.TableChange{}
	for _, table := range order {
		for _, i := range tables[table] {
			alters[table] = append(alters[table], steps[i].alter)
			if steps[i].phase == phaseKeys {
				steps[i].keys = true
			}
		}
		pairs[table] = replacements(relations[table], alters[table])
	}
	// replaced reports a key of a table, by its columns, that this request drops or changes.
	replaced := func(table string, columns []string) int {
		at := tables[table]
		n := slices.IndexFunc(at, func(i int) bool {
			s := steps[i]
			return s.alter.HasDropConstraint() && !isForeignKey(s.alter) && slices.Equal(indexed(relations[table], s.alter), columns)
		})
		if n < 0 {
			return -1
		}
		return at[n]
	}
	// retyped reports one of a table's columns that is given another kind of type, which no foreign key lets it have.
	retyped := func(table string, columns []string) bool {
		return slices.ContainsFunc(tables[table], func(i int) bool {
			column := steps[i].alter.GetAlterColumn()
			was := ColumnOf(relations[table], column.GetName())
			return retypesColumn(steps[i].alter) && slices.Contains(columns, column.GetName()) && !strings.EqualFold(typeWord(was.GetDataType()), typeWord(column.GetDataType()))
		})
	}
	partner := func(table string, i int) (int, bool) {
		n, ok := pairs[table][slices.Index(tables[table], i)]
		if !ok {
			return 0, false
		}
		return tables[table][n], true
	}
	// keyOf is the step that makes the key a foreign key is to refer to, -1 where nothing here changes it, and false where
	// it can't be there before the one at a step goes.
	keyOf := func(to *dbselectv1.ConstraintSpec, at int) (int, bool) {
		table, columns := to.GetReferencedTable(), to.GetReferencedColumns()
		if own := to.GetReferencedSchema(); own != "" && own != schema || len(tables[table]) == 0 {
			return -1, true
		}
		for _, i := range tables[table] {
			if add := steps[i].alter.GetAddConstraint(); isKey(add.GetKind()) && slices.Equal(add.GetColumns(), columns) {
				made := i
				for _, old := range tables[table] {
					if by, ok := partner(table, old); ok && by == i {
						made = old
					}
				}
				return made, made != at && replaced(table, columns) < 0
			}
		}
		return -1, replaced(table, columns) < 0
	}
	var awaits func(i, other int) bool
	awaits = func(i, other int) bool {
		return i == other || slices.ContainsFunc(first[i], func(j int) bool { return awaits(j, other) })
	}
	for _, table := range order {
		r := relations[table]
		for _, i := range tables[table] {
			drop := steps[i].alter
			if _, drops := droppedName(drop); !drops {
				continue
			}
			by, ok := partner(table, i)
			if !ok {
				last[i] = steps[i].phase == phaseDropKeys && waits(r, drop, alters[table])
				if dropsKey(r, drop) {
					names := asItIs
					if last[i] {
						names = now
					}
					steps[i].replaces, steps[i].by = replacement(comparison, r, alters[table], drop, nil, names), steps[i].place
				}
				continue
			}
			change := replacement(comparison, r, alters[table], drop, steps[by].alter, now)
			phase := phaseReplace
			if isForeignKey(drop) {
				was := change.Was
				at := -1
				if own := was.GetReferencedSchema(); own == "" || own == schema {
					at = replaced(was.GetReferencedTable(), was.GetReferencedColumns())
				}
				keyBy, changes := 0, false
				if at >= 0 {
					keyBy, changes = partner(steps[at].table, at)
				}
				if retyped(table, was.GetColumns()) || retyped(was.GetReferencedTable(), was.GetReferencedColumns()) {
					gaps = append(gaps, gap{table, steps[i].place, steps[by].place, *change})
					if key, ok := keyOf(change.New, -1); ok {
						steps[by].phase, steps[by].alone = phaseReplace, true
						if key >= 0 {
							first[by] = append(first[by], key)
						}
					}
					continue
				}
				if at >= 0 {
					key := steps[at]
					if changes {
						now := steps[keyBy].alter.GetAddConstraint()
						if fk := change.New; isKey(now.GetKind()) && fk.GetReferencedTable() == key.table && slices.Equal(fk.GetReferencedColumns(), now.GetColumns()) {
							held[at] = append(held[at], HeldKey{Table: table, Was: was, Again: change.Again, New: fk})
							also[at] = append(also[at], steps[i].place, steps[by].place)
							gone[i], gone[by] = true, true
							continue
						}
					}
					to, ok := keyOf(change.New, at)
					if ok && (to < 0 || !awaits(to, at)) {
						steps[i].replaces, steps[i].added, steps[i].by, steps[i].phase = change, steps[by].alter, steps[by].place, phaseReplace
						gone[by] = true
						first[at] = append(first[at], i)
						if to >= 0 {
							first[i] = append(first[i], to)
						}
						continue
					}
					gaps = append(gaps, gap{table, steps[i].place, steps[by].place, *change})
					if changes {
						checks = append(checks, step{phase: phaseReplace, index: key.index, place: key.place, table: key.table,
							replaces: &Replacement{New: steps[keyBy].alter.GetAddConstraint()}},
							step{phase: phaseReplace, index: steps[i].index, place: steps[i].place, table: table, replaces: &Replacement{New: change.New}})
						steps[i].phase, steps[i].alone = phaseReplace, true
						holds = append(holds, steps[i])
						gone[i] = true
						if to >= 0 && to != at && !awaits(at, to) {
							first[to], first[by] = append(first[to], at), append(first[by], to)
						}
					}
					continue
				}
				phase = phaseForeignKeys
			} else if isForeignKey(steps[by].alter) {
				phase = phaseForeignKeys
			}
			steps[i].replaces, steps[i].added, steps[i].by, steps[i].phase = change, steps[by].alter, steps[by].place, phase
			gone[by] = true
		}
	}
	for at, keys := range held {
		steps[at].replaces.Held, steps[at].also = keys, also[at]
	}
	for at, needs := range first {
		// A key goes once nothing refers to it, and one that is new comes before what does.
		for _, i := range append(needs, at) {
			s := &steps[i]
			s.phase, s.alone, last[i] = phaseReplace, true, false
			if s.replaces != nil && s.replaces.New == nil {
				s.replaces = replacement(comparison, relations[s.table], alters[s.table], s.alter, nil, now)
			}
		}
	}
	out := slices.Concat(checks, holds)
	placed := map[int]bool{}
	var place func(i int)
	place = func(i int) {
		if placed[i] || gone[i] || last[i] {
			return
		}
		placed[i] = true
		for _, before := range first[i] {
			place(before)
		}
		out = append(out, steps[i])
	}
	for i := range steps {
		place(i)
	}
	for i, s := range steps {
		if last[i] {
			s.phase, s.keys = phaseKeys, true
			out = append(out, s)
		}
	}
	return out, gaps, nil
}

// typeWord is a type without its length.
func typeWord(t string) string {
	word, rest, _ := strings.Cut(t, "(")
	_, rest, _ = strings.Cut(rest, ")")
	return strings.TrimSpace(word) + rest
}

// waits reports a drop that can wait for what its table gains: something does, and none of it has its name or begins
// with the same column, for which the database would take its index, or refuse another.
func waits(r *dbselectv1.RelationDetails, drop *dbselectv1.TableChange, changes []*dbselectv1.TableChange) bool {
	old, drops := droppedName(drop)
	was := indexed(r, drop)
	gains := false
	for _, c := range changes {
		name, adds := addedName(c)
		if !adds || isForeignKey(c) {
			continue
		}
		if columns := addedColumns(c); name == old || len(was) > 0 && len(columns) > 0 && was[0] == columns[0] {
			return false
		}
		gains = true
	}
	return drops && gains && !isForeignKey(drop)
}

// planReplaced renders a step that replaces a constraint or an index, or that checks the rows for one.
func planReplaced(ctx context.Context, replacer Replacer, schema string, s step) ([]Statement, error) {
	if s.replaces.fits() {
		st, ok := replacer.PlanFits(schema, s.table, s.replaces.New)
		if !ok {
			return nil, nil
		}
		st.Change = s.place
		return []Statement{st}, nil
	}
	stmts, err := replacer.PlanReplace(ctx, schema, s.table, *s.replaces)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.table, err)
	}
	for i := range stmts {
		stmts[i].Change, stmts[i].Also = s.place, append([]int{s.place, s.by}, s.also...)
	}
	return stmts, nil
}

// replacedInOrder is a plan of a table's changes in the order given, with each constraint and index that changes as one
// statement where the first of the new ones is added, and the columns it was on dropped after. One that goes with
// nothing in its place goes once the new ones are there, as replacing has it.
func replacedInOrder(ctx context.Context, db DB, replacer Replacer, schema, table string, changes []*dbselectv1.TableChange, stmts []Statement) ([]Statement, error) {
	var comparison Comparison
	if comparer, ok := db.(SchemaComparer); ok {
		comparison = comparer.Comparison()
	}
	if !slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool { _, drops := droppedName(c); return drops }) {
		return stmts, nil
	}
	r, err := relationNow(ctx, db, schema, table)
	if errors.Is(err, ErrRelationNotFound) {
		return stmts, nil
	}
	if err != nil {
		return nil, err
	}
	pairs := replacements(r, changes)
	// before gives the names a table's columns have once the changes before one of them are made.
	before := func(i int) func(of, column string) string {
		return func(of, column string) string {
			for _, c := range changes[:i] {
				if rename := c.GetRenameColumn(); of == table && rename.GetName() == column && rename.GetNewName() != "" {
					return rename.GetNewName()
				}
			}
			return column
		}
	}
	// drop is a key's, with nothing in its place.
	drop := func(i, at int) error {
		if !dropsKey(r, changes[i]) {
			return nil
		}
		one, err := replacer.PlanReplace(ctx, schema, table, *replacement(comparison, r, changes, changes[i], nil, before(at)))
		if err != nil {
			return err
		}
		for n := range one {
			one[n].Change = i
		}
		n := slices.IndexFunc(stmts, func(st Statement) bool { return st.Change == i })
		if n < 0 {
			return nil
		}
		stmts = slices.Insert(slices.DeleteFunc(stmts, func(st Statement) bool { return st.Change == i }), n, one...)
		return nil
	}
	first := slices.IndexFunc(changes, func(c *dbselectv1.TableChange) bool { _, adds := addedName(c); return adds })
	if first < 0 {
		for i := range changes {
			if err := drop(i, i); err != nil {
				return nil, err
			}
		}
		return stmts, nil
	}
	now := before(first)
	lastAdd := len(changes) - 1
	for _, adds := addedName(changes[lastAdd]); !adds; _, adds = addedName(changes[lastAdd]) {
		lastAdd--
	}
	var swaps []Statement
	apart := map[int]bool{}
	late, last := map[int]bool{}, map[int]bool{}
	for i, c := range changes {
		by, ok := pairs[i]
		if i > first {
			if !ok {
				if err := drop(i, i); err != nil {
					return nil, err
				}
			}
			continue
		}
		if !ok {
			last[i] = waits(r, c, changes) && !slices.ContainsFunc(changes, func(other *dbselectv1.TableChange) bool {
				return other.HasDropColumn() && slices.Contains(indexed(r, c), other.GetDropColumn())
			})
			at := i
			if last[i] {
				at = lastAdd
			}
			if err := drop(i, at); err != nil {
				return nil, err
			}
			continue
		}
		// What comes between may make the columns of the new one.
		if slices.ContainsFunc(changes[first:max(by, first)], func(c *dbselectv1.TableChange) bool {
			return c.HasAddColumn() || c.HasRenameColumn() || c.HasAlterColumn()
		}) {
			continue
		}
		one, err := replacer.PlanReplace(ctx, schema, table, *replacement(comparison, r, changes, c, changes[by], now))
		if err != nil {
			return nil, err
		}
		for n := range one {
			one[n].Change, one[n].Also = i, []int{i, by}
		}
		swaps = append(swaps, one...)
		apart[i], apart[by] = true, true
		for n, other := range changes[:first] {
			if n > i && other.HasDropColumn() && slices.Contains(indexed(r, c), other.GetDropColumn()) {
				late[n] = true
			}
		}
	}
	var early, dropped, after, waited, rest []Statement
	for _, st := range stmts {
		switch {
		case apart[st.Change]:
		case late[st.Change]:
			dropped = append(dropped, st)
		case last[st.Change]:
			waited = append(waited, st)
		case st.Change < first:
			early = append(early, st)
		case st.Change <= lastAdd:
			after = append(after, st)
		default:
			rest = append(rest, st)
		}
	}
	return slices.Concat(early, swaps, dropped, after, waited, rest), nil
}
