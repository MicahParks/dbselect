package sqlite

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var suggestSchema = []string{
	"CREATE TABLE numbers (n INTEGER PRIMARY KEY)",
	"INSERT INTO numbers WITH RECURSIVE k(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM k WHERE n < 200000) SELECT n FROM k",
	"CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT NOT NULL, region INT NOT NULL)",
	"INSERT INTO customers SELECT n, 'c' || n || '@example.com', n % 2000 FROM numbers WHERE n <= 20000",
	`CREATE TABLE "Or ders" (id INTEGER PRIMARY KEY, customer_id INT NOT NULL, stage TEXT NOT NULL, at TEXT NOT NULL, total REAL, word TEXT, nick TEXT COLLATE NOCASE, body TEXT, kind INT, gone INT)`,
	`INSERT INTO "Or ders" SELECT n, 1 + n * 7919 % 20000, substr('abcde', 1 + n % 5, 1), datetime('2026-01-01', (n * 7919 % 200000) || ' minutes'), n % 977, 'w' || (n % 40000), 'N' || (n % 40000),
	 printf('%.1200c', 'b') || n, n % 4, CASE WHEN n % 1000 = 0 THEN n END FROM numbers`,
	`CREATE INDEX "orders_kind" ON "Or ders" (kind)`,
	"CREATE TABLE small (id INTEGER PRIMARY KEY, a INT)",
	"INSERT INTO small SELECT n, n FROM numbers WHERE n <= 900",
	"CREATE TABLE twos (a INT, b INT, c INT, PRIMARY KEY (a, b)) WITHOUT ROWID",
	"INSERT INTO twos SELECT n, n, n % 5000 FROM numbers WHERE n <= 30000",
	"CREATE TABLE stamps (id INTEGER PRIMARY KEY, a INT)",
	"INSERT INTO stamps SELECT n * 1000000007, n % 30000 FROM numbers WHERE n <= 100000",
	`CREATE VIEW open_orders AS SELECT * FROM "Or ders" WHERE gone IS NULL`,
	"CREATE TABLE empty (a INT)",
}

func TestSuggestIndexes(t *testing.T) {
	t.Run("without statistics", func(t *testing.T) { testSuggestIndexes(t) })
	t.Run("after ANALYZE", func(t *testing.T) { testSuggestIndexes(t, "ANALYZE") })
}

