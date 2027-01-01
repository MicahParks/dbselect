package engine

import (
	"slices"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestHeld(t *testing.T) {
	t.Parallel()
	column := func(name, dataType, generated string) *dbselectv1.ColumnDetails {
		return dbselectv1.ColumnDetails_builder{Name: new(name), DataType: new(dataType), Generated: new(generated)}.Build()
	}
	counting := column("id", "int", "")
	counting.SetIdentity("auto_increment")
	table := func(name string, columns []*dbselectv1.ColumnDetails, indexes ...*dbselectv1.Index) *dbselectv1.RelationDetails {
		return dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Columns: columns, Indexes: indexes}.Build()
	}
	index := func(name string, columns ...string) *dbselectv1.Index {
		return dbselectv1.Index_builder{Name: new(name), Columns: columns}.Build()
	}
	read := table("t", []*dbselectv1.ColumnDetails{column("a", "int", ""), column("g", "int", "a * 2"), column("v", "varchar(20)", "")}, index("t_a", "a"), index("t_v", "v"))
	read.SetConstraints([]*dbselectv1.Constraint{dbselectv1.Constraint_builder{Name: new("t_ck"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new("a > 0")}.Build()})
	pointing := table("p", nil)
	pointing.SetConstraints([]*dbselectv1.Constraint{dbselectv1.Constraint_builder{
		Name: new("p_fk"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), ReferencedSchema: new("s"), ReferencedTable: new("t"), ReferencedColumns: []string{"a"},
	}.Build()})
	view := dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new("v"), Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), ViewQuery: new("SELECT s.f(a) FROM t")}.Build()
	retype := func(name, to string) *dbselectv1.SchemaChange {
		return alterTable("t", dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(name), DataType: new(to)}.Build()}.Build())
	}
	dropColumn := alterTable("t", dbselectv1.TableChange_builder{DropColumn: new("a")}.Build())
	dropIndex := func(name string) *dbselectv1.SchemaChange {
		return alterTable("t", dbselectv1.TableChange_builder{DropIndex: new(name)}.Build())
	}
	remade := func(name string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{ReplaceRoutine: dbselectv1.RoutineChange_builder{Id: new(name + "(integer)"), Name: new(name), Remake: new(true)}.Build()}.Build()
	}
	tests := map[string]struct {
		now, becomes []*dbselectv1.RelationDetails
		changes      []*dbselectv1.SchemaChange
		holding      Holding
		want         []string
	}{
		"a generated column reads the one dropped": {
			now: []*dbselectv1.RelationDetails{read}, changes: []*dbselectv1.SchemaChange{dropColumn},
			want: []string{"Dropping the column a of t is refused while the column g, which is generated from it, is there."},
		},
		"and goes too": {
			now: []*dbselectv1.RelationDetails{read}, becomes: []*dbselectv1.RelationDetails{table("t", nil)}, changes: []*dbselectv1.SchemaChange{dropColumn},
		},
		"what holds a column to its type": {
			now: []*dbselectv1.RelationDetails{read, pointing}, changes: []*dbselectv1.SchemaChange{retype("a", "bigint")}, holding: Holding{Generated: true, Indexed: true},
			want: []string{
				"A new type for the column a of t is refused while the column g, which is generated from it, is there.",
				"A new type for the column a of t is refused while the check t_ck is there.",
				"A new type for the column a of t is refused while the index t_a is there.",
				"A new type for the column a of t is refused while the foreign key p_fk is there.",
			},
		},
		"an index that goes first": {
			now: []*dbselectv1.RelationDetails{read}, changes: []*dbselectv1.SchemaChange{dropIndex("t_v"), retype("v", "int")}, holding: Holding{Indexed: true},
		},
		"a longer text in an index": {
			now: []*dbselectv1.RelationDetails{read}, changes: []*dbselectv1.SchemaChange{retype("v", "varchar(100)")}, holding: Holding{Indexed: true},
		},
		"a shorter text in an index": {
			now: []*dbselectv1.RelationDetails{read}, changes: []*dbselectv1.SchemaChange{retype("v", "varchar(5)")}, holding: Holding{Indexed: true},
			want: []string{"A new type for the column v of t is refused while the index t_v is there."},
		},
		"the key of a column that counts": {
			now:     []*dbselectv1.RelationDetails{table("t", []*dbselectv1.ColumnDetails{counting}, index("t_id", "id"))},
			becomes: []*dbselectv1.RelationDetails{table("t", []*dbselectv1.ColumnDetails{counting})}, changes: []*dbselectv1.SchemaChange{dropIndex("t_id")}, holding: Holding{Counting: true},
			want: []string{"Dropping the key of the column id of t is refused while the column is AUTO_INCREMENT."},
		},
		"a routine a view calls": {
			now: []*dbselectv1.RelationDetails{view}, changes: []*dbselectv1.SchemaChange{remade("f"), remade("t")}, holding: Holding{Routines: true},
			want: []string{"The routine f(integer) is dropped, which is refused while the view v calls it."},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if tc.becomes == nil {
				tc.becomes = tc.now
			}
			plan := &Blueprint{Now: &SchemaSnapshot{Schema: "s", Relations: tc.now}, Becomes: &SchemaSnapshot{Schema: "s", Relations: tc.becomes}}
			if got := Held(plan, tc.changes, tc.holding); !slices.Equal(got, tc.want) {
				t.Errorf("says %q, want %q", got, tc.want)
			}
		})
	}
}
