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

// TogetherAlterer is an engine that keeps each statement as it runs, and takes several changes of a table in one. A
// key, an index, or a foreign key that changes is one statement there: refused, it leaves the old one in place.
type TogetherAlterer interface {
	// PlanTogether renders changes of a table as one statement, or as two that each leave a foreign key on the table: the
	// second gives the new one the name that the first took from the old.
	PlanTogether(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]Statement, error)
	// ForeignKeysTo are the foreign keys of any table that reference a table, each by its table's schema and name.
	ForeignKeysTo(ctx context.Context, schema, name string) ([]TableKey, error)
	// Referable reports whether a foreign key's column of one type may reference a column of the other.
	Referable(one, other string) bool
}

// TableKey is a key or a foreign key, and the table it is of.
type TableKey struct {
	Schema, Table string
	Key           *dbselectv1.Constraint
}

// droppedName is the name of the key or the index that a change drops, and addedName of the one it adds.
func droppedName(c *dbselectv1.TableChange) (string, bool) {
	switch c.WhichChange() {
	case dbselectv1.TableChange_DropConstraint_case:
		return c.GetDropConstraint().GetName(), true
	case dbselectv1.TableChange_DropIndex_case:
		return c.GetDropIndex(), true
	}
	return "", false
}

func addedName(c *dbselectv1.TableChange) (string, bool) {
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddConstraint_case:
		return c.GetAddConstraint().GetName(), true
	case dbselectv1.TableChange_AddIndex_case:
		return c.GetAddIndex().GetName(), true
	}
	return "", false
}

func addedColumns(c *dbselectv1.TableChange) []string {
	if c.HasAddIndex() {
		return c.GetAddIndex().GetColumns()
	}
	return c.GetAddConstraint().GetColumns()
}

func isForeignKey(c *dbselectv1.TableChange) bool {
	foreign := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	return c.GetDropConstraint().GetKind() == foreign || c.GetAddConstraint().GetKind() == foreign
}

// indexed are the columns a table's key or index of a name is on.
func indexed(r *dbselectv1.RelationDetails, drop *dbselectv1.TableChange) []string {
	if drop.HasDropConstraint() {
		c, _ := firstOf(r.GetConstraints(), func(c *dbselectv1.Constraint) bool {
			return c.GetName() == drop.GetDropConstraint().GetName() && c.GetKind() == drop.GetDropConstraint().GetKind()
		})
		return c.GetColumns()
	}
	i, _ := firstOf(r.GetIndexes(), named[*dbselectv1.Index](drop.GetDropIndex()))
	out := make([]string, len(i.GetColumns()))
	for n, c := range i.GetColumns() {
		out[n] = unquoted(c)
	}
	return out
}

