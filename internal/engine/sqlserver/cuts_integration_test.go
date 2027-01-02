package sqlserver

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCutChanges ends each change of what SQL Server replaces at each of its messages.
func TestCutChanges(t *testing.T) { eachOwned(t, testCutChanges) }

func testCutChanges(t *testing.T, _, raw string) {
	const (
		primary = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
		unique  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
		foreign = dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
		check   = dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
	)
	direct := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "sa", "Dbselect-sa-1")).(*DB)
	lines := func(t *testing.T, query string) []string {
		t.Helper()
		var out []string
		err := direct.each(context.WithoutCancel(t.Context()), query, nil, func(rows *sql.Rows) error {
			var line sql.NullString
			if err := rows.Scan(&line); err != nil {
				return err
			}
			out = append(out, line.String)
			return nil
		})
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return out
	}
	alter := func(table string, changes ...*dbselectv1.TableChange) func(context.Context, engine.DB) error {
		return func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, "dbo", table, changes...)
		}
	}
	trigger := func(name, definition string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: new(name), Definition: new(definition)}.Build()}.Build()
	}
	enginetest.CutAtEach(t, enginetest.Cuts{
		Driver: Driver{}, URL: raw,
		Make: func(t *testing.T) {
			enginetest.Exec(t, direct, "DROP VIEW IF EXISTS cuts_v", "DROP TABLE IF EXISTS cuts_t, cuts_p",
				"CREATE TABLE cuts_p (a INT NOT NULL CONSTRAINT cuts_p_k PRIMARY KEY, b INT NOT NULL CONSTRAINT cuts_p_b UNIQUE)",
				"CREATE TABLE cuts_t (id INT NOT NULL CONSTRAINT cuts_k PRIMARY KEY, a INT NOT NULL CONSTRAINT cuts_u UNIQUE, b INT NOT NULL, note VARCHAR(40), CONSTRAINT cuts_c CHECK (a > 0), CONSTRAINT cuts_f FOREIGN KEY (b) REFERENCES cuts_p (a) ON DELETE CASCADE)",
				"CREATE INDEX cuts_i ON cuts_t (note)", "INSERT INTO cuts_p VALUES (1, 1)", "INSERT INTO cuts_t VALUES (1, 2, 1, 'x')",
				"CREATE TRIGGER cuts_g ON cuts_t AFTER INSERT AS SET NOCOUNT ON", "EXEC sp_settriggerorder 'cuts_g', 'First', 'INSERT'",
				"EXEC sp_addextendedproperty 'MS_Description', 'kept', 'SCHEMA', 'dbo', 'TABLE', 'cuts_t', 'TRIGGER', 'cuts_g'",
				"CREATE VIEW cuts_v WITH SCHEMABINDING AS SELECT id, a, note FROM dbo.cuts_t WHERE a > 1",
				"CREATE UNIQUE CLUSTERED INDEX cuts_vi ON cuts_v (id)", "CREATE INDEX cuts_vn ON cuts_v (note) WITH (FILLFACTOR = 70)",
				"CREATE STATISTICS cuts_vs ON cuts_v (note, a)",
				"CREATE TRIGGER cuts_vg ON cuts_v INSTEAD OF INSERT AS SET NOCOUNT ON", "DISABLE TRIGGER cuts_vg ON cuts_v",
				"GRANT SELECT ON cuts_v (id, note) TO dbselect_plain", "GRANT INSERT ON cuts_v TO dbselect_plain",
				"EXEC sp_addextendedproperty 'MS_Description', 'view', 'SCHEMA', 'dbo', 'VIEW', 'cuts_v'",
				"EXEC sp_addextendedproperty 'MS_Description', 'column', 'SCHEMA', 'dbo', 'VIEW', 'cuts_v', 'COLUMN', 'note'",
			)
		},
		Look: func(t *testing.T) string {
			var out []string
			for _, query := range []string{
				"SELECT CONCAT(OBJECT_NAME(object_id), ' ', OBJECT_DEFINITION(object_id)) FROM sys.sql_modules WHERE OBJECT_NAME(object_id) LIKE 'cuts%' ORDER BY 1",
				"SELECT CONCAT(OBJECT_NAME(i.object_id), ' ', i.name, ' ', i.type_desc COLLATE DATABASE_DEFAULT, i.is_unique, i.is_primary_key, i.fill_factor, i.is_disabled, (SELECT STRING_AGG(COL_NAME(c.object_id, c.column_id), ',') WITHIN GROUP (ORDER BY c.index_column_id) FROM sys.index_columns c WHERE c.object_id = i.object_id AND c.index_id = i.index_id)) FROM sys.indexes i WHERE OBJECT_NAME(i.object_id) LIKE 'cuts%' ORDER BY 1",
				"SELECT CONCAT(name, ' ', definition) FROM sys.check_constraints WHERE name LIKE 'cuts%'",
				"SELECT CONCAT(f.name, ' ', f.delete_referential_action_desc COLLATE DATABASE_DEFAULT, f.is_not_trusted, f.is_disabled, COL_NAME(c.referenced_object_id, c.referenced_column_id)) FROM sys.foreign_keys f JOIN sys.foreign_key_columns c ON c.constraint_object_id = f.object_id WHERE f.name LIKE 'cuts%'",
				"SELECT CONCAT(t.name, t.is_disabled, e.type_desc COLLATE DATABASE_DEFAULT, e.is_first, e.is_last) FROM sys.triggers t JOIN sys.trigger_events e ON e.object_id = t.object_id WHERE t.name LIKE 'cuts%' ORDER BY 1",
				"SELECT CONCAT(OBJECT_NAME(major_id), ' ', class_desc COLLATE DATABASE_DEFAULT, ' ', COALESCE(CASE class WHEN 1 THEN COL_NAME(major_id, minor_id) END, ''), ' ', CAST(value AS NVARCHAR(100))) FROM sys.extended_properties WHERE class IN (1, 7) AND OBJECT_NAME(major_id) LIKE 'cuts%' ORDER BY 1",
				"SELECT CONCAT(OBJECT_NAME(major_id), ' ', permission_name COLLATE DATABASE_DEFAULT, ' ', state_desc COLLATE DATABASE_DEFAULT, ' ', COL_NAME(major_id, minor_id), ' ', USER_NAME(grantee_principal_id)) FROM sys.database_permissions WHERE class = 1 AND OBJECT_NAME(major_id) LIKE 'cuts%' ORDER BY 1",
				"SELECT CONCAT(name, (SELECT STRING_AGG(COL_NAME(c.object_id, c.column_id), ',') FROM sys.stats_columns c WHERE c.object_id = s.object_id AND c.stats_id = s.stats_id)) FROM sys.stats s WHERE user_created = 1 AND OBJECT_NAME(object_id) LIKE 'cuts%' ORDER BY 1",
			} {
				out = append(out, lines(t, query)...)
			}
			return strings.Join(out, "\n")
		},
		Ended: func(t *testing.T) {
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if n := lines(t, "SELECT CAST(COUNT(*) AS VARCHAR(20)) FROM sys.dm_exec_sessions WHERE program_name = 'dbselect/cut'"); n[0] == "0" {
					return
				} else if time.Now().After(deadline) {
					t.Fatalf("%s sessions go on", n[0])
				}
			}
		},
		Changes: map[string]func(context.Context, engine.DB) error{
			"a primary key": alter("cuts_t", enginetest.Drops(primary, "cuts_k"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("cuts_k"), Kind: primary.Enum(), Columns: []string{"id", "a"}})),
			"a unique key":  alter("cuts_t", enginetest.Drops(unique, "cuts_u"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("cuts_u"), Kind: unique.Enum(), Columns: []string{"a", "b"}})),
			"a check":       alter("cuts_t", enginetest.Drops(check, "cuts_c"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("cuts_c"), Kind: check.Enum(), Check: new("a > 1")})),
			"a foreign key": alter("cuts_t", enginetest.Drops(foreign, "cuts_f"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("cuts_f"), Kind: foreign.Enum(), Columns: []string{"b"},
				ReferencedSchema: new("dbo"), ReferencedTable: new("cuts_p"), ReferencedColumns: []string{"b"}, OnDelete: new("CASCADE")})),
			"an index": alter("cuts_t", dbselectv1.TableChange_builder{DropIndex: new("cuts_i")}.Build(),
				dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("cuts_i"), Columns: []string{"note", "a"}}.Build()}.Build()),
			"a trigger":        alter("cuts_t", trigger("cuts_g", "CREATE TRIGGER cuts_g ON cuts_t AFTER INSERT, UPDATE AS SET NOCOUNT OFF")),
			"a trigger's name": alter("cuts_t", trigger("cuts_g", "CREATE TRIGGER cuts_h ON cuts_t AFTER INSERT AS SET NOCOUNT OFF")),
			"a view":           alter("cuts_v", dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id, a, note FROM dbo.cuts_t WHERE a > 2")}.Build()),
		},
	})
}
