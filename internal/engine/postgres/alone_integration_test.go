package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompareRunsOne applies a compare's view and trigger whose text holds a second statement that the app may not see:
// the server refuses each whole.
func TestCompareRunsOne(t *testing.T) { eachServer(t, testCompareRunsOne) }

func testCompareRunsOne(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	drop := "DROP SCHEMA IF EXISTS dbselect_alone CASCADE"
	t.Cleanup(func() { enginetest.Try(t, db, drop) })
	enginetest.Exec(t, db, drop, "CREATE SCHEMA dbselect_alone", "CREATE TABLE dbselect_alone.t (id integer)", "CREATE TABLE dbselect_alone.kept (id integer)",
		"CREATE VIEW dbselect_alone.w AS SELECT 1 AS a",
		"CREATE FUNCTION dbselect_alone.f() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$")
	const more = " --\r; DROP TABLE dbselect_alone.kept"
	alter := func(name string, c *dbselectv1.TableChange) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: &name, Changes: []*dbselectv1.TableChange{c}}.Build()}.Build()
	}
	for name, change := range map[string]*dbselectv1.SchemaChange{
		"a view":         dbselectv1.SchemaChange_builder{CreateView: dbselectv1.NewView_builder{Name: new("v"), Query: new("SELECT 1 AS a" + more)}.Build()}.Build(),
		"a view's query": alter("w", dbselectv1.TableChange_builder{SetViewQuery: new("SELECT 1 AS a" + more)}.Build()),
		"a trigger":      alter("t", dbselectv1.TableChange_builder{AddTrigger: new("CREATE TRIGGER g BEFORE INSERT ON dbselect_alone.t FOR EACH ROW EXECUTE FUNCTION dbselect_alone.f()" + more)}.Build()),
	} {
		t.Run(name, func(t *testing.T) {
			stmts, err := engine.PlanSchema(t.Context(), db, "dbselect_alone", []*dbselectv1.SchemaChange{change})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := engine.ApplySchema(t.Context(), db, db.(engine.DDLApplier), stmts); err == nil {
				t.Error("it is applied")
			}
			console, err := db.Console(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			if got := enginetest.Value(t, console, "SELECT pg_catalog.to_regclass('dbselect_alone.kept')::text"); got != "dbselect_alone.kept" {
				t.Errorf("the other table is %q", got)
			}
		})
	}
}