// together is steps on an engine that keeps each statement as it runs: a key or an index that changes is one
// statement's, an index goes once what replaces it is there, and a foreign key whose columns take another type
// stands aside for them. What the engine would refuse whatever the order is refused before anything runs.
func together(ctx context.Context, db DB, alterer TogetherAlterer, schema string, steps []step) ([]step, error) {
	relations := map[string]*dbselectv1.RelationDetails{}
	relation := func(table string) (*dbselectv1.RelationDetails, error) {
		if r, ok := relations[table]; ok {
			return r, nil
		}
		r, err := relationNow(ctx, db, schema, table)
		if err != nil && !errors.Is(err, ErrRelationNotFound) {
			return nil, err
		}
		relations[table] = r
		return r, nil
	}
	steps, err := aroundTypes(ctx, alterer, schema, steps, relation)
	if err != nil {
		return nil, err
	}
	groups := 0
	var last []int
	for at := range steps {
		drop := steps[at]
		old, ok := droppedName(drop.alter)
		if !ok || isForeignKey(drop.alter) {
			continue
		}
		r, err := relation(drop.table)
		if err != nil {
			return nil, err
		}
		was := indexed(r, drop.alter)
		if at+1 < len(steps) && steps[at+1].index == drop.index && steps[at+1].table == drop.table {
			if _, adds := addedName(steps[at+1].alter); adds && !isForeignKey(steps[at+1].alter) {
				groups++
				columns := addedColumns(steps[at+1].alter)
				steps[at].one, steps[at+1].one = groups, groups
				phase := tablePhase(steps[at+1].alter)
				var before, after []int
				for i, s := range steps {
					if s.table != drop.table || s.one != 0 {
						continue
					}
					switch alter := s.alter.GetAlterColumn(); {
					case slices.Contains(columns, cmp.Or(alter.GetName(), s.alter.GetAddColumn().GetName())):
						after = append(after, i)
					case slices.Contains(was, alter.GetName()):
						before = append(before, i)
					}
				}
				switch {
				case len(before) > 0 && len(after) > 0:
					// The old key goes before one column changes, and the new comes after another does.
					for _, i := range slices.Concat(before, after) {
						steps[i].one = groups
					}
					phase = phaseColumns
				case len(after) == 0 && phase == phaseKeys && len(columns) > 0:
					phase = phaseDropKeys
				}
				for i := range steps {
					if steps[i].one == groups {
						steps[i].phase = phase
					}
				}
				continue
			}
		}
		stays := len(was) > 0 && !slices.ContainsFunc(steps, func(s step) bool {
			name, adds := addedName(s.alter)
			return s.table == drop.table && (adds && name == old || slices.Contains(was, s.alter.GetAlterColumn().GetName()))
		})
		primary := drop.alter.GetDropConstraint().GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
		if stays && !primary && slices.ContainsFunc(steps, func(s step) bool {
			_, adds := addedName(s.alter)
			return adds && s.table == drop.table && !isForeignKey(s.alter)
		}) {
			// A foreign key may need it until the one that takes its place is there.
			last = append(last, at)
		}
	}
	if steps, err = foreignKeysTogether(steps, groups, relation); err != nil {
		return nil, err
	}
	if err := indexesTogether(steps, relation); err != nil {
		return nil, err
	}
	last = slices.DeleteFunc(last, func(i int) bool { return steps[i].one != 0 })
	if len(last) == 0 {
		return steps, nil
	}
	out := make([]step, 0, len(steps))
	for i, s := range steps {
		if !slices.Contains(last, i) {
			out = append(out, s)
		}
	}
	for _, i := range last {
		s := steps[i]
		s.phase = phaseKeys
		out = append(out, s)
	}
	return out, nil
}

// indexesTogether makes one statement of the changes of a table's indexes of which one takes the name that another
// leaves, and of the drop of an index with the addition of one on the same columns and more: MySQL drops by itself the
// index it made for a foreign key once another serves the key, and then finds none to drop. A statement that changes a
// foreign key too takes them in.
func indexesTogether(steps []step, relation func(string) (*dbselectv1.RelationDetails, error)) error {
	// phases are when the groups of steps run that change nothing but indexes and foreign keys.
	phases, groups := map[int]int{}, 0
	for _, s := range steps {
		groups = max(groups, s.one)
	}
	for one := 1; one <= groups; one++ {
		of := func(test func(*dbselectv1.TableChange) bool) bool {
			return slices.ContainsFunc(steps, func(s step) bool { return s.one == one && test(s.alter) })
		}
		switch {
		case of(func(c *dbselectv1.TableChange) bool { return !changesIndex(c) && !isForeignKey(c) }):
		case of(isForeignKey):
			phases[one] = phaseForeignKeys
		default:
			phases[one] = phaseKeys
		}
	}
	free := func(s step) bool { return changesIndex(s.alter) && (s.one == 0 || phases[s.one] != 0) }
	join := func(i, j int) {
		one := cmp.Or(steps[i].one, steps[j].one)
		if one == 0 {
			groups++
			one = groups
		}
		was := []int{steps[i].one, steps[j].one}
		phases[one] = max(phases[was[0]], phases[was[1]], phaseKeys)
		for n := range steps {
			if n == i || n == j || steps[n].one != 0 && slices.Contains(was, steps[n].one) {
				steps[n].one, steps[n].phase = one, phases[one]
			}
		}
	}
	for i, leaves := range steps {
		if !free(leaves) {
			continue
		}
		r, err := relation(leaves.table)
		if err != nil {
			return err
		}
		was := indexed(r, leaves.alter)
		if leaves.alter.HasRenameIndex() {
			was = nil
		}
		if slices.ContainsFunc(steps, func(s step) bool {
			return s.table == leaves.table && retypesColumn(s.alter) && slices.Contains(was, s.alter.GetAlterColumn().GetName())
		}) {
			continue
		}
		for j, takes := range steps {
			if j == i || takes.table != leaves.table || !free(takes) || takes.one != 0 && takes.one == steps[i].one {
				continue
			}
			name, left := leftName(leaves.alter)
			taken, ok := takenName(takes.alter)
			if left && ok && strings.EqualFold(name, taken) || len(was) > 0 && leads(addedColumns(takes.alter), was) {
				join(i, j)
			}
		}
	}
	// An index that now waits for a foreign key's statement is there for the other keys that need it.
	for i := range steps {
		if _, adds := addedName(steps[i].alter); !adds || isForeignKey(steps[i].alter) || phases[steps[i].one] != phaseForeignKeys {
			continue
		}
		for j, key := range steps {
			if key.alter.GetAddConstraint().GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && key.table == steps[i].table &&
				key.one != steps[i].one && (key.one == 0 || phases[key.one] != 0) && leads(addedColumns(steps[i].alter), addedColumns(key.alter)) {
				join(i, j)
			}
		}
	}
	return nil
}