func testSuggestIndexes(t *testing.T, after ...string) {
	db, file := prepared(t)
	// The queries run in this process, whatever runs the suggestions' statements: no sqlite3 takes a function of it.
	opened, err := Driver{}.Open(t.Context(), engine.Params{File: file, PoolSize: 1, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.Close)
	reader := opened.(*DB).db
	reader.SetMaxOpenConns(1)
	reader.SetConnMaxIdleTime(0)
	calls := 0
	conn, err := reader.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// A condition written first is asked of every row read.
	err = conn.Raw(func(c any) error {
		return c.(interface {
			function(string, *sqlite.FunctionImpl) error
		}).function("seen", &sqlite.FunctionImpl{
			NArgs: 1, Scalar: func(sqlite.Context, []sqlite.Value) (sqlite.Value, error) {
				calls++
				return sqlite.IntegerValue(1), nil
			},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	enginetest.SuggestIndexes(t, enginetest.Planned{
		DB: db, Schemas: []string{Schema}, Tried: "SQLite's own planner, on an empty copy of the tables",
		Make: append(slices.Clone(suggestSchema), after...),
		Reads: func(t *testing.T, statement string) (float64, []string) {
			calls = 0
			read := func(statement string, each func(rows *sql.Rows)) {
				rows, err := reader.QueryContext(t.Context(), statement)
				if err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
				defer rows.Close()
				for rows.Next() {
					each(rows)
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
			}
			// An EXPLAIN alone does not see that another connection changed the schema.
			read(statement, func(*sql.Rows) {})
			var indexes []string
			read("EXPLAIN QUERY PLAN "+statement, func(rows *sql.Rows) {
				var id, parent, unused, detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				if _, x, ok := strings.Cut(detail, " INDEX "); ok {
					x, _, _ = strings.Cut(x, " (")
					indexes = append(indexes, x)
				}
			})
			return float64(calls), indexes
		},
		Unchanged: func(t *testing.T) string {
			var n, stat int
			if err := db.db.QueryRow(`SELECT (SELECT count(*) FROM "Or ders" WHERE id > 0), (SELECT count(*) FROM sqlite_master)`).Scan(&n, &stat); err != nil {
				t.Fatal(err)
			}
			return fmt.Sprint(n, stat)
		},
		Queries: map[string]enginetest.PlannedQuery{
			"one value": {Typed: true, SQL: `SELECT * FROM "Or ders" WHERE customer_id = 7`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND customer_id = 7`,
				Want: []string{"Or ders: customer_id"}},
			"a parameter": {SQL: `SELECT * FROM "Or ders" o WHERE o.word = ?`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND o.word = 'w7'`, Want: []string{"Or ders: word"}},
			"two values": {SQL: `SELECT * FROM "Or ders" o WHERE stage = 'a' AND total = 5`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND stage = 'a' AND total = 5`,
				Want: []string{"Or ders: total, stage"}},
			"a value, a sort, and a limit": {SQL: `SELECT * FROM "Or ders" WHERE stage = 'a' ORDER BY at DESC LIMIT 10`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND stage = 'a' ORDER BY at DESC LIMIT 10`,
				Want: []string{"Or ders: stage, at"}},
			"a sort by two, and a limit": {SQL: `SELECT * FROM "Or ders" ORDER BY at DESC, total LIMIT 10`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) ORDER BY at DESC, total LIMIT 10`,
				Want: []string{"Or ders: at, total DESC"}},
			"an index to widen":           {SQL: `SELECT * FROM "Or ders" WHERE stage = 'a' AND kind = 2 ORDER BY at LIMIT 10`, Passed: "Its plan reads its tables by their indexes"},
			"a value that many rows have": {SQL: `SELECT * FROM "Or ders" WHERE stage = 'a'`, Passed: "Its conditions keep too many rows"},
			"no value, in few rows":       {SQL: `SELECT * FROM "Or ders" WHERE gone IS NOT NULL AND total = 5`, Want: []string{"Or ders: total"}, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND gone IS NOT NULL AND total = 5`},
			"no value, in most rows":      {SQL: `SELECT * FROM "Or ders" WHERE gone IS NULL`, Passed: "Its conditions keep too many rows"},
			"through a view": {SQL: `SELECT * FROM open_orders WHERE customer_id = 5`, Run: `SELECT * FROM open_orders o WHERE seen(o.id) AND customer_id = 5`,
				Want: []string{"Or ders: customer_id"}},
			"a range":       {SQL: `SELECT * FROM "Or ders" WHERE at > '2026-05-01'`, Passed: "It asks for a range whose ends"},
			"an OR":         {SQL: `SELECT * FROM "Or ders" WHERE customer_id = 1 OR word = 'x'`, Passed: "Its conditions are ones that no index"},
			"an expression": {SQL: `SELECT * FROM "Or ders" WHERE lower(word) = 'x'`, Passed: "Its conditions are ones that no index"},
			"a collation":   {SQL: `SELECT * FROM "Or ders" WHERE word = 'x' COLLATE NOCASE`, Passed: "Its conditions are ones that no index"},
			"a column's own collation": {SQL: `SELECT * FROM "Or ders" WHERE nick = 'n5'`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND nick = 'n5'`,
				Want: []string{"Or ders: nick"}},
			"a wide column":          {SQL: `SELECT * FROM "Or ders" WHERE body = 'x'`, Passed: "The columns it filters by are too wide"},
			"a small table":          {SQL: `SELECT * FROM small WHERE a = 5`, Passed: "It reads too few rows"},
			"an empty table":         {SQL: `SELECT * FROM empty WHERE a = 5`, Passed: "It reads too few rows"},
			"a table with no row id": {SQL: `SELECT * FROM twos WHERE c = 5`, Run: `SELECT * FROM twos o WHERE seen(o.a) AND c = 5`, Want: []string{"twos: c"}},
			"row ids far apart":      {SQL: `SELECT * FROM stamps WHERE a = 5`, Run: `SELECT * FROM stamps o WHERE seen(o.id) AND a = 5`, Want: []string{"stamps: a"}},
			"a join": {SQL: `SELECT o.* FROM customers c JOIN "Or ders" o ON o.customer_id = c.id WHERE c.email = 'c7@example.com'`,
				Run: `SELECT o.* FROM customers c JOIN "Or ders" o ON seen(o.id) AND o.customer_id = c.id WHERE c.email = 'c7@example.com'`, Want: []string{"Or ders: customer_id"}},
			"a list": {SQL: `SELECT * FROM "Or ders" WHERE customer_id IN (1, 2, 3) ORDER BY at LIMIT 5`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND customer_id IN (1, 2, 3) ORDER BY at LIMIT 5`,
				Want: []string{"Or ders: customer_id"}},
			"every row":   {SQL: `SELECT sum(total) FROM "Or ders"`, Passed: "It asks for every row"},
			"the key":     {SQL: `SELECT * FROM "Or ders" WHERE id = 5`, Passed: "Its plan reads its tables by their indexes"},
			"a delete":    {SQL: `DELETE FROM "Or ders" WHERE customer_id = 5`, Run: `SELECT * FROM "Or ders" o WHERE seen(o.id) AND customer_id = 5`, Want: []string{"Or ders: customer_id"}},
			"no table":    {SQL: `SELECT 1`, Passed: "Its plan reads its tables by their indexes"},
			"a mistake":   {SQL: `SELECT * FROM nowhere`, Passed: "The database could not plan it: no such table: nowhere"},
			"an insert":   {SQL: `INSERT INTO small VALUES (1, 2)`, Passed: "It is neither a query"},
			"a pragma":    {SQL: `PRAGMA user_version = 5`, Passed: "It is neither a query"},
			"two at once": {SQL: `SELECT 1; DELETE FROM small`, Passed: "It is not one statement"},
		},
	})
}

func (c *conn) function(name string, impl *sqlite.FunctionImpl) error {
	return c.raw.CreateFunction(name, impl)
}
