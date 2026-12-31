package enginetest

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// ComparingRoutines is two schemas of one database for the compare of routines, each statement's schema written
// {schema}.
type ComparingRoutines struct {
	DB                         engine.DB
	SourceSchema, TargetSchema string
	// Drop drops a schema where it is, each statement run and let refuse; Setup makes what both have alike.
	Drop, Setup, SourceOnly, TargetOnly []string
	// Want are the differences, each its id and its action, "by hand" after one the app does not apply, and
	// Uncompared the routines passed over.
	Want, Uncompared []string
	// Keeps is a query of the target's grants and owners, which the changes leave as they were, and Calls run once
	// they are made.
	Keeps string
	Calls []string
}

// CompareRoutines compares the two schemas live and from the source's file, applies every difference the app applies,
// and compares again.
func CompareRoutines(t *testing.T, c ComparingRoutines) {
	ctx := t.Context()
	comparer := c.DB.(engine.SchemaComparer)
	drop := func() {
		Try(t, c.DB, schemaIn(c.Drop, c.TargetSchema)...)
		Try(t, c.DB, schemaIn(c.Drop, c.SourceSchema)...)
	}
	drop()
	t.Cleanup(drop)
	Exec(t, c.DB, schemaIn(append(slices.Clone(c.Setup), c.SourceOnly...), c.SourceSchema)...)
	_, file := TakeSnapshot(t, c.DB, c.SourceSchema)
	for name, source := range map[string]*snapshot.File{"live": nil, "from a file": file} {
		t.Run(name, func(t *testing.T) {
			Try(t, c.DB, schemaIn(c.Drop, c.TargetSchema)...)
			Exec(t, c.DB, schemaIn(append(slices.Clone(c.Setup), c.TargetOnly...), c.TargetSchema)...)
			compare := func() (differences []*dbselectv1.SchemaDifference, uncompared []string) {
				t.Helper()
				_, to, err := engine.ReadCompared(ctx, c.DB, c.TargetSchema)
				if err != nil {
					t.Fatal(err)
				}
				var out []*dbselectv1.UncomparedRoutine
				if source != nil {
					s := c.DB.(engine.Snapshotter)
					differences, _, out = engine.CompareSnapshot(source, to, s.Comparison(), s.SnapshotWords(), engine.WordsOf(c.DB))
				} else {
					_, from, err := engine.ReadCompared(ctx, c.DB, c.SourceSchema)
					if err != nil {
						t.Fatal(err)
					}
					differences, out = engine.Compare(from, to, comparer.Comparison()), engine.UncomparedRoutines(from, to)
				}
				for _, r := range out {
					uncompared = append(uncompared, r.GetName())
				}
				return differences, uncompared
			}
			first, uncompared := compare()
			if got, want := slices.Sorted(slices.Values(shownDifferences(first))), slices.Sorted(slices.Values(c.Want)); !slices.Equal(got, want) {
				t.Fatalf("got %q\nwant %q\n%s", got, want, differing(first))
			}
			if !slices.Equal(uncompared, c.Uncompared) {
				t.Errorf("passed over %q, want %q", uncompared, c.Uncompared)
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
			kept := Answer(t, c.DB, schemaIn([]string{c.Keeps}, c.TargetSchema)[0])
			if kept == "" {
				t.Fatal("the target grants nothing")
			}
			stmts, err := engine.PlanSchema(ctx, c.DB, c.TargetSchema, changes)
			if err != nil {
				t.Fatal(err)
			}
			if applied, err := engine.ApplySchema(ctx, c.DB, comparer, stmts); err != nil {
				t.Fatalf("%d of these applied:\n%s\n%v", applied, strings.Join(engine.Displays(stmts), ";\n"), err)
			}
			second, _ := compare()
			var left []string
			for _, d := range second {
				left = append(left, d.GetId())
			}
			if !slices.Equal(left, byHand) {
				t.Fatalf("after these:\n%s\nleft %q, want %q\n%s", strings.Join(engine.Displays(stmts), ";\n"), left, byHand, differing(second))
			}
			if now := Answer(t, c.DB, schemaIn([]string{c.Keeps}, c.TargetSchema)[0]); now != kept {
				t.Errorf("grants and owners after:\n%s\nbefore:\n%s\nby:\n%s", now, kept, strings.Join(engine.Displays(stmts), ";\n"))
			}
			if uncompiled, err := engine.Uncompiled(ctx, c.DB, c.TargetSchema, changes); err != nil || len(uncompiled) > 0 {
				t.Errorf("left uncompiled: %q, %v", uncompiled, err)
			}
			Exec(t, c.DB, schemaIn(c.Calls, c.TargetSchema)...)
		})
	}
}

// Answer is a query's rows, a line each.
func Answer(t *testing.T, db engine.DB, query string) string {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	var lines []string
	err = console.Execute(t.Context(), engine.ExecParams{SQL: query, MaxRows: 100}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			t.Fatalf("%s: %v", query, e.GetFailed().GetError())
		}
		for _, row := range e.GetRows().GetRows() {
			var cells []string
			for _, cell := range row.GetCells() {
				cells = append(cells, cell.GetText())
			}
			lines = append(lines, strings.Join(cells, " "))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}
