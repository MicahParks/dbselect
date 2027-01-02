package engine

import (
	"cmp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// movedTo is a schema with every name its own schema qualifies qualified by another's.
func movedTo(c Comparison, s *SchemaSnapshot, schema string) *SchemaSnapshot {
	k := &comparer{c: c, from: s.Schema, to: schema, fromQualified: qualifier(s.Schema), toQualified: qualifier(schema)}
	out := &SchemaSnapshot{Schema: schema, Enums: s.Enums}
	own := func(name string) string {
		if name == s.Schema {
			return schema
		}
		return name
	}
	for _, r := range s.Relations {
		r = proto.CloneOf(r)
		r.SetSchema(schema)
		r.SetViewQuery(k.write(r.GetViewQuery()))
		r.SetDefinition(k.write(r.GetDefinition()))
		for _, c := range r.GetColumns() {
			c.SetDataType(k.write(c.GetDataType()))
			c.SetDefaultValue(k.write(c.GetDefaultValue()))
			c.SetGenerated(k.write(c.GetGenerated()))
			c.SetCollation(k.write(c.GetCollation()))
			c.SetBeyond(k.write(c.GetBeyond()))
		}
		for _, c := range r.GetConstraints() {
			c.SetDefinition(k.write(c.GetDefinition()))
			c.SetCheck(k.write(c.GetCheck()))
			c.SetReferencedSchema(own(c.GetReferencedSchema()))
		}
		for _, i := range r.GetIndexes() {
			i.SetDefinition(k.write(i.GetDefinition()))
		}
		for _, t := range r.GetTriggers() {
			t.SetDefinition(k.write(t.GetDefinition()))
		}
		out.Relations = append(out.Relations, r)
	}
	for _, q := range s.Sequences {
		q = proto.CloneOf(q)
		q.SetSchema(schema)
		if rest, ok := strings.CutPrefix(q.GetOwnedBy(), s.Schema+"."); ok {
			q.SetOwnedBy(schema + "." + rest)
		}
		out.Sequences = append(out.Sequences, q)
	}
	for _, r := range s.Routines {
		r = proto.CloneOf(r)
		r.SetSchema(schema)
		r.SetId(k.write(r.GetId()))
		r.SetReturnType(k.write(r.GetReturnType()))
		if r.GetSource() != "" {
			r.SetSource(k.routineIn(r.GetSource()))
		}
		if r.GetBody() != "" {
			r.SetBody(k.routineIn(r.GetBody()))
		}
		out.Routines = append(out.Routines, r)
	}
	return out
}

// routineIn is writeSource for a comparer that may not know the engine's routines.
func (k *comparer) routineIn(text string) string {
	if k.c.Routines == nil {
		return k.write(text)
	}
	return k.writeSource(text)
}

// becoming is a schema once changes are made to it, and nothing else: what a change adds is as from, which it was
// compared with, has it.
type becoming struct {
	k    *comparer
	from *SchemaSnapshot
	// was is the schema before the changes.
	was *SchemaSnapshot
	out *SchemaSnapshot
}

// kept gives an index that a change makes the settings of the one it replaces, which are not its source's.
func (b *becoming) kept(table string, i *dbselectv1.Index) *dbselectv1.Index {
	old, _ := firstOf(b.was.relation(table).GetIndexes(), func(old *dbselectv1.Index) bool {
		return old.GetName() == i.GetName() || old.GetPrimary() && i.GetPrimary()
	})
	i.SetSettings(old.GetSettings())
	return i
}

// becomes is target once changes of Compare(from, target) are made to it.
func becomes(c Comparison, from, target *SchemaSnapshot, changes []*dbselectv1.SchemaChange) *SchemaSnapshot {
	own := qualifier(target.Schema)
	b := &becoming{k: &comparer{c: c, from: target.Schema, to: target.Schema, fromQualified: own, toQualified: own}, from: movedTo(c, from, target.Schema), was: target, out: &SchemaSnapshot{
		Schema: target.Schema, Enums: slices.Clone(target.Enums), Sequences: slices.Clone(target.Sequences), Routines: slices.Clone(target.Routines),
	}}
	for _, r := range target.Relations {
		b.out.Relations = append(b.out.Relations, proto.CloneOf(r))
	}
	for _, c := range changes {
		b.change(c)
	}
	return b.out
}

// firstOf is the first of list that is so, or the zero value.
func firstOf[T any](list []T, is func(T) bool) (T, bool) {
	if i := slices.IndexFunc(list, is); i >= 0 {
		return list[i], true
	}
	var none T
	return none, false
}

func named[T interface{ GetName() string }](name string) func(T) bool {
	return func(t T) bool { return t.GetName() == name }
}

func (b *becoming) change(c *dbselectv1.SchemaChange) {
	switch c.WhichChange() {
	case dbselectv1.SchemaChange_CreateTable_case:
		b.table(c.GetCreateTable())
	case dbselectv1.SchemaChange_DropTable_case:
		b.dropRelation(c.GetDropTable())
	case dbselectv1.SchemaChange_AlterTable_case:
		if r := b.out.relation(c.GetAlterTable().GetName()); r != nil {
			for _, change := range c.GetAlterTable().GetChanges() {
				b.alter(r, change)
			}
		}
	case dbselectv1.SchemaChange_CreateView_case:
		if v := b.from.relation(c.GetCreateView().GetName()); v != nil {
			v = proto.CloneOf(v)
			v.SetComment("")
			for _, column := range v.GetColumns() {
				column.SetComment("")
				column.SetDefaultValue("")
			}
			v.SetTriggers(nil)
			v.SetIndexes(nil)
			b.out.Relations = append(b.out.Relations, v)
		}
	case dbselectv1.SchemaChange_DropView_case:
		b.dropRelation(c.GetDropView())
	case dbselectv1.SchemaChange_CreateSequence_case:
		if s, ok := firstOf(b.from.Sequences, named[*dbselectv1.SequenceDetails](c.GetCreateSequence().GetName())); ok {
			b.out.Sequences = append(b.out.Sequences, proto.CloneOf(s))
		}
	case dbselectv1.SchemaChange_DropSequence_case:
		b.out.Sequences = slices.DeleteFunc(b.out.Sequences, named[*dbselectv1.SequenceDetails](c.GetDropSequence()))
	case dbselectv1.SchemaChange_AlterSequence_case:
		b.sequence(c.GetAlterSequence())
	case dbselectv1.SchemaChange_CreateEnum_case:
		if e, ok := firstOf(b.from.Enums, named[*dbselectv1.EnumType](c.GetCreateEnum().GetName())); ok {
			b.out.Enums = append(b.out.Enums, e)
		}
	case dbselectv1.SchemaChange_DropEnum_case:
		b.out.Enums = slices.DeleteFunc(b.out.Enums, named[*dbselectv1.EnumType](c.GetDropEnum()))
	case dbselectv1.SchemaChange_CreateRoutine_case:
		if r, ok := firstOf(b.from.Routines, func(r *dbselectv1.RoutineDetails) bool { return r.GetId() == c.GetCreateRoutine().GetId() }); ok {
			r = proto.CloneOf(r)
			r.SetComment("")
			b.out.Routines = append(b.out.Routines, r)
		}
	case dbselectv1.SchemaChange_ReplaceRoutine_case:
		b.routine(c.GetReplaceRoutine())
	case dbselectv1.SchemaChange_DropRoutine_case:
		b.out.Routines = slices.DeleteFunc(b.out.Routines, func(r *dbselectv1.RoutineDetails) bool { return r.GetId() == c.GetDropRoutine() })
	}
}

// table is a new table with what its change makes of it: a part made by hand is not there.
func (b *becoming) table(create *dbselectv1.NewTable) {
	from := b.from.relation(create.GetName())
	if from == nil {
		return
	}
	r := proto.CloneOf(from)
	r.SetComment("")
	r.SetConstraints(nil)
	r.SetPrimaryKey(nil)
	r.SetIndexes(nil)
	r.SetTriggers(nil)
	r.SetAccessMethod("")
	r.SetOptions(create.GetTable().GetBeyond())
	r.SetColumns(slices.DeleteFunc(r.GetColumns(), func(c *dbselectv1.ColumnDetails) bool {
		c.SetComment("")
		b.without(c)
		return !slices.ContainsFunc(create.GetTable().GetColumns(), func(spec *dbselectv1.ColumnSpec) bool { return spec.GetName() == c.GetName() })
	}))
	for _, c := range from.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY && b.k.byHandKey(c) == "" {
			b.addConstraint(r, c, c.GetName())
		}
	}
	b.out.Relations = append(b.out.Relations, r)
	for _, then := range create.GetThen() {
		b.alter(r, then)
	}
}

