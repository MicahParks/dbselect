package oracle

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCompareRoutines(t *testing.T) {
	t.Parallel()
	eachEnd(t, testCompareRoutines)
}

// testCompareRoutines compares two users' schemas, as system, who makes them. EVEN calls ODD, which sorts after it, and
// not the other way too: Oracle compiles no two functions that call each other outside a package.
func testCompareRoutines(t *testing.T, s server) {
	enginetest.CompareRoutines(t, enginetest.ComparingRoutines{
		DB:           enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")),
		SourceSchema: "DBSELECT_CMPR_A",
		TargetSchema: "DBSELECT_CMPR_B",
		Drop:         []string{"DROP USER {schema} CASCADE"},
		Setup: []string{
			"CREATE USER {schema} IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS",
			"CREATE TABLE {schema}.t (id NUMBER(10) PRIMARY KEY, n NUMBER(10))",
			"CREATE PROCEDURE {schema}.same(a IN NUMBER DEFAULT 1, b OUT NUMBER) IS\n-- as it was; and stays\nBEGIN\n  SELECT count(*) + a INTO b FROM {schema}.t;\nEND;",
			"CREATE PACKAGE {schema}.constants AS\n  one CONSTANT NUMBER := 1;\nEND constants;",
		},
		SourceOnly: []string{
			"CREATE FUNCTION {schema}.odd(n NUMBER) RETURN NUMBER IS BEGIN RETURN MOD(n, 2); END;",
			"CREATE FUNCTION {schema}.even(n NUMBER) RETURN NUMBER IS BEGIN RETURN 1 - {schema}.odd(n); END;",
			"CREATE FUNCTION {schema}.twice(a NUMBER) RETURN NUMBER DETERMINISTIC IS BEGIN RETURN a * 2; END;",
			"CREATE TABLE {schema}.made (id NUMBER(10) PRIMARY KEY, n NUMBER(10))",
			"CREATE VIEW {schema}.a_view AS SELECT id, {schema}.twice(n) AS n FROM {schema}.made",
			"CREATE PACKAGE {schema}.tools AS\n  FUNCTION add_one(id NUMBER) RETURN NUMBER;\n  FUNCTION rows_made RETURN NUMBER;\nEND tools;",
			"CREATE PACKAGE BODY {schema}.tools AS\n  FUNCTION add_one(id NUMBER) RETURN NUMBER IS\n  BEGIN\n    INSERT INTO {schema}.made VALUES (id, {schema}.even(id));\n    RETURN 1;\n  END;\n" +
				"  FUNCTION rows_made RETURN NUMBER IS\n    made NUMBER;\n  BEGIN\n    SELECT count(*) INTO made FROM {schema}.a_view;\n    RETURN made;\n  END;\nEND tools;",
			"CREATE PACKAGE {schema}.fresh AS\n  PROCEDURE nothing;\nEND fresh;",
			"CREATE PACKAGE BODY {schema}.fresh AS\n  PROCEDURE nothing IS\n  BEGIN\n    NULL;\n  END;\nEND fresh;",
			"CREATE PACKAGE {schema}.bare AS\n  one CONSTANT NUMBER := 1;\nEND bare;",
			"CREATE FUNCTION {schema}.either RETURN NUMBER IS BEGIN RETURN 1; END;",
		},
		TargetOnly: []string{
			"CREATE FUNCTION {schema}.twice(a NUMBER) RETURN NUMBER DETERMINISTIC IS BEGIN RETURN a + a; END;",
			"GRANT EXECUTE ON {schema}.twice TO PUBLIC",
			"CREATE PACKAGE {schema}.tools AS\n  FUNCTION add_one(id NUMBER) RETURN NUMBER;\nEND tools;",
			"CREATE PACKAGE BODY {schema}.tools AS\n  FUNCTION add_one(id NUMBER) RETURN NUMBER IS\n  BEGIN\n    RETURN id + 1;\n  END;\nEND tools;",
			"GRANT EXECUTE ON {schema}.tools TO PUBLIC",
			"CREATE PACKAGE {schema}.bare AS\n  one CONSTANT NUMBER := 1;\nEND bare;",
			"CREATE PACKAGE BODY {schema}.bare AS\nBEGIN\n  NULL;\nEND bare;",
			"CREATE FUNCTION {schema}.gone(a NUMBER) RETURN NUMBER IS BEGIN RETURN a; END;",
			"CREATE VIEW {schema}.old_view AS SELECT {schema}.gone(n) AS n FROM {schema}.t",
			"CREATE PROCEDURE {schema}.either IS BEGIN NULL; END;",
		},
		Want: []string{
			"routine:EVEN add", "routine:ODD add", "routine:TWICE change", "table:MADE add", "view:A_VIEW add", "routine:TOOLS change",
			"routine:FRESH add", "routine:BARE change", "routine:EITHER change by hand", "routine:GONE drop", "view:OLD_VIEW drop",
		},
		Keeps: "SELECT table_name, grantee, privilege FROM dba_tab_privs WHERE owner = '{schema}' ORDER BY 1",
		Calls: []string{
			"DECLARE n NUMBER; BEGIN n := {schema}.tools.add_one(4); n := 1 / {schema}.tools.rows_made; COMMIT; END;",
			"SELECT 1 / (n - 1) FROM {schema}.a_view",
		},
	})
}
