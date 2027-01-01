package oracle

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var suggestSchema = []string{
	"CREATE TABLE suggest_customers (id NUMBER(9) PRIMARY KEY, email VARCHAR2(80) NOT NULL, name VARCHAR2(80) NOT NULL, region NUMBER(9) NOT NULL)",
	"INSERT /*+ APPEND */ INTO suggest_customers SELECT LEVEL, 'c' || LEVEL || '@example.com', 'n' || LEVEL, MOD(LEVEL, 2000) FROM dual CONNECT BY LEVEL <= 20000",
	"COMMIT",
	`CREATE TABLE suggest_orders (id NUMBER(9) PRIMARY KEY, customer_id NUMBER(9) NOT NULL, stage VARCHAR2(10) NOT NULL, created_at DATE NOT NULL,
	  total NUMBER(10, 2) NOT NULL, code VARCHAR2(20) NOT NULL, kind NUMBER(9) NOT NULL, sent_at DATE, note CLOB, filler VARCHAR2(200))`,
	`INSERT /*+ APPEND */ INTO suggest_orders (id, customer_id, stage, created_at, total, code, kind, sent_at, filler)
	 SELECT n, 1 + MOD(n * 7919, 20000), 's' || MOD(n, 5), DATE '2026-01-01' + MOD(n * 7919, 200000) / 1440, MOD(n, 977), 'k' || MOD(n * 31, 50000), MOD(n, 4),
	   CASE WHEN MOD(n, 3) = 0 THEN DATE '2026-01-01' + MOD(n, 50000) / 1440 END, RPAD('b', 100) FROM (SELECT LEVEL AS n FROM dual CONNECT BY LEVEL <= 200000)`,
	"COMMIT",
	"CREATE INDEX suggest_orders_kind ON suggest_orders (kind)",
	"CREATE INDEX suggest_customers_email ON suggest_customers (email) INVISIBLE",
	"CREATE TABLE suggest_small AS SELECT LEVEL AS id, MOD(LEVEL, 100) AS a FROM dual CONNECT BY LEVEL <= 2000",
	"CREATE TABLE suggest_parted (id NUMBER, a NUMBER, at NUMBER) PARTITION BY RANGE (at) (PARTITION p1 VALUES LESS THAN (30), PARTITION p2 VALUES LESS THAN (MAXVALUE))",
	"INSERT /*+ APPEND */ INTO suggest_parted SELECT LEVEL, MOD(LEVEL, 30000), MOD(LEVEL, 59) FROM dual CONNECT BY LEVEL <= 200000",
	"COMMIT",
	"BEGIN FOR t IN (SELECT table_name FROM user_tables WHERE table_name LIKE 'SUGGEST\\_%' ESCAPE '\\') LOOP DBMS_STATS.GATHER_TABLE_STATS(USER, t.table_name); END LOOP; END;",
	"CREATE TABLE suggest_fresh (id NUMBER, a NUMBER)",
	"INSERT INTO suggest_fresh SELECT LEVEL, MOD(LEVEL, 10000) FROM dual CONNECT BY LEVEL <= 30000",
	"COMMIT",
	// Made by the insert or not, it has none now, and its rows are counted.
	"BEGIN DBMS_STATS.DELETE_TABLE_STATS(USER, 'SUGGEST_FRESH'); DBMS_STATS.SET_TABLE_STATS(USER, 'SUGGEST_FRESH', numrows => 30000, numblks => 100); END;",
}

