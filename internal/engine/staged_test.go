package engine

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestDiffers(t *testing.T) {
	key := func(name string, columns ...string) *dbselectv1.Constraint {
		return dbselectv1.Constraint_builder{Name: proto.String(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: columns}.Build()
	}
	table := func(change func(r *dbselectv1.RelationDetails)) *dbselectv1.RelationDetails {
		r := tableOf("s", "t", columnOf("id", "int", false, ""), columnOf("email", "text", true, ""))
		r.SetPrimaryKey([]string{"id"})
		r.SetIndexes([]*dbselectv1.Index{indexOn("t_email_idx", false, "", "email")})
		r.SetConstraints([]*dbselectv1.Constraint{key("", "a"), key("", "b")})
		if change != nil {
			change(r)
		}
		return r
	}
	tests := map[string]struct {
		change func(r *dbselectv1.RelationDetails)
		want   []string
	}{
		"as it was": {},
		"grown, measured, and moved": {change: func(r *dbselectv1.RelationDetails) {
			r.SetEstimatedRows(12)
			r.SetSizeBytes(1 << 20)
			r.SetTablespace("fast")
			r.SetDefinition("CREATE TABLE t (…) AUTO_INCREMENT=12")
			r.GetIndexes()[0].SetSizeBytes(4096)
		}},
		"a column's type": {
			change: func(r *dbselectv1.RelationDetails) { r.GetColumns()[1].SetDataType("varchar(80)") },
			want:   []string{"column email"},
		},
		"a column added": {
			change: func(r *dbselectv1.RelationDetails) {
				r.SetColumns(append(r.GetColumns(), columnOf("extra", "int", true, "")))
			},
			want: []string{"column extra"},
		},
		"an index dropped, the key and the comment changed": {
			change: func(r *dbselectv1.RelationDetails) {
				r.SetIndexes(nil)
				r.SetPrimaryKey([]string{"id", "email"})
				r.SetComment("people")
			},
			want: []string{"comment", "primary key", "index t_email_idx"},
		},
		"one of two unnamed keys": {
			change: func(r *dbselectv1.RelationDetails) { r.GetConstraints()[1].SetColumns([]string{"c"}) },
			want:   []string{"key"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Differs(table(nil), table(tt.change)); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// placing is a recording that renames tables and plans one statement a change, each naming its place.
type placing struct{ recording }

func (placing) RenamesTables() {}

func (placing) PlanAlter(_ context.Context, _, name string, changes []*dbselectv1.TableChange) ([]Statement, error) {
	stmts := make([]Statement, len(changes))
	for i, c := range changes {
		stmts[i] = DDL(name + " " + fmt.Sprint(c.WhichChange()))
		stmts[i].Change = i
	}
	return stmts, nil
}

func TestAppliedChanges(t *testing.T) {
	tc := func(b dbselectv1.TableChange_builder) *dbselectv1.TableChange { return b.Build() }
	foreignKey := tc(dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum()}.Build()})
	// Their places: 0 and 1 the table t's, 2 the table n, 3 its key, 4 the drop.
	changes := []*dbselectv1.SchemaChange{
		alterTable("t", tc(dbselectv1.TableChange_builder{RenameTable: proto.String("u")}), foreignKey),
		dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{Name: proto.String("n"), Then: []*dbselectv1.TableChange{foreignKey}}.Build()}.Build(),
		dbselectv1.SchemaChange_builder{DropTable: proto.String("old")}.Build(),
	}
	stmts, err := PlanSchema(t.Context(), placing{}, "s", changes)
	if err != nil {
		t.Fatal(err)
	}
	places := make([]int, len(stmts))
	for i, st := range stmts {
		places[i] = st.Change
	}
	// The tables, then the keys, then the drop, and the new name once nothing names the table as it was.
	if want := []int{2, 1, 3, 4, 0}; !slices.Equal(places, want) {
		t.Fatalf("the statements make the changes %v, want %v: %q", places, want, Displays(stmts))
	}
	for applied, want := range [][]uint32{nil, {2}, {1, 2}, {1, 2, 3}, {1, 2, 3, 4}, {0, 1, 2, 3, 4}} {
		if got := AppliedChanges(changes, stmts, applied); !slices.Equal(got, want) {
			t.Errorf("after %d statements the changes %v are applied, want %v", applied, got, want)
		}
	}
	t.Run("a change of two statements", func(t *testing.T) {
		stmts := []Statement{{Change: 0}, {Change: 1}, {Change: 1}}
		two := []*dbselectv1.SchemaChange{alterTable("t", foreignKey, foreignKey)}
		if got := AppliedChanges(two, stmts, 2); !slices.Equal(got, []uint32{0}) {
			t.Errorf("half of a change is applied: %v", got)
		}
	})
}
