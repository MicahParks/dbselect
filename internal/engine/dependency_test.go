package engine

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	aTable    = dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE
	aView     = dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW
	aKey      = dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	aForeign  = dbselectv1.DependencyKind_DEPENDENCY_KIND_FOREIGN_KEY
	anIndex   = dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
	aKeptView = dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW
)

// recordedDB answers every list with the same dependents.
type recordedDB struct {
	DB
	dependents []*dbselectv1.DependencyObject
	routines   []*dbselectv1.RoutineDetails
}

func (d *recordedDB) Routines(context.Context, string) ([]*dbselectv1.RoutineDetails, error) {
	return d.routines, nil
}

func (d *recordedDB) Routine(context.Context, string, string) (*dbselectv1.RoutineDetails, error) {
	return nil, ErrRoutineNotFound
}

func (d *recordedDB) Dependencies(_ context.Context, q DependencyQuery) (*dbselectv1.DependencyLevel, error) {
	level := &dbselectv1.DependencyLevel{}
	for _, o := range d.dependents {
		level.SetDependencies(append(level.GetDependencies(), dbselectv1.Dependency_builder{Object: o}.Build()))
	}
	return level, nil
}

func dropping(table string) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{DropTable: proto.String(table)}.Build()
}

func altering(table string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: proto.String(table), Changes: changes}.Build()}.Build()
}

func TestAssessDependents(t *testing.T) {
	dependents := []*dbselectv1.DependencyObject{
		PartObject(aKey, "app", "orders", "orders_pkey"),
		PartObject(anIndex, "app", "orders", "orders_idx"),
		PartObject(aForeign, "app", "lines", "lines_fk"),
		dbselectv1.DependencyObject_builder{Kind: aView.Enum(), Schema: proto.String("app"), Name: proto.String("totals")}.Build(),
		dbselectv1.DependencyObject_builder{Kind: aKeptView.Enum(), Schema: proto.String("app"), Name: proto.String("kept")}.Build(),
		dbselectv1.DependencyObject_builder{Kind: aView.Enum(), Schema: proto.String("other"), Name: proto.String("totals")}.Build(),
	}
	column := dbselectv1.TableChange_builder{DropColumn: proto.String("total")}.Build()
	retype := dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("total"), DataType: proto.String("bigint")}.Build()}.Build()
	key := dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("lines_fk"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum()}.Build()}.Build()
	view := func(name string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{DropView: proto.String(name)}.Build()
	}
	routines := []*dbselectv1.RoutineDetails{
		dbselectv1.RoutineDetails_builder{Id: proto.String("tally(integer)"), Name: proto.String("tally"), Kind: dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION.Enum()}.Build(),
	}
	routine := func(id string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{DropRoutine: proto.String(id)}.Build()
	}
	replaced := func(remake bool) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{ReplaceRoutine: dbselectv1.RoutineChange_builder{Id: proto.String("tally(integer)"), Remake: proto.Bool(remake)}.Build()}.Build()
	}
	everything := "app.totals other.totals app.kept orders_pkey lines_fk orders_idx"
	tests := map[string]struct {
		changes []*dbselectv1.SchemaChange
		want    []string
	}{
		"a dropped table keeps what is on it": {[]*dbselectv1.SchemaChange{dropping("orders")}, []string{"0/0 orders: app.totals other.totals app.kept orders_pkey lines_fk orders_idx"}},
		"what another change drops is left out": {[]*dbselectv1.SchemaChange{dropping("orders"), view("totals"), view("kept"), altering("lines", key)},
			[]string{"0/0 orders: other.totals orders_pkey orders_idx", "1/0 totals: other.totals", "2/0 kept: other.totals"}},
		"and what is on a table another drops": {[]*dbselectv1.SchemaChange{dropping("orders"), dropping("lines")},
			[]string{"0/0 orders: app.totals other.totals app.kept orders_pkey orders_idx", "1/0 lines: app.totals other.totals app.kept lines_fk"}},
		"a column dropped, and one given a type": {[]*dbselectv1.SchemaChange{altering("orders", column, retype)},
			[]string{"0/0 orders.total: app.totals other.totals app.kept orders_pkey lines_fk orders_idx", "0/1 orders.total bigint: app.totals other.totals app.kept orders_pkey lines_fk orders_idx"}},
		"nothing dropped or retyped":             {[]*dbselectv1.SchemaChange{altering("orders", key)}, nil},
		"a dropped routine, by its id":           {[]*dbselectv1.SchemaChange{routine("tally(integer)")}, []string{"0/0 tally: " + everything}},
		"a routine dropped to be made again":     {[]*dbselectv1.SchemaChange{replaced(true)}, []string{"0/0 tally: " + everything}},
		"one replaced where it is, and one gone": {[]*dbselectv1.SchemaChange{replaced(false), routine("lost()")}, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			out, err := AssessDependents(t.Context(), &recordedDB{dependents: dependents, routines: routines}, "app", tt.changes)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range out {
				line := strings.TrimRight(strings.Trim(c.GetObject().GetName()+"."+c.GetColumn(), ".")+" "+c.GetDataType(), " ") + ":"
				for _, d := range c.GetLevel().GetDependencies() {
					o := d.GetObject()
					if o.GetTable() == "" {
						line += " " + o.GetSchema() + "." + o.GetName()
					} else {
						line += " " + o.GetName()
					}
				}
				got = append(got, string(rune('0'+c.GetChange()))+"/"+string(rune('0'+c.GetPart()))+" "+line)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

func TestNameScan(t *testing.T) {
	scan := NameScan{Syntax: sqlsplit.PostgreSQL, Same: func(n sqlsplit.Name, want string) bool {
		return n.Text == want || !n.Quoted && strings.EqualFold(n.Text, want)
	}}
	object := dbselectv1.DependencyObject_builder{Kind: aTable.Enum(), Schema: proto.String("app"), Name: proto.String("orders")}.Build()
	here := func(schema string) bool { return schema == "app" }
	tests := map[string]struct {
		text   string
		bare   func(string) bool
		column string
		want   string
	}{
		"named with its schema":             {"SELECT * FROM app.orders", nil, "", "found"},
		"in another schema":                 {"SELECT * FROM other.orders", here, "", ""},
		"bare, where its schema is reached": {"SELECT * FROM Orders", here, "", "found"},
		"bare, where it is not":             {"SELECT * FROM orders", nil, "", ""},
		"in a string":                       {"SELECT 'app.orders'", here, "", ""},
		"in a comment":                      {"SELECT 1 -- app.orders\n/* app.orders */", here, "", ""},
		"part of a longer name":             {"SELECT * FROM app.orders_old, app.all_orders", here, "", ""},
		"with a column":                     {"SELECT o.total FROM app.orders o", nil, "total", "found total"},
		"without that column":               {"SELECT o.id FROM app.orders o", nil, "total", ""},
		"a function of the column's name":   {"SELECT total(1) FROM app.orders o", nil, "total", ""},
		"the columns it names":              {"SELECT id, total FROM app.orders o", nil, "", "found id,total"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var got string
			for _, d := range scan.NamedIn([]Text{{Object: object, Text: tt.text, Bare: tt.bare}}, object, []string{"id", "total"}, tt.column) {
				if d.GetEvidence() != dbselectv1.DependencyEvidence_DEPENDENCY_EVIDENCE_NAMED {
					t.Errorf("evidence = %v", d.GetEvidence())
				}
				got = strings.TrimSpace("found " + strings.Join(d.GetColumns(), ","))
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
