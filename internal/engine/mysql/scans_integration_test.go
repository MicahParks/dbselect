package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"regexp"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const suggestRows = `(SELECT 1 + a.d + 10 * b.d + 100 * c.d + 1000 * d.d + 10000 * e.d + 100000 * f.d AS n
  FROM suggest.digits a, suggest.digits b, suggest.digits c, suggest.digits d, suggest.digits e, suggest.digits f WHERE f.d < 2) x`

var suggestSchema = []string{
	"CREATE DATABASE suggest CHARACTER SET utf8mb4",
	"CREATE TABLE suggest.digits (d INT PRIMARY KEY)",
	"INSERT INTO suggest.digits VALUES (0), (1), (2), (3), (4), (5), (6), (7), (8), (9)",
	"CREATE TABLE suggest.customers (id INT PRIMARY KEY, email VARCHAR(80) NOT NULL, name VARCHAR(80) NOT NULL, region INT NOT NULL)",
	"INSERT INTO suggest.customers SELECT n, CONCAT('c', n, '@example.com'), CONCAT('n', n), n % 2000 FROM " + suggestRows + " WHERE n <= 20000",
	`CREATE TABLE suggest.orders (
	  id INT PRIMARY KEY, customer_id INT NOT NULL, stage ENUM('new', 'paid', 'sent', 'done', 'lost') NOT NULL, created_at DATETIME NOT NULL,
	  total DECIMAL(10, 2) NOT NULL, code VARCHAR(20) NOT NULL, word VARCHAR(900) NOT NULL, note TEXT, shop INT NOT NULL, day DATE NOT NULL,
	  gone_at DATETIME, uncounted INT NOT NULL, KEY orders_shop (shop), KEY orders_stage_total (stage, total))`,
	`INSERT INTO suggest.orders SELECT n, 1 + n % 20000, 1 + n % 5, '2026-01-01' + INTERVAL n MINUTE, n % 977, CONCAT('k', n % 50000), CONCAT('w', n % 40000),
	  REPEAT('b', 200), n % 40, '2020-01-01' + INTERVAL n % 2000 DAY, IF(n % 3 = 0, '2026-01-01', NULL), n % 10000 FROM ` + suggestRows,
	"CREATE TABLE suggest.events (id INT PRIMARY KEY, kind INT NOT NULL, at DATETIME NOT NULL, note VARCHAR(10), KEY events_kind (kind))",
	"INSERT INTO suggest.events SELECT n, n % 4, '2026-01-01' + INTERVAL n * 7919 % 200000 MINUTE, IF(n % 2 = 0, 'x', NULL) FROM " + suggestRows,
	"CREATE TABLE suggest.small AS SELECT n AS id, n % 100 AS a FROM " + suggestRows + " WHERE n <= 2000",
	"CREATE TABLE suggest.parted (id INT NOT NULL, a INT NOT NULL, at INT NOT NULL) PARTITION BY RANGE (at) (PARTITION p0 VALUES LESS THAN (30), PARTITION p1 VALUES LESS THAN (60))",
	"INSERT INTO suggest.parted SELECT n, n % 30000, n % 59 FROM " + suggestRows,
	"CREATE TABLE suggest.words (id INT PRIMARY KEY, other VARCHAR(20) COLLATE utf8mb4_unicode_ci NOT NULL, raw VARBINARY(20) NOT NULL, put INT NOT NULL, KEY words_put (put))",
	"INSERT INTO suggest.words SELECT n, CONCAT('k', n % 30000), CONCAT('k', n % 30000), n % 30000 FROM " + suggestRows,
	"CREATE TABLE suggest.old (id INT PRIMARY KEY, a INT NOT NULL, b VARCHAR(200) NOT NULL, c VARCHAR(200) NOT NULL) ENGINE=MyISAM",
	"INSERT INTO suggest.old SELECT n, n % 30000, n % 100, n % 101 FROM " + suggestRows,
	"CREATE VIEW suggest.paid AS SELECT id, customer_id, code FROM suggest.orders WHERE stage = 'paid'",
	"CREATE TABLE suggest.log (n INT)",
	"CREATE FUNCTION suggest.writes(n INT) RETURNS INT DETERMINISTIC MODIFIES SQL DATA BEGIN INSERT INTO suggest.log VALUES (n); RETURN n; END",
	"ANALYZE TABLE suggest.customers, suggest.orders, suggest.events, suggest.small, suggest.parted, suggest.words, suggest.old",
}

