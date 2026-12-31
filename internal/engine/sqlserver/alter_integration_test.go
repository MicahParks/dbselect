package sqlserver

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// keptSQL is what the server holds of a column.
const keptSQL = `
SELECT CONCAT(TYPE_NAME(c.user_type_id) COLLATE DATABASE_DEFAULT, ' ', c.max_length, CASE c.is_nullable WHEN 1 THEN ' null' ELSE '' END, ' ' + NULLIF(c.collation_name, CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS SYSNAME)) COLLATE DATABASE_DEFAULT,
  CASE c.is_sparse WHEN 1 THEN ' sparse' ELSE '' END, ' ' + mc.masking_function COLLATE DATABASE_DEFAULT, ' ' + x.name COLLATE DATABASE_DEFAULT, CASE c.is_xml_document WHEN 1 THEN ' document' ELSE '' END, ' ' + dc.name COLLATE DATABASE_DEFAULT + dc.definition COLLATE DATABASE_DEFAULT, CASE c.is_identity WHEN 1 THEN ' identity' ELSE '' END)
FROM sys.columns c
LEFT JOIN sys.masked_columns mc ON mc.object_id = c.object_id AND mc.column_id = c.column_id
LEFT JOIN sys.xml_schema_collections x ON x.xml_collection_id = NULLIF(c.xml_collection_id, 0)
LEFT JOIN sys.default_constraints dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
WHERE c.object_id = OBJECT_ID('kept.t') AND c.name = @p1`

func TestAlterKeeps(t *testing.T) { eachServer(t, testAlterKeeps) }

func testAlterKeeps(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	drop := []string{"DROP TABLE IF EXISTS kept.t", "DROP TYPE IF EXISTS kept.[a phone]", "IF EXISTS (SELECT 1 FROM sys.xml_schema_collections WHERE name = 'shape') DROP XML SCHEMA COLLECTION kept.shape", "DROP SCHEMA IF EXISTS kept"}
	et.Exec(t, db, drop...)
	t.Cleanup(func() { et.Exec(t, db, drop...) })
	et.Exec(t, db, "CREATE SCHEMA kept", "CREATE TYPE kept.[a phone] FROM varchar(20)",
		`CREATE XML SCHEMA COLLECTION kept.shape AS N'<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema"><xsd:element name="a" type="xsd:string"/></xsd:schema>'`)
	read := func(t *testing.T, column string) string {
		t.Helper()
		var kept string
		if err := db.db.QueryRowContext(t.Context(), keptSQL, column).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(kept)
	}
	setup := []string{"DROP TABLE IF EXISTS kept.t", `CREATE TABLE kept.t (id INT IDENTITY, code VARCHAR(20) COLLATE Latin1_General_BIN2 NOT NULL CONSTRAINT my_code DEFAULT 'x',
		plain VARCHAR(20) DEFAULT 'p', few INT SPARSE, rare VARCHAR(10) COLLATE Latin1_General_BIN2 SPARSE, card VARCHAR(20) MASKED WITH (FUNCTION = 'partial(1,"it''s",0)'),
		phone kept.[a phone] NOT NULL, doc XML(DOCUMENT kept.shape))`}
	change := func(changes ...*dbselectv1.TableChange) []*dbselectv1.TableChange { return changes }
	et.Keeps(t, db, "kept", "t", setup, read, map[string]et.Kept{
		"a longer type": {Column: "code", Changes: change(et.Retype("code", "varchar(40)")), Want: "varchar 40 Latin1_General_BIN2 my_code('x')",
			Shows: "ALTER COLUMN [code] varchar(40) COLLATE Latin1_General_BIN2 NOT NULL"},
		"another type of text":       {Column: "code", Changes: change(et.Retype("code", "[sys].[nvarchar](40)")), Want: "nvarchar 80 Latin1_General_BIN2 my_code('x')"},
		"whether it takes NULL":      {Column: "code", Changes: change(et.SetNullable("code", true)), Want: "varchar 20 null Latin1_General_BIN2 my_code('x')"},
		"a type that is not text":    {Column: "code", Changes: change(et.Retype("code", "int"), et.SetDefault("code", "1")), Want: "int 4 my_code((1))"},
		"a type with a collation":    {Column: "code", Changes: change(et.Retype("code", "varchar(40) COLLATE Latin1_General_CI_AS")), Want: "varchar 40 Latin1_General_CI_AS my_code('x')"},
		"a default SQL Server named": {Column: "plain", Changes: change(et.Retype("plain", "varchar(40)")), Want: "varchar 40 null DF_t_plain('p')"},
		"a sparse column":            {Column: "few", Changes: change(et.Retype("few", "bigint")), Want: "bigint 8 null sparse", Shows: "[few] bigint SPARSE NULL"},
		"a sparse column of text":    {Column: "rare", Changes: change(et.Retype("rare", "varchar(30)")), Want: "varchar 30 null Latin1_General_BIN2 sparse"},
		"a mask": {Column: "card", Changes: change(et.Retype("card", "varchar(30)")), Want: `varchar 30 null partial(1, "it''s", 0)`,
			Shows: "MASKED WITH (FUNCTION = 'partial("},
		"a mask, by whether it takes NULL":       {Column: "card", Changes: change(et.SetNullable("card", false)), Want: `varchar 20 partial(1, "it''s", 0)`},
		"a customer's own type":                  {Column: "phone", Changes: change(et.SetNullable("phone", true)), Want: "a phone 20 null"},
		"a schema of XML":                        {Column: "doc", Changes: change(et.SetNullable("doc", false)), Want: "xml -1 shape document"},
		"an identity":                            {Column: "id", Changes: change(et.Retype("id", "bigint")), Want: "bigint 8 identity"},
		"after a rename":                         {Column: "note", Changes: change(et.RenameColumn("code", "note"), et.Retype("note", "varchar(40)")), Want: "varchar 40 Latin1_General_BIN2 my_code('x')"},
		"two changes to one column, and a third": {Column: "plain", Changes: change(et.Retype("plain", "varchar(40)"), et.SetDefault("plain", "'q'"), et.SetNullable("plain", false)), Want: "varchar 40 DF_t_plain('q')"},
	})
}

