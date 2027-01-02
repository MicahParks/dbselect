package oracle

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestTriggersOfAnother: a login that changes another schema's trigger, or a view that has some, leaves them there, though
// their definitions name no schema and the login has a table of the same name.
func TestTriggersOfAnother(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		owner := open(t, s)
		db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")).(*DB)
		clear := func() {
			enginetest.Try(t, db, "DROP TRIGGER system.owned_x", "DROP VIEW dbselect.owned_v", "DROP TABLE dbselect.owned_t PURGE", "DROP TABLE system.owned_t PURGE", "DROP VIEW system.owned_v")
		}
		clear()
		t.Cleanup(clear)
		enginetest.Exec(t, owner, "CREATE TABLE owned_t (id NUMBER(10), a NUMBER(10))", "CREATE VIEW owned_v AS SELECT id, a FROM owned_t",
			"CREATE TRIGGER owned_g BEFORE INSERT ON owned_t FOR EACH ROW BEGIN :NEW.a := 1; END;",
			"CREATE TRIGGER owned_h INSTEAD OF INSERT ON owned_v FOR EACH ROW BEGIN NULL; END;", "ALTER TRIGGER owned_h DISABLE",
			"CREATE TRIGGER owned_i INSTEAD OF INSERT ON owned_v FOR EACH ROW FOLLOWS owned_h BEGIN NULL; END;")
		apply := func(table string, change *dbselectv1.TableChange) error {
			stmts, err := db.PlanAlter(t.Context(), schema, table, []*dbselectv1.TableChange{change})
			if err == nil {
				_, err = db.ApplyDDL(t.Context(), stmts)
			}
			return err
		}
		triggers := func() string {
			return read(t, db, "SELECT LISTAGG(owner || '.' || trigger_name || ' ' || table_owner || '.' || table_name || ' ' || status, ', ') WITHIN GROUP (ORDER BY owner, trigger_name) FROM dba_triggers WHERE trigger_name LIKE 'OWNED%'")
		}
		const want = "DBSELECT.OWNED_G DBSELECT.OWNED_T ENABLED, DBSELECT.OWNED_H DBSELECT.OWNED_V DISABLED, DBSELECT.OWNED_I DBSELECT.OWNED_V ENABLED"
		view := dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id, a FROM owned_t WHERE id > 0")}.Build()
		both := func(t *testing.T) {
			r, err := db.Relation(t.Context(), schema, "OWNED_T")
			if err != nil {
				t.Fatal(err)
			}
			shown := r.GetTriggers()[0].GetDefinition()
			if err := apply("OWNED_T", enginetest.ReplaceTrigger("OWNED_G", strings.Replace(shown, ":= 1", ":= 2", 1))); err != nil {
				t.Errorf("the trigger: %v", err)
			}
			if err := apply("OWNED_V", view); err != nil {
				t.Errorf("the view: %v", err)
			}
			if got := triggers(); got != want {
				t.Errorf("the triggers are %s", got)
			}
		}
		t.Run("alone", both)
		enginetest.Exec(t, db, "CREATE TABLE system.owned_t (id NUMBER(10), a NUMBER(10))", "CREATE VIEW system.owned_v AS SELECT id, a FROM system.owned_t")
		t.Run("with its own of the name", both)

		enginetest.Exec(t, db, "CREATE TRIGGER owned_x INSTEAD OF DELETE ON dbselect.owned_v FOR EACH ROW BEGIN NULL; END;")
		for name, err := range map[string]error{
			"the view":    apply("OWNED_V", view),
			"its trigger": apply("OWNED_V", enginetest.ReplaceTrigger("OWNED_X", "CREATE TRIGGER owned_x INSTEAD OF DELETE ON owned_v FOR EACH ROW BEGIN NULL; END;")),
		} {
			if err == nil || !strings.Contains(err.Error(), "OWNED_X is in another schema, SYSTEM, so nothing was changed") {
				t.Errorf("%s, with a trigger of another schema: %v", name, err)
			}
		}
		if got := triggers(); got != want+", SYSTEM.OWNED_X DBSELECT.OWNED_V ENABLED" {
			t.Errorf("the triggers are then %s", got)
		}
	})
}

