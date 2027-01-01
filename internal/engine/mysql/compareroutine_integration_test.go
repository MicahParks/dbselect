package mysql

import (
	"errors"
	"os"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompareRoutines compares two databases of one server, as root, who makes them.
func TestCompareRoutines(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			for _, user := range []string{"dbselect_cmpr", "dbselect_cmpr_owner"} {
				enginetest.Exec(t, db, "DROP USER IF EXISTS '"+user+"'@'%'", "CREATE USER '"+user+"'@'%' IDENTIFIED BY 'dbselect'")
				t.Cleanup(func() { enginetest.Try(t, db, "DROP USER IF EXISTS '"+user+"'@'%'") })
			}
			c := enginetest.ComparingRoutines{
				DB:           db,
				SourceSchema: "dbselect_cmpr_a",
				TargetSchema: "dbselect_cmpr_b",
				Drop:         []string{"DROP DATABASE IF EXISTS {schema}"},
				Setup: []string{
					"CREATE DATABASE {schema}",
					"CREATE TABLE {schema}.t (id int PRIMARY KEY, n int)",
					"CREATE PROCEDURE {schema}.same(IN a int, OUT b int) READS SQL DATA COMMENT 'it''s the same' SELECT count(*) + a INTO b FROM {schema}.t",
				},
				SourceOnly: []string{
					"CREATE FUNCTION {schema}.even(n int) RETURNS bool DETERMINISTIC RETURN CASE WHEN n = 0 THEN true ELSE {schema}.odd(n - 1) END",
					"CREATE FUNCTION {schema}.odd(n int) RETURNS bool DETERMINISTIC RETURN CASE WHEN n = 0 THEN false ELSE {schema}.even(n - 1) END",
					"CREATE FUNCTION {schema}.twice(a int) RETURNS bigint DETERMINISTIC RETURN a * 2",
					"CREATE FUNCTION {schema}.folded(a varchar(20) CHARSET utf8mb4 COLLATE utf8mb4_bin) RETURNS varchar(20) CHARSET utf8mb4 COLLATE utf8mb4_bin DETERMINISTIC RETURN concat(a, a)",
					"CREATE FUNCTION {schema}.either() RETURNS int DETERMINISTIC RETURN 1",
					"CREATE TABLE {schema}.made (id int PRIMARY KEY, n int)",
					"CREATE VIEW {schema}.a_view AS SELECT id, {schema}.twice(n) AS n FROM {schema}.made",
					"CREATE PROCEDURE {schema}.add_one(IN id int)\nBEGIN\n  -- one row; no more\n  INSERT INTO {schema}.made VALUES (id, {schema}.twice(id));\nEND",
				},
				TargetOnly: []string{
					"CREATE DEFINER='dbselect_cmpr_owner'@'%' FUNCTION {schema}.twice(a int) RETURNS bigint DETERMINISTIC RETURN a + a",
					"GRANT EXECUTE ON FUNCTION {schema}.twice TO 'dbselect_cmpr'@'%' WITH GRANT OPTION",
					"CREATE FUNCTION {schema}.gone(a int) RETURNS int DETERMINISTIC RETURN a",
					"CREATE VIEW {schema}.old_view AS SELECT {schema}.gone(n) AS n FROM {schema}.t",
					"CREATE PROCEDURE {schema}.either() SELECT 1",
				},
				Want: []string{
					"routine:FUNCTION even add", "routine:FUNCTION odd add", "routine:FUNCTION twice change", "routine:FUNCTION folded add",
					"routine:FUNCTION either add", "routine:PROCEDURE either drop", "routine:PROCEDURE add_one add", "routine:FUNCTION gone drop",
					"table:made add", "view:a_view add", "view:old_view drop",
				},
				Keeps: "SELECT r.DEFINER, p.User, p.Proc_priv FROM information_schema.ROUTINES r JOIN mysql.procs_priv p ON p.Db = r.ROUTINE_SCHEMA AND p.Routine_name = r.ROUTINE_NAME WHERE r.ROUTINE_SCHEMA = '{schema}'",
				// The view and the function it calls run with their definers' rights.
				Calls: []string{"CALL {schema}.add_one(4)", "SELECT 1 / (n = 16) FROM {schema}.a_view",
					"SELECT 1 / (SELECT count(*) FROM information_schema.PARAMETERS WHERE SPECIFIC_SCHEMA = '{schema}' AND SPECIFIC_NAME = 'folded' AND COLLATION_NAME = 'utf8mb4_bin')"},
			}
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				c.SourceOnly = append(c.SourceOnly, "CREATE AGGREGATE FUNCTION {schema}.added(n int) RETURNS int\nBEGIN\n  DECLARE total int DEFAULT 0;\n"+
					"  DECLARE CONTINUE HANDLER FOR NOT FOUND RETURN total;\n  LOOP\n    FETCH GROUP NEXT ROW;\n    SET total = total + n;\n  END LOOP;\nEND")
				c.Want = append(c.Want, "routine:FUNCTION added add")
				c.Calls = append(c.Calls, "SELECT 1 / {schema}.added(n) FROM {schema}.made")
			}
			enginetest.Exec(t, db, "GRANT SELECT, INSERT, EXECUTE ON dbselect_cmpr_b.* TO 'dbselect_cmpr_owner'@'%'")
			enginetest.CompareRoutines(t, c)
			t.Run("refused", func(t *testing.T) { refusedRoutine(t, db) })
		})
	}
}

