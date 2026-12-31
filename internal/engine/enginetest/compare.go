package enginetest

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Comparing is a database for the schema compare suite: two schemas made from one fixture, each then given what
// the other lacks. Each statement is run on its side's database, a schema's name in it written {schema}.
//
// Both sides have cmp_parent (id, code) and cmp_t (id, parent_id, qty, note, kind), its foreign key cmp_t_parent_fk
// to cmp_parent, its check cmp_t_qty_check, and its trigger cmp_trg, and the view cmp_v of cmp_t's id and note.
// The source's cmp_t has a column added, qty of a wider type, a default for note, kind not taking NULL, the foreign
// key cascading, another check under the name, its note index named cmp_t_note_index, cmp_t_qty_idx on qty,
// cmp_t_expr_idx the editor cannot make, and another trigger; it has cmp_new (id an identity, label, parent_id,
// unique, checked, and referencing cmp_parent, and cmp_new_parent_idx) and its view cmp_new_v, and cmp_v of other
// rows. The target's cmp_t has gone and cmp_t_gone_idx on it, its note index named cmp_t_note_idx; it has cmp_old and
// its view cmp_old_v. Where the engine has them, the source's cmp_t has a comment and a comment on note, and of the
// sequences both have cmp_seq, the source's of another increment, the source cmp_new_seq, and the target
// cmp_old_seq.
type Comparing struct {
	// Source and Target hold the two schemas: one database for both on a server, two files on SQLite.
	Source, Target             engine.DB
	SourceSchema, TargetSchema string
	// Drop drops a schema where it is, each statement run and let refuse; Setup makes what both sides have alike.
	Drop, Setup []string
	// SourceOnly and TargetOnly are what each side has that the other lacks.
	SourceOnly, TargetOnly []string
	// Fold names an object as its unquoted name makes it: Oracle's upper case. Nil keeps the name as written.
	Fold func(string) string
	// DBML is what the source has that DBML cannot hold, a kind each: "views: cmp_new_v, cmp_v".
	DBML []string
	// Types make cmp_types, a table of the engine's own types, names, defaults, and keys, which the source's file
	// holds and makes in the target. Made is what else the file makes there, each a difference's id.
	Types, Made []string
	// Comments and Sequences are a fixture's comments and sequences, where the engine has them.
	Comments, Sequences bool
}

// want are the differences the fixture makes, each its id and its action, "by hand" after one the app does not
// apply.
func (c Comparing) want() []string {
	fold := c.Fold
	if fold == nil {
		fold = func(s string) string { return s }
	}
	table := "table:" + fold("cmp_t") + "/"
	want := []string{
		"table:" + fold("cmp_new") + " add",
		"table:" + fold("cmp_old") + " drop",
		table + "column:" + fold("added") + " add",
		table + "column:" + fold("qty") + " change",
		table + "column:" + fold("note") + " change",
		table + "column:" + fold("kind") + " change",
		table + "column:" + fold("gone") + " drop",
		table + "foreign-key:" + fold("cmp_t_parent_fk") + " change",
		table + "check:" + fold("cmp_t_qty_check") + " change",
		table + "index:" + fold("cmp_t_note_idx") + ">" + fold("cmp_t_note_index") + " rename",
		table + "index:" + fold("cmp_t_qty_idx") + " add",
		table + "index:" + fold("cmp_t_gone_idx") + " drop",
		table + "index:" + fold("cmp_t_expr_idx") + " add by hand",
		table + "trigger:" + fold("cmp_trg") + " change",
		"view:" + fold("cmp_v") + "/query change",
		"view:" + fold("cmp_new_v") + " add",
		"view:" + fold("cmp_old_v") + " drop",
	}
	if c.Comments {
		want = append(want, table+"comment add", table+"comment:"+fold("note")+" add")
	}
	if c.Sequences {
		want = append(want,
			"sequence:"+fold("cmp_seq")+" change",
			"sequence:"+fold("cmp_new_seq")+" add",
			"sequence:"+fold("cmp_old_seq")+" drop",
		)
	}
	return want
}

// schemaIn is statements with the schema's name for {schema}.
func schemaIn(statements []string, schema string) []string {
	out := make([]string, len(statements))
	for i, s := range statements {
		out[i] = strings.ReplaceAll(s, "{schema}", schema)
	}
	return out
}

