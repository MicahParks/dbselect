package engine

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// ImpactAssessor is an engine that says what its schema changes lock, scan, and rewrite: CAPABILITY_CHANGE_IMPACT.
type ImpactAssessor interface {
	TableAlterer
	// Assess judges each of a table's changes by itself, in their order, and reads the table's size. It is by rules
	// the engine's suite measured on every version it runs against, so a change, a version, or a table no rule covers
	// is NotKnown, never harmless. It changes nothing. A table that is not there is ErrRelationNotFound. A nil change
	// is the table's drop.
	Assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error)
}

// LockKeeper is a transactional engine whose every change to a table, once made, keeps others from reading and writing
// it until the transaction ends, whatever it blocked as it ran. KeepsLock names that lock.
type LockKeeper interface{ KeepsLock() string }

// NotKnown is the impact of a change no measured rule covers, and why none does.
func NotKnown(reason string) *dbselectv1.ChangeImpact {
	return dbselectv1.ChangeImpact_builder{Reason: new(reason)}.Build()
}

// Known is a measured rule's impact. lock is the lock in the database's own words, empty where it has none.
func Known(blocking dbselectv1.Blocking, work dbselectv1.TableWork, lock, reason string) *dbselectv1.ChangeImpact {
	return dbselectv1.ChangeImpact_builder{
		Blocking: blocking.Enum(),
		Work:     work.Enum(),
		Lock:     new(lock),
		Reason:   new(reason),
	}.Build()
}

// Instant is the impact of a change to the catalog alone: whatever it blocks, it blocks for a moment.
func Instant(blocking dbselectv1.Blocking, lock string) *dbselectv1.ChangeImpact {
	return Known(blocking, dbselectv1.TableWork_TABLE_WORK_NONE, lock, "It changes the catalog alone, whatever the table's size.")
}

// Gentler gives an impact another way to the same end.
func Gentler(i *dbselectv1.ChangeImpact, advice string, statements ...string) *dbselectv1.ChangeImpact {
	i.SetGentler(dbselectv1.GentlerWay_builder{Advice: new(advice), Statements: statements}.Build())
	return i
}

// Worst is the impact of a change made in several steps: the most any of them blocks and does, with the reason and
// the gentler way of the step that does the most. A step not known makes the whole so.
func Worst(steps ...*dbselectv1.ChangeImpact) *dbselectv1.ChangeImpact {
	var worst *dbselectv1.ChangeImpact
	for _, s := range steps {
		if s.GetWork() == dbselectv1.TableWork_TABLE_WORK_UNSPECIFIED || s.GetBlocking() == dbselectv1.Blocking_BLOCKING_UNSPECIFIED {
			return s
		}
		if worst == nil || cmp.Or(cmp.Compare(s.GetWork(), worst.GetWork()), cmp.Compare(s.GetBlocking(), worst.GetBlocking())) > 0 {
			worst = s
		}
	}
	return worst
}

// Harmless reports an impact there is nothing to say of: known, and of the catalog alone.
func Harmless(i *dbselectv1.ChangeImpact) bool {
	return i.GetWork() == dbselectv1.TableWork_TABLE_WORK_NONE && i.GetBlocking() != dbselectv1.Blocking_BLOCKING_UNSPECIFIED
}

// smallTable is the size up to which a table is read or written whole in a moment, and smallRows the rows, where the
// server keeps no size.
const (
	smallTable = 10 << 20
	smallRows  = 10_000
)

