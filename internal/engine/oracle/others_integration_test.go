package oracle

import (
	"database/sql"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// A query of the server's list is judged by the plan the server holds, and one typed by EXPLAIN PLAN, and neither
// runs the function of another login that it calls, which leaves a row each time.
func TestOthersQueriesAreNotRun(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, s server) {
		admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")).(*DB)
		enginetest.Try(t, admin, "DROP USER suggest_other CASCADE")
		t.Cleanup(func() { enginetest.Exec(t, admin, "DROP USER suggest_other CASCADE") })
		enginetest.Exec(t, admin, `CREATE USER suggest_other IDENTIFIED BY "`+enginetest.LoginPassword+`" QUOTA UNLIMITED ON USERS`,
			"CREATE TABLE suggest_other.told (x NUMBER)",
			"CREATE FUNCTION suggest_other.tells(x NUMBER) RETURN NUMBER DETERMINISTIC AS PRAGMA AUTONOMOUS_TRANSACTION; BEGIN INSERT INTO told VALUES (x); COMMIT; RETURN x; END;",
			"CREATE TABLE suggest_other.t AS SELECT LEVEL AS id, MOD(LEVEL, 10000) AS a FROM dual CONNECT BY LEVEL <= 100000",
			"BEGIN DBMS_STATS.GATHER_TABLE_STATS('SUGGEST_OTHER', 'T'); END;")
		count := func(query string, args ...any) (n int) {
			t.Helper()
			if err := admin.db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		const query = "SELECT /* suggest_other */ id FROM suggest_other.t WHERE a = suggest_other.tells(77)"
		if err := sqldb.Each(t.Context(), admin.db, query, nil, func(*sql.Rows) error { return nil }); err != nil {
			t.Fatal(err)
		}
		told := count("SELECT COUNT(*) FROM suggest_other.told")
		if told == 0 {
			t.Fatal("the query itself left no row")
		}
		var id string
		if err := admin.db.QueryRowContext(t.Context(), "SELECT MAX(sql_id) FROM v$sqlstats WHERE TO_CHAR(SUBSTR(sql_fulltext, 1, 3000)) = :1", query).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for name, typed := range map[string]bool{"of the list": false, "the customer's own": true} {
			out := enginetest.Suggest(t, admin, engine.PlannedQuery{Typed: typed, QueryStatistic: dbselectv1.QueryStatistic_builder{Id: &id, Query: new(query), Calls: new(uint64(1)), Rows: new(uint64(10))}.Build()})
			if len(out.GetFindings()) != 1 || !strings.EqualFold(out.GetFindings()[0].GetColumns()[0], "a") {
				t.Errorf("%s: suggested %v", name, out)
			}
			if now := count("SELECT COUNT(*) FROM suggest_other.told"); now != told {
				t.Errorf("%s: it ran the function %d times", name, now-told)
			}
		}
	})
}