// without takes from a new column what it is made without.
func (b *becoming) without(c *dbselectv1.ColumnDetails) {
	if !collationClause.MatchString(c.GetCollation()) {
		c.ClearCollation()
	}
	beyond := proto.CloneOf(c)
	beyond.ClearCollation()
	if _, left := b.k.newType(beyond, ""); left != "" {
		c.ClearBeyond()
		c.SetInvisible(c.GetInvisible() && b.k.c.Invisible != "")
	}
}

func (b *becoming) dropRelation(name string) {
	b.out.Relations = slices.DeleteFunc(b.out.Relations, named[*dbselectv1.RelationDetails](name))
	// A sequence that a column owns goes with it.
	b.out.Sequences = slices.DeleteFunc(b.out.Sequences, func(s *dbselectv1.SequenceDetails) bool {
		return strings.HasPrefix(s.GetOwnedBy(), b.out.Schema+"."+name+".")
	})
}

func (b *becoming) sequence(changes *dbselectv1.SequenceChanges) {
	i := slices.IndexFunc(b.out.Sequences, named[*dbselectv1.SequenceDetails](changes.GetName()))
	if i < 0 {
		return
	}
	s, c := proto.CloneOf(b.out.Sequences[i]), changes.GetChange()
	if c.HasIncrement() {
		s.SetIncrement(c.GetIncrement())
	}
	if c.HasMinValue() {
		s.SetMinValue(c.GetMinValue())
	}
	if c.HasMaxValue() {
		s.SetMaxValue(c.GetMaxValue())
	}
	if c.HasCache() {
		s.SetCache(c.GetCache())
	}
	if c.HasCycle() {
		s.SetCycle(c.GetCycle())
	}
	b.out.Sequences[i] = s
}