func changesIndex(c *dbselectv1.TableChange) bool {
	_, leaves := leftName(c)
	_, takes := takenName(c)
	return leaves || takes
}

// leftName is the name an index has no more once a change is made, and takenName the one it has then.
func leftName(c *dbselectv1.TableChange) (string, bool) {
	if c.HasRenameIndex() {
		return c.GetRenameIndex().GetName(), true
	}
	kind := c.GetDropConstraint().GetKind()
	return cmp.Or(c.GetDropIndex(), c.GetDropConstraint().GetName()), c.HasDropIndex() || kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
}

func takenName(c *dbselectv1.TableChange) (string, bool) {
	if c.HasRenameIndex() {
		return c.GetRenameIndex().GetNewName(), true
	}
	kind := c.GetAddConstraint().GetKind()
	return cmp.Or(c.GetAddIndex().GetName(), c.GetAddConstraint().GetName()), c.HasAddIndex() || kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
}

// foreignKeysTogether is steps with the drop of each foreign key and the addition of the one in its place as one
// statement's, run once what the new one references is there, and with the index that the new one needs. groups is how
// many statements of several changes there are. A foreign key that must go before another change can run stays apart.
func foreignKeysTogether(steps []step, groups int, relation func(string) (*dbselectv1.RelationDetails, error)) ([]step, error) {
	foreign := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	var indexes []step
	for at, drop := range steps {
		if drop.alter.GetDropConstraint().GetKind() != foreign {
			continue
		}
		name := drop.alter.GetDropConstraint().GetName()
		replaces := func(i int, named bool) bool {
			s := steps[i]
			add := s.alter.GetAddConstraint()
			return s.one == 0 && s.index == drop.index && s.table == drop.table && add.GetKind() == foreign && (!named || add.GetName() == name)
		}
		by := slices.IndexFunc(steps, func(s step) bool { return s.alter.HasAddConstraint() && s.alter.GetAddConstraint().GetName() == name })
		if by < 0 || !replaces(by, true) {
			if by = at + 1; by == len(steps) || !replaces(by, false) {
				continue
			}
		}
		r, err := relation(drop.table)
		if err != nil {
			return nil, err
		}
		old, ok := firstOf(r.GetConstraints(), func(c *dbselectv1.Constraint) bool { return c.GetKind() == foreign && c.GetName() == name })
		if !ok {
			continue
		}
		with, free, err := besides(steps, drop.table, old, relation)
		if err != nil {
			return nil, err
		}
		if !free {
			continue
		}
		groups++
		for _, i := range append(with, at, by) {
			steps[i].one, steps[i].phase = groups, phaseForeignKeys
		}
		add := steps[by].alter.GetAddConstraint()
		if index := missingIndex(r, steps, drop.table, add); index != nil {
			indexes = append(indexes, step{phase: phaseForeignKeys, index: drop.index, place: steps[by].place, table: drop.table, one: groups,
				alter: dbselectv1.TableChange_builder{AddIndex: index}.Build()})
		}
	}
	return append(steps, indexes...), nil
}

