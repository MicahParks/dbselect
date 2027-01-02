package engine

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// TestCompareDBMLCasts has a file's check, index, and default that are the target's but for a cast.
func TestCompareDBMLCasts(t *testing.T) {
	table := func(check, part, value string) *SchemaSnapshot {
		r := dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new("t"), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
			Columns: []*dbselectv1.ColumnDetails{dbselectv1.ColumnDetails_builder{Name: new("a"), DataType: new("timestamp"), Nullable: new(true), DefaultValue: new(value)}.Build()}}.Build()
		r.SetConstraints([]*dbselectv1.Constraint{dbselectv1.Constraint_builder{Name: new("c"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
			Check: new(check), Definition: new("CHECK (" + check + ")")}.Build()})
		r.SetIndexes([]*dbselectv1.Index{dbselectv1.Index_builder{Name: new("i"), Columns: []string{part}, Method: new("btree"), Definition: new("CREATE INDEX i ON s.t (" + part + ")")}.Build()})
		return &SchemaSnapshot{Schema: "s", Relations: []*dbselectv1.RelationDetails{r}}
	}
	same := [3]string{"a > 1", "lower(a)", "f(a)"}
	for name, tt := range map[string]struct {
		file, target [3]string
		want         string
	}{
		"none":                       {same, same, ""},
		"the same":                   {[3]string{"a::int > 1", same[1], same[2]}, [3]string{"((a)::integer > 1)", same[1], same[2]}, ""},
		"to text, the engine's":      {[3]string{"a = 'x'", same[1], same[2]}, [3]string{"((a)::text = 'x'::text)", same[1], same[2]}, ""},
		"of a list, the engine's":    {[3]string{"a = ANY ((ARRAY['x', 'y']))", same[1], same[2]}, [3]string{"(a = ANY ((ARRAY['x'::character varying, 'y'::character varying])::text[]))", same[1], same[2]}, ""},
		"of a literal, the engine's": {[3]string{"a > 0", same[1], same[2]}, [3]string{"(a > (0)::numeric)", same[1], same[2]}, ""},
		"of a literal, the file's":   {[3]string{"(a / 2::numeric) > 1", same[1], same[2]}, [3]string{"((a / 2) > 1)", same[1], same[2]}, "the check c of t is taken as the same, though a cast in it differs: ::numeric in the file, none in the target"},
		"the file's alone":           {[3]string{"a::date > 1", same[1], same[2]}, same, "the check c of t is taken as the same, though a cast in it differs: ::date in the file, none in the target"},
		"the target's alone":         {same, [3]string{"((a)::date > 1)", same[1], same[2]}, "the check c of t is taken as the same, though a cast in it differs: none in the file, ::date in the target"},
		"to another type":            {[3]string{"a::decimal(10, 2) > 1", same[1], same[2]}, [3]string{"((a)::decimal(10,3) > 1)", same[1], same[2]}, "the check c of t is taken as the same, though a cast in it differs: ::decimal(10,2) in the file, ::decimal(10,3) in the target"},
		"of a call":                  {[3]string{"f('x')::date > 1", same[1], same[2]}, [3]string{"(f('x'::text) > 1)", same[1], same[2]}, "the check c of t is taken as the same, though a cast in it differs: ::date in the file, none in the target"},
		"an index's":                 {[3]string{same[0], "lower(a::date)", same[2]}, same, "the index i of t is taken as the same, though a cast in it differs: ::date in the file, none in the target"},
		"a default's":                {[3]string{same[0], same[1], "f(a)::date"}, same, "the default of t.a is taken as the same, though a cast in it differs: ::date in the file, none in the target"},
	} {
		t.Run(name, func(t *testing.T) {
			text := "Table t {\n a timestamp [default: `" + tt.file[2] + "`]\n checks {\n `" + tt.file[0] + "`\n }\n indexes {\n `" + tt.file[1] + "`\n }\n}\n"
			differences, report := compareText(t, text, table(tt.target[0], tt.target[1], tt.target[2]), fileWords)
			if len(differences) > 0 {
				t.Errorf("got %q, want none", ids(differences))
			}
			var notes []string
			for _, n := range report.GetNotes() {
				notes = append(notes, n.GetText())
			}
			if got := strings.Join(notes, "\n"); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDBMLTextReferences has a foreign key that DBML can say, and those it cannot for want of what they reference.
func TestDBMLTextReferences(t *testing.T) {
	table := func(name string, constraints ...*dbselectv1.Constraint) *dbselectv1.RelationDetails {
		return dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Constraints: constraints,
			Columns: []*dbselectv1.ColumnDetails{dbselectv1.ColumnDetails_builder{Name: new("a"), DataType: new("integer"), Nullable: new(true)}.Build()}}.Build()
	}
	key := func(name, to string, columns ...string) *dbselectv1.Constraint {
		return dbselectv1.Constraint_builder{Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{"a"},
			ReferencedSchema: new("s"), ReferencedTable: new(to), ReferencedColumns: columns}.Build()
	}
	schema := &SchemaSnapshot{Schema: "s", Relations: []*dbselectv1.RelationDetails{table("p"), table("t", key("seen", "p", "a"), key("unseen", "p"), key("gone", "q", "a"))}}
	text, report, err := DBMLText(schema, &dbselectv1.Schema{}, nil, testComparison, fileWords)
	if err != nil {
		t.Fatal(err)
	}
	const want = "// DBML cannot say these, so they are left out:\n" +
		"//   1 reference whose columns can't be read: unseen on t\n" +
		"//   1 reference to a table that is not here: gone on t\n"
	if report.GetComment() != want || report.GetReferences() != 1 || !strings.Contains(text, "Ref seen: t.a > p.a\n") {
		t.Errorf("got:\n%s", text)
	}
}