func (b *becoming) routine(c *dbselectv1.RoutineChange) {
	is := func(r *dbselectv1.RoutineDetails) bool { return r.GetId() == c.GetId() }
	i := slices.IndexFunc(b.out.Routines, is)
	from, ok := firstOf(b.from.Routines, is)
	if i < 0 || !ok {
		return
	}
	was := b.out.Routines[i]
	r := proto.CloneOf(from)
	r.SetComment(was.GetComment())
	if c.GetSource() == "" {
		r.SetSource(was.GetSource())
	}
	switch {
	case c.GetDropBody():
		r.SetBody("")
	case c.GetBody() == "":
		r.SetBody(was.GetBody())
		r.SetBodyUnreadable(was.GetBodyUnreadable())
	}
	b.out.Routines[i] = r
}

// addConstraint adds a key, with the index behind it, a foreign key, or a check, under a name.
func (b *becoming) addConstraint(r *dbselectv1.RelationDetails, c *dbselectv1.Constraint, name string) {
	made := proto.CloneOf(c)
	made.SetName(name)
	r.SetConstraints(append(r.GetConstraints(), made))
	if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
		r.SetPrimaryKey(c.GetColumns())
	}
	kind := c.GetKind()
	if kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK || kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && !b.k.c.KeysIndex {
		return
	}
	from := b.from.relation(r.GetName())
	for _, i := range from.GetIndexes() {
		if slices.ContainsFunc(r.GetIndexes(), named[*dbselectv1.Index](i.GetName())) {
			continue
		}
		if i.GetName() == c.GetName() || i.GetPrimary() && c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			behind := proto.CloneOf(i)
			if i.GetName() == c.GetName() {
				behind.SetName(name)
			}
			r.SetIndexes(append(r.GetIndexes(), b.kept(r.GetName(), behind)))
		}
	}
}

func (b *becoming) dropConstraint(r *dbselectv1.RelationDetails, gone func(*dbselectv1.Constraint) bool) {
	r.SetConstraints(slices.DeleteFunc(r.GetConstraints(), func(c *dbselectv1.Constraint) bool {
		if !gone(c) {
			return false
		}
		primary := c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
		if primary {
			r.SetPrimaryKey(nil)
		}
		if primary || c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE || c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION {
			r.SetIndexes(slices.DeleteFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool {
				return i.GetName() == c.GetName() || i.GetPrimary() && primary ||
					b.k.c.OneIndex && i.GetUnique() && slices.EqualFunc(i.GetColumns(), c.GetColumns(), func(indexed, column string) bool { return unquoted(indexed) == column })
			}))
		}
		return true
	}))
}