// A default is a constraint of its own, and the column is not dropped while it is there. A check stops the drop still.
func TestDropColumn(t *testing.T) { eachServer(t, testDropColumn) }

func testDropColumn(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	et.Exec(t, db, "DROP TABLE IF EXISTS dbo.drops", "CREATE TABLE dbo.drops (id INT, a INT DEFAULT 1, b INT CONSTRAINT [b's] DEFAULT 2, c INT CONSTRAINT checked DEFAULT 3 CHECK (c > 0), d INT DEFAULT 4, e INT)")
	t.Cleanup(func() { et.Exec(t, db, "DROP TABLE IF EXISTS dbo.drops") })
	drop := func(column string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{DropColumn: &column}.Build()
	}
	plan := func(changes ...*dbselectv1.TableChange) string {
		t.Helper()
		stmts, err := db.PlanAlter(t.Context(), "dbo", "drops", changes)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range stmts {
			out = append(out, s.Display)
		}
		return strings.Join(out, "\n")
	}
	if got, want := plan(drop("b"), drop("e")), "ALTER TABLE [dbo].[drops] DROP CONSTRAINT [b's];\nALTER TABLE [dbo].[drops] DROP COLUMN [b];\nALTER TABLE [dbo].[drops] DROP COLUMN [e];"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if n, err := alter(t.Context(), db, "drops", drop("a"), et.SetDefault("b", "5"), et.RenameColumn("b", "bb"), drop("bb"), et.SetDefault("e", "6"), drop("e"), et.SetDefault("d", ""), drop("d")); err != nil {
		t.Fatalf("%d applied: %v", n, err)
	}
	if n, err := alter(t.Context(), db, "drops", drop("c")); err == nil || n != 0 {
		t.Errorf("a column with a check: %d applied, %v", n, err)
	}
	r, err := db.Relation(t.Context(), "dbo", "drops")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetColumns()) != 2 || r.GetColumns()[1].GetName() != "c" || r.GetColumns()[1].GetDefaultValue() != "((3))" {
		t.Errorf("a refused drop took the default: %v", r.GetColumns())
	}
}
