package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// ErrDifferenceGone is a chosen difference that the two sides, as they are now, do not have.
var ErrDifferenceGone = errors.New("the two schemas no longer differ as they did when this was chosen")

// MigrationWords is what writing an engine's changes as a file must know beyond how each is planned.
type MigrationWords struct {
	// Before and After stand around a file's statements: a transaction's, where the engine's DDL has one.
	Before, After []string
	// Frame is those of one file, and its statements between them, where they depend on what it runs.
	Frame func(stmts []Statement) (before []string, within []Statement, after []string)
	// Opens is what one file's statements need said to the database first, after Before, and a sentence each of why.
	Opens func(plan *Blueprint, changes []*dbselectv1.SchemaChange) (lines, why []string)
	// Statement is a statement as a file has it, with what ends it. Nil ends it in a semicolon.
	Statement func(sql string) string
	// Runs says how a file of the engine's runs, a sentence each.
	Runs []string
	// ViewsHold is an engine that refuses a column's new type while a view reads the column, and a view's new query
	// that takes a column away: a file drops those views and makes them again.
	ViewsHold bool
	// Last is a column made again, which the engine can only put after the others.
	Last bool
	// Owns gives a sequence made again to its column. Nil is an engine whose sequences have none.
	Owns func(schema, sequence, table, column string) string
	// Names is a name for a key or a check that the database would make one up for, which no other file could then
	// drop. Nil is an engine whose made-up names are the same each time.
	Names func(table string, c *dbselectv1.ConstraintSpec) string
	// NotKept are the properties the changes set back without a snapshot saying what they were, a sentence each.
	NotKept func(plan *Blueprint, changes []*dbselectv1.SchemaChange) []string
	// Refuses is what the engine may refuse of the changes beyond what any would, a sentence each.
	Refuses func(plan *Blueprint, changes []*dbselectv1.SchemaChange) []string
	// NotCompared are the properties of a schema's objects that a compare does not look at.
	NotCompared []string
	// Fills reports a type whose empty value the engine gives the rows of a table in a new column that takes no NULL and
	// has no default. Nil refuses every such column.
	Fills func(dataType string) bool
}

func (w MigrationWords) fills(dataType string) bool { return w.Fills != nil && w.Fills(dataType) }

// GivenName is a name for a key or a check: its kind, its table, and its columns, or a sum of what a check holds. It is
// the same each time, and no longer than any engine takes.
func GivenName(table string, c *dbselectv1.ConstraintSpec) string {
	kinds := map[dbselectv1.ConstraintKind]string{
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "PK", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE: "UQ",
		dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY: "FK", dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK: "CK",
	}
	sum := func(text string) string {
		h := fnv.New32a()
		_, _ = h.Write([]byte(text))
		return fmt.Sprintf("%08X", h.Sum32())
	}
	name := kinds[c.GetKind()] + "_" + table
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		name += "_" + sum(collapse(c.GetCheck()))
	default:
		name += "_" + strings.Join(c.GetColumns(), "_")
	}
	if len(name) <= 128 {
		return name
	}
	short := name[:110]
	for !utf8.ValidString(short) {
		short = short[:len(short)-1]
	}
	return short + "_" + sum(name)
}

// Rehearser is an offline database that runs what it plans.
type Rehearser interface {
	// Rehearse runs the statements and reads what they made.
	Rehearse(ctx context.Context, stmts []Statement) (*SchemaSnapshot, error)
}

// MigrationSide is a side of a migration: a schema's snapshot, and what a file calls it.
type MigrationSide struct {
	Snapshot *snapshot.File
	Name     string
}

// Migration is the file that makes the target's structure the source's, and the one that takes it back.
type Migration struct{ Up, Down MigrationFile }

type MigrationFile struct {
	Statements []Statement
	Gaps       []Gap
	words      MigrationWords
	syntax     sqlsplit.Syntax
	// opens and why are what its words say by Opens.
	opens, why []string
}

// Gap is what a file cannot do, or leaves to be done.
type Gap struct {
	Kind dbselectv1.MigrationGapKind
	// Text is a sentence, and Source and Target what each side has of a difference.
	Text           string
	Source, Target string
	// Difference is the id of the one it is.
	Difference string
}

