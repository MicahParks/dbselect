package enginetest

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Designing is a database for the suite of changes to many tables planned as one, as an ER diagram stages them.
// Setup makes, in Schema, dsn_live (id its primary key, note), dsn_gone (id its primary key), and dsn_refs (id its
// primary key, gone_id), its foreign key dsn_refs_gone_fk to dsn_gone.
type Designing struct {
	DB     engine.DB
	Schema string
	// Integer is the type of the tables' numbers.
	Integer string
	// Drop drops what a run before left, each statement let refuse.
	Drop, Setup []string
	// AddColumn adds the column extra to the table dsn_b, by a statement of another session.
	AddColumn string
	// Fold names an object as its unquoted name makes it: Oracle's upper case. Nil keeps the name as written.
	Fold func(string) string
}

type design struct {
	Designing
	comparer engine.SchemaComparer
}

func (d design) name(s string) string {
	if d.Fold == nil {
		return s
	}
	return d.Fold(s)
}

func (d design) names(list ...string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = d.name(s)
	}
	return out
}

func (d design) column(name string, nullable bool) *dbselectv1.ColumnSpec {
	return dbselectv1.ColumnSpec_builder{Name: new(d.name(name)), DataType: new(d.Integer), Nullable: new(nullable)}.Build()
}

// references is the foreign key of one column to a table's id.
func (d design) references(name, column, table string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{
		Name:              new(d.name(name)),
		Kind:              dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
		Columns:           d.names(column),
		ReferencedSchema:  new(d.Schema),
		ReferencedTable:   new(d.name(table)),
		ReferencedColumns: d.names("id"),
	}.Build()}.Build()
}

// create is a table of an id, its primary key, and the columns, then what follows.
func (d design) create(name string, columns []string, then ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
	specs := []*dbselectv1.ColumnSpec{d.column("id", false)}
	for _, c := range columns {
		specs = append(specs, d.column(c, true))
	}
	return dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{
		Name:  new(d.name(name)),
		Table: dbselectv1.TableSpec_builder{Columns: specs, PrimaryKey: d.names("id")}.Build(),
		Then:  then,
	}.Build()}.Build()
}

func (d design) alter(name string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new(d.name(name)), Changes: changes}.Build()}.Build()
}

func (d design) drop(name string) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{DropTable: new(d.name(name))}.Build()
}

func (d design) relation(t *testing.T, name string) *dbselectv1.RelationDetails {
	t.Helper()
	r, err := d.DB.Relation(t.Context(), d.Schema, d.name(name))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// changedSince is what ChangedSince says of each table: "dsn_b differs: column extra".
func (d design) changedSince(t *testing.T, changes []*dbselectv1.SchemaChange, was ...*dbselectv1.RelationDetails) []string {
	t.Helper()
	changed, err := engine.ChangedSince(t.Context(), d.DB, d.Schema, changes, dbselectv1.StagedAgainst_builder{Tables: was}.Build())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range changed {
		reason := strings.ToLower(strings.TrimPrefix(c.GetReason().String(), "CHANGED_TABLE_REASON_"))
		out = append(out, strings.TrimSuffix(c.GetName()+" "+reason+": "+strings.Join(c.GetDiffers(), ", "), ": "))
	}
	return out
}

// keys are the schema's foreign keys among the suite's tables: "dsn_a.b_id > dsn_b".
func (d design) keys(t *testing.T) []string {
	t.Helper()
	diagram, err := d.DB.(engine.SchemaDiagrammer).SchemaDiagram(t.Context(), d.Schema)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range diagram.GetForeignKeys() {
		if strings.HasPrefix(k.GetTable(), d.name("dsn_")) {
			out = append(out, k.GetTable()+"."+strings.Join(k.GetColumns(), ",")+" > "+k.GetReferencedTable())
		}
	}
	slices.Sort(out)
	return out
}

// assessed holds the engine to a rule for each change to a table that exists: each impact names its statements, the
// rename and the drop among them, and none is not known.
func (d design) assessed(t *testing.T, changes []*dbselectv1.SchemaChange) {
	t.Helper()
	if _, ok := d.DB.(engine.ImpactAssessor); !ok {
		return
	}
	tables, err := engine.AssessSchema(t.Context(), d.DB, d.Schema, changes, false)
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]bool{}
	for _, table := range tables {
		for _, c := range table.GetChanges() {
			said[table.GetName()+": "+c.GetChange()] = true
			if c.GetWork() == dbselectv1.TableWork_TABLE_WORK_UNSPECIFIED || c.GetBlocking() == dbselectv1.Blocking_BLOCKING_UNSPECIFIED {
				t.Errorf("%s: %s is not known: %s", table.GetName(), c.GetChange(), c.GetReason())
			}
		}
	}
	for _, want := range []string{d.name("dsn_live") + ": rename the table", d.name("dsn_gone") + ": drop the table"} {
		if !said[want] {
			t.Errorf("nothing is said of %q among %v", want, said)
		}
	}
	if len(tables) != 3 {
		t.Errorf("%d tables are assessed, want the three that exist", len(tables))
	}
}

