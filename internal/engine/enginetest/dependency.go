package enginetest

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Depending is a database for the dependency suite, whose lists are written by hand.
type Depending struct {
	DB engine.DB
	// Drop drops what Setup makes, each where it may not exist: run and let refuse. Setup makes it.
	Drop, Setup []string
	Lists       []DependencyList
	Changes     []DependencyChange
}

// DependencyList is one level as DependencyLines writes it, in any order.
type DependencyList struct {
	Of     *dbselectv1.DependencyObject
	Column string
	// Uses asks for what the object uses, and not for what uses it.
	Uses bool
	Want []string
}

// DependencyChange is a drop of an object or of its column, or the column's new type, made on a database set up
// again for it, with what the list says of each dependent, which the change then proves.
type DependencyChange struct {
	Of               *dbselectv1.DependencyObject
	Column, DataType string
	// Want are DependencyLines, which end in the effect.
	Want []string
	// Unblock removes each dependent that stops the change, a statement or a few for each: the change is refused
	// until the last is gone, so there is one for each.
	Unblock [][]string
	// Refused is a change nothing done to a dependent allows, as another type for a column a table is partitioned by.
	Refused bool
	// Use is a statement that uses a dependent, by its schema.name. It works before the change. After it, one of a
	// dependent left broken is refused, and one of a dependent said to be left alone works.
	Use map[string]string
}

// Object names a table, a view, or another object with no table of its own.
func Object(kind dbselectv1.DependencyKind, schema, name string) *dbselectv1.DependencyObject {
	return dbselectv1.DependencyObject_builder{Kind: kind.Enum(), Schema: proto.String(schema), Name: proto.String(name)}.Build()
}

// DependencyLines writes each dependency as "kind schema.table.name (columns) evidence effect", without what it
// has none of, sorted. A routine is its schema and its id.
func DependencyLines(level *dbselectv1.DependencyLevel) []string {
	word := func(s, prefix string) string {
		return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(s, prefix)), "_", " ")
	}
	var out []string
	for _, d := range level.GetDependencies() {
		o := d.GetObject()
		kind := word(o.GetKind().String(), "DEPENDENCY_KIND_")
		if o.GetKind() == dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER {
			kind = o.GetType()
		}
		line := kind + " " + dependencyName(o)
		if len(d.GetColumns()) > 0 {
			line += " (" + strings.Join(slices.Sorted(slices.Values(d.GetColumns())), ", ") + ")"
		}
		line += " " + word(d.GetEvidence().String(), "DEPENDENCY_EVIDENCE_")
		if d.GetEffect() != dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNSPECIFIED {
			line += " " + word(d.GetEffect().String(), "DEPENDENCY_EFFECT_")
		}
		out = append(out, line)
	}
	slices.Sort(out)
	return out
}

func dependencyName(o *dbselectv1.DependencyObject) string {
	name := o.GetName()
	if o.GetId() != "" {
		name = o.GetId()
	}
	parts := []string{o.GetSchema(), o.GetTable(), name}
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), ".")
}

// SameLines compares lists, whatever their order.
func SameLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	want = slices.Sorted(slices.Values(want))
	if slices.Equal(got, want) {
		return
	}
	var lines []string
	for _, g := range got {
		if !slices.Contains(want, g) {
			lines = append(lines, "+ "+g)
		}
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			lines = append(lines, "- "+w)
		}
	}
	t.Errorf("%s: listed (+) and not wanted, or wanted (-) and not listed:\n%s", what, strings.Join(lines, "\n"))
}

func direction(uses bool) dbselectv1.DependencyDirection {
	if uses {
		return dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
	}
	return dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY
}

// DependencySuite checks each list against the one written by hand, then makes each change on the database set up
// again, and checks that it does to each dependent what its list said.
func DependencySuite(t *testing.T, d Depending) {
	fresh := func(t *testing.T) {
		t.Helper()
		Try(t, d.DB, d.Drop...)
		ExecCommitted(t, d.DB, d.Setup...)
	}
	t.Cleanup(func() { Try(t, d.DB, d.Drop...) })
	fresh(t)
	title := func(o *dbselectv1.DependencyObject, column string) string {
		name := dependencyName(o)
		if column != "" {
			name += "." + column
		}
		return name
	}
	for _, l := range d.Lists {
		what := "used by "
		if l.Uses {
			what = "uses "
		}
		t.Run(what+title(l.Of, l.Column), func(t *testing.T) {
			level, err := engine.ListDependencies(t.Context(), d.DB, engine.DependencyQuery{Object: l.Of, Column: l.Column, Direction: direction(l.Uses)})
			if err != nil {
				t.Fatal(err)
			}
			SameLines(t, what+title(l.Of, l.Column), DependencyLines(level), l.Want)
			if len(level.GetUnread()) > 0 {
				t.Errorf("a login that reads all says %q", level.GetUnread())
			}
		})
	}
	for _, c := range d.Changes {
		what := "drop "
		if c.DataType != "" {
			what = "retype "
		}
		t.Run(what+title(c.Of, c.Column), func(t *testing.T) {
			fresh(t)
			changeDependents(t, d.DB, c)
		})
	}
}