// counted has each server gather the statistics it keeps of columns.
var counted = map[bool][]string{
	false: {
		"ANALYZE TABLE suggest.customers UPDATE HISTOGRAM ON email, region",
		"ANALYZE TABLE suggest.orders UPDATE HISTOGRAM ON customer_id, stage, created_at, total, code, day, gone_at",
		"ANALYZE TABLE suggest.events UPDATE HISTOGRAM ON kind, at, note",
		"ANALYZE TABLE suggest.small UPDATE HISTOGRAM ON a",
		"ANALYZE TABLE suggest.parted UPDATE HISTOGRAM ON a",
		"ANALYZE TABLE suggest.words UPDATE HISTOGRAM ON other, raw",
		"ANALYZE TABLE suggest.old UPDATE HISTOGRAM ON a, b, c",
		"ALTER TABLE suggest.words ALTER INDEX words_put INVISIBLE",
	},
	true: {
		"ANALYZE TABLE suggest.customers PERSISTENT FOR ALL",
		"ANALYZE TABLE suggest.orders PERSISTENT FOR COLUMNS (customer_id, stage, created_at, total, code, day, gone_at) INDEXES ALL",
		"ANALYZE TABLE suggest.events PERSISTENT FOR ALL",
		"ANALYZE TABLE suggest.small PERSISTENT FOR ALL",
		"ANALYZE TABLE suggest.parted PERSISTENT FOR ALL",
		"ANALYZE TABLE suggest.words PERSISTENT FOR ALL",
		"ANALYZE TABLE suggest.old PERSISTENT FOR ALL",
		"ALTER TABLE suggest.words ALTER INDEX words_put IGNORED",
	},
}

