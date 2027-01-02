package sqlserver

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMadeAgain: a view, a trigger, an index, and a constraint that a change makes again keep what no definition of
// theirs says, and a view that was renamed is the one that changes.
func TestMadeAgain(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := []string{"DROP VIEW IF EXISTS again_v, again_was, again_i", "DROP TABLE IF EXISTS again_t, again_p"}
		et.Exec(t, db, drop...)
		t.Cleanup(func() { et.Exec(t, db, drop...) })
		// The settings of a module are those of the batch that holds its statement.
		under := func(sql string) string {
			return "EXEC ('SET ANSI_NULLS OFF; SET QUOTED_IDENTIFIER OFF; EXEC (''" + strings.ReplaceAll(sql, "'", "''''") + "'')')"
		}
		described := func(kind, name string) string {
			return "EXEC sp_addextendedproperty 'MS_Description', 'kept', 'SCHEMA', 'dbo', 'TABLE', 'again_t', '" + kind + "', '" + name + "'"
		}
		et.Exec(t, db,
			"CREATE TABLE again_p (id INT PRIMARY KEY)",
			"CREATE TABLE again_t (id INT NOT NULL, p INT CONSTRAINT again_d DEFAULT 1, note VARCHAR(20), made INT DEFAULT 1, CONSTRAINT again_pk PRIMARY KEY (id), "+
				"CONSTRAINT again_c CHECK (p > 0), CONSTRAINT again_f FOREIGN KEY (p) REFERENCES again_p (id))",
			"CREATE INDEX again_x ON again_t (note)",
			under(`CREATE VIEW again_was AS SELECT id, "text" AS said FROM dbo.again_t WHERE note <> NULL`),
			"EXEC sp_rename 'again_was', 'again_v'",
			"CREATE VIEW again_was AS SELECT 1 AS other",
			under(`CREATE TRIGGER again_first ON again_t AFTER UPDATE, DELETE AS SET NOCOUNT ON`),
			"CREATE TRIGGER again_last ON again_t AFTER UPDATE AS SET NOCOUNT ON",
			"CREATE TRIGGER again_other ON again_t AFTER UPDATE AS SET NOCOUNT ON",
			"EXEC sp_settriggerorder 'again_first', 'First', 'UPDATE'",
			"EXEC sp_settriggerorder 'again_last', 'Last', 'UPDATE'",
			"EXEC sp_settriggerorder 'again_first', 'Last', 'DELETE'",
			described("TRIGGER", "again_first"), described("INDEX", "again_x"), described("CONSTRAINT", "again_pk"), described("CONSTRAINT", "again_c"),
			described("CONSTRAINT", "again_f"), described("CONSTRAINT", "again_d"),
			// Its default has a name that the server made up.
			"DECLARE @made SYSNAME = (SELECT name FROM sys.default_constraints WHERE parent_object_id = OBJECT_ID('again_t') AND name <> 'again_d'); "+
				"EXEC sp_addextendedproperty 'MS_Description', 'kept', 'SCHEMA', 'dbo', 'TABLE', 'again_t', 'CONSTRAINT', @made",
			"CREATE VIEW again_i WITH SCHEMABINDING AS SELECT id, note FROM dbo.again_t",
			"CREATE UNIQUE CLUSTERED INDEX again_ix ON again_i (id)",
			"CREATE STATISTICS again_s ON again_i (note, id) WITH NORECOMPUTE", "CREATE STATISTICS again_gone ON again_i (note)",
			"EXEC sp_addextendedproperty 'MS_Description', 'kept', 'SCHEMA', 'dbo', 'VIEW', 'again_i', 'INDEX', 'again_ix'",
			"EXEC sp_addextendedproperty 'Number', 5, 'SCHEMA', 'dbo', 'VIEW', 'again_i', 'INDEX', 'again_ix'",
		)
		change := func(table string, changes ...*dbselectv1.TableChange) {
			t.Helper()
			if _, err := alter(t.Context(), db, table, changes...); err != nil {
				t.Fatal(err)
			}
		}
		expect := func(what, query, want string) {
			t.Helper()
			if got := one(t, db, query); got != want {
				t.Errorf("%s: %q, want %q", what, got, want)
			}
		}
		const under2 = "SELECT CONCAT(uses_ansi_nulls, uses_quoted_identifier) FROM sys.sql_modules WHERE object_id = OBJECT_ID("
		query := func(sql string) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{SetViewQuery: new(sql)}.Build()
		}

		r, err := db.Relation(t.Context(), "dbo", "again_v")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(r.GetDefinition(), "CREATE VIEW [dbo].[again_v] AS") {
			t.Errorf("a renamed view is %q", r.GetDefinition())
		}
		change("again_v", query(`SELECT id, "words" AS said FROM dbo.again_t WHERE note <> NULL`))
		expect("the view changed", "SELECT CONCAT(OBJECT_DEFINITION(OBJECT_ID('again_v')), OBJECT_DEFINITION(OBJECT_ID('again_was')))",
			`CREATE VIEW [dbo].[again_v] AS`+"\n"+`SELECT id, "words" AS said FROM dbo.again_t WHERE note <> NULLCREATE VIEW again_was AS SELECT 1 AS other`)
		expect("the view's settings", under2+"'again_v')", "00")
		change("again_was", query("SELECT 2 AS other"))
		expect("the settings after it", under2+"'again_was')", "11")
		change("again_i", query("SELECT id, note, p FROM dbo.again_t"))
		expect("the view's index", "SELECT STRING_AGG(CONCAT(name, ' ', CONVERT(VARCHAR(10), SQL_VARIANT_PROPERTY(value, 'BaseType')), ' ', CONVERT(VARCHAR(10), value)), ', ') WITHIN GROUP (ORDER BY name) "+
			"FROM sys.extended_properties WHERE class = 7 AND major_id = OBJECT_ID('again_i')", "MS_Description varchar kept, Number int 5")
		const statistics = "SELECT STRING_AGG(CONCAT(s.name, ' ', s.no_recompute, ' ', COL_NAME(c.object_id, c.column_id)), ', ') WITHIN GROUP (ORDER BY s.name, c.stats_column_id) " +
			"FROM sys.stats s JOIN sys.stats_columns c ON c.object_id = s.object_id AND c.stats_id = s.stats_id WHERE s.user_created = 1 AND s.object_id = OBJECT_ID('again_i')"
		expect("the view's statistics", statistics, "again_gone 0 note, again_s 1 note, again_s 1 id")
		change("again_i", query("SELECT id, p FROM dbo.again_t"))
		expect("the view's statistics, without their column", statistics, "NULL")

		const order = "SELECT CONCAT(OBJECTPROPERTY(OBJECT_ID('again_first'), 'ExecIsFirstUpdateTrigger'), OBJECTPROPERTY(OBJECT_ID('again_first'), 'ExecIsLastDeleteTrigger'), " +
			"OBJECTPROPERTY(OBJECT_ID('again_last'), 'ExecIsLastUpdateTrigger'))"
		change("again_t", et.ReplaceTrigger("again_first", "CREATE TRIGGER again_first ON again_t AFTER UPDATE, DELETE AS BEGIN SET NOCOUNT ON; END"))
		expect("the order of the triggers", order, "111")
		expect("the trigger's settings", under2+"'again_first')", "00")
		expect("the trigger's description", "SELECT CONVERT(VARCHAR(10), value) FROM sys.extended_properties WHERE major_id = OBJECT_ID('again_first')", "kept")
		// One whose statement gives it another name is still that one, and another trigger's name is not for it to take.
		change("again_t", et.ReplaceTrigger("again_first", "CREATE TRIGGER again_named ON again_t AFTER UPDATE, DELETE AS SET NOCOUNT ON"))
		expect("the order of a trigger renamed", strings.ReplaceAll(order, "again_first", "again_named"), "111")
		expect("its settings", under2+"'again_named')", "00")
		expect("its description", "SELECT CONVERT(VARCHAR(10), value) FROM sys.extended_properties WHERE major_id = OBJECT_ID('again_named')", "kept")
		if _, err := alter(t.Context(), db, "again_t", et.ReplaceTrigger("again_named", "CREATE OR ALTER TRIGGER again_other ON again_t AFTER UPDATE AS SET NOCOUNT OFF")); err == nil || !strings.Contains(err.Error(), "named again_other, so nothing was changed") {
			t.Errorf("a trigger that takes another's name: %v", err)
		}
		expect("both triggers", "SELECT CONCAT(OBJECT_DEFINITION(OBJECT_ID('again_named')), OBJECT_DEFINITION(OBJECT_ID('again_other')))",
			"CREATE TRIGGER again_named ON again_t AFTER UPDATE, DELETE AS SET NOCOUNT ONCREATE TRIGGER again_other ON again_t AFTER UPDATE AS SET NOCOUNT ON")
		on := func(name string, enabled bool) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new(name), Enabled: new(enabled)}.Build()}.Build()
		}
		change("again_t", et.ReplaceTrigger("again_named", "CREATE TRIGGER again_first ON again_t AFTER UPDATE, DELETE AS SET NOCOUNT ON"), on("again_named", false))
		expect("a trigger renamed that was off", "SELECT STRING_AGG(CONCAT(name, is_disabled), ' ') WITHIN GROUP (ORDER BY name) FROM sys.triggers WHERE parent_id = OBJECT_ID('again_t')", "again_first1 again_last0 again_other0")
		// One that no longer answers an event has no place in it.
		change("again_t", et.ReplaceTrigger("again_last", "CREATE TRIGGER again_last ON again_t AFTER INSERT AS SET NOCOUNT ON"))
		expect("the order where the event is gone", order, "110")

		key := func(name string, kind dbselectv1.ConstraintKind, more func(*dbselectv1.ConstraintSpec)) *dbselectv1.TableChange {
			c := dbselectv1.ConstraintSpec_builder{Name: new(name), Kind: kind.Enum()}.Build()
			more(c)
			return dbselectv1.TableChange_builder{AddConstraint: c}.Build()
		}
		gone := func(name string, kind dbselectv1.ConstraintKind) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(name), Kind: kind.Enum()}.Build()}.Build()
		}
		const primary, check, foreign = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK, dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
		change("again_t", gone("again_pk", primary), gone("again_c", check), gone("again_f", foreign), dbselectv1.TableChange_builder{DropIndex: new("again_x")}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("p"), DefaultValue: new("2")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("made"), DataType: new("bigint")}.Build()}.Build(),
			key("again_pk", primary, func(c *dbselectv1.ConstraintSpec) { c.SetColumns([]string{"id"}) }),
			key("again_c", check, func(c *dbselectv1.ConstraintSpec) { c.SetCheck("p > 1") }),
			key("again_f", foreign, func(c *dbselectv1.ConstraintSpec) {
				c.SetColumns([]string{"p"})
				c.SetReferencedSchema("dbo")
				c.SetReferencedTable("again_p")
				c.SetReferencedColumns([]string{"id"})
				c.SetOnDelete("CASCADE")
			}),
			dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("again_x"), Columns: []string{"note", "id"}}.Build()}.Build())
		expect("what is described", "SELECT STRING_AGG(name, ', ') WITHIN GROUP (ORDER BY name) FROM (SELECT o.name FROM sys.extended_properties p JOIN sys.objects o ON o.object_id = p.major_id "+
			"WHERE p.class = 1 AND o.parent_object_id = OBJECT_ID('again_t') AND p.value = 'kept' UNION ALL SELECT i.name FROM sys.extended_properties p "+
			"JOIN sys.indexes i ON i.object_id = p.major_id AND i.index_id = p.minor_id WHERE p.class = 7 AND p.major_id = OBJECT_ID('again_t')) x", "again_c, again_d, again_f, again_first, again_pk, again_x, DF_again_t_made")
	})
}