// namesColumn reports a constraint or an index that is on a column.
func namesColumn(columns []string, column string) bool {
	return slices.ContainsFunc(columns, func(c string) bool { return c == column || unquoted(c) == column })
}

func (b *becoming) alter(r *dbselectv1.RelationDetails, c *dbselectv1.TableChange) {
	was := proto.CloneOf(r)
	b.alterAlone(r, c)
	for _, child := range b.out.Relations {
		if slices.Contains(parentsOf(child), r.GetName()) {
			b.passOn(child, was, r, c)
		}
	}
}

// passOn makes in a partition, or in a table that inherits, what the database makes there of its parent's change.
func (b *becoming) passOn(child, was, parent *dbselectv1.RelationDetails, c *dbselectv1.TableChange) {
	partition := child.GetPartitionOf() != ""
	if child.GetHistoryOf() != "" && !c.HasAddColumn() && !c.HasDropColumn() && !c.HasAlterColumn() {
		return
	}
	from := b.from.relation(child.GetName())
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		if made := ColumnOf(parent, c.GetAddColumn().GetName()); made != nil && ColumnOf(child, made.GetName()) == nil {
			made = proto.CloneOf(made)
			if child.GetHistoryOf() != "" {
				made.SetDefaultValue("")
				made.SetDefaultName("")
			}
			child.SetColumns(append(child.GetColumns(), made))
		}
	case dbselectv1.TableChange_DropColumn_case:
		b.alter(child, c)
	case dbselectv1.TableChange_AlterColumn_case:
		alter := c.GetAlterColumn()
		column, made := ColumnOf(child, alter.GetName()), ColumnOf(parent, alter.GetName())
		if column == nil || made == nil {
			return
		}
		if alter.HasDataType() {
			column.SetDataType(made.GetDataType())
			column.SetEnumLabels(made.GetEnumLabels())
		}
		if alter.HasNullable() {
			column.SetNullable(made.GetNullable())
		}
		if alter.HasDefaultValue() && child.GetHistoryOf() == "" {
			column.SetDefaultValue(made.GetDefaultValue())
		}
	case dbselectv1.TableChange_AddConstraint_case:
		key := func(c *dbselectv1.Constraint) string { return b.k.constraintKey(c, false) }
		made := parent.GetConstraints()[max(len(parent.GetConstraints())-1, 0):]
		if len(parent.GetConstraints()) == len(was.GetConstraints()) || !partition && !isCheck(made[0]) ||
			slices.ContainsFunc(child.GetConstraints(), func(c *dbselectv1.Constraint) bool { return key(c) == key(made[0]) }) {
			return
		}
		if its, ok := firstOf(from.GetConstraints(), func(c *dbselectv1.Constraint) bool { return key(c) == key(made[0]) }); ok {
			b.addConstraint(child, its, its.GetName())
			return
		}
		b.addConstraint(child, made[0], made[0].GetName())
	case dbselectv1.TableChange_DropConstraint_case:
		gone, ok := firstOf(was.GetConstraints(), named[*dbselectv1.Constraint](c.GetDropConstraint().GetName()))
		if ok && (partition || isCheck(gone)) {
			b.dropConstraint(child, func(c *dbselectv1.Constraint) bool {
				return b.k.constraintKey(c, false) == b.k.constraintKey(gone, false)
			})
		}
	case dbselectv1.TableChange_RenameConstraint_case:
		if old, ok := firstOf(was.GetConstraints(), named[*dbselectv1.Constraint](c.GetRenameConstraint().GetName())); ok && isCheck(old) {
			b.alter(child, c)
		}
	case dbselectv1.TableChange_AddIndex_case, dbselectv1.TableChange_DropIndex_case:
		if !partition {
			return
		}
		key := func(i *dbselectv1.Index) string { return b.k.indexKey(i, false) }
		if c.HasDropIndex() {
			if gone, ok := firstOf(was.GetIndexes(), named[*dbselectv1.Index](c.GetDropIndex())); ok {
				child.SetIndexes(slices.DeleteFunc(child.GetIndexes(), func(i *dbselectv1.Index) bool { return key(i) == key(gone) }))
			}
			return
		}
		made, ok := firstOf(parent.GetIndexes(), named[*dbselectv1.Index](c.GetAddIndex().GetName()))
		like := func(i *dbselectv1.Index) bool { return key(i) == key(made) }
		if its, has := firstOf(from.GetIndexes(), like); ok && has && !slices.ContainsFunc(child.GetIndexes(), like) {
			child.SetIndexes(append(child.GetIndexes(), proto.CloneOf(its)))
		}
	case dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_DropTrigger_case, dbselectv1.TableChange_SetTriggerEnabled_case:
		if !partition {
			return
		}
		names := map[string]bool{}
		for _, t := range slices.Concat(was.GetTriggers(), parent.GetTriggers()) {
			now, has := firstOf(parent.GetTriggers(), named[*dbselectv1.Trigger](t.GetName()))
			old, had := firstOf(was.GetTriggers(), named[*dbselectv1.Trigger](t.GetName()))
			names[t.GetName()] = has != had || !proto.Equal(now, old)
		}
		for name, changes := range names {
			if !changes {
				continue
			}
			child.SetTriggers(slices.DeleteFunc(child.GetTriggers(), named[*dbselectv1.Trigger](name)))
			its, ok := firstOf(from.GetTriggers(), named[*dbselectv1.Trigger](name))
			if now, has := firstOf(parent.GetTriggers(), named[*dbselectv1.Trigger](name)); ok && has {
				its = proto.CloneOf(its)
				its.SetEnabled(now.GetEnabled())
				child.SetTriggers(append(child.GetTriggers(), its))
			}
		}
	}
}