// refusedRoutine has the server refuse a routine's new source after statements that were applied: the routine and its
// grants are as they were, and so is what was applied.
func refusedRoutine(t *testing.T, db engine.DB) {
	const schema = "dbselect_cmpr_c"
	drop := "DROP DATABASE IF EXISTS " + schema
	enginetest.Exec(t, db, drop, "CREATE DATABASE "+schema, "CREATE FUNCTION "+schema+".f(a int) RETURNS int DETERMINISTIC RETURN a + 1",
		"GRANT EXECUTE ON FUNCTION "+schema+".f TO 'dbselect_cmpr'@'%'")
	t.Cleanup(func() { enginetest.Try(t, db, drop) })
	routine := func(name, source string) *dbselectv1.RoutineChange {
		return dbselectv1.RoutineChange_builder{Id: new("FUNCTION " + name), Name: new(name), Kind: dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION.Enum(), Source: &source}.Build()
	}
	stmts, err := engine.PlanSchema(t.Context(), db, schema, []*dbselectv1.SchemaChange{
		dbselectv1.SchemaChange_builder{CreateRoutine: routine("e", "CREATE FUNCTION e() RETURNS int DETERMINISTIC RETURN 1")}.Build(),
		dbselectv1.SchemaChange_builder{ReplaceRoutine: routine("f", "CREATE FUNCTION f(a int) RETURNS int DETERMINISTIC RETURN a +")}.Build(),
	})
	if err != nil {
		t.Fatal(err)
	}
	applied, err := engine.ApplySchema(t.Context(), db, db.(engine.SchemaComparer), stmts)
	if _, refused := errors.AsType[*engine.RoutineRefused](err); !refused || applied != 1 {
		t.Fatalf("%d applied, %v", applied, err)
	}
	routines, err := db.(engine.RoutineReader).Routines(t.Context(), schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(routines) != 2 || !strings.HasSuffix(routines[1].GetSource(), "RETURN a + 1") {
		t.Fatalf("left %v", routines)
	}
	if got, want := enginetest.Answer(t, db, "SELECT User, Routine_name, Proc_priv FROM mysql.procs_priv WHERE Db = '"+schema+"'"), "dbselect_cmpr f Execute"; got != want {
		t.Errorf("grants %q, want %q", got, want)
	}
}