// foreignKeysInOne is a plan of changes in the order given with each foreign key that is dropped and added again right
// after changed as PlanSchema changes one, on an engine that is a TogetherAlterer.
func foreignKeysInOne(ctx context.Context, alterer TableAlterer, schema, table string, changes []*dbselectv1.TableChange, stmts []Statement) ([]Statement, error) {
	joiner, joins := alterer.(TogetherAlterer)
	db, reads := alterer.(DB)
	if !joins || !reads {
		return stmts, nil
	}
	foreign := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	steps := make([]step, len(changes))
	for i, c := range changes {
		steps[i] = step{table: table, alter: c}
	}
	for i := 1; i < len(changes); i++ {
		if changes[i-1].GetDropConstraint().GetKind() != foreign || changes[i].GetAddConstraint().GetKind() != foreign {
			continue
		}
		r, err := relationNow(ctx, db, schema, table)
		if err != nil {
			return nil, err
		}
		pair := []*dbselectv1.TableChange{changes[i-1], changes[i]}
		if index := missingIndex(r, steps[:i], table, changes[i].GetAddConstraint()); index != nil {
			pair = slices.Insert(pair, 1, dbselectv1.TableChange_builder{AddIndex: index}.Build())
		}
		one, err := joiner.PlanTogether(ctx, schema, table, pair)
		if err != nil {
			return nil, err
		}
		for n := range one {
			one[n].Change, one[n].Also = i-1, []int{i}
		}
		at := slices.IndexFunc(stmts, func(st Statement) bool { return st.Change == i-1 })
		stmts = slices.DeleteFunc(slices.Clone(stmts), func(st Statement) bool { return st.Change == i-1 || st.Change == i })
		stmts = slices.Insert(stmts, at, one...)
		i++
	}
	return stmts, nil
}

// besides are the steps to run in the statement that changes a foreign key of a table: those of the index the old one
// needs, which the database keeps while it is there. free is false where another step needs the old one gone before.
func besides(steps []step, table string, old *dbselectv1.Constraint, relation func(string) (*dbselectv1.RelationDetails, error)) (with []int, free bool, err error) {
	for i, s := range steps {
		own, theirs := s.table == table, s.table == old.GetReferencedTable()
		if s.alter == nil || !own && !theirs {
			continue
		}
		if retypesColumn(s.alter) {
			if column := s.alter.GetAlterColumn().GetName(); own && slices.Contains(old.GetColumns(), column) || theirs && slices.Contains(old.GetReferencedColumns(), column) {
				return nil, false, nil
			}
			continue
		}
		if _, drops := droppedName(s.alter); !drops || isForeignKey(s.alter) {
			continue
		}
		r, err := relation(s.table)
		if err != nil {
			return nil, false, err
		}
		was := indexed(r, s.alter)
		if theirs && leads(was, old.GetReferencedColumns()) {
			return nil, false, nil
		}
		if !own || !leads(was, old.GetColumns()) {
			continue
		}
		if !s.alter.HasDropIndex() {
			return nil, false, nil
		}
		for j, other := range steps {
			if j == i || s.one != 0 && other.one == s.one {
				if isForeignKey(other.alter) {
					return nil, false, nil
				}
				with = append(with, j)
			}
		}
	}
	return with, true, nil
}

// leads reports an index on columns of which these are the first.
func leads(columns, with []string) bool {
	return len(columns) >= len(with) && slices.Equal(columns[:len(with)], with)
}

// missingIndex is the index that a new foreign key needs and neither the table nor steps have, nil for none: the
// database would make one itself, under the key's name, which another index may have.
func missingIndex(r *dbselectv1.RelationDetails, steps []step, table string, key *dbselectv1.ConstraintSpec) *dbselectv1.IndexSpec {
	gone, names, now := map[string]bool{}, map[string]bool{}, map[string]string{}
	for _, s := range steps {
		if s.table != table {
			continue
		}
		if name, ok := droppedName(s.alter); ok && !isForeignKey(s.alter) {
			gone[name] = true
		}
		if rename := s.alter.GetRenameColumn(); rename != nil {
			now[rename.GetName()] = rename.GetNewName()
		}
	}
	as := func(column string) string { return cmp.Or(now[column], column) }
	for _, s := range steps {
		if name, ok := addedName(s.alter); ok && s.table == table && !isForeignKey(s.alter) {
			if names[name] = true; leads(addedColumns(s.alter), key.GetColumns()) {
				return nil
			}
		}
	}
	for _, i := range r.GetIndexes() {
		if gone[i.GetName()] {
			continue
		}
		columns := make([]string, len(i.GetColumns()))
		for n, c := range i.GetColumns() {
			columns[n] = as(unquoted(c))
		}
		if names[i.GetName()] = true; leads(columns, key.GetColumns()) {
			return nil
		}
	}
	for _, c := range r.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY && leads(c.GetColumns(), key.GetColumns()) {
			return nil
		}
	}
	first := cmp.Or(key.GetName(), strings.Join(key.GetColumns(), "_"))
	name := first
	for n := 2; names[name]; n++ {
		name = fmt.Sprintf("%s_%d", first, n)
	}
	return dbselectv1.IndexSpec_builder{Name: new(name), Columns: key.GetColumns()}.Build()
}

