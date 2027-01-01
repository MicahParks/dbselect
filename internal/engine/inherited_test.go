package engine

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// TestPassOn holds the schema a change leaves to what the database makes of it in the tables that have their columns from
// the one changed.
func TestPassOn(t *testing.T) {
	t.Parallel()
	column := func(name, dataType, value string) *dbselectv1.ColumnDetails {
		return dbselectv1.ColumnDetails_builder{Name: new(name), DataType: new(dataType), DefaultValue: new(value)}.Build()
	}
	schema := func(columns ...*dbselectv1.ColumnDetails) *SchemaSnapshot {
		made := func(name string) dbselectv1.RelationDetails_builder {
			return dbselectv1.RelationDetails_builder{Schema: new("s"), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Columns: columns}
		}
		part, heir, past := made("part"), made("heir"), made("past")
		part.PartitionOf, heir.Inherits, past.HistoryOf = new("t"), []string{"t"}, new("t")
		part.Indexes = []*dbselectv1.Index{dbselectv1.Index_builder{Name: new("part_n"), Columns: []string{"n"}}.Build()}
		out := &SchemaSnapshot{Schema: "s"}
		for _, b := range []dbselectv1.RelationDetails_builder{made("t"), part, heir, past, made("other")} {
			out.Relations = append(out.Relations, b.Build())
		}
		return out
	}
	check := dbselectv1.ConstraintSpec_builder{Name: new("t_ck"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new("n > 0")}.Build()
	tests := map[string]struct {
		from   []*dbselectv1.ColumnDetails
		change *dbselectv1.TableChange
		want   string
	}{
		"a column made": {
			from:   []*dbselectv1.ColumnDetails{column("n", "int", ""), column("m", "text", "'x'")},
			change: dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: new("m"), DataType: new("text"), DefaultValue: new("'x'")}.Build()}.Build(),
			want:   "t: n int, m text 'x'; part: n int, m text 'x', part_n; heir: n int, m text 'x'; past: n int, m text; other: n int",
		},
		"a column dropped": {
			change: dbselectv1.TableChange_builder{DropColumn: new("n")}.Build(),
			want:   "t: ; part: ; heir: ; past: ; other: n int",
		},
		"a new type": {
			from:   []*dbselectv1.ColumnDetails{column("n", "bigint", "")},
			change: dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("n"), DataType: new("bigint")}.Build()}.Build(),
			want:   "t: n bigint; part: n bigint, part_n; heir: n bigint; past: n bigint; other: n int",
		},
		"a check": {
			from:   []*dbselectv1.ColumnDetails{column("n", "int", "")},
			change: dbselectv1.TableChange_builder{AddConstraint: check}.Build(),
			want:   "t: n int, t_ck; part: n int, part_n, t_ck; heir: n int, t_ck; past: n int; other: n int",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			from := schema(tc.from...)
			from.Relations[0].SetConstraints([]*dbselectv1.Constraint{dbselectv1.Constraint_builder{Name: new("t_ck"), Kind: check.GetKind().Enum(), Check: new(check.GetCheck())}.Build()})
			var got []string
			for _, r := range becomes(Comparison{}, from, schema(column("n", "int", "")), []*dbselectv1.SchemaChange{alterTable("t", tc.change)}).Relations {
				var parts []string
				for _, c := range r.GetColumns() {
					parts = append(parts, strings.TrimSpace(c.GetName()+" "+c.GetDataType()+" "+c.GetDefaultValue()))
				}
				for _, i := range r.GetIndexes() {
					parts = append(parts, i.GetName())
				}
				for _, c := range r.GetConstraints() {
					parts = append(parts, c.GetName())
				}
				got = append(got, r.GetName()+": "+strings.Join(parts, ", "))
			}
			if got := strings.Join(got, "; "); got != tc.want {
				t.Errorf("leaves %q, want %q", got, tc.want)
			}
		})
	}
}