const (
	gapLost        = dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_LOST
	gapNotRestored = dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_NOT_RESTORED
	gapByHand      = dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_BY_HAND
	gapNotChosen   = dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_NOT_CHOSEN
	gapNotKept     = dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_NOT_KEPT
	gapRefused     = dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_REFUSED
)

// PlanMigration plans the chosen of the differences between two snapshots, by id, as a file each way. No database is
// read, so both run on any that has the target's structure. The down is planned from what the up leaves, not from the
// source: what was not chosen, or is made by hand, is in neither.
func PlanMigration(ctx context.Context, driver OfflineDriver, source, target *snapshot.File, chosen []string) (*Migration, error) {
	e, ok := ByName(target.Engine)
	if !ok || source.Engine != target.Engine {
		return nil, unsupported("a migration between " + source.Engine + " and " + target.Engine)
	}
	offline := func(plan *Blueprint) (Migrator, error) {
		db, err := driver.Offline(ctx, e, target.ServerVersion, plan)
		if err != nil {
			return nil, fmt.Errorf("failed to plan without a database: %w", err)
		}
		return db, nil
	}
	db, err := offline(&Blueprint{Now: &SchemaSnapshot{Schema: target.Schema}, Becomes: &SchemaSnapshot{Schema: target.Schema}})
	if err != nil {
		return nil, err
	}
	comparison, words, held, writes := db.Comparison(), db.SnapshotWords(), WordsOf(db), db.MigrationWords()
	db.Close()

	compared := CompareSnapshots(source, target, comparison, words, held)
	unseen := map[string]bool{}
	for _, id := range chosen {
		unseen[id] = true
	}
	var made, byHand, others []*dbselectv1.SchemaDifference
	for _, d := range compared.Differences {
		switch {
		case !d.HasChange():
			byHand = append(byHand, d)
		case unseen[d.GetId()]:
			made = append(made, d)
		default:
			others = append(others, d)
		}
		if d.HasChange() {
			delete(unseen, d.GetId())
		}
	}
	if len(unseen) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrDifferenceGone, slices.Sorted(keysOf(unseen))[0])
	}
	if len(made) == 0 {
		return nil, errors.New("a migration needs a difference to write")
	}

	up := &Blueprint{Now: compared.Target, From: compared.Source}
	upChanges := changesOf(made, writes)
	up.Becomes = becomes(comparison, compared.Source, compared.Target, upChanges)
	m := &Migration{Up: MigrationFile{words: writes, syntax: words.Syntax}, Down: MigrationFile{words: writes, syntax: words.Syntax}}
	after, err := m.Up.plan(ctx, offline, up, upChanges)
	if err != nil {
		return nil, fmt.Errorf("the up: %w", err)
	}
	has := func(ds []*dbselectv1.SchemaDifference, id string) bool {
		return slices.ContainsFunc(ds, func(d *dbselectv1.SchemaDifference) bool { return d.GetId() == id })
	}
	// leaves are the differences a file leaves to be made by hand. Where it was run on a database in memory, they are
	// what is left there: a key made may have made a column's identity with it.
	leaves := func(want, got *SchemaSnapshot, hand, others []*dbselectv1.SchemaDifference) []*dbselectv1.SchemaDifference {
		if _, rehearsed := db.(Rehearser); !rehearsed {
			return hand
		}
		left := compareHeld(want, got, comparison, words, held)
		hand = slices.DeleteFunc(slices.Clone(hand), func(d *dbselectv1.SchemaDifference) bool { return !has(left, d.GetId()) })
		for _, d := range left {
			if !has(hand, d.GetId()) && !has(others, d.GetId()) {
				hand = append(hand, d)
			}
		}
		return hand
	}

	down := &Blueprint{Now: after, Becomes: compared.Target, From: compared.Target}
	back := compareHeld(compared.Target, after, comparison, words, held)
	var restored, lost []*dbselectv1.SchemaDifference
	for _, d := range back {
		if d.HasChange() {
			restored = append(restored, d)
		} else {
			lost = append(lost, d)
		}
	}
	downChanges := changesOf(restored, writes)
	if len(lost) > 0 {
		// What is made again by hand is not there for a plan that names it.
		down.Becomes = becomes(comparison, compared.Target, after, downChanges)
	}
	if len(downChanges) > 0 {
		made, err := m.Down.plan(ctx, offline, down, downChanges)
		if err != nil {
			return nil, fmt.Errorf("the down: %w", err)
		}
		lost = leaves(compared.Target, made, lost, nil)
	}

	left := leaves(compared.Source, after, byHand, others)
	byHand = slices.DeleteFunc(byHand, func(d *dbselectv1.SchemaDifference) bool { return !has(left, d.GetId()) })
	m.Up.Gaps = slices.Concat(losses(up, upChanges), m.Up.Gaps, handGaps(left, others))
	unrestored := handGaps(lost, nil)
	for i := range unrestored {
		// The down is compared the other way round.
		unrestored[i].Source, unrestored[i].Target = unrestored[i].Target, unrestored[i].Source
	}
	m.Down.Gaps = slices.Concat(notRestored(up, upChanges, writes), losses(down, downChanges), m.Down.Gaps, unrestored, handGaps(byHand, others))
	return m, nil
}