func (b *becoming) alterAlone(r *dbselectv1.RelationDetails, c *dbselectv1.TableChange) {
	from := b.from.relation(r.GetName())
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		if column := ColumnOf(from, c.GetAddColumn().GetName()); column != nil {
			column = proto.CloneOf(column)
			column.SetComment("")
			b.without(column)
			r.SetColumns(append(r.GetColumns(), column))
		}
	case dbselectv1.TableChange_DropColumn_case:
		name := c.GetDropColumn()
		b.out.Sequences = slices.DeleteFunc(b.out.Sequences, func(s *dbselectv1.SequenceDetails) bool {
			return s.GetOwnedBy() == b.out.Schema+"."+r.GetName()+"."+name
		})
		r.SetColumns(slices.DeleteFunc(r.GetColumns(), named[*dbselectv1.ColumnDetails](name)))
		b.dropConstraint(r, func(c *dbselectv1.Constraint) bool { return namesColumn(c.GetColumns(), name) })
		r.SetIndexes(slices.DeleteFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool {
			return namesColumn(i.GetColumns(), name) || namesColumn(i.GetInclude(), name)
		}))
	case dbselectv1.TableChange_AlterColumn_case:
		alter := c.GetAlterColumn()
		column, source := ColumnOf(r, alter.GetName()), ColumnOf(from, alter.GetName())
		if column == nil || source == nil {
			return
		}
		if alter.HasDataType() {
			column.SetDataType(source.GetDataType())
			column.SetEnumLabels(source.GetEnumLabels())
		}
		if alter.HasNullable() {
			column.SetNullable(alter.GetNullable())
		}
		if alter.HasDefaultValue() {
			column.SetDefaultValue(source.GetDefaultValue())
			column.SetDefaultName(source.GetDefaultName())
		}
		if alter.HasInvisible() {
			column.SetInvisible(alter.GetInvisible())
		}
	case dbselectv1.TableChange_AddConstraint_case:
		spec := c.GetAddConstraint()
		// A name the database made up is not in the spec, and one the spec gives is the constraint's from then on.
		like := func(c *dbselectv1.Constraint) bool {
			return proto.Equal(b.k.constraintSpec(c, spec.GetName()), spec) && !slices.ContainsFunc(r.GetConstraints(), func(has *dbselectv1.Constraint) bool {
				return has.GetKind() == c.GetKind() && has.GetName() == cmp.Or(spec.GetName(), c.GetName())
			})
		}
		found, ok := firstOf(from.GetConstraints(), func(c *dbselectv1.Constraint) bool { return c.GetName() == spec.GetName() && like(c) })
		if !ok {
			found, ok = firstOf(from.GetConstraints(), like)
		}
		if ok {
			b.addConstraint(r, found, cmp.Or(spec.GetName(), found.GetName()))
		}
	case dbselectv1.TableChange_DropConstraint_case:
		drop := c.GetDropConstraint()
		b.dropConstraint(r, func(c *dbselectv1.Constraint) bool {
			return c.GetName() == drop.GetName() && c.GetKind() == drop.GetKind()
		})
	case dbselectv1.TableChange_RenameConstraint_case:
		rename := c.GetRenameConstraint()
		for _, c := range r.GetConstraints() {
			if c.GetName() == rename.GetName() {
				c.SetName(rename.GetNewName())
			}
		}
		renameIndex(r, rename)
	case dbselectv1.TableChange_AddIndex_case:
		if i, ok := firstOf(from.GetIndexes(), named[*dbselectv1.Index](c.GetAddIndex().GetName())); ok && !slices.ContainsFunc(r.GetIndexes(), named[*dbselectv1.Index](i.GetName())) {
			r.SetIndexes(append(r.GetIndexes(), b.kept(r.GetName(), proto.CloneOf(i))))
		}
	case dbselectv1.TableChange_DropIndex_case:
		r.SetIndexes(slices.DeleteFunc(r.GetIndexes(), named[*dbselectv1.Index](c.GetDropIndex())))
	case dbselectv1.TableChange_RenameIndex_case:
		renameIndex(r, c.GetRenameIndex())
	case dbselectv1.TableChange_SetComment_case:
		r.SetComment(c.GetSetComment())
	case dbselectv1.TableChange_SetColumnComment_case:
		if column := ColumnOf(r, c.GetSetColumnComment().GetName()); column != nil {
			column.SetComment(c.GetSetColumnComment().GetComment())
		}
	case dbselectv1.TableChange_SetViewQuery_case:
		r.SetViewQuery(c.GetSetViewQuery())
		if c.HasViewHead() {
			r.SetViewColumns(c.GetViewHead().GetColumns())
			r.SetOptions(c.GetViewHead().GetOptions())
		}
		r.SetDefinition(from.GetDefinition())
		was := r.GetColumns()
		r.SetColumns(proto.CloneOf(from).GetColumns())
		for _, column := range r.GetColumns() {
			old, _ := firstOf(was, named[*dbselectv1.ColumnDetails](column.GetName()))
			column.SetComment(old.GetComment())
			column.SetDefaultValue(old.GetDefaultValue())
		}
	case dbselectv1.TableChange_AddTrigger_case:
		b.addTrigger(r, c.GetAddTrigger())
	case dbselectv1.TableChange_ReplaceTrigger_case:
		r.SetTriggers(slices.DeleteFunc(r.GetTriggers(), named[*dbselectv1.Trigger](c.GetReplaceTrigger().GetName())))
		b.addTrigger(r, c.GetReplaceTrigger().GetDefinition())
	case dbselectv1.TableChange_DropTrigger_case:
		r.SetTriggers(slices.DeleteFunc(r.GetTriggers(), named[*dbselectv1.Trigger](c.GetDropTrigger())))
	case dbselectv1.TableChange_SetTriggerEnabled_case:
		if t, ok := firstOf(r.GetTriggers(), named[*dbselectv1.Trigger](c.GetSetTriggerEnabled().GetName())); ok {
			t.SetEnabled(c.GetSetTriggerEnabled().GetEnabled())
		}
	}
}

func (b *becoming) addTrigger(r *dbselectv1.RelationDetails, definition string) {
	t, ok := firstOf(b.from.relation(r.GetName()).GetTriggers(), func(t *dbselectv1.Trigger) bool { return t.GetDefinition() == definition })
	if !ok {
		return
	}
	t = proto.CloneOf(t)
	t.SetEnabled(true)
	r.SetTriggers(append(r.GetTriggers(), t))
}

func renameIndex(r *dbselectv1.RelationDetails, rename *dbselectv1.RenameObject) {
	for _, i := range r.GetIndexes() {
		if i.GetName() == rename.GetName() {
			i.SetName(rename.GetNewName())
		}
	}
}