// DesignSuite plans and applies changes to many tables as one: two new tables whose foreign keys make a cycle, a
// table that exists changed, renamed, and referencing one of them, and a table dropped with the key that references
// it. Then one that the database refuses midway, and one whose tables changed since it was staged.
func DesignSuite(t *testing.T, fixture Designing) {
	ctx := t.Context()
	d := design{Designing: fixture}
	drop := func() { Try(t, d.DB, d.Drop...) }
	drop()
	t.Cleanup(drop)
	Exec(t, d.DB, d.Setup...)
	var ok bool
	if d.comparer, ok = d.DB.(engine.SchemaComparer); !ok {
		t.Fatal("the engine plans no schema change")
	}

	// The changes come in an order that does not apply: keys before the tables they reference, a drop first.
	changes := []*dbselectv1.SchemaChange{
		d.drop("dsn_gone"),
		d.alter("dsn_live",
			dbselectv1.TableChange_builder{RenameTable: new(d.name("dsn_renamed"))}.Build(),
			d.references("dsn_live_a_fk", "a_id", "dsn_a"),
			dbselectv1.TableChange_builder{AddColumn: d.column("a_id", true)}.Build(),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: new(d.name("note")), NewName: new(d.name("remark"))}.Build()}.Build(),
		),
		d.create("dsn_a", []string{"b_id", "live_id", "self_id"},
			d.references("dsn_a_b_fk", "b_id", "dsn_b"),
			d.references("dsn_a_live_fk", "live_id", "dsn_live"),
			d.references("dsn_a_self_fk", "self_id", "dsn_a"),
		),
		d.create("dsn_b", []string{"a_id"}, d.references("dsn_b_a_fk", "a_id", "dsn_a")),
		d.alter("dsn_refs", dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{
			Name: new(d.name("dsn_refs_gone_fk")), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
		}.Build()}.Build()),
	}
	was := []*dbselectv1.RelationDetails{d.relation(t, "dsn_live"), d.relation(t, "dsn_gone"), d.relation(t, "dsn_refs")}
	if got := d.changedSince(t, changes, was...); len(got) > 0 {
		t.Fatalf("a schema nothing changed differs: %q", got)
	}
	d.assessed(t, changes)
	stmts, err := engine.PlanSchema(ctx, d.DB, d.Schema, changes)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := d.comparer.ApplyDDL(ctx, stmts); err != nil {
		t.Fatalf("%d of these applied:\n%s\n%v", applied, strings.Join(engine.Displays(stmts), "\n"), err)
	}
	a, b, renamed := d.name("dsn_a"), d.name("dsn_b"), d.name("dsn_renamed")
	want := []string{
		a + "." + d.name("b_id") + " > " + b,
		a + "." + d.name("live_id") + " > " + renamed,
		a + "." + d.name("self_id") + " > " + a,
		b + "." + d.name("a_id") + " > " + a,
		renamed + "." + d.name("a_id") + " > " + a,
	}
	if got := d.keys(t); !slices.Equal(got, want) {
		t.Fatalf("after these:\n%s\nthe keys are %q, want %q", strings.Join(engine.Displays(stmts), "\n"), got, want)
	}
	if got := columnNames(d.relation(t, "dsn_renamed")); !slices.Equal(got, d.names("id", "remark", "a_id")) {
		t.Errorf("dsn_renamed has %q", got)
	}
	if got := d.changedSince(t, changes[:1], was...); !slices.Equal(got, []string{d.name("dsn_gone") + " gone"}) {
		t.Errorf("a dropped table is %q", got)
	}

	t.Run("refused midway", func(t *testing.T) {
		// The table is made, then the column of a name dsn_b has is refused, so neither key is added.
		changes := []*dbselectv1.SchemaChange{
			d.alter("dsn_b",
				dbselectv1.TableChange_builder{AddColumn: d.column("id", true)}.Build(),
				d.references("dsn_b_c_fk", "a_id", "dsn_c"),
			),
			d.create("dsn_c", []string{"b_id"}, d.references("dsn_c_b_fk", "b_id", "dsn_b")),
		}
		stmts, err := engine.PlanSchema(ctx, d.DB, d.Schema, changes)
		var applied int
		if err == nil {
			applied, err = d.comparer.ApplyDDL(ctx, stmts)
		}
		if err == nil {
			t.Fatal("a second column of one name was added")
		}
		if d.DB.Describe(err) == nil {
			t.Errorf("the refusal is not the database's: %v", err)
		}
		_, made := d.DB.Relation(ctx, d.Schema, d.name("dsn_c"))
		if engine.Has(d.DB, dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL) {
			if applied != 0 || made == nil {
				t.Errorf("%d statements stay after %v, and reading dsn_c answers %v: nothing should", applied, err, made)
			}
			return
		}
		if applied != 1 || made != nil {
			t.Errorf("%d statements stay after %v, and reading dsn_c answers %v: its CREATE TABLE alone should", applied, err, made)
		}
		// The changes in their places: the column, dsn_b's key, dsn_c, and its key.
		if got := engine.AppliedChanges(changes, stmts, applied); !slices.Equal(got, []uint32{2}) {
			t.Errorf("the changes applied are %v, want dsn_c's creation alone", got)
		}
	})

	t.Run("changed since", func(t *testing.T) {
		was := d.relation(t, "dsn_b")
		changes := []*dbselectv1.SchemaChange{
			d.alter("dsn_b", dbselectv1.TableChange_builder{AddColumn: d.column("more", true)}.Build()),
			d.create("dsn_a", nil),
		}
		Exec(t, d.DB, d.AddColumn)
		got := d.changedSince(t, changes, was)
		if want := []string{b + " differs: column " + d.name("extra"), a + " exists"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func columnNames(r *dbselectv1.RelationDetails) []string {
	var out []string
	for _, c := range r.GetColumns() {
		out = append(out, c.GetName())
	}
	return out
}