// TestTriggerOfAnotherSchema: a trigger whose definition names no schema stays on its table as it changes, though the
// login's own schema has a table of the same name.
func TestTriggerOfAnotherSchema(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := []string{"DROP TABLE IF EXISTS again_s.bare_t, dbo.bare_t", "DROP USER IF EXISTS again_u", "DROP SCHEMA IF EXISTS again_s"}
		et.Exec(t, db, drop...)
		t.Cleanup(func() { et.Exec(t, db, drop...) })
		et.Exec(t, db, "CREATE SCHEMA again_s", "CREATE USER again_u WITHOUT LOGIN WITH DEFAULT_SCHEMA = again_s", "ALTER ROLE db_ddladmin ADD MEMBER again_u",
			"CREATE TABLE again_s.bare_t (id INT)", "CREATE TABLE dbo.bare_t (id INT)",
			"EXECUTE AS USER = 'again_u'; EXEC ('CREATE TRIGGER bare_g ON bare_t AFTER INSERT AS SET NOCOUNT ON'); REVERT")
		r, err := db.Relation(t.Context(), "again_s", "bare_t")
		if err != nil {
			t.Fatal(err)
		}
		for _, change := range []*dbselectv1.TableChange{
			et.ReplaceTrigger("bare_g", strings.Replace(r.GetTriggers()[0].GetDefinition(), "ON bare_t AFTER INSERT", "ON bare_t AFTER UPDATE", 1)),
			dbselectv1.TableChange_builder{AddTrigger: new("CREATE TRIGGER bare_h ON bare_t AFTER UPDATE AS SET NOCOUNT ON")}.Build(),
		} {
			if err := et.AlterAs(t.Context(), db, "again_s", "bare_t", change); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := one(t, db, "SELECT STRING_AGG(CONCAT(t.name, ' ', OBJECT_SCHEMA_NAME(t.parent_id), ' ', e.type_desc COLLATE DATABASE_DEFAULT), ', ') WITHIN GROUP (ORDER BY t.name) "+
			"FROM sys.triggers t JOIN sys.trigger_events e ON e.object_id = t.object_id WHERE OBJECT_NAME(t.parent_id) = 'bare_t'"), "bare_g again_s UPDATE, bare_h again_s UPDATE"; got != want {
			t.Errorf("the triggers are %s, want %s", got, want)
		}
	})
}