// aroundTypes drops each foreign key that holds a column to its type before the column takes another, and adds it again
// after.
func aroundTypes(ctx context.Context, alterer TogetherAlterer, schema string, steps []step, relation func(string) (*dbselectv1.RelationDetails, error)) ([]step, error) {
	types := map[[2]string]step{}
	tables := []string{}
	for _, s := range steps {
		if !retypesColumn(s.alter) {
			continue
		}
		r, err := relation(s.table)
		if err != nil {
			return nil, err
		}
		if was := ColumnOf(r, s.alter.GetAlterColumn().GetName()); was == nil || alterer.Referable(was.GetDataType(), s.alter.GetAlterColumn().GetDataType()) {
			continue
		}
		types[[2]string{s.table, s.alter.GetAlterColumn().GetName()}] = s
		if !slices.Contains(tables, s.table) {
			tables = append(tables, s.table)
		}
	}
	var out []step
	seen := map[[2]string]bool{}
	aside := func(k TableKey) error {
		if k.Schema != schema {
			return fmt.Errorf("the foreign key %s of %s.%s holds a column of %s to its type: drop it first", k.Key.GetName(), k.Schema, k.Table, k.Key.GetReferencedTable())
		}
		id := [2]string{k.Table, k.Key.GetName()}
		if seen[id] || slices.ContainsFunc(steps, func(s step) bool {
			return s.table == k.Table && isForeignKey(s.alter) && s.alter.GetDropConstraint().GetName() == k.Key.GetName()
		}) {
			return nil
		}
		seen[id] = true
		goes := slices.ContainsFunc(steps, func(s step) bool { return s.change.HasDropTable() && s.change.GetDropTable() == k.Table })
		typeOf := func(table, column string) (string, *step, error) {
			if s, ok := types[[2]string{table, column}]; ok {
				return s.alter.GetAlterColumn().GetDataType(), &s, nil
			}
			r, err := relation(table)
			return ColumnOf(r, column).GetDataType(), nil, err
		}
		var by *step
		for i, column := range k.Key.GetColumns() {
			if i >= len(k.Key.GetReferencedColumns()) || k.Key.GetReferencedSchema() != schema {
				break
			}
			own, moved, err := typeOf(k.Table, column)
			if err != nil {
				return err
			}
			theirs, alsoMoved, err := typeOf(k.Key.GetReferencedTable(), k.Key.GetReferencedColumns()[i])
			if err != nil {
				return err
			}
			if by = cmp.Or(by, moved, alsoMoved); moved == nil && alsoMoved == nil {
				continue
			}
			if !goes && !alterer.Referable(own, theirs) {
				return fmt.Errorf("the foreign key %s holds %s.%s to the type of %s.%s, and they would be %s and %s: change both, or drop the foreign key first",
					k.Key.GetName(), k.Table, column, k.Key.GetReferencedTable(), k.Key.GetReferencedColumns()[i], own, theirs)
			}
		}
		if by == nil {
			return nil
		}
		out = append(out, step{phase: phaseDropForeignKeys, index: by.index, place: by.place, table: k.Table, alter: dropConstraint(k.Key)})
		if goes {
			return nil
		}
		same := comparer{from: schema, to: schema}
		out = append(out, step{phase: phaseForeignKeys, index: by.index, place: by.place, table: k.Table,
			alter: dbselectv1.TableChange_builder{AddConstraint: same.constraintSpec(k.Key, k.Key.GetName())}.Build()})
		return nil
	}
	for _, table := range tables {
		r, err := relation(table)
		if err != nil {
			return nil, err
		}
		keys, err := alterer.ForeignKeysTo(ctx, schema, table)
		if err != nil {
			return nil, err
		}
		for _, c := range r.GetConstraints() {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
				keys = append(keys, TableKey{Schema: schema, Table: table, Key: c})
			}
		}
		for _, k := range keys {
			if err := aside(k); err != nil {
				return nil, err
			}
		}
	}
	return append(steps, out...), nil
}