func TestSuggestIndexes(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		db := open(t, s)
		typed := func(sql string, want ...string) enginetest.PlannedQuery {
			return enginetest.PlannedQuery{SQL: sql, Typed: true, Want: want}
		}
		passed := func(sql, why string) enginetest.PlannedQuery {
			return enginetest.PlannedQuery{SQL: sql, Typed: true, Passed: why}
		}
		enginetest.SuggestIndexes(t, enginetest.Planned{
			DB: db, Schemas: []string{"DBSELECT"}, Table: "SUGGEST_",
			Make:  suggestSchema,
			Drop:  []string{"DROP TABLE suggest_orders PURGE", "DROP TABLE suggest_customers PURGE", "DROP TABLE suggest_small PURGE", "DROP TABLE suggest_parted PURGE", "DROP TABLE suggest_fresh PURGE"},
			Reads: func(t *testing.T, sql string) (float64, []string) { return readBlocks(t, db, sql) },
			Queries: map[string]enginetest.PlannedQuery{
				"one value":                                typed("SELECT * FROM suggest_orders WHERE customer_id = 7;", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a hidden index":                           passed("SELECT * FROM suggest_customers WHERE email = 'c7@example.com'", "The index SUGGEST_CUSTOMERS_EMAIL begins with the columns it filters by, and is hidden from the planner."),
				"a list":                                   typed("SELECT id FROM suggest_orders WHERE code IN ('k7', 'k8', 'k9')", "SUGGEST_ORDERS: CODE"),
				"a value beside one with many":             typed("SELECT * FROM suggest_orders WHERE kind = 2 AND code = 'k7'", "SUGGEST_ORDERS: CODE"),
				"a sort and a limit":                       typed("SELECT * FROM (SELECT * FROM suggest_orders ORDER BY created_at DESC) WHERE ROWNUM <= 10", "SUGGEST_ORDERS: CREATED_AT"),
				"a value, a sort, and a limit":             typed("SELECT * FROM (SELECT * FROM suggest_orders WHERE stage = 's1' ORDER BY created_at DESC) WHERE ROWNUM <= 10", "SUGGEST_ORDERS: STAGE, CREATED_AT"),
				"two sorted from the last":                 typed("SELECT * FROM (SELECT id FROM suggest_orders ORDER BY created_at DESC, customer_id DESC) WHERE ROWNUM <= 10", "SUGGEST_ORDERS: CREATED_AT, CUSTOMER_ID"),
				"a sort of a column that may hold nothing": passed("SELECT * FROM (SELECT * FROM suggest_orders ORDER BY sent_at) WHERE ROWNUM <= 10", "It asks for every row"),
				"a sort both ways":                         passed("SELECT * FROM (SELECT * FROM suggest_orders ORDER BY created_at DESC, total) WHERE ROWNUM <= 10", "It asks for every row"),
				"a limit that soon has enough":             passed("SELECT * FROM suggest_orders WHERE stage = 's1' AND ROWNUM <= 3", "Its conditions keep too many rows"),
				"every row":                                passed("SELECT * FROM suggest_orders", "It asks for every row"),
				"a range of most of a table":               passed("SELECT * FROM suggest_orders WHERE created_at > DATE '2026-01-05'", "Its conditions keep too many rows"),
				"a short range":                            typed("SELECT SUM(total) FROM suggest_orders WHERE created_at BETWEEN DATE '2026-02-01' AND DATE '2026-02-01' + 0.1", "SUGGEST_ORDERS: CREATED_AT"),
				"a range that is not known":                passed("SELECT SUM(total) FROM suggest_orders WHERE created_at > :1", "It asks for a range whose ends"),
				"a value that many rows have":              passed("SELECT SUM(total) FROM suggest_orders WHERE stage = 's1'", "Its conditions keep too many rows"),
				"no value":                                 passed("SELECT SUM(total) FROM suggest_orders WHERE sent_at IS NULL", "Its conditions are ones that no index"),
				"an OR":                                    passed("SELECT * FROM suggest_orders WHERE customer_id = 7 OR total = 5", "Its conditions are ones that no index"),
				"a pattern":                                passed("SELECT * FROM suggest_orders WHERE code LIKE '%7'", "Its conditions are ones that no index"),
				"an expression":                            passed("SELECT * FROM suggest_orders WHERE UPPER(code) = 'K7'", "Its conditions are ones that no index"),
				"a text compared with a number":            typed("SELECT * FROM suggest_orders WHERE code = 7", "SUGGEST_ORDERS: mismatch CODE"),
				"national characters":                      typed("SELECT * FROM suggest_orders WHERE code = N'k7'", "SUGGEST_ORDERS: mismatch CODE"),
				"a small table":                            passed("SELECT * FROM suggest_small WHERE a = 5", "It reads too few rows"),
				"a table with no statistics":               {SQL: "SELECT * FROM suggest_fresh WHERE a = 5", Typed: true, Passed: "No statistics of the columns", Remedy: "DBMS_STATS.GATHER_TABLE_STATS('DBSELECT', 'SUGGEST_FRESH')"},
				"a partitioned table":                      typed("SELECT * FROM suggest_parted WHERE a = 5", "SUGGEST_PARTED: A"),
				"a join by a key with no index":            typed("SELECT o.total FROM suggest_customers c JOIN suggest_orders o ON o.customer_id = c.id WHERE c.region = 7", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a join of every row":                      passed("SELECT SUM(o.total) FROM suggest_customers c JOIN suggest_orders o ON o.customer_id = c.id", "It asks for every row"),
				"a list from another table":                typed("SELECT stage FROM suggest_orders WHERE customer_id IN (SELECT id FROM suggest_customers WHERE region = 7)", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a list of another's largest":              typed("SELECT stage FROM suggest_orders WHERE customer_id IN (SELECT MAX(id) FROM suggest_customers WHERE region < 7 GROUP BY region)", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a value of either of two":                 typed("SELECT id FROM suggest_orders WHERE customer_id = 5 OR customer_id = 9", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a row that has none":                      typed("SELECT c.name FROM suggest_customers c WHERE c.region = 7 AND NOT EXISTS (SELECT 1 FROM suggest_orders o WHERE o.customer_id = c.id)", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a subquery for one value":                 typed("SELECT * FROM suggest_orders WHERE customer_id = (SELECT MAX(id) FROM suggest_small)", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"an update":                                typed("UPDATE suggest_orders SET total = 1 WHERE customer_id = 9", "SUGGEST_ORDERS: CUSTOMER_ID"),
				"a delete":                                 typed("DELETE FROM suggest_orders WHERE code = 'k9'", "SUGGEST_ORDERS: CODE"),
				"an update of every row":                   passed("UPDATE suggest_orders SET total = 1", "It is not a plain UPDATE"),
				"a read that locks":                        passed("SELECT * FROM suggest_orders WHERE customer_id = 7 FOR UPDATE", "It may write"),
				"a program":                                passed("BEGIN DELETE FROM suggest_orders WHERE customer_id = 7; END;", "It is neither a query"),
				"a table that is gone":                     passed("SELECT * FROM suggest_gone WHERE a = 1", "The database could not plan it: "),
				"no table":                                 passed("SELECT 1 FROM dual", "Its plan reads its tables by their indexes"),
				"one row by its key":                       passed("SELECT * FROM suggest_orders WHERE id = 5", "Its plan reads its tables by their indexes"),
				"a plan the server no longer holds":        {SQL: "SELECT * FROM suggest_orders WHERE code = :1", Passed: "The server no longer holds its plan"},
			},
		})
		testSuggestHeld(t, db)
	})
}

// A query as the server lists it is judged by the plan it ran by, with what each call returned.
func testSuggestHeld(t *testing.T, db *DB) {
	conn, err := db.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, s := range []string{
		"CREATE TABLE suggest_held AS SELECT LEVEL AS id, MOD(LEVEL, 10000) AS a, 'k' || LEVEL AS code FROM dual CONNECT BY LEVEL <= 100000",
		"BEGIN DBMS_STATS.GATHER_TABLE_STATS(USER, 'SUGGEST_HELD'); END;",
	} {
		if _, err := conn.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _, _ = db.db.ExecContext(context.Background(), "DROP TABLE suggest_held PURGE") }()
	for query, want := range map[string]struct {
		args   []any
		column string
		found  float64
	}{
		"SELECT /* suggest_held one */ * FROM suggest_held WHERE a = :1":                                                    {[]any{77}, "A", 10},
		"SELECT /* suggest_held range */ * FROM suggest_held WHERE id > :1":                                                 {[]any{99_980}, "ID", 20},
		"SELECT /* suggest_held subquery */ * FROM suggest_held WHERE a = (SELECT MAX(id) FROM suggest_held WHERE id < :1)": {[]any{78}, "A", 10},
		"SELECT /* suggest_held join */ x.id FROM suggest_held x JOIN suggest_held y ON y.id = x.a WHERE x.code = :1":       {[]any{"k5"}, "CODE", 1},
	} {
		t.Run(query[:strings.Index(query, "*/")+2], func(t *testing.T) {
			for range 3 {
				if err := sqldb.Each(t.Context(), conn, query, want.args, func(*sql.Rows) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			counters, err := db.QueryCounters(t.Context(), false)
			if err != nil || len(counters.Gaps) > 0 {
				t.Fatal(err, counters.Gaps)
			}
			var id string
			if err := conn.QueryRowContext(t.Context(), "SELECT MAX(sql_id) FROM v$sqlstats WHERE TO_CHAR(SUBSTR(sql_fulltext, 1, 3000)) = :1", query).Scan(&id); err != nil {
				t.Fatal(err)
			}
			for _, c := range counters.Queries {
				if c.ID != id {
					continue
				}
				out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{
					Id: new(c.ID), Query: new(query), Calls: new(c.Calls), Rows: new(c.Rows),
				}.Build()})
				for _, f := range out.GetFindings() {
					if f.GetColumns()[0] == want.column && f.GetQueries()[0].GetRowsFound() == want.found {
						return
					}
				}
				t.Fatalf("suggested %v", out)
			}
			t.Fatalf("the query %q is not listed", id)
		})
	}
}

// readBlocks runs a statement, undoes it, and returns how many blocks it read and the indexes of its plan. The server
// counts no rows that a scan passed over.
func readBlocks(t *testing.T, db *DB, query string) (blocks float64, indexes []string) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	query = strings.TrimSuffix(query, ";")
	err = db.RolledBack(ctx, conn, func() error {
		if _, err := conn.ExecContext(ctx, "EXPLAIN PLAN SET STATEMENT_ID = 'suggest' FOR "+query); err != nil {
			return err
		}
		return sqldb.Each(ctx, conn, "SELECT object_name FROM plan_table WHERE statement_id = 'suggest' AND operation = 'INDEX'", nil, func(rows *sql.Rows) error {
			var name string
			err := rows.Scan(&name)
			indexes = append(indexes, name)
			return err
		})
	})
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	read := func() (n float64) {
		if err := conn.QueryRowContext(ctx, "SELECT m.value FROM v$mystat m JOIN v$statname n ON n.statistic# = m.statistic# WHERE n.name = 'session logical reads'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The first run parses it, which reads the dictionary.
	for range 2 {
		from := read()
		if err := db.RolledBack(ctx, conn, func() error {
			if !strings.HasPrefix(query, "SELECT") {
				_, err := conn.ExecContext(ctx, query)
				return err
			}
			return sqldb.Each(ctx, conn, query, nil, func(*sql.Rows) error { return nil })
		}); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		blocks = read() - from
	}
	return blocks, indexes
}
