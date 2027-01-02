package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

var routineComparison = Comparison{IndexMethod: "btree", Syntax: sqlsplit.PostgreSQL, Routines: &RoutineComparison{
	Before: "before",
	Resolves: func(source string) string {
		head, _, _ := strings.Cut(source, "$$")
		return head
	},
	Compiles: func(_ string, c *dbselectv1.RoutineChange) string { return "compile " + c.GetName() },
}}

const (
	functionKind  = dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
	procedureKind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
	packageKind   = dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE
)

func routineIn(schema, id string, kind dbselectv1.RoutineKind, source string) *dbselectv1.RoutineDetails {
	name, _, _ := strings.Cut(id, "(")
	return dbselectv1.RoutineDetails_builder{Id: &id, Schema: &schema, Name: &name, Kind: kind.Enum(), Source: &source}.Build()
}

func TestCompareRoutines(t *testing.T) {
	function := func(schema, id, source string) []*dbselectv1.RoutineDetails {
		return []*dbselectv1.RoutineDetails{routineIn(schema, id, functionKind, source)}
	}
	unread := func(r *dbselectv1.RoutineDetails, why string) []*dbselectv1.RoutineDetails {
		r.SetSource("")
		r.SetUnreadable(why)
		return []*dbselectv1.RoutineDetails{r}
	}
	made := func(schema, extension string) []*dbselectv1.RoutineDetails {
		r := routineIn(schema, "f()", functionKind, "CREATE FUNCTION f() AS $$1$$")
		r.SetExtension(extension)
		return []*dbselectv1.RoutineDetails{r}
	}
	pack := func(schema, body, hidden string) []*dbselectv1.RoutineDetails {
		r := routineIn(schema, "p", packageKind, "CREATE PACKAGE p AS END;")
		r.SetBody(body)
		r.SetBodyUnreadable(hidden)
		return []*dbselectv1.RoutineDetails{r}
	}
	for name, tt := range map[string]struct {
		source, target   []*dbselectv1.RoutineDetails
		want, uncompared []string
		// writes is the text of the first difference's change.
		writes string
	}{
		"the same but for its schema, its case, and what ends its lines": {
			source: function("a", "f(a.mood)", "CREATE FUNCTION a.f(m a.mood) RETURNS int AS $$SELECT 1 FROM a.t  \r\n$$;\n"),
			target: function("b", "f(b.mood)", "CREATE OR REPLACE function b.f(m b.mood) RETURNS int AS $$SELECT 1 FROM b.t\n$$"),
		},
		"space in a line counts": {
			source: function("a", "f()", "CREATE FUNCTION a.f() AS $$\n  return 1$$"),
			target: function("b", "f()", "CREATE FUNCTION b.f() AS $$\n return 1$$"),
			want:   []string{"routine:f() change"}, writes: "CREATE FUNCTION b.f() AS $$\n  return 1$$",
		},
		"a comment counts": {
			source: function("a", "f()", "CREATE FUNCTION a.f() AS $$-- one\n1$$"),
			target: function("b", "f()", "CREATE FUNCTION b.f() AS $$-- two\n1$$"),
			want:   []string{"routine:f() change"}, writes: "CREATE FUNCTION b.f() AS $$-- one\n1$$",
		},
		"another overload is another function": {
			source: function("a", "f(int)", "CREATE FUNCTION a.f(int) AS $$1$$"),
			target: function("b", "f(text)", "CREATE FUNCTION b.f(text) AS $$1$$"),
			want:   []string{"routine:f(int) add", "routine:f(text) drop"}, writes: "CREATE FUNCTION b.f(int) AS $$1$$",
		},
		"another kind is by hand": {
			source: function("a", "f()", "CREATE FUNCTION a.f() AS $$1$$"),
			target: []*dbselectv1.RoutineDetails{routineIn("b", "f()", procedureKind, "CREATE PROCEDURE b.f() AS $$1$$")},
			want:   []string{"routine:f() change by hand"},
		},
		"a source not shown is no difference": {
			source:     function("a", "f()", "CREATE FUNCTION a.f() AS $$1$$"),
			target:     unread(routineIn("b", "f()", functionKind, ""), "not yours"),
			uncompared: []string{"f(): in the target, not yours"},
		},
		"a source not shown cannot be made": {
			source: unread(routineIn("a", "f()", functionKind, ""), "not yours"),
			want:   []string{"routine:f() add by hand"},
		},
		"an extension's, on one side alone": {
			target: made("b", "pgcrypto"), uncompared: []string{"f(): the extension pgcrypto made it"},
		},
		"an aggregate": {
			source: unread(routineIn("a", "f(int)", dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE, ""), "an aggregate has no source"), uncompared: []string{"f(int): an aggregate has no source"},
		},
		"a package's body alone": {
			source: pack("a", "CREATE PACKAGE BODY a.p AS 1 END;", ""), target: pack("b", "CREATE PACKAGE BODY b.p AS 2 END;", ""),
			want: []string{"routine:p change"}, writes: "CREATE PACKAGE BODY b.p AS 1 END;",
		},
		"a package's body the source has not": {
			source: pack("a", "", NoPackageBody), target: pack("b", "CREATE PACKAGE BODY b.p AS 2 END;", ""),
			want: []string{"routine:p change"}, writes: "drop",
		},
		"a package's body not shown": {
			source: pack("a", "", "not yours"), target: pack("b", "CREATE PACKAGE BODY b.p AS 2 END;", ""),
			uncompared: []string{"p: its body, in the source: not yours"},
		},
		"a new package's body not shown": {source: pack("a", "", "not yours"), want: []string{"routine:p add by hand"}},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := &SchemaSnapshot{Schema: "a", Routines: tt.source}, &SchemaSnapshot{Schema: "b", Routines: tt.target}
			ds := Compare(from, to, routineComparison)
			got := make([]string, len(ds))
			for i, d := range ds {
				got[i] = d.GetId() + " " + strings.ToLower(strings.TrimPrefix(d.GetAction().String(), "DIFFERENCE_ACTION_"))
				if !d.HasChange() {
					got[i] += " by hand"
				}
				if drop := d.GetAction() == dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP; drop != d.GetDestructive() {
					t.Errorf("%s starts unchecked: %v", d.GetId(), d.GetDestructive())
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
			if tt.writes != "" {
				c := changedRoutine(ds[0].GetChange())
				wrote := strings.Trim(c.GetSource()+"\n"+c.GetBody(), "\n")
				if c.GetDropBody() {
					wrote += "drop"
				}
				if wrote != tt.writes {
					t.Errorf("wrote %q, want %q", wrote, tt.writes)
				}
			}
			var uncompared []string
			for _, r := range UncomparedRoutines(from, to) {
				uncompared = append(uncompared, r.GetName()+": "+r.GetReason())
			}
			if !slices.Equal(uncompared, tt.uncompared) {
				t.Errorf("passed over %q, want %q", uncompared, tt.uncompared)
			}
		})
	}
}