func keysOf[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// changesOf are the differences' changes, each key and check named.
func changesOf(ds []*dbselectv1.SchemaDifference, words MigrationWords) []*dbselectv1.SchemaChange {
	out := make([]*dbselectv1.SchemaChange, len(ds))
	for i, d := range ds {
		out[i] = proto.CloneOf(d.GetChange())
		if words.Names == nil {
			continue
		}
		table, changes := out[i].GetAlterTable().GetName(), out[i].GetAlterTable().GetChanges()
		if out[i].HasCreateTable() {
			table, changes = out[i].GetCreateTable().GetName(), out[i].GetCreateTable().GetThen()
		}
		for _, c := range changes {
			if spec := c.GetAddConstraint(); spec != nil && spec.GetName() == "" {
				spec.SetName(words.Names(table, spec))
			}
		}
	}
	return out
}

// plan plans a file's statements, and is the schema they leave.
func (f *MigrationFile) plan(ctx context.Context, offline func(*Blueprint) (Migrator, error), plan *Blueprint, changes []*dbselectv1.SchemaChange) (*SchemaSnapshot, error) {
	db, err := offline(plan)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	planned := changes
	if f.words.ViewsHold {
		var gaps []Gap
		planned, gaps = standAside(plan, changes)
		f.Gaps = append(f.Gaps, gaps...)
	}
	stmts, err := PlanSchema(ctx, db, plan.Now.Schema, planned)
	if err != nil {
		return nil, err
	}
	if f.words.Owns != nil {
		for _, st := range ownedAgain(plan, changes, f.words) {
			if !slices.ContainsFunc(stmts, func(made Statement) bool { return made.SQL == st.SQL }) {
				stmts = append(stmts, st)
			}
		}
	}
	if err := runsAlone(stmts, f.syntax); err != nil {
		return nil, err
	}
	f.Statements = stmts
	if f.words.Opens != nil {
		f.opens, f.why = f.words.Opens(plan, changes)
	}
	for _, st := range stmts {
		for _, text := range st.Loses {
			f.Gaps = append(f.Gaps, Gap{Kind: gapNotKept, Text: text})
		}
	}
	if f.words.NotKept != nil {
		for _, text := range f.words.NotKept(plan, changes) {
			f.Gaps = append(f.Gaps, Gap{Kind: gapNotKept, Text: text})
		}
	}
	f.Gaps = append(f.Gaps, refusals(changes, f.words)...)
	if f.words.Refuses != nil {
		for _, text := range f.words.Refuses(plan, changes) {
			f.Gaps = append(f.Gaps, Gap{Kind: gapRefused, Text: text})
		}
	}
	if rehearser, ok := db.(Rehearser); ok {
		return rehearser.Rehearse(ctx, stmts)
	}
	return plan.Becomes, nil
}

// ownedAgain are the statements that give each sequence the changes make to the column that owned it.
func ownedAgain(plan *Blueprint, changes []*dbselectv1.SchemaChange, words MigrationWords) []Statement {
	var out []Statement
	for _, c := range changes {
		name := c.GetCreateSequence().GetName()
		s, ok := firstOf(plan.Becomes.Sequences, named[*dbselectv1.SequenceDetails](name))
		if !c.HasCreateSequence() || !ok || s.GetOwnedBy() == "" {
			continue
		}
		for _, r := range plan.Becomes.Relations {
			for _, column := range r.GetColumns() {
				if plan.Becomes.Schema+"."+r.GetName()+"."+column.GetName() == s.GetOwnedBy() {
					out = append(out, DDL(words.Owns(plan.Becomes.Schema, name, r.GetName(), column.GetName())))
				}
			}
		}
	}
	return out
}

// standAside is changes with each view in their way dropped before them and made again after: one that reads a
// column of a new type, one whose new query is not the old with columns after it, and each view over those.
func standAside(plan *Blueprint, changes []*dbselectv1.SchemaChange) ([]*dbselectv1.SchemaChange, []Gap) {
	view, materialized := dbselectv1.RelationKind_RELATION_KIND_VIEW, dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW
	aside, dropped := map[string]bool{}, map[string]bool{}
	type column struct{ table, name string }
	var retyped []column
	for _, c := range changes {
		if c.HasDropView() {
			dropped[c.GetDropView()] = true
		}
		table := c.GetAlterTable().GetName()
		for _, change := range c.GetAlterTable().GetChanges() {
			switch {
			case change.HasSetViewQuery() && !extends(plan.Relation(table), plan.Becoming(table)):
				aside[table] = true
			case retypesColumn(change):
				for _, name := range withHeirs(plan.Now, table) {
					retyped = append(retyped, column{name, change.GetAlterColumn().GetName()})
				}
			}
		}
	}
	var gaps []Gap
	reads := map[string]wordSet{}
	for _, r := range plan.Now.Relations {
		if !isTable(r) && !dropped[r.GetName()] {
			reads[r.GetName()] = wordsIn(cmp.Or(r.GetViewQuery(), r.GetDefinition()))
		}
	}
	for grown := true; grown; {
		grown = false
		for name, words := range reads {
			over := slices.ContainsFunc(retyped, func(c column) bool { return words.has(c.table) && words.has(c.name) })
			for other := range aside {
				over = over || other != name && words.has(other)
			}
			if over && !aside[name] {
				aside[name], grown = true, true
			}
		}
	}
	if len(aside) == 0 {
		return changes, nil
	}
	var drops, makes []difference
	var out, after []*dbselectv1.SchemaChange
	for _, c := range changes {
		table := c.GetAlterTable()
		switch {
		case c.HasDropView():
			drops = append(drops, difference{object: c.GetDropView(), query: plan.Relation(c.GetDropView()).GetViewQuery(), change: c})
		case c.HasCreateView():
			makes = append(makes, difference{object: c.GetCreateView().GetName(), query: c.GetCreateView().GetQuery(), change: c})
		case table != nil && table.GetChanges()[0].HasSetViewQuery():
			if !aside[table.GetName()] {
				makes = append(makes, difference{object: table.GetName(), query: table.GetChanges()[0].GetSetViewQuery(), change: c})
			}
		case table != nil && aside[table.GetName()]:
			// The view is made again as the changes leave it.
		default:
			out = append(out, c)
		}
	}
	for _, name := range slices.Sorted(keysOf(aside)) {
		was, r := plan.Relation(name), plan.Becoming(name)
		if was.GetKind() == materialized || was.GetViewQuery() == "" {
			gaps = append(gaps, Gap{Kind: gapNotKept, Text: "The " + kindName(was) + " " + name + " reads what this file changes, which is refused while it is there: drop it before, and make it again after."})
			continue
		}
		if was.GetKind() != view || r == nil {
			continue
		}
		drops = append(drops, difference{object: name, query: was.GetViewQuery(), change: dbselectv1.SchemaChange_builder{DropView: new(name)}.Build()})
		makes = append(makes, difference{object: name, query: r.GetViewQuery(), change: dbselectv1.SchemaChange_builder{
			CreateView: dbselectv1.NewView_builder{Name: new(name), Query: new(r.GetViewQuery()), Columns: r.GetViewColumns(), Options: new(r.GetOptions())}.Build(),
		}.Build()})
		var then []*dbselectv1.TableChange
		if r.GetComment() != "" {
			then = append(then, dbselectv1.TableChange_builder{SetComment: new(r.GetComment())}.Build())
		}
		for _, c := range r.GetColumns() {
			if c.GetComment() != "" {
				then = append(then, columnComment(c.GetName(), c.GetComment()))
			}
			if c.GetDefaultValue() != "" {
				then = append(then, viewDefault(c.GetName(), c.GetDefaultValue()))
			}
		}
		k := comparer{from: plan.Now.Schema, to: plan.Now.Schema}
		for _, t := range r.GetTriggers() {
			then = append(then, k.addTrigger(t)...)
		}
		if len(then) > 0 {
			after = append(after, alterTable(name, then...))
		}
		gaps = append(gaps, Gap{Kind: gapNotKept, Text: "The view " + name + " is in the way of a change, so it is dropped and made again: who may read it, and who owns it, are set back to a new view's."})
	}
	dependent(drops, true)
	dependent(makes, false)
	for _, d := range slices.Concat(drops, makes) {
		out = append(out, d.change)
	}
	return append(out, after...), gaps
}

// extends reports a view whose columns are another's, with more after them at most.
func extends(was, becomes *dbselectv1.RelationDetails) bool {
	if len(becomes.GetColumns()) < len(was.GetColumns()) {
		return false
	}
	for i, c := range was.GetColumns() {
		if to := becomes.GetColumns()[i]; to.GetName() != c.GetName() || collapse(to.GetDataType()) != collapse(c.GetDataType()) {
			return false
		}
	}
	return true
}

// each calls fn with every change of a table that is there, and with every other change and none.
func each(changes []*dbselectv1.SchemaChange, fn func(c *dbselectv1.SchemaChange, table string, change *dbselectv1.TableChange)) {
	for _, c := range changes {
		if !c.HasAlterTable() {
			fn(c, "", nil)
			continue
		}
		for _, change := range c.GetAlterTable().GetChanges() {
			fn(c, c.GetAlterTable().GetName(), change)
		}
	}
}

// losses are the rows, the values, and the numbers that changes remove.
func losses(plan *Blueprint, changes []*dbselectv1.SchemaChange) []Gap {
	var out []Gap
	add := func(text string, args ...any) {
		out = append(out, Gap{Kind: gapLost, Text: fmt.Sprintf(text, args...)})
	}
	each(changes, func(c *dbselectv1.SchemaChange, table string, change *dbselectv1.TableChange) {
		switch {
		case c.HasDropTable():
			add("The table %s is dropped, with every row in it.", c.GetDropTable())
		case c.HasDropSequence():
			add("The sequence %s is dropped, with the number it had reached.", c.GetDropSequence())
		case change.HasDropColumn():
			add("The column %s of %s is dropped, with every value in it.", change.GetDropColumn(), table)
		case retypesColumn(change):
			column := change.GetAlterColumn()
			was, _ := plan.Column(table, column.GetName())
			add("The column %s of %s goes from %s to %s: a value the new type cannot hold is refused, rounded, or cut.", column.GetName(), table, was.GetDataType(), column.GetDataType())
		}
	})
	return out
}

// notRestored is what the up's changes remove, as the down says it.
func notRestored(up *Blueprint, changes []*dbselectv1.SchemaChange, words MigrationWords) []Gap {
	var out []Gap
	add := func(text string, args ...any) {
		out = append(out, Gap{Kind: gapNotRestored, Text: fmt.Sprintf(text, args...)})
	}
	each(changes, func(c *dbselectv1.SchemaChange, table string, change *dbselectv1.TableChange) {
		switch {
		case c.HasDropTable():
			add("The rows of the table %s are not brought back: the table is made again empty.", c.GetDropTable())
		case c.HasDropSequence():
			s, _ := firstOf(up.Now.Sequences, named[*dbselectv1.SequenceDetails](c.GetDropSequence()))
			add("The number the sequence %s had reached is not brought back: it starts again at %s.", c.GetDropSequence(), cmp.Or(s.GetStartValue(), "its first"))
		case change.HasDropColumn():
			was, _ := up.Column(table, change.GetDropColumn())
			place := "is made again"
			if words.Last {
				place += ", after the table's other columns,"
			}
			has := "NULL"
			switch {
			case was.GetDefaultValue() != "":
				has = "its default, " + was.GetDefaultValue()
			case !was.GetNullable() && words.fills(was.GetDataType()):
				has = "its type's empty value"
			case !was.GetNullable():
				has = "a value you give it"
			}
			add("The values of the column %s of %s are not brought back: the column %s and every row has %s there.", change.GetDropColumn(), table, place, has)
		case retypesColumn(change):
			was, _ := up.Column(table, change.GetAlterColumn().GetName())
			add("The column %s of %s goes back to %s, and a value that the up rounded or cut stays as it is.", change.GetAlterColumn().GetName(), table, was.GetDataType())
		}
	})
	return out
}

// refusals are the changes that a table's rows may keep the database from making.
func refusals(changes []*dbselectv1.SchemaChange, words MigrationWords) []Gap {
	var out []Gap
	add := func(text string, args ...any) {
		out = append(out, Gap{Kind: gapRefused, Text: fmt.Sprintf(text, args...)})
	}
	keys := false
	each(changes, func(_ *dbselectv1.SchemaChange, table string, change *dbselectv1.TableChange) {
		column, alter := change.GetAddColumn(), change.GetAlterColumn()
		switch {
		case column != nil && !column.GetNullable() && strings.TrimSpace(column.GetDefaultValue()) == "" && !words.fills(column.GetDataType()):
			add("Adding the column %s to %s is refused while the table has a row: the column takes no NULL and has no default.", column.GetName(), table)
		case alter.HasNullable() && !alter.GetNullable():
			add("Making the column %s of %s NOT NULL is refused while a row has NULL there.", alter.GetName(), table)
		case change.HasAddConstraint():
			keys = true
		}
	})
	if keys {
		add("Adding a key, a foreign key, or a check to a table is refused while a row breaks it.")
	}
	return out
}

// handGaps are the differences no statement of a file makes.
func handGaps(byHand, others []*dbselectv1.SchemaDifference) []Gap {
	var out []Gap
	of := func(d *dbselectv1.SchemaDifference) string {
		text := objectWords[d.GetObjectKind()] + " " + d.GetObject()
		if d.GetPart() != "" {
			text = d.GetPart() + " of the " + text
		} else {
			text = "the " + text
		}
		return strings.ToUpper(text[:1]) + text[1:]
	}
	for _, d := range byHand {
		reason := cmp.Or(strings.TrimSuffix(d.GetReason(), "."), "the statements of this file do not make it as it is to be")
		out = append(out, Gap{Kind: gapByHand, Text: of(d) + ": " + reason + ".", Source: d.GetSourceText(), Target: d.GetTargetText(), Difference: d.GetId()})
	}
	for _, d := range others {
		out = append(out, Gap{Kind: gapNotChosen, Text: of(d) + ": " + actionWords[d.GetAction()] + ".", Source: d.GetSourceText(), Target: d.GetTargetText(), Difference: d.GetId()})
	}
	return out
}

var objectWords = map[dbselectv1.SchemaObjectKind]string{
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_TABLE:     "table",
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_VIEW:      "view",
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_SEQUENCE:  "sequence",
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_ENUM:      "enum type",
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_FUNCTION:  "function",
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_PROCEDURE: "procedure",
	dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_PACKAGE:   "package",
}

var actionWords = map[dbselectv1.DifferenceAction]string{
	dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD:    "the source has it and the target does not",
	dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP:   "the target has it and the source does not",
	dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE: "it differs",
	dbselectv1.DifferenceAction_DIFFERENCE_ACTION_RENAME: "its name differs",
}

// MigrationTitle is what a migration's files say of themselves.
type MigrationTitle struct {
	Source, Target MigrationSide
	// Engine is its name in a sentence, and Version the app's.
	Engine, Version string
	Written         time.Time
	// UpName and DownName are the files' names, empty where none is given.
	UpName, DownName string
}
