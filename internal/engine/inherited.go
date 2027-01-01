package engine

import (
	"cmp"
	"slices"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// parentsOf are the tables a table has its columns from, as it names them.
func parentsOf(r *dbselectv1.RelationDetails) []string {
	if of := cmp.Or(r.GetPartitionOf(), r.GetHistoryOf()); of != "" {
		return []string{of}
	}
	return r.GetInherits()
}

// withHeirs is a table and those that have their columns from it, and so on.
func withHeirs(in *SchemaSnapshot, table string) []string {
	out := []string{table}
	for i := 0; i < len(out); i++ {
		for _, r := range in.Relations {
			if slices.Contains(parentsOf(r), out[i]) && !slices.Contains(out, r.GetName()) {
				out = append(out, r.GetName())
			}
		}
	}
	return out
}

// inherited is a table of both schemas without the differences its parents' changes make in it: the database makes each of
// them in the partitions and in the tables that inherit, and refuses it there.
func (k *comparer) inherited(s, t *dbselectv1.RelationDetails) (source, target *dbselectv1.RelationDetails) {
	source, target = s, t
	for _, name := range parentsOf(s) {
		ps, pt := k.sources[name], k.targets[name]
		if ps == nil || pt == nil || !slices.Contains(parentsOf(t), name) || (s.GetPartitionOf() == "") != (t.GetPartitionOf() == "") {
			continue
		}
		if source == s {
			source, target = proto.CloneOf(s), proto.CloneOf(t)
		}
		k.inheritedColumns(source, target, ps, pt)
		k.inheritedConstraints(source, target, ps, pt)
		if s.GetPartitionOf() == "" {
			continue
		}
		source.SetIndexes(theirs(source.GetIndexes(), target.GetIndexes(), ps.GetIndexes(), pt.GetIndexes(), k.keyed(true), k.keyed(false)))
		target.SetIndexes(theirs(target.GetIndexes(), source.GetIndexes(), pt.GetIndexes(), ps.GetIndexes(), k.keyed(false), k.keyed(true)))
		k.inheritedTriggers(source, target, ps, pt)
	}
	return source, target
}

func (k *comparer) keyed(source bool) func(*dbselectv1.Index) string {
	return func(i *dbselectv1.Index) string { return k.indexKey(i, source) }
}

// theirs is a table's list without what its parent has too and neither the other side's table nor its parent does.
func theirs[T any](own, other, parents, others []T, key, otherKey func(T) string) []T {
	has := func(list []T, key func(T) string) map[string]bool {
		out := map[string]bool{}
		for _, one := range list {
			out[key(one)] = true
		}
		return out
	}
	there, parent, otherParent := has(other, otherKey), has(parents, key), has(others, otherKey)
	return slices.DeleteFunc(slices.Clone(own), func(one T) bool {
		what := key(one)
		return !there[what] && parent[what] && !otherParent[what]
	})
}

func (k *comparer) inheritedColumns(s, t, ps, pt *dbselectv1.RelationDetails) {
	name := (*dbselectv1.ColumnDetails).GetName
	s.SetColumns(slices.DeleteFunc(s.GetColumns(), func(c *dbselectv1.ColumnDetails) bool {
		was := ColumnOf(ps, name(c))
		if ColumnOf(t, name(c)) != nil || was == nil || ColumnOf(pt, name(c)) != nil {
			return false
		}
		// A history has no default of its own.
		if s.GetHistoryOf() == "" && (c.GetNullable() != was.GetNullable() || c.GetDefaultValue() != was.GetDefaultValue()) {
			k.add(difference{kind: objectKind(s), object: s.GetName(), id: objectID(s) + "/column:" + name(c), part: "column " + name(c),
				action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, source: columnText(c), reason: byHandInherited, phase: phaseColumns})
		}
		return true
	}))
	t.SetColumns(slices.DeleteFunc(t.GetColumns(), func(c *dbselectv1.ColumnDetails) bool {
		return ColumnOf(s, name(c)) == nil && ColumnOf(pt, name(c)) != nil && ColumnOf(ps, name(c)) == nil
	}))
	for _, c := range s.GetColumns() {
		to, from, was := ColumnOf(t, name(c)), ColumnOf(ps, name(c)), ColumnOf(pt, name(c))
		if to == nil || from == nil || was == nil {
			continue
		}
		// It has its parent's type, whatever that is.
		c.SetDataType(k.movedBack(to.GetDataType()))
		c.SetCollation(k.movedBack(to.GetCollation()))
		if c.GetNullable() == from.GetNullable() && to.GetNullable() == was.GetNullable() {
			c.SetNullable(to.GetNullable())
		}
		if c.GetDefaultValue() == from.GetDefaultValue() && to.GetDefaultValue() == was.GetDefaultValue() {
			c.SetDefaultValue(k.movedBack(to.GetDefaultValue()))
		}
		if c.GetGenerated() == from.GetGenerated() && to.GetGenerated() == was.GetGenerated() {
			c.SetGenerated(k.movedBack(to.GetGenerated()))
		}
		if c.GetIdentity() == from.GetIdentity() && to.GetIdentity() == was.GetIdentity() {
			c.SetIdentity(to.GetIdentity())
		}
		if c.GetBeyond() == from.GetBeyond() && to.GetBeyond() == was.GetBeyond() {
			c.SetBeyond(to.GetBeyond())
		}
	}
}

// movedBack is the target's text as the source would have it, which then does not differ.
func (k *comparer) movedBack(text string) string {
	back := comparer{c: k.c, from: k.to, to: k.from, fromQualified: k.toQualified, toQualified: k.fromQualified}
	return back.write(text)
}

// inheritedConstraints leaves a partition none of its parent's that one side lacks, and a table that inherits no check of
// them: it has no key of its parent's.
func (k *comparer) inheritedConstraints(s, t, ps, pt *dbselectv1.RelationDetails) {
	keyed := func(source bool) func(c *dbselectv1.Constraint) string {
		return func(c *dbselectv1.Constraint) string { return k.constraintKey(c, source) }
	}
	passed := func(r *dbselectv1.RelationDetails) []*dbselectv1.Constraint {
		if s.GetPartitionOf() != "" {
			return r.GetConstraints()
		}
		return slices.DeleteFunc(slices.Clone(r.GetConstraints()), func(c *dbselectv1.Constraint) bool { return !isCheck(c) })
	}
	s.SetConstraints(theirs(s.GetConstraints(), t.GetConstraints(), passed(ps), passed(pt), keyed(true), keyed(false)))
	t.SetConstraints(theirs(t.GetConstraints(), s.GetConstraints(), passed(pt), passed(ps), keyed(false), keyed(true)))
	// A check's new name is its parent's too.
	for _, c := range s.GetConstraints() {
		old, ok := firstOf(t.GetConstraints(), func(old *dbselectv1.Constraint) bool { return k.constraintKey(old, false) == k.constraintKey(c, true) })
		if ok && isCheck(c) && hasConstraint(ps, c.GetName()) && hasConstraint(pt, old.GetName()) {
			c.SetName(old.GetName())
		}
	}
}

func isCheck(c *dbselectv1.Constraint) bool {
	return c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
}

func hasConstraint(r *dbselectv1.RelationDetails, name string) bool {
	return slices.ContainsFunc(r.GetConstraints(), named[*dbselectv1.Constraint](name))
}

// inheritedTriggers leaves a partition none of the triggers its parent's change makes, drops, replaces, or turns on or off
// in it.
func (k *comparer) inheritedTriggers(s, t, ps, pt *dbselectv1.RelationDetails) {
	find := func(r *dbselectv1.RelationDetails, name string) *dbselectv1.Trigger {
		found, _ := firstOf(r.GetTriggers(), named[*dbselectv1.Trigger](name))
		return found
	}
	same := func(a, b *dbselectv1.Trigger) bool {
		return a.GetEnabled() == b.GetEnabled() && k.read(a.GetDefinition(), true) == k.read(b.GetDefinition(), false)
	}
	var names []string
	for _, r := range []*dbselectv1.RelationDetails{s, t} {
		for _, trigger := range r.GetTriggers() {
			names = append(names, trigger.GetName())
		}
	}
	for _, name := range names {
		from, to := find(ps, name), find(pt, name)
		if (from == nil) != (find(s, name) == nil) || (to == nil) != (find(t, name) == nil) || from == nil && to == nil || from != nil && to != nil && same(from, to) {
			continue
		}
		s.SetTriggers(slices.DeleteFunc(s.GetTriggers(), named[*dbselectv1.Trigger](name)))
		t.SetTriggers(slices.DeleteFunc(t.GetTriggers(), named[*dbselectv1.Trigger](name)))
	}
}