// TestTriggerInAnotherSchema: a trigger of another schema than its table's is dropped, disabled, and enabled there, and
// the table's schema keeps its own of that name. Where a login may not, the change says so.
func TestTriggerInAnotherSchema(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		owner := open(t, s)
		db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")).(*DB)
		clear := func() {
			enginetest.Try(t, db, "DROP TRIGGER system.apart_g", "DROP TABLE dbselect.apart_t PURGE", "DROP TABLE dbselect.apart_o PURGE")
		}
		t.Cleanup(clear)
		triggers := func() string {
			return read(t, db, "SELECT LISTAGG(owner || ' ' || table_name || ' ' || status, ', ') WITHIN GROUP (ORDER BY owner) FROM dba_triggers WHERE trigger_name = 'APART_G'")
		}
		enabled := func(on bool) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new("APART_G"), Enabled: new(on)}.Build()}.Build()
		}
		drop := dbselectv1.TableChange_builder{DropTrigger: new("APART_G")}.Build()
		const own, other = "DBSELECT APART_O ENABLED", ", SYSTEM APART_T ENABLED"
		for name, test := range map[string]struct {
			db      *DB
			change  *dbselectv1.TableChange
			want    string
			refused bool
		}{
			"dropped":                    {db, drop, own, false},
			"disabled":                   {db, enabled(false), own + ", SYSTEM APART_T DISABLED", false},
			"enabled":                    {db, enabled(true), own + other, false},
			"dropped by who may not":     {owner, drop, own + other, true},
			"disabled by who may not":    {owner, enabled(false), own + other, true},
			"replaced, which is by hand": {db, enginetest.ReplaceTrigger("APART_G", "CREATE TRIGGER apart_g BEFORE INSERT ON apart_t BEGIN NULL; END;"), own + other, true},
		} {
			t.Run(name, func(t *testing.T) {
				clear()
				enginetest.Exec(t, owner, "CREATE TABLE apart_t (id NUMBER(10))", "CREATE TABLE apart_o (id NUMBER(10))", "CREATE TRIGGER apart_g BEFORE INSERT ON apart_o BEGIN NULL; END;")
				enginetest.Exec(t, db, "CREATE TRIGGER apart_g BEFORE INSERT ON dbselect.apart_t BEGIN NULL; END;")
				err := enginetest.AlterAs(t.Context(), test.db, schema, "APART_T", test.change)
				if (err != nil) != test.refused {
					t.Errorf("the change: %v", err)
				}
				if got := triggers(); got != test.want {
					t.Errorf("the triggers are %s, want %s, and the change said %v", got, test.want, err)
				}
			})
		}
		t.Run("beside the table's own", func(t *testing.T) {
			clear()
			enginetest.Exec(t, owner, "CREATE TABLE apart_t (id NUMBER(10))", "CREATE TRIGGER apart_g BEFORE INSERT ON apart_t BEGIN NULL; END;")
			enginetest.Exec(t, db, "CREATE TRIGGER apart_g BEFORE INSERT ON dbselect.apart_t BEGIN NULL; END;")
			const both = "DBSELECT APART_T ENABLED, SYSTEM APART_T ENABLED"
			for _, change := range []*dbselectv1.TableChange{drop, enabled(false)} {
				if err := enginetest.AlterAs(t.Context(), db, schema, "APART_T", change); err == nil || !strings.Contains(err.Error(), "one in the schema DBSELECT and one in SYSTEM") && !strings.Contains(err.Error(), "one in the schema SYSTEM and one in DBSELECT") {
					t.Errorf("one of two triggers of a name: %v", err)
				}
			}
			stmts, err := db.PlanAlter(t.Context(), schema, "APART_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("APART_G", "CREATE TRIGGER apart_g BEFORE DELETE ON apart_t BEGIN NULL; END;")})
			if err != nil || len(stmts) != 1 || len(stmts[0].Owed) != 1 {
				t.Fatalf("%d statements, %v", len(stmts), err)
			}
			if got := triggers(); got != both {
				t.Errorf("the triggers are %s", got)
			}
			// As a change that is cut short leaves it.
			enginetest.Exec(t, owner, "DROP TRIGGER apart_g")
			if unsure, err := db.again(t.Context(), stmts[0].Owed[0]); unsure || err != nil {
				t.Errorf("the trigger is not put back: %t, %v", unsure, err)
			}
			if got := triggers(); got != both {
				t.Errorf("put back, the triggers are %s", got)
			}
		})
	})
}