func TestSuggestIndexes(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			mariadb := server.want == dbselectv1.Engine_ENGINE_MARIADB
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			pool := serverOf(t, db).db
			var long strings.Builder
			for i := range 1100 {
				fmt.Fprintf(&long, ", 'k%d'", i)
			}
			noValue, remedy, shown := "It has a ? in the place", "UPDATE HISTOGRAM ON `uncounted`;", "VISIBLE;"
			if mariadb {
				shown = "NOT IGNORED;"
				remedy = "PERSISTENT FOR COLUMNS (`uncounted`) INDEXES ();"
			}
			typed := func(sql string, want ...string) enginetest.PlannedQuery {
				return enginetest.PlannedQuery{SQL: sql, Typed: true, Database: "suggest", Want: want}
			}
			passed := func(sql, why string) enginetest.PlannedQuery {
				return enginetest.PlannedQuery{SQL: sql, Typed: true, Database: "suggest", Passed: why}
			}
			queries := map[string]enginetest.PlannedQuery{
				"one value":                            typed("SELECT * FROM orders WHERE customer_id = 7", "orders: customer_id"),
				"a name by its schema":                 typed("SELECT * FROM suggest.orders o WHERE o.customer_id = 7 -- mine", "orders: customer_id"),
				"a text":                               typed("SELECT * FROM orders WHERE code = 'k7'", "orders: code"),
				"a text of a collation of its own":     typed("SELECT * FROM words WHERE other = 'k7'", "words: other"),
				"bytes":                                typed("SELECT * FROM words WHERE raw = 'k7'", "words: raw"),
				"another storage engine":               typed("SELECT * FROM old WHERE a = 7", "old: a"),
				"a key another engine has no room for": typed("SELECT * FROM old WHERE b = '7' AND c = '9'", "old: c"),
				"a hidden index": {SQL: "SELECT * FROM words WHERE put = 7", Typed: true, Database: "suggest",
					Passed: "The index words_put begins with the columns it filters by, and is hidden from the planner.", Remedy: "ALTER TABLE `suggest`.`words` ALTER INDEX `words_put` " + shown},
				"an EXISTS":                        typed("SELECT name FROM customers c WHERE EXISTS (SELECT 1 FROM orders o WHERE o.customer_id = c.id AND o.day = '2021-01-01')", "orders: day"),
				"a list":                           typed("SELECT * FROM orders WHERE code IN ('k7', 'k8', 'k9')", "orders: code"),
				"a value, a sort, and a limit":     typed("SELECT * FROM orders WHERE stage = 'paid' ORDER BY created_at DESC LIMIT 20", "orders: stage, created_at"),
				"a sort and a limit":               typed("SELECT id FROM orders ORDER BY created_at LIMIT 5", "orders: created_at"),
				"a sort without a limit":           passed("SELECT * FROM orders ORDER BY created_at", "It asks for every row"),
				"a limit that soon has enough":     passed("SELECT * FROM events WHERE note IS NULL LIMIT 1", "It reads too few rows"),
				"a limit alone":                    passed("SELECT * FROM events LIMIT 10", "It reads too few rows"),
				"a limit after a count":            typed("SELECT COUNT(*) FROM orders WHERE customer_id = 7 LIMIT 1", "orders: customer_id"),
				"a range of most of a table":       passed("SELECT * FROM orders WHERE created_at > '2026-01-05'", "Its conditions keep too many rows"),
				"a short range":                    typed("SELECT SUM(total) FROM orders WHERE day BETWEEN '2021-01-01' AND '2021-01-05'", "orders: day"),
				"a value that many rows have":      passed("SELECT COUNT(*) FROM orders WHERE stage = 'paid'", "Its conditions keep too many rows"),
				"no value, in many rows":           passed("SELECT * FROM orders WHERE gone_at IS NULL", "Its conditions keep too many rows"),
				"an OR":                            passed("SELECT * FROM orders WHERE customer_id = 7 OR total = 5", "Its conditions are ones that no index"),
				"a pattern":                        passed("SELECT * FROM orders WHERE code LIKE '%7'", "Its conditions are ones that no index"),
				"an expression":                    passed("SELECT * FROM orders WHERE REVERSE(code) = '7k'", "Its conditions are ones that no index"),
				"a calculation":                    passed("SELECT * FROM orders WHERE customer_id + 1 = 7", "Its conditions are ones that no index"),
				"a text compared with a number":    typed("SELECT * FROM orders WHERE code = 7", "orders: mismatch code"),
				"a text joined to a number":        typed("SELECT SUM(o.total) FROM customers c STRAIGHT_JOIN orders o ON o.code = c.id WHERE c.id < 5", "orders: mismatch code"),
				"another collation":                typed("SELECT * FROM orders WHERE code COLLATE utf8mb4_bin = 'k7'", "orders: mismatch code"),
				"a wide column":                    passed("SELECT * FROM orders WHERE word = 'w7'", "The columns it filters by are too wide"),
				"a column of long texts":           passed("SELECT * FROM orders WHERE note = 'w7'", "The columns it filters by are too wide"),
				"a small table":                    passed("SELECT * FROM small WHERE a = 5", "It reads too few rows"),
				"a column with no statistics":      {SQL: "SELECT * FROM orders WHERE uncounted = 7", Typed: true, Database: "suggest", Passed: "No statistics of the columns", Remedy: remedy},
				"a partitioned table":              typed("SELECT * FROM parted WHERE a = 5", "parted: a"),
				"an index to widen":                typed("SELECT * FROM events WHERE kind = 2 ORDER BY at LIMIT 10", "events: kind, at widens events_kind"),
				"a join by a key with no index":    typed("SELECT o.total FROM customers c JOIN orders o ON o.customer_id = c.id WHERE c.region = 7", "orders: customer_id"),
				"a join of every row":              passed("SELECT SUM(o.total) FROM customers c JOIN orders o ON o.customer_id = c.id", "Its conditions keep too many rows"),
				"a subquery for each row":          typed("SELECT c.name, (SELECT MAX(o.total) FROM orders o WHERE o.customer_id = c.id) FROM customers c WHERE c.id < 20", "orders: customer_id"),
				"a subquery for one value":         typed("SELECT * FROM orders WHERE customer_id = (SELECT MAX(d) FROM digits)", "orders: customer_id"),
				"a view":                           typed("SELECT * FROM paid WHERE customer_id = 1", "orders: customer_id"),
				"an update":                        typed("UPDATE orders SET note = 'y' WHERE customer_id = 9", "orders: customer_id"),
				"a delete":                         typed("DELETE FROM orders WHERE code = 'k9'", "orders: code"),
				"a delete of several tables":       passed("DELETE o FROM orders o JOIN customers c ON c.id = o.customer_id WHERE c.region = 5", "It changes several tables"),
				"an update of every row":           passed("UPDATE orders SET note = 'y'", "It is not a plain UPDATE"),
				"a read that locks":                passed("SELECT * FROM orders WHERE customer_id = 7 FOR UPDATE", "It may write"),
				"a function that writes":           passed("SELECT * FROM orders WHERE customer_id = suggest.writes(5)", "The database could not plan it: "),
				"a delete by one that writes":      passed("DELETE FROM orders WHERE customer_id = suggest.writes(5)", "The database could not plan it: "),
				"a table that is gone":             passed("SELECT * FROM gone WHERE a = 1", "The database could not plan it: "),
				"the server's own tables":          passed("SELECT COUNT(*) FROM mysql.help_topic WHERE description LIKE '%x%'", "It reads the database's own tables"),
				"a ? for a value":                  passed("SELECT * FROM orders WHERE customer_id = ?", noValue),
				"no table":                         passed("SELECT 1", "Its plan reads its tables by their indexes"),
				"one row by its key":               passed("SELECT * FROM orders WHERE id = 5", "Its plan reads its tables by their indexes"),
				"an example the server cut short":  {SQL: "SELECT * FROM `orders` WHERE `code` = ?", Sample: "SELECT * FROM orders WHERE code = 'aaaa...", Database: "suggest", Passed: "The server keeps only the start"},
				"a range by what it returned":      {SQL: "SELECT * FROM `orders` WHERE `uncounted` > ?", Sample: "SELECT * FROM orders WHERE uncounted > 9998", Run: "SELECT * FROM orders WHERE uncounted > 9998", Database: "suggest", Calls: 3, Returned: 20, Want: []string{"orders: uncounted"}},
				"a value by what it returned":      {SQL: "SELECT * FROM `orders` WHERE `uncounted` = ?", Sample: "SELECT * FROM orders WHERE uncounted = 7", Run: "SELECT * FROM orders WHERE uncounted = 7", Database: "suggest", Calls: 3, Returned: 20, Want: []string{"orders: uncounted"}},
				"a count, which returned one row":  {SQL: "SELECT COUNT ( * ) FROM `orders` WHERE `uncounted` = ?", Sample: "SELECT COUNT(*) FROM orders WHERE uncounted = 7", Database: "suggest", Calls: 3, Returned: 1, Passed: "No statistics of the columns", Remedy: remedy},
				"an update, which changed no rows": {SQL: "UPDATE `orders` SET `note` = ? WHERE `uncounted` = ?", Sample: "UPDATE orders SET note = 'y' WHERE uncounted = 7", Database: "suggest", Calls: 3, Returned: 0, Passed: "No statistics of the columns", Remedy: remedy},
			}
			if !strings.HasPrefix(name, "MariaDB 10") {
				// The older MariaDB's histogram takes each value of a list for many more rows than it has.
				queries["a list of a thousand and more"] = typed("SELECT * FROM orders WHERE code IN ('k0'"+long.String()+")", "orders: code")
			}
			if !mariadb {
				// Only MySQL's histogram tells a value that no row has.
				queries["a value few rows have beside one that many do"] = typed("SELECT note FROM events WHERE kind = 2 AND note = 'y'", "events: kind, note widens events_kind")
			}
			if mariadb {
				maps.Copy(queries, map[string]enginetest.PlannedQuery{
					"a digest with no example": {SQL: "SELECT * FROM `orders` WHERE `code` = ?", Database: "suggest", Passed: "MariaDB keeps the query without its values", Remedy: "events_statements_history_long"},
				})
			}
			enginetest.SuggestIndexes(t, enginetest.Planned{
				DB: db, Schemas: []string{"suggest"},
				Drop:    []string{"DROP DATABASE IF EXISTS suggest"},
				Make:    append(suggestSchema, counted[mariadb]...),
				Reads:   func(t *testing.T, sql string) (float64, []string) { return readRows(t, pool, mariadb, sql) },
				Queries: queries,
				Unchanged: func(t *testing.T) string {
					var n string
					if err := pool.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM suggest.log").Scan(&n); err != nil {
						t.Fatal(err)
					}
					return n
				},
			})
		})
	}
}