// AssessSchema is what a schema's changes do to the tables they alter, each table's in the order PlanSchema runs
// them, or as they are listed. On an engine that applies them in one transaction, a change also blocks what a lock
// taken before it on its table does, since each is held to the end. A table the changes make is empty, so what is added
// to it is left out, as is what is done to a view, a sequence, or an enum: none has rows of its own.
func AssessSchema(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange, asListed bool) ([]*dbselectv1.TableImpact, error) {
	assessor, ok := db.(ImpactAssessor)
	if !ok {
		return nil, unsupported("saying what a structure change locks")
	}
	comparer, ok := db.(SchemaComparer)
	if !ok {
		return nil, unsupported("comparing schemas")
	}
	whole := comparer.Comparison().Whole
	_, declares := db.(KeyDeclarer)
	steps, err := stepsOf(changes, whole, declares)
	if err != nil {
		return nil, err
	}
	made := map[string]bool{}
	for _, c := range changes {
		if c.HasCreateTable() {
			made[c.GetCreateTable().GetName()] = true
		}
	}
	for i, s := range steps {
		if s.change.HasDropTable() {
			steps[i].table = s.change.GetDropTable()
		}
	}
	steps = slices.DeleteFunc(steps, func(s step) bool { return !s.change.HasDropTable() && (s.alter == nil || made[s.table]) })
	if steps, err = renamed(ctx, db, comparer, schema, steps); err != nil {
		return nil, err
	}
	if !asListed {
		inOrder(steps, whole)
	}
	var tables []string
	byTable := map[string][]step{}
	for _, s := range steps {
		if s.alter != nil {
			if err := Refused(db, []*dbselectv1.TableChange{s.alter}); err != nil {
				return nil, err
			}
		}
		if byTable[s.table] == nil {
			tables = append(tables, s.table)
		}
		byTable[s.table] = append(byTable[s.table], s)
	}
	_, together := db.(TransactionalDDL)
	var out []*dbselectv1.TableImpact
	for _, name := range tables {
		alters := make([]*dbselectv1.TableChange, len(byTable[name]))
		for i, s := range byTable[name] {
			alters[i] = s.alter
		}
		impact, err := assessor.Assess(ctx, schema, name, alters)
		if err != nil {
			return nil, err
		}
		judged := impact.GetChanges()
		for i, c := range judged {
			c.SetChange(ChangeWords(alters[i]))
			c.SetChangeIndex(uint32(byTable[name][i].index))
		}
		if err := statementsOf(ctx, comparer, schema, name, alters, judged, whole); err != nil {
			return nil, err
		}
		if together {
			kept := ""
			if keeper, ok := db.(LockKeeper); ok {
				kept = keeper.KeepsLock()
			}
			hold(judged, kept)
		}
		size := cmp.Or(impact.GetSizeBytes(), impact.GetFileSizeBytes())
		impact.SetSmall(size <= smallTable && (size > 0 || impact.HasSizeBytes()) ||
			!impact.HasSizeBytes() && !impact.HasFileSizeBytes() && impact.HasEstimatedRows() && impact.GetEstimatedRows() <= smallRows)
		out = append(out, impact)
	}
	return out, nil
}

// statementsOf gives each change's impact the statements that make it. A Whole engine plans them together, so its worst
// impact has them all, but for the table's drop.
func statementsOf(ctx context.Context, comparer SchemaComparer, schema, name string, alters []*dbselectv1.TableChange, impacts []*dbselectv1.ChangeImpact, whole bool) error {
	if whole {
		var together []*dbselectv1.TableChange
		var theirs []*dbselectv1.ChangeImpact
		for i, c := range alters {
			if c == nil {
				stmts, err := comparer.PlanDrop(schema, name)
				if err != nil {
					return err
				}
				impacts[i].SetStatements(Displays(stmts))
				continue
			}
			together, theirs = append(together, c), append(theirs, impacts[i])
		}
		if len(together) == 0 {
			return nil
		}
		stmts, err := comparer.PlanAlter(ctx, schema, name, together)
		if err == nil {
			Worst(theirs...).SetStatements(Displays(stmts))
		}
		return err
	}
	for i, c := range alters {
		var stmts []Statement
		var err error
		if c == nil {
			stmts, err = comparer.PlanDrop(schema, name)
		} else {
			stmts, err = comparer.PlanAlter(ctx, schema, name, []*dbselectv1.TableChange{c})
		}
		if err != nil {
			return err
		}
		impacts[i].SetStatements(Displays(stmts))
	}
	return nil
}

// hold raises what each change of one transaction blocks to the most a change before it does. kept is a LockKeeper's.
func hold(changes []*dbselectv1.ChangeImpact, kept string) {
	var by, lock string
	var held dbselectv1.Blocking
	for _, c := range changes {
		if c.GetBlocking() == dbselectv1.Blocking_BLOCKING_UNSPECIFIED {
			continue
		}
		if held > c.GetBlocking() {
			c.SetBlocking(held)
			c.SetReason(strings.TrimSpace(c.GetReason() + " The lock is an earlier change's, “" + by + "”, held until the last change is done."))
			c.SetLock(lock)
			continue
		}
		by, lock, held = c.GetChange(), c.GetLock(), c.GetBlocking()
		if kept != "" {
			lock, held = kept, dbselectv1.Blocking_BLOCKING_READS_AND_WRITES
		}
	}
}

