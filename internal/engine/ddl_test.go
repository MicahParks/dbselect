package engine

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func column(name, dataType string, nullable bool, defaultValue string) *dbselectv1.ColumnSpec {
	return dbselectv1.ColumnSpec_builder{
		Name:         proto.String(name),
		DataType:     proto.String(dataType),
		Nullable:     proto.Bool(nullable),
		DefaultValue: proto.String(defaultValue),
	}.Build()
}

func TestAlterer(t *testing.T) {
	whole := Alterer{
		Dialect: numbered,
		Rel:     `"s"."t"`,
		Table:   "t",
		CreateIndex: func(name string, unique bool) string {
			return CreateIndex(unique) + numbered.Quote(name) + ` ON "s"."t"`
		},
		DropIndex:   func(name string) string { return "DROP INDEX " + numbered.Quote("s", name) },
		RenameTable: func(to string) string { return "RENAME TO " + numbered.Quote(to) },
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			return []string{"one for " + c.GetName(), "two for " + c.GetName()}, nil
		},
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			return "DROP CONSTRAINT " + numbered.Quote(c.GetName()), nil
		},
	}
	core := whole
	core.AlterColumn, core.DropConstraint = nil, nil

	alterColumn := dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("a"), Nullable: proto.Bool(true)}.Build()}.Build()
	foreignKey := dbselectv1.ConstraintSpec_builder{
		Name:              proto.String("t_owner"),
		Kind:              dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
		Columns:           []string{"owner"},
		ReferencedSchema:  proto.String("s"),
		ReferencedTable:   proto.String("people"),
		ReferencedColumns: []string{"id"},
		OnDelete:          proto.String("set null"),
	}.Build()
	constraint := func(spec *dbselectv1.ConstraintSpec) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddConstraint: spec}.Build()
	}
	check := dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String(" qty > 0 ")}.Build()
	index := func(name string, unique bool, columns ...string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: proto.String(name), Unique: proto.Bool(unique), Columns: columns}.Build()}.Build()
	}

	tests := map[string]struct {
		alterer     Alterer
		changes     []*dbselectv1.TableChange
		want        []string
		unsupported bool
		wantErr     bool
	}{
		"every change, in the order given": {
			alterer: whole,
			changes: []*dbselectv1.TableChange{
				dbselectv1.TableChange_builder{AddColumn: column("qty", " int ", false, " 0 ")}.Build(),
				dbselectv1.TableChange_builder{AddColumn: column("note", "text", true, "")}.Build(),
				dbselectv1.TableChange_builder{DropColumn: proto.String("old")}.Build(),
				dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("a"), NewName: proto.String("b c")}.Build()}.Build(),
				alterColumn,
				constraint(foreignKey),
				constraint(check),
				dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("t_old")}.Build()}.Build(),
				index("", true, "a", "b"),
				index("by_a", false, "a"),
				dbselectv1.TableChange_builder{DropIndex: proto.String("by_b")}.Build(),
				dbselectv1.TableChange_builder{RenameTable: proto.String("u")}.Build(),
			},
			want: []string{
				`ALTER TABLE "s"."t" ADD COLUMN "qty" int DEFAULT 0 NOT NULL;`,
				`ALTER TABLE "s"."t" ADD COLUMN "note" text;`,
				`ALTER TABLE "s"."t" DROP COLUMN "old";`,
				`ALTER TABLE "s"."t" RENAME COLUMN "a" TO "b c";`,
				`one for a;`,
				`two for a;`,
				`ALTER TABLE "s"."t" ADD CONSTRAINT "t_owner" FOREIGN KEY ("owner") REFERENCES "s"."people" ("id") ON DELETE SET NULL;`,
				`ALTER TABLE "s"."t" ADD CHECK (qty > 0);`,
				`ALTER TABLE "s"."t" DROP CONSTRAINT "t_old";`,
				`CREATE UNIQUE INDEX "t_a_b_idx" ON "s"."t" ("a", "b");`,
				`CREATE INDEX "by_a" ON "s"."t" ("a");`,
				`DROP INDEX "s"."by_b";`,
				`ALTER TABLE "s"."t" RENAME TO "u";`,
			},
		},
		"an engine that changes no column in place":    {alterer: core, changes: []*dbselectv1.TableChange{alterColumn}, unsupported: true},
		"an engine that adds no key to a table":        {alterer: core, changes: []*dbselectv1.TableChange{constraint(check)}, unsupported: true},
		"an engine that drops no key":                  {alterer: core, changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{DropConstraint: &dbselectv1.DropConstraint{}}.Build()}, unsupported: true},
		"an index that holds other columns":            {alterer: core, changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: proto.String("i"), Columns: []string{"a"}, Include: []string{"b", "c"}}.Build()}.Build()}, want: []string{`CREATE INDEX "i" ON "s"."t" ("a") INCLUDE ("b", "c");`}},
		"what such an engine does":                     {alterer: core, changes: []*dbselectv1.TableChange{index("i", false, "a")}, want: []string{`CREATE INDEX "i" ON "s"."t" ("a");`}},
		"nothing":                                      {alterer: whole, wantErr: true},
		"an empty change":                              {alterer: whole, changes: []*dbselectv1.TableChange{{}}, wantErr: true},
		"a column without a type":                      {alterer: whole, changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddColumn: column("a", " ", true, "")}.Build()}, wantErr: true},
		"a column without a name":                      {alterer: whole, changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddColumn: column("", "int", true, "")}.Build()}, wantErr: true},
		"a column changed in nothing":                  {alterer: whole, changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("a")}.Build()}.Build()}, wantErr: true},
		"an index of no column":                        {alterer: whole, changes: []*dbselectv1.TableChange{index("i", false)}, wantErr: true},
		"a foreign key that does something else":       {alterer: whole, changes: []*dbselectv1.TableChange{constraint(dbselectv1.ConstraintSpec_builder{Kind: foreignKey.GetKind().Enum(), Columns: []string{"a"}, ReferencedSchema: proto.String("s"), ReferencedTable: proto.String("p"), ReferencedColumns: []string{"id"}, OnDelete: proto.String("cascade; drop table p")}.Build())}, wantErr: true},
		"a foreign key of two columns to one":          {alterer: whole, changes: []*dbselectv1.TableChange{constraint(dbselectv1.ConstraintSpec_builder{Kind: foreignKey.GetKind().Enum(), Columns: []string{"a", "b"}, ReferencedSchema: proto.String("s"), ReferencedTable: proto.String("p"), ReferencedColumns: []string{"id"}}.Build())}, wantErr: true},
		"a check without a condition":                  {alterer: whole, changes: []*dbselectv1.TableChange{constraint(dbselectv1.ConstraintSpec_builder{Kind: check.GetKind().Enum()}.Build())}, wantErr: true},
		"a constraint of no kind the editor adds":      {alterer: whole, changes: []*dbselectv1.TableChange{constraint(dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION.Enum()}.Build())}, wantErr: true},
		"a statement of an earlier change is not kept": {alterer: whole, changes: []*dbselectv1.TableChange{index("i", false, "a"), {}}, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stmts, err := tt.alterer.Plan(tt.changes)
			if tt.unsupported || tt.wantErr {
				if err == nil || errors.Is(err, ErrUnsupported) != tt.unsupported || stmts != nil {
					t.Fatalf("stmts = %v, err = %v", stmts, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := Displays(stmts); !slices.Equal(got, tt.want) {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
		})
	}
}

func TestCreateTable(t *testing.T) {
	tests := map[string]struct {
		table   *dbselectv1.TableSpec
		want    string
		wantErr bool
	}{
		"columns and a key": {
			table: dbselectv1.TableSpec_builder{
				Columns:    []*dbselectv1.ColumnSpec{column("id", "integer", false, ""), column("label", "text", true, "'new'")},
				PrimaryKey: []string{"id"},
			}.Build(),
			want: "CREATE TABLE \"s\".\"t\" (\n  \"id\" integer NOT NULL,\n  \"label\" text DEFAULT 'new',\n  PRIMARY KEY (\"id\")\n);",
		},
		"no key": {
			table: dbselectv1.TableSpec_builder{Columns: []*dbselectv1.ColumnSpec{column("v", "text", true, "")}}.Build(),
			want:  "CREATE TABLE \"s\".\"t\" (\n  \"v\" text\n);",
		},
		"no column":             {table: &dbselectv1.TableSpec{}, wantErr: true},
		"a column with no type": {table: dbselectv1.TableSpec_builder{Columns: []*dbselectv1.ColumnSpec{column("v", "", true, "")}}.Build(), wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			st, err := numbered.CreateTable(`"s"."t"`, tt.table)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil || st.Display != tt.want || st.SQL+";" != st.Display {
				t.Errorf("got %q, %v", st.Display, err)
			}
		})
	}
	if got := DropTable(`"s"."t"`).Display; got != `DROP TABLE "s"."t";` {
		t.Errorf("drop = %q", got)
	}
}