// planning records the plans of routines too.
type planning struct {
	recording
	now []*dbselectv1.RoutineDetails
}

func (p planning) Routines(context.Context, string) ([]*dbselectv1.RoutineDetails, error) {
	return p.now, nil
}
func (p planning) Routine(context.Context, string, string) (*dbselectv1.RoutineDetails, error) {
	return nil, errors.New("not read")
}

func (planning) PlanRoutine(context.Context, *dbselectv1.RoutineDetails, dbselectv1.RoutinePart, string) (RoutinePlan, error) {
	return RoutinePlan{}, nil
}
func (planning) ApplyRoutine(context.Context, RoutinePlan) error { return nil }
func (planning) PlanNewRoutine(_ string, c *dbselectv1.RoutineChange) ([]Statement, error) {
	return []Statement{DDL("create " + c.GetName())}, nil
}

func (planning) PlanChangedRoutine(_ context.Context, was *dbselectv1.RoutineDetails, _ *dbselectv1.RoutineChange) ([]Statement, error) {
	return []Statement{DDL("replace " + was.GetName())}, nil
}

func (planning) PlanDropRoutine(was *dbselectv1.RoutineDetails) ([]Statement, error) {
	return []Statement{DDL("drop " + was.GetName())}, nil
}

func TestPlanRoutines(t *testing.T) {
	routine := func(name, source string) *dbselectv1.RoutineChange {
		return dbselectv1.RoutineChange_builder{Id: new(name + "()"), Name: &name, Kind: functionKind.Enum(), Source: &source}.Build()
	}
	create := func(name, source string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{CreateRoutine: routine(name, source)}.Build()
	}
	table := func(name, value string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{Name: &name, Table: dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{column("c", "int", true, value)},
		}.Build()}.Build()}.Build()
	}
	view := func(name, query string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{CreateView: dbselectv1.NewView_builder{Name: &name, Query: &query}.Build()}.Build()
	}
	drop := func(id string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{DropRoutine: &id}.Build()
	}
	now := []*dbselectv1.RoutineDetails{
		routineIn("s", "f()", functionKind, "f() $$1$$"), routineIn("s", "of_old()", functionKind, "of_old(old) $$1$$"), routineIn("s", "calls()", functionKind, "calls() of_old $$1$$"),
	}
	for name, tt := range map[string]struct {
		changes []*dbselectv1.SchemaChange
		want    []string
	}{
		"before what calls it, by its body too": {
			changes: []*dbselectv1.SchemaChange{create("a", "a() $$ b $$"), create("b", "b() $$ f $$"), dbselectv1.SchemaChange_builder{ReplaceRoutine: routine("f", "f() $$ 2 $$")}.Build()},
			want:    []string{"before", "replace f", "create b", "create a"},
		},
		"two that call each other": {
			changes: []*dbselectv1.SchemaChange{create("a", "a() $$ b $$"), create("b", "b() $$ a $$")},
			want:    []string{"before", "create a", "create b", "compile a"},
		},
		"a table's default calls it, and it takes another's row": {
			changes: []*dbselectv1.SchemaChange{table("plain", ""), table("t", "g()"), create("g", "g(plain) $$ t $$")},
			want:    []string{"create plain", "before", "create g", "create t", "compile g"},
		},
		"it takes a view's row, and another view calls it": {
			changes: []*dbselectv1.SchemaChange{view("v1", "SELECT g(v2) FROM v2"), view("v2", "SELECT 1"), create("g", "g(v2) $$ 1 $$")},
			want:    []string{"create view v2", "before", "create g", "create view v1"},
		},
		"dropped after what calls it, and before the table it takes a row of": {
			changes: []*dbselectv1.SchemaChange{
				drop("of_old()"), drop("calls()"), dbselectv1.SchemaChange_builder{DropTable: new("old")}.Build(),
				dbselectv1.SchemaChange_builder{DropView: new("uses")}.Build(),
			},
			want: []string{"drop view uses", "drop calls", "drop of_old", "drop old"},
		},
		"a check is added once it is there": {
			changes: []*dbselectv1.SchemaChange{
				alterTable("t", dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new("g(c) > 0")}.Build()}.Build()),
				create("g", "g() $$ 1 $$"),
			},
			want: []string{"before", "create g", "alter t", "  add_constraint"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := planning{recording: recording{comparison: routineComparison}, now: now}
			stmts, err := PlanSchema(t.Context(), db, "s", tt.changes)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, st := range stmts {
				got = append(got, st.SQL)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestCompareSnapshotRoutine has a file say of a routine what is not the routine: it is left to a person.
func TestCompareSnapshotRoutine(t *testing.T) {
	for name, tt := range map[string]struct {
		source, reason string
		syntax         sqlsplit.Syntax
	}{
		"a function":                {source: "CREATE FUNCTION a.f() RETURNS int LANGUAGE sql AS $$SELECT 1; SELECT 2$$"},
		"one of statements":         {source: "CREATE FUNCTION a.f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; SELECT 2; END"},
		"and another statement":     {source: "CREATE FUNCTION a.f() RETURNS int LANGUAGE sql AS 'SELECT 1'; DROP TABLE t", reason: "it holds 2 statements"},
		"and another batch":         {source: "CREATE FUNCTION a.f() RETURNS int AS BEGIN RETURN 1 END\nGO\nDROP TABLE t", syntax: sqlsplit.TSQL, reason: "it holds 2 statements"},
		"another statement":         {source: "DROP TABLE t", reason: "does not create it"},
		"another function":          {source: "CREATE FUNCTION a.g() RETURNS int AS 'SELECT 1'", reason: "does not create it"},
		"another schema's":          {source: "CREATE FUNCTION c.f() RETURNS int AS 'SELECT 1'", reason: "does not create it"},
		"a procedure of the name":   {source: "CREATE PROCEDURE a.f() AS 'SELECT 1'", reason: "does not create it"},
		"a login to run it as":      {source: "CREATE DEFINER=`root`@`%` FUNCTION a.f() RETURNS int RETURN 1", syntax: sqlsplit.MySQL, reason: "before its name"},
		"a comment before its name": {source: "CREATE /* of */ FUNCTION a.f() RETURNS int AS 'SELECT 1'"},
	} {
		t.Run(name, func(t *testing.T) {
			if tt.syntax == (sqlsplit.Syntax{}) {
				tt.syntax = sqlsplit.PostgreSQL
			}
			c := routineComparison
			c.Syntax, c.Routines = tt.syntax, &RoutineComparison{}
			file := &snapshot.File{Schema: "a", Routines: []snapshot.Routine{{ID: "f()", Name: "f", Kind: "function", Source: snapshot.Text(tt.source)}}}
			ds, _, _ := CompareSnapshot(file, &SchemaSnapshot{Schema: "b"}, c, SnapshotWords{Syntax: tt.syntax}, fileWords)
			if len(ds) != 1 || ds[0].HasChange() != (tt.reason == "") || !strings.Contains(ds[0].GetReason(), tt.reason) {
				t.Errorf("got %v, want the reason %q", ds, tt.reason)
			}
		})
	}
}
