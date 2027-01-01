package enginetest

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Clauses is two schemas alike but for what their tables, columns, keys, indexes, and views have that not every engine
// has: a collation, a key that is deferrable, a view that names its columns.
type Clauses struct {
	Source, Target []string
	// Made are the differences the app makes, and Hand those it names and leaves to hand. Later are those it names too, and
	// makes once the rest is made.
	Made, Hand, Later []string
}

// ClausesSuite makes the target of a compare the source, and expects to be left with the differences made by hand: none
// is left out without a word.
func ClausesSuite(t *testing.T, c Comparing, clauses Clauses) {
	t.Helper()
	ctx := t.Context()
	drop := func() {
		Try(t, c.Source, schemaIn(c.Drop, c.SourceSchema)...)
		Try(t, c.Target, schemaIn(c.Drop, c.TargetSchema)...)
	}
	drop()
	t.Cleanup(drop)
	ExecCommitted(t, c.Source, schemaIn(append(slices.Clone(c.Setup), clauses.Source...), c.SourceSchema)...)
	ExecCommitted(t, c.Target, schemaIn(append(slices.Clone(c.Setup), clauses.Target...), c.TargetSchema)...)
	comparer := c.Target.(engine.SchemaComparer)
	compare := func() []*dbselectv1.SchemaDifference {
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
	var changes []*dbselectv1.SchemaChange
	var made, handed []string
	for _, d := range compare() {
		if d.HasChange() {
			changes, made = append(changes, d.GetChange()), append(made, d.GetId())
			continue
		}
		handed = append(handed, d.GetId())
	}
	for _, id := range clauses.Later {
		if !slices.Contains(handed, id) {
			t.Errorf("%s is not named at first", id)
		}
	}
	if slices.Sort(made); !slices.Equal(made, slices.Sorted(slices.Values(clauses.Made))) {
		t.Errorf("makes %q, want %q", made, clauses.Made)
	}
	stmts, err := engine.PlanSchema(ctx, c.Target, c.TargetSchema, changes)
	if err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(engine.Displays(stmts), "\n")
	if applied, err := engine.ApplySchema(ctx, c.Target, comparer, stmts); err != nil {
		t.Fatalf("%d of these applied:\n%s\n%v", applied, plan, err)
	}
	left := compare()
	var ids []string
	for _, d := range left {
		ids = append(ids, d.GetId())
		if d.HasChange() != slices.Contains(clauses.Later, d.GetId()) {
			t.Errorf("%s is left, and to change: %t", d.GetId(), d.HasChange())
		}
	}
	want := slices.Concat(clauses.Hand, clauses.Later)
	slices.Sort(want)
	if slices.Sort(ids); !slices.Equal(ids, want) {
		t.Errorf("after these:\n%s\nleft %q, want %q\n%s", plan, ids, want, differing(left))
	}
}