var keyRead = regexp.MustCompile(`"key": "([^"]+)"`)

// readRows runs a statement, undoes it, and returns how many rows the server read for it and the indexes of its plan.
func readRows(t *testing.T, pool *sql.DB, mariadb bool, query string) (rows float64, indexes []string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, s := range []string{"USE suggest", "START TRANSACTION"} {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
	status := "performance_schema.session_status"
	if mariadb {
		status = "information_schema.SESSION_STATUS"
	}
	read := func() (n float64) {
		if err := conn.QueryRowContext(ctx, "SELECT SUM(VARIABLE_VALUE) FROM "+status+" WHERE VARIABLE_NAME LIKE 'Handler\\_read%'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var plan string
	if err := conn.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+query).Scan(&plan); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	for _, m := range keyRead.FindAllStringSubmatch(plan, -1) {
		indexes = append(indexes, m[1])
	}
	// What reading the status reads itself.
	first, second := read(), read()
	if strings.HasPrefix(query, "SELECT") {
		err = sqldb.Each(ctx, conn, query, nil, func(*sql.Rows) error { return nil })
	} else {
		_, err = conn.ExecContext(ctx, query)
	}
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return read() - second - (second - first), indexes
}

// A login that owns its own tables and administers nothing is given the same suggestion.
func TestSuggestIndexesToAnOwner(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			root := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			drop := []string{"DROP DATABASE IF EXISTS suggest_owned", "DROP USER IF EXISTS 'suggest_owner'@'%'"}
			counted := "ANALYZE TABLE suggest_owned.t UPDATE HISTOGRAM ON a"
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				counted = "ANALYZE TABLE suggest_owned.t PERSISTENT FOR ALL"
			}
			enginetest.Try(t, root, drop...)
			t.Cleanup(func() { enginetest.Try(t, root, drop...) })
			enginetest.ExecCommitted(t, root, "CREATE DATABASE suggest_owned CHARACTER SET utf8mb4", "CREATE TABLE suggest_owned.digits (d INT PRIMARY KEY)",
				"INSERT INTO suggest_owned.digits VALUES (0), (1), (2), (3), (4), (5), (6), (7), (8), (9)", "CREATE TABLE suggest_owned.t (id INT PRIMARY KEY, a INT NOT NULL)",
				"INSERT INTO suggest_owned.t SELECT n, n % 10000 FROM (SELECT 1 + a.d + 10 * b.d + 100 * c.d + 1000 * d.d + 10000 * e.d AS n FROM suggest_owned.digits a, suggest_owned.digits b, suggest_owned.digits c, suggest_owned.digits d, suggest_owned.digits e) x",
				"ANALYZE TABLE suggest_owned.t", counted, "CREATE USER 'suggest_owner'@'%' IDENTIFIED BY 'suggest_Owner1'", "GRANT ALL ON suggest_owned.* TO 'suggest_owner'@'%'")
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				enginetest.ExecCommitted(t, root, "GRANT SELECT ON mysql.column_stats TO 'suggest_owner'@'%'", "GRANT SELECT ON mysql.table_stats TO 'suggest_owner'@'%'")
			}
			owner := enginetest.OpenURL(t, Driver{}, strings.Replace(enginetest.As(t, raw, "suggest_owner", "suggest_Owner1"), "/dbselect", "/suggest_owned", 1))
			out := enginetest.Suggest(t, owner, engine.PlannedQuery{Typed: true, QueryStatistic: dbselectv1.QueryStatistic_builder{
				Query: new("SELECT id FROM t WHERE a = 77"), Database: new("suggest_owned"),
			}.Build()})
			if len(out.GetFindings()) != 1 || out.GetFindings()[0].GetColumns()[0] != "a" {
				t.Fatalf("suggested %v", out)
			}
		})
	}
}

