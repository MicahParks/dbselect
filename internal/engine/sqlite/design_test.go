package sqlite

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestDesign(t *testing.T) {
	path := filepath.Join(t.TempDir(), "design.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	enginetest.DesignSuite(t, enginetest.Designing{
		DB:      open(t, path, false),
		Schema:  Schema,
		Integer: "INTEGER",
		Setup: []string{
			"CREATE TABLE dsn_live (id INTEGER PRIMARY KEY, note TEXT)",
			"CREATE TABLE dsn_gone (id INTEGER PRIMARY KEY)",
			"CREATE TABLE dsn_refs (id INTEGER PRIMARY KEY, gone_id INTEGER CONSTRAINT dsn_refs_gone_fk REFERENCES dsn_gone (id))",
			"INSERT INTO dsn_gone VALUES (1)",
			"INSERT INTO dsn_refs VALUES (1, 1)",
		},
		AddColumn: "ALTER TABLE dsn_b ADD COLUMN extra INTEGER",
	})
}

// TestPlanKeyedTable makes a new table with its keys declared, where a table that exists is made again.
func TestPlanKeyedTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keyed.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, path, false)
	key := func(column, table string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{
			Kind:              dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
			Columns:           []string{column},
			ReferencedSchema:  proto.String(Schema),
			ReferencedTable:   proto.String(table),
			ReferencedColumns: []string{"id"},
		}.Build()}.Build()
	}
	create := func(name, column, references string) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{
			Name: proto.String(name),
			Table: dbselectv1.TableSpec_builder{
				Columns: []*dbselectv1.ColumnSpec{
					dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("INTEGER")}.Build(),
					dbselectv1.ColumnSpec_builder{Name: proto.String(column), DataType: proto.String("INTEGER"), Nullable: proto.Bool(true)}.Build(),
				},
				PrimaryKey: []string{"id"},
			}.Build(),
			Then: []*dbselectv1.TableChange{key(column, references)},
		}.Build()}.Build()
	}
	stmts, err := engine.PlanSchema(t.Context(), db, Schema, []*dbselectv1.SchemaChange{create("a", "b_id", "b"), create("b", "a_id", "a")})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"CREATE TABLE \"main\".\"a\" (\n  \"id\" INTEGER NOT NULL,\n  \"b_id\" INTEGER,\n  PRIMARY KEY (\"id\"),\n  FOREIGN KEY (\"b_id\") REFERENCES \"b\" (\"id\")\n);",
		"CREATE TABLE \"main\".\"b\" (\n  \"id\" INTEGER NOT NULL,\n  \"a_id\" INTEGER,\n  PRIMARY KEY (\"id\"),\n  FOREIGN KEY (\"a_id\") REFERENCES \"a\" (\"id\")\n);",
	}
	if got := engine.Displays(stmts); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if _, err := db.ApplyDDL(t.Context(), stmts); err != nil {
		t.Fatal(err)
	}
}