// shownDifferences are differences by id and action, "by hand" after one the app does not apply.
func shownDifferences(ds []*dbselectv1.SchemaDifference) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.GetId() + " " + strings.ToLower(strings.TrimPrefix(d.GetAction().String(), "DIFFERENCE_ACTION_"))
		if !d.HasChange() {
			out[i] += " by hand"
		}
	}
	return out
}

func differing(ds []*dbselectv1.SchemaDifference) string {
	var lines []string
	for _, d := range ds {
		lines = append(lines, d.GetId()+": "+d.GetReason()+": "+d.GetSourceText()+" | "+d.GetTargetText())
	}
	return strings.Join(lines, "\n")
}

// CompareSuite compares the two schemas, expecting exactly the fixture's differences, plans and applies every difference the app
// applies to the target, in one ApplyDDL, and compares again, expecting only those it does not.
func CompareSuite(t *testing.T, c Comparing) {
	ctx := t.Context()
	drop := func() {
		Try(t, c.Source, schemaIn(c.Drop, c.SourceSchema)...)
		Try(t, c.Target, schemaIn(c.Drop, c.TargetSchema)...)
	}
	drop()
	t.Cleanup(drop)
	Exec(t, c.Source, schemaIn(append(slices.Clone(c.Setup), c.SourceOnly...), c.SourceSchema)...)
	Exec(t, c.Target, schemaIn(append(slices.Clone(c.Setup), c.TargetOnly...), c.TargetSchema)...)
	// The source has every kind of object, so its document is checked here too.
	t.Run("document", func(t *testing.T) { Document(t, c.Source, c.SourceSchema) })
	comparer, ok := c.Target.(engine.SchemaComparer)
	if !ok {
		t.Fatal("the engine compares no schemas")
	}
	t.Run("dbml", func(t *testing.T) { DBMLRoundTrip(t, c.Source.(dbmlDB), c.SourceSchema, c.DBML) })
	compare := func(t *testing.T) []*dbselectv1.SchemaDifference {
		t.Helper()
		_, source, err := engine.ReadCompared(ctx, c.Source, c.SourceSchema)
		if err != nil {
			t.Fatal(err)
		}
		_, target, err := engine.ReadCompared(ctx, c.Target, c.TargetSchema)
		if err != nil {
			t.Fatal(err)
		}
		return engine.Compare(source, target, comparer.Comparison())
	}

	first := compare(t)
	t.Run("snapshot", func(t *testing.T) { Snapshots(t, c, first) })
	if got, want := slices.Sorted(slices.Values(shownDifferences(first))), slices.Sorted(slices.Values(c.want())); !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q\n%s", got, want, differing(first))
	}
	var changes []*dbselectv1.SchemaChange
	var byHand []string
	for _, d := range first {
		if d.HasChange() {
			changes = append(changes, d.GetChange())
		} else {
			byHand = append(byHand, d.GetId())
		}
	}
	stmts, err := engine.PlanSchema(ctx, c.Target, c.TargetSchema, changes)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := comparer.ApplyDDL(ctx, stmts); err != nil {
		t.Fatalf("%d of these applied:\n%s\n%v", applied, strings.Join(engine.Displays(stmts), "\n"), err)
	}
	second := compare(t)
	var left []string
	for _, d := range second {
		left = append(left, d.GetId())
	}
	if !slices.Equal(left, byHand) {
		t.Fatalf("after these:\n%s\nleft %q, want %q\n%s", strings.Join(engine.Displays(stmts), "\n"), left, byHand, differing(second))
	}
	// The source's file makes again the table it has with a key, a reference, a check, and an index, and another of
	// the engine's own types.
	t.Run("table made from dbml", func(t *testing.T) {
		fold := c.Fold
		if fold == nil {
			fold = func(s string) string { return s }
		}
		stmts, err := engine.PlanSchema(ctx, c.Target, c.TargetSchema, []*dbselectv1.SchemaChange{
			dbselectv1.SchemaChange_builder{DropView: new(fold("cmp_new_v"))}.Build(),
			dbselectv1.SchemaChange_builder{DropTable: new(fold("cmp_new"))}.Build(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := comparer.ApplyDDL(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		Exec(t, c.Source, schemaIn(c.Types, c.SourceSchema)...)
		text := DBMLRoundTrip(t, c.Source.(dbmlDB), c.SourceSchema, c.DBML)
		got := ApplyDBML(t, c.Target.(dbmlDB), c.TargetSchema, text)
		want := append([]string{"table:" + fold("cmp_new"), "table:" + fold("cmp_types")}, c.Made...)
		if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}