// A query as the server lists it is planned by the example kept of it, with what each call returned.
func TestSuggestIndexesOfADigest(t *testing.T) {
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
			pool := serverOf(t, db).db
			var kept int
			if err := pool.QueryRowContext(t.Context(), "SELECT @@performance_schema").Scan(&kept); err != nil {
				t.Fatal(err)
			}
			if kept == 0 {
				t.Skip("performance_schema is off")
			}
			enginetest.Try(t, db, "DROP DATABASE IF EXISTS suggest_digest")
			enginetest.ExecCommitted(t, db, "CREATE DATABASE suggest_digest", "CREATE TABLE suggest_digest.digits (d INT PRIMARY KEY)",
				"INSERT INTO suggest_digest.digits VALUES (0), (1), (2), (3), (4), (5), (6), (7), (8), (9)", "CREATE TABLE suggest_digest.t (id INT PRIMARY KEY, a INT NOT NULL)",
				"INSERT INTO suggest_digest.t SELECT n, n % 10000 FROM (SELECT 1 + a.d + 10 * b.d + 100 * c.d + 1000 * d.d + 10000 * e.d AS n FROM suggest_digest.digits a, suggest_digest.digits b, suggest_digest.digits c, suggest_digest.digits d, suggest_digest.digits e) x",
				"ANALYZE TABLE suggest_digest.t")
			defer enginetest.Try(t, db, "DROP DATABASE IF EXISTS suggest_digest")
			conn, err := pool.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.ExecContext(t.Context(), "USE suggest_digest"); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err := sqldb.Each(t.Context(), conn, "SELECT id, a FROM t WHERE a = 77", nil, func(*sql.Rows) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			counters, err := db.(engine.QueryLister).QueryCounters(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			var mine []*engine.QueryCounter
			for _, c := range counters.Queries {
				if c.Database == "suggest_digest" {
					mine = append(mine, c)
				}
			}
			if err := db.(engine.QueryLister).QueryTexts(t.Context(), false, mine); err != nil {
				t.Fatal(err)
			}
			for _, c := range mine {
				if !strings.Contains(c.Text, "WHERE `a` = ?") {
					continue
				}
				out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{
					Id: new(c.ID), Query: new(c.Text), Sample: new(c.Sample), Database: new(c.Database), Calls: new(c.Calls), Rows: new(c.Rows),
				}.Build()})
				if len(out.GetFindings()) != 1 || out.GetFindings()[0].GetColumns()[0] != "a" || out.GetFindings()[0].GetQueries()[0].GetRowsFound() != 10 {
					t.Fatalf("suggested %v", out)
				}
				return
			}
			t.Fatalf("the query is not among %d", len(mine))
		})
	}
}