// ChangeWords is a change in a few words. A nil one is the table's drop.
func ChangeWords(c *dbselectv1.TableChange) string {
	if c == nil {
		return "drop the table"
	}
	list := func(columns []string) string { return strings.Join(columns, ", ") }
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		return "add column " + c.GetAddColumn().GetName()
	case dbselectv1.TableChange_DropColumn_case:
		return "drop column " + c.GetDropColumn()
	case dbselectv1.TableChange_RenameColumn_case:
		return "rename column " + c.GetRenameColumn().GetName()
	case dbselectv1.TableChange_AlterColumn_case:
		a := c.GetAlterColumn()
		var parts []string
		if a.HasDataType() {
			parts = append(parts, "type")
		}
		if a.HasNullable() {
			parts = append(parts, map[bool]string{true: "NULL", false: "NOT NULL"}[a.GetNullable()])
		}
		if a.HasDefaultValue() {
			parts = append(parts, "default")
		}
		if a.HasInvisible() {
			parts = append(parts, "visibility")
		}
		return "change column " + a.GetName() + "'s " + strings.Join(parts, " and ")
	case dbselectv1.TableChange_AddConstraint_case:
		s := c.GetAddConstraint()
		switch s.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
			return "add primary key on " + list(s.GetColumns())
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
			return "add unique key on " + list(s.GetColumns())
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
			return "add foreign key to " + s.GetReferencedTable()
		}
		return strings.TrimSpace("add check " + s.GetName())
	case dbselectv1.TableChange_DropConstraint_case:
		return "drop constraint " + c.GetDropConstraint().GetName()
	case dbselectv1.TableChange_AddIndex_case:
		if c.GetAddIndex().GetUnique() {
			return "add unique index on " + list(c.GetAddIndex().GetColumns())
		}
		return "add index on " + list(c.GetAddIndex().GetColumns())
	case dbselectv1.TableChange_DropIndex_case:
		return "drop index " + c.GetDropIndex()
	case dbselectv1.TableChange_RenameIndex_case:
		return "rename index " + c.GetRenameIndex().GetName()
	case dbselectv1.TableChange_RenameConstraint_case:
		return "rename constraint " + c.GetRenameConstraint().GetName()
	case dbselectv1.TableChange_RenameTable_case:
		return "rename the table"
	case dbselectv1.TableChange_SetComment_case:
		return "set the comment"
	case dbselectv1.TableChange_SetColumnComment_case:
		return "set column " + c.GetSetColumnComment().GetName() + "'s comment"
	case dbselectv1.TableChange_SetViewQuery_case:
		return "change the query"
	case dbselectv1.TableChange_AddTrigger_case:
		return "add a trigger"
	case dbselectv1.TableChange_ReplaceTrigger_case:
		return "replace trigger " + c.GetReplaceTrigger().GetName()
	case dbselectv1.TableChange_DropTrigger_case:
		return "drop trigger " + c.GetDropTrigger()
	case dbselectv1.TableChange_SetTriggerEnabled_case:
		return "turn trigger " + c.GetSetTriggerEnabled().GetName() + " on or off"
	}
	return "change the table"
}

// constant is one literal and nothing more: a number, a string with no backslash, TRUE, FALSE, or NULL.
var constant = regexp.MustCompile(`(?i)^\s*(?:[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?|N?'(?:[^'\\]|'')*'|true|false|null)\s*$`)

// Constant reports a default every engine takes as a constant. Any other expression is not one for certain.
func Constant(expression string) bool { return constant.MatchString(expression) }

// AddedIndexName is the index's name as Alterer makes it.
func AddedIndexName(table string, index *dbselectv1.IndexSpec) string {
	return cmp.Or(index.GetName(), table+"_"+strings.Join(index.GetColumns(), "_")+"_idx")
}