func changeDependents(t *testing.T, db engine.DB, c DependencyChange) {
	ctx := t.Context()
	level, err := engine.ListDependencies(ctx, db, engine.DependencyQuery{
		Object: c.Of, Column: c.Column, Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY,
		Change: engine.DependencyChange{Drop: c.DataType == "", DataType: c.DataType},
	})
	if err != nil {
		t.Fatal(err)
	}
	SameLines(t, "the change", DependencyLines(level), c.Want)
	for name, use := range c.Use {
		if refused := runs(ctx, t, db, use); refused != nil {
			t.Fatalf("%s did not work before the change: %v", name, refused)
		}
	}
	change := func() error {
		stmts, err := plannedChange(ctx, db, c)
		if err == nil {
			_, err = db.(engine.DDLApplier).ApplyDDL(ctx, stmts)
		}
		return err
	}
	if c.Refused {
		if err := change(); err == nil {
			t.Fatal("the change was made")
		}
		return
	}
	stops := 0
	for _, dep := range level.GetDependencies() {
		if dep.GetEffect() == dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_STOPS {
			stops++
		}
	}
	if stops != len(c.Unblock) {
		t.Fatalf("%d dependents stop the change, and %d are taken away", stops, len(c.Unblock))
	}
	for _, unblock := range c.Unblock {
		if err := change(); err == nil {
			t.Fatalf("the change was made before %q", unblock)
		}
		ExecCommitted(t, db, unblock...)
	}
	if err := change(); err != nil {
		t.Fatalf("the change was refused with nothing said to stop it: %v", err)
	}
	for _, dep := range level.GetDependencies() {
		o := dep.GetObject()
		name := o.GetSchema() + "." + o.GetName()
		use, usable := c.Use[name]
		switch dep.GetEffect() {
		case dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_GOES:
			if o.GetTable() != "" && hasPart(ctx, t, db, o) {
				t.Errorf("%s was said to go, and is there", name)
			}
		case dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_BREAKS:
			if !usable {
				t.Errorf("%s was said to be left broken, and the test does not use it", name)
			} else if runs(ctx, t, db, use) == nil {
				t.Errorf("%s was said to be left broken, and works", name)
			}
		case dbselectv1.DependencyEffect_DEPENDENCY_EFFECT_UNSPECIFIED:
			if usable {
				if refused := runs(ctx, t, db, use); refused != nil {
					t.Errorf("%s was said to be left alone, and fails: %v", name, refused)
				}
			}
			if o.GetTable() != "" && !hasPart(ctx, t, db, o) {
				t.Errorf("%s was said to be left alone, and is gone", name)
			}
		}
	}
}

// runs runs a statement on a console of its own and returns the database's refusal. What it wrote is not kept where
// the console holds a transaction.
func runs(ctx context.Context, t *testing.T, db engine.DB, statement string) *dbselectv1.QueryError {
	t.Helper()
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	return refusal(ctx, console, statement)
}

func plannedChange(ctx context.Context, db engine.DB, c DependencyChange) ([]engine.Statement, error) {
	schema, name := c.Of.GetSchema(), c.Of.GetName()
	alter := func(table string, change *dbselectv1.TableChange) ([]engine.Statement, error) {
		return db.(engine.TableAlterer).PlanAlter(ctx, schema, table, []*dbselectv1.TableChange{change})
	}
	switch c.Of.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW:
		return db.(engine.ViewCreator).PlanDropView(schema, name)
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY:
		r, err := db.Relation(ctx, schema, c.Of.GetTable())
		if err != nil {
			return nil, err
		}
		for _, k := range r.GetConstraints() {
			if k.GetName() == name {
				return alter(c.Of.GetTable(), dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String(name), Kind: k.GetKind().Enum()}.Build()}.Build())
			}
		}
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX:
		return alter(c.Of.GetTable(), dbselectv1.TableChange_builder{DropIndex: proto.String(name)}.Build())
	}
	switch {
	case c.Column == "":
		return db.(engine.TableDropper).PlanDrop(schema, name)
	case c.DataType == "":
		return alter(name, dbselectv1.TableChange_builder{DropColumn: proto.String(c.Column)}.Build())
	}
	return alter(name, dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String(c.Column), DataType: proto.String(c.DataType)}.Build()}.Build())
}

// hasPart reports a key, a check, an index, a trigger, or a generated column that its table has.
func hasPart(ctx context.Context, t *testing.T, db engine.DB, o *dbselectv1.DependencyObject) bool {
	t.Helper()
	r, err := db.Relation(ctx, o.GetSchema(), o.GetTable())
	if err != nil {
		return false
	}
	switch o.GetKind() {
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX:
		return slices.ContainsFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool { return i.GetName() == o.GetName() })
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER:
		return slices.ContainsFunc(r.GetTriggers(), func(i *dbselectv1.Trigger) bool { return i.GetName() == o.GetName() })
	case dbselectv1.DependencyKind_DEPENDENCY_KIND_GENERATED_COLUMN:
		return slices.ContainsFunc(r.GetColumns(), func(i *dbselectv1.ColumnDetails) bool { return i.GetName() == o.GetName() })
	}
	return slices.ContainsFunc(r.GetConstraints(), func(i *dbselectv1.Constraint) bool { return i.GetName() == o.GetName() })
}

// Many skips a test that makes 5,000 objects on a server that takes minutes to, unless DBSELECT_TEST_MANY is set.
func Many(t *testing.T) {
	t.Helper()
	if os.Getenv("DBSELECT_TEST_MANY") == "" {
		t.Skip("DBSELECT_TEST_MANY is not set")
	}
}

// DependencyTime reads what uses each object, and fails where one read takes longer than limit. It returns the
// longest: the measure of a schema of thousands of objects.
func DependencyTime(t *testing.T, db engine.DB, limit time.Duration, queries ...engine.DependencyQuery) time.Duration {
	t.Helper()
	var longest time.Duration
	for _, q := range queries {
		start := time.Now()
		level, err := engine.ListDependencies(t.Context(), db, q)
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d in %s", dependencyName(q.Object), len(level.GetDependencies()), took.Round(time.Millisecond))
		if took > limit {
			t.Errorf("%s took %s", dependencyName(q.Object), took)
		}
		longest = max(longest, took)
	}
	return longest
}
