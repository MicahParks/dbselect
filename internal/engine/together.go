package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// TogetherAlterer is an engine that keeps each statement as it runs, and takes several changes of a table in one. A
// key or an index that changes is one statement there: refused, it leaves the old one in place.
type TogetherAlterer interface {
	// PlanTogether renders changes of a table as one statement.
	PlanTogether(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (Statement, error)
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
			// A foreign key cannot be added in the statement that drops the one of its name.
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
