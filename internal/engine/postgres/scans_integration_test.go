package postgres

import (
	"context"
	neturl "net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const suggestSchemaSQL = `
CREATE SCHEMA suggest;
CREATE TYPE suggest.stage AS ENUM ('new', 'paid', 'sent', 'done', 'lost');
CREATE TABLE suggest.customers (id INT PRIMARY KEY, email VARCHAR(80) NOT NULL, name TEXT NOT NULL, region INT NOT NULL);
CREATE TABLE suggest."Orders" (
  id INT PRIMARY KEY, customer_id INT NOT NULL CONSTRAINT orders_customer REFERENCES suggest.customers,
  stage suggest.stage NOT NULL, created_at TIMESTAMPTZ NOT NULL, total NUMERIC(10, 2) NOT NULL, code VARCHAR(20) NOT NULL,
  word TEXT NOT NULL, note TEXT, doc JSON, body TEXT, shop INT NOT NULL, day DATE NOT NULL, gone_at TIMESTAMPTZ
);
INSERT INTO suggest.customers SELECT n, 'c' || n || '@example.com', 'n' || n, n % 2000 FROM generate_series(1, 20000) n;
INSERT INTO suggest."Orders"
SELECT n, 1 + n % 20000, (ARRAY['new', 'paid', 'sent', 'done', 'lost'])[1 + n % 5]::suggest.stage, '2026-01-01'::timestamptz + n * interval '1 minute',
       n % 977, 'k' || n % 50000, 'w' || n % 40000, CASE WHEN n % 1000 = 0 THEN 'x' END, '{}', repeat('b', 900) || n, n % 40,
       '2020-01-01'::date + n % 2000, CASE WHEN n % 3 = 0 THEN now() END
FROM generate_series(1, 200000) n;
CREATE INDEX orders_shop ON suggest."Orders" (shop);
CREATE INDEX orders_stage_total ON suggest."Orders" (stage, total);
CREATE TABLE suggest.events AS
SELECT n AS id, n % 4 AS kind, '2026-01-01'::timestamptz + (n * 7919 % 200000) * interval '1 minute' AS at, CASE WHEN n % 2 = 0 THEN 'x' END AS note FROM generate_series(1, 200000) n;
CREATE INDEX events_kind ON suggest.events (kind);
CREATE TABLE suggest.small AS SELECT n AS id, n % 100 AS a FROM generate_series(1, 2000) n;
CREATE TABLE suggest.fresh WITH (autovacuum_enabled = false) AS SELECT n AS id, n % 10000 AS a FROM generate_series(1, 30000) n;
CREATE TABLE suggest.parted (id INT NOT NULL, a INT NOT NULL, at DATE NOT NULL) PARTITION BY RANGE (at);
CREATE TABLE suggest.parted_1 PARTITION OF suggest.parted FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE suggest.parted_2 PARTITION OF suggest.parted FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
INSERT INTO suggest.parted SELECT n, n % 30000, '2026-01-01'::date + n % 59 FROM generate_series(1, 200000) n;
CREATE TABLE suggest.log (n INT);
CREATE FUNCTION suggest.writes(n INT) RETURNS INT LANGUAGE plpgsql AS $$ BEGIN INSERT INTO suggest.log VALUES (n); RETURN n; END $$;
CREATE FUNCTION suggest.innocent(n INT) RETURNS INT IMMUTABLE LANGUAGE plpgsql AS $$ BEGIN RETURN suggest.writes(n); END $$;
ANALYZE suggest.customers, suggest."Orders", suggest.events, suggest.small, suggest.parted, suggest.parted_1, suggest.parted_2`

func TestSuggestIndexes(t *testing.T) {
	t.Parallel()
	eachServer(t, testSuggestIndexes)
}

func testSuggestIndexes(t *testing.T, url string) {
	sessionless(t, url)
	// The extension is for a database of the test's own.
	admin := enginetest.OpenURL(t, Driver{}, url).(*PostgreSQL).pool
	for _, sql := range []string{"DROP DATABASE IF EXISTS suggest_indexes WITH (FORCE)", "CREATE DATABASE suggest_indexes"} {
		if _, err := admin.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE suggest_indexes WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	own, err := neturl.Parse(url)
	if err != nil {
		t.Fatal(err)
	}
	own.Path = "/suggest_indexes"
	db := enginetest.OpenURL(t, Driver{}, own.String())
	pool := db.(*PostgreSQL).pool
	_, err = pool.Exec(t.Context(), "CREATE EXTENSION IF NOT EXISTS hypopg")
	tried := "HypoPG"
	if err != nil {
		tried = ""
	}
	t.Logf("tried with %q", tried)
	t.Cleanup(func() {
		// What a plan and its trial make is the session's, which the next to use the connection has too.
		one, err := Driver{}.Open(context.Background(), engine.Params{URL: own.String(), PoolSize: 1, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer one.Close()
		if _, err := one.(*PostgreSQL).pool.Exec(context.Background(), "CREATE TABLE left_over AS SELECT n AS id, n % 10000 AS a FROM generate_series(1, 30000) n; ANALYZE left_over"); err != nil {
			t.Fatal(err)
		}
		for sql, findings := range map[string]int{"SELECT * FROM left_over WHERE a = $1": 1, "SELECT * FROM left_over WHERE a = $1 AND gone = $2": 0, "SELECT * FROM left_over WHERE id + 1 = $1": 0} {
			out, err := engine.SuggestIndexes(context.Background(), one, one.(*PostgreSQL), []engine.PlannedQuery{{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(sql)}.Build()}}, func(int) {})
			if err != nil || len(out.GetFindings()) != findings {
				t.Errorf("%s: %v, %v", sql, out, err)
			}
		}
		count := "SELECT (SELECT count(*) FROM pg_prepared_statements WHERE name LIKE 'dbselect%')"
		if tried != "" {
			count += " + (SELECT count(*) FROM public.hypopg())"
		}
		var left int
		if err := one.(*PostgreSQL).pool.QueryRow(context.Background(), count).Scan(&left); err != nil || left != 0 {
			t.Errorf("%d prepared statements and hypothetical indexes are left, %v", left, err)
		}
	})
	enginetest.SuggestIndexes(t, enginetest.Planned{
		DB: db, Schemas: []string{"suggest"}, Tried: tried,
		Drop:  []string{"DROP SCHEMA IF EXISTS suggest CASCADE"},
		Make:  []string{suggestSchemaSQL},
		Reads: func(t *testing.T, sql string) (float64, []string) { return readRows(t, pool, sql) },
		Unchanged: func(t *testing.T) string {
			var n string
			if err := pool.QueryRow(t.Context(), "SELECT count(*)::text FROM suggest.log").Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		},
		Queries: map[string]enginetest.PlannedQuery{
			"one value": {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = $1`, Run: `SELECT * FROM suggest."Orders" WHERE customer_id = 7`,
				Want: []string{"Orders: customer_id"}},
			"a value as it was typed": {SQL: `SELECT * FROM suggest."Orders" o WHERE o.customer_id = 7 -- mine`, Typed: true,
				Want: []string{"Orders: customer_id"}},
			// pg_stat_statements puts a parameter where the server reads only a value written out.
			"a value after its type's name": {SQL: `SELECT id, created_at + interval $1 hour, extract($2 from created_at), day - date $3 FROM suggest."Orders" WHERE customer_id = $4 AND created_at < timestamp with time zone $5`,
				Run:  `SELECT id, created_at + interval '1' hour, extract(epoch from created_at), day - date '2020-01-01' FROM suggest."Orders" WHERE customer_id = 7 AND created_at < timestamp with time zone '2030-01-01'`,
				Want: []string{"Orders: customer_id"}},
			"a parameter the server reads nowhere":        {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id IN ($1 $2)`, Passed: "pg_stat_statements keeps it with a number in place of a value"},
			"a parameter the server reads nowhere, typed": {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id IN ($1 $2)`, Typed: true, Passed: `The database could not plan it: syntax error at or near "$2"`},
			"a name by the type its index has": {SQL: `SELECT * FROM suggest."Orders" WHERE code = $1`, Run: `SELECT * FROM suggest."Orders" WHERE code = 'k7'`,
				Want: []string{"Orders: code"}},
			"a value, a sort, and a limit": {SQL: `SELECT * FROM suggest."Orders" WHERE stage = $1 ORDER BY created_at DESC LIMIT $2`, Calls: 5, Returned: 20,
				Run: `SELECT * FROM suggest."Orders" WHERE stage = 'paid' ORDER BY created_at DESC LIMIT 20`, Want: []string{"Orders: stage, created_at"}},
			"a limit that is not known": {SQL: `SELECT * FROM suggest."Orders" WHERE stage = $1 ORDER BY created_at DESC LIMIT $2`,
				Passed: "Its conditions keep too many rows"},
			"a sort and a limit":           {SQL: `SELECT id FROM suggest."Orders" ORDER BY created_at LIMIT 5`, Want: []string{"Orders: created_at"}},
			"a sort without a limit":       {SQL: `SELECT * FROM suggest."Orders" ORDER BY created_at`, Passed: "It asks for every row"},
			"a limit that soon has enough": {SQL: `SELECT * FROM suggest.events WHERE note IS NULL LIMIT 1`, Passed: "It reads too few rows"},
			"a range by what it returned": {SQL: `SELECT * FROM suggest."Orders" WHERE created_at > $1`, Calls: 3, Returned: 50,
				Run: `SELECT * FROM suggest."Orders" WHERE created_at > '2026-05-19 20:30:00+00'`, Want: []string{"Orders: created_at"}},
			"a range that is not known":      {SQL: `SELECT count(*) FROM suggest."Orders" WHERE created_at > $1`, Calls: 3, Returned: 1, Passed: "It asks for a range whose ends"},
			"a range of most of a table":     {SQL: `SELECT * FROM suggest."Orders" WHERE created_at > '2026-01-05'`, Passed: "Its conditions keep too many rows"},
			"a short range":                  {SQL: `SELECT sum(total) FROM suggest."Orders" WHERE day BETWEEN '2021-01-01' AND '2021-01-05'`, Want: []string{"Orders: day"}},
			"a value that many rows have":    {SQL: `SELECT count(*) FROM suggest."Orders" WHERE stage = $1`, Passed: "Its conditions keep too many rows"},
			"no value, in many rows":         {SQL: `SELECT * FROM suggest."Orders" WHERE gone_at IS NULL`, Passed: "Its conditions keep too many rows"},
			"an OR":                          {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = $1 OR total = $2`, Passed: "Its conditions are ones that no index"},
			"a value of either of two":       {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = 5 OR customer_id = 9`, Want: []string{"Orders: customer_id"}},
			"a pattern":                      {SQL: `SELECT * FROM suggest."Orders" WHERE word LIKE $1`, Passed: "Its conditions are ones that no index"},
			"an expression":                  {SQL: `SELECT * FROM suggest."Orders" WHERE lower(word) = $1`, Passed: "Its conditions are ones that no index"},
			"a calculation":                  {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id + 1 = $1`, Passed: "Its conditions are ones that no index"},
			"another type":                   {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = 5.5`, Want: []string{"Orders: mismatch customer_id"}},
			"a day of a time":                {SQL: `SELECT * FROM suggest."Orders" WHERE created_at::date = $1`, Want: []string{"Orders: mismatch created_at"}},
			"another collation":              {SQL: `SELECT * FROM suggest."Orders" WHERE word COLLATE "C" = $1`, Want: []string{"Orders: mismatch word"}},
			"another collation of the value": {SQL: `SELECT * FROM suggest."Orders" WHERE word = $1 COLLATE "C"`, Passed: "Its conditions are ones that no index"},
			"another collation of a varchar": {SQL: `SELECT * FROM suggest."Orders" WHERE code COLLATE "C" = $1`, Passed: "Its conditions are ones that no index"},
			"a wide column":                  {SQL: `SELECT * FROM suggest."Orders" WHERE body = $1`, Passed: "The columns it filters by are too wide"},
			"a small table":                  {SQL: `SELECT * FROM suggest.small WHERE a = $1`, Passed: "It reads too few rows"},
			"a table with no statistics":     {SQL: `SELECT * FROM suggest.fresh WHERE a = $1`, Passed: "No statistics of the columns", Remedy: `ANALYZE "suggest"."fresh";`},
			"a partitioned table":            {SQL: `SELECT * FROM suggest.parted WHERE a = $1`, Run: `SELECT * FROM suggest.parted WHERE a = 5`, Want: []string{"parted: a"}},
			"an index to widen": {SQL: `SELECT * FROM suggest.events WHERE kind = $1 ORDER BY at LIMIT 10`, Run: `SELECT * FROM suggest.events WHERE kind = 2 ORDER BY at LIMIT 10`,
				Want: []string{"events: kind, at widens events_kind"}},
			"a join by a key with no index": {SQL: `SELECT o.total FROM suggest.customers c JOIN suggest."Orders" o ON o.customer_id = c.id WHERE c.region = $1`,
				Run: `SELECT o.total FROM suggest.customers c JOIN suggest."Orders" o ON o.customer_id = c.id WHERE c.region = 7`, Want: []string{"Orders: customer_id"}},
			"a join of every row": {SQL: `SELECT sum(o.total) FROM suggest.customers c JOIN suggest."Orders" o ON o.customer_id = c.id`, Passed: "Its conditions keep too many rows"},
			"a subquery for each row": {SQL: `SELECT c.name, (SELECT max(o.total) FROM suggest."Orders" o WHERE o.customer_id = c.id) FROM suggest.customers c WHERE c.id < 20`,
				Want: []string{"Orders: customer_id"}},
			"an update": {SQL: `UPDATE suggest."Orders" SET note = $1 WHERE customer_id = $2`, Run: `UPDATE suggest."Orders" SET note = 'y' WHERE customer_id = 9`,
				Want: []string{"Orders: customer_id"}},
			"a delete":                                {SQL: `DELETE FROM suggest."Orders" WHERE word = $1`, Run: `DELETE FROM suggest."Orders" WHERE word = 'w9'`, Want: []string{"Orders: word"}},
			"an update of every row":                  {SQL: `UPDATE suggest."Orders" SET note = $1`, Passed: "It is not a plain UPDATE"},
			"a CTE that writes":                       {SQL: `WITH gone AS (DELETE FROM suggest."Orders" WHERE customer_id = $1 RETURNING *) SELECT * FROM gone`, Passed: "It may write"},
			"a read that locks":                       {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = $1 FOR UPDATE`, Passed: "It may write"},
			"two statements":                          {SQL: `SELECT 1; DROP TABLE suggest.small`, Passed: "It is not one statement"},
			"a function that writes as it is planned": {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = suggest.innocent(5)`, Passed: "The database could not plan it: cannot execute INSERT in a read-only transaction"},
			"a table that is gone":                    {SQL: `SELECT * FROM suggest.gone WHERE a = $1`, Passed: `The database could not plan it: relation "suggest.gone" does not exist`},
			"the server's own tables":                 {SQL: `SELECT count(*) FROM pg_catalog.pg_attribute WHERE attname || 'x' = $1`, Passed: "It reads the database's own tables"},
			"the order of an index, for few of its rows": {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = $1 ORDER BY id LIMIT 1`, Run: `SELECT * FROM suggest."Orders" WHERE customer_id = 19000 ORDER BY id LIMIT 1`,
				Want: []string{"Orders: customer_id"}},
			"every value of an array": {SQL: `SELECT * FROM suggest."Orders" WHERE customer_id = ALL ('{7,7}'::int[])`, Passed: "Its conditions are ones that no index"},
			"a sample":                {SQL: `SELECT * FROM suggest."Orders" TABLESAMPLE SYSTEM (1) WHERE customer_id = 7`, Passed: "Its plan reads its tables by their indexes, or scans none that one could serve"},
			"no table":                {SQL: `SELECT 1`, Passed: "Its plan reads its tables by their indexes"},
		},
	})
}

// Planning runs a function it can work out beforehand, and what one leaves beyond its rows goes with the plan.
func TestPlanningLeavesNothing(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, Pooler: serverOf(url).pooler, PoolSize: 1, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		enginetest.Try(t, db, "DROP SCHEMA planning CASCADE")
		enginetest.ExecCommitted(t, db, `CREATE SCHEMA planning; CREATE TABLE planning.t AS SELECT n AS id, n % 10000 AS a FROM generate_series(1, 30000) n; ANALYZE planning.t;
			CREATE FUNCTION planning.tells() RETURNS INT STABLE LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_notify('planning', 'told'), set_config('planning.left', 'left', false); RETURN 7; END $$`)
		defer enginetest.Exec(t, db, "DROP SCHEMA planning CASCADE")
		pool := db.(*PostgreSQL).pool
		listener, err := pool.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		told := listener.Hijack()
		defer told.Close(context.Background())
		if _, err := told.Exec(t.Context(), "LISTEN planning"); err != nil {
			t.Fatal(err)
		}
		out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM planning.t WHERE a = planning.tells()")}.Build()})
		if len(out.GetFindings()) != 1 {
			t.Errorf("suggested %v", out)
		}
		var left string
		if err := pool.QueryRow(t.Context(), "SELECT COALESCE(current_setting('planning.left', true), '')").Scan(&left); err != nil || left != "" {
			t.Errorf("planning left the setting %q, %v", left, err)
		}
		if serverOf(url).pooler {
			return
		}
		// What was told before this is here before its answer is.
		if _, err := told.Exec(t.Context(), "SELECT 1"); err != nil {
			t.Fatal(err)
		}
		waiting, cancel := context.WithCancel(t.Context())
		cancel()
		if n, err := told.WaitForNotification(waiting); err == nil {
			t.Errorf("planning told %q", n.Payload)
		}
	})
}

// readRows runs a statement, undoes it, and returns how many rows of its tables it read and the indexes it read.
func readRows(t *testing.T, pool interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}, sql string) (rows float64, indexes []string) {
	t.Helper()
	tx, err := pool.BeginTx(t.Context(), pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	var text string
	if err := tx.QueryRow(t.Context(), "EXPLAIN (ANALYZE, VERBOSE, FORMAT JSON) "+sql).Scan(&text); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	top, err := topOf(text)
	if err != nil {
		t.Fatal(err)
	}
	var visit func(engine.Object)
	visit = func(o engine.Object) {
		if kind := o.String("Node Type"); strings.Contains(kind, "Scan") && kind != "Bitmap Index Scan" {
			loops, _ := o.Number("Actual Loops")
			for _, key := range []string{"Actual Rows", "Rows Removed by Filter", "Rows Removed by Index Recheck"} {
				n, _ := o.Number(key)
				rows += n * loops
			}
		}
		if x := o.String("Index Name"); x != "" {
			indexes = append(indexes, x)
		}
		for _, c := range plansOf(o) {
			visit(c)
		}
	}
	visit(top)
	// A partition's index by the name of the one it is a part of.
	for i, x := range indexes {
		if err := tx.QueryRow(t.Context(), "SELECT r.relname FROM pg_class c JOIN pg_class r ON r.oid = COALESCE(pg_partition_root(c.oid), c.oid) WHERE c.relname = $1", x).Scan(&indexes[i]); err != nil {
			t.Fatal(err)
		}
	}
	return rows, indexes
}

// A pooler keeps a connection for a transaction alone: a plan and its trial are each one.
func TestSuggestIndexesThroughAPooler(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		if !serverOf(url).pooler {
			t.Skip("the server is reached with no pooler")
		}
		db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, Pooler: true, PoolSize: 2, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		enginetest.Try(t, db, "DROP SCHEMA suggest CASCADE")
		enginetest.ExecCommitted(t, db, "CREATE SCHEMA suggest; CREATE TABLE suggest.t AS SELECT n AS id, n % 10000 AS a FROM generate_series(1, 30000) n; ANALYZE suggest.t")
		defer enginetest.Exec(t, db, "DROP SCHEMA suggest CASCADE")
		for range 5 {
			out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM suggest.t WHERE a = $1")}.Build()})
			if len(out.GetFindings()) != 1 || out.GetFindings()[0].GetIndex() != "t_a_idx" {
				t.Fatalf("suggested %v", out)
			}
		}
	})
}

// A table that is vacuumed or altered while an index is tried on it is given the same suggestion.
func TestSuggestIndexesBesideChanges(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		admin := enginetest.OpenURL(t, Driver{}, url).(*PostgreSQL).pool
		drop := "DROP DATABASE IF EXISTS suggest_beside WITH (FORCE)"
		for _, sql := range []string{drop, "CREATE DATABASE suggest_beside"} {
			if _, err := admin.Exec(t.Context(), sql); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { _, _ = admin.Exec(context.Background(), drop) })
		own, err := neturl.Parse(url)
		if err != nil {
			t.Fatal(err)
		}
		own.Path = "/suggest_beside"
		db := enginetest.OpenURL(t, Driver{}, own.String())
		pool := db.(*PostgreSQL).pool
		if _, err := pool.Exec(t.Context(), "CREATE EXTENSION hypopg"); err != nil {
			t.Skipf("no index is tried without HypoPG: %v", err)
		}
		if _, err := pool.Exec(t.Context(), "CREATE TABLE busy WITH (autovacuum_enabled = false) AS SELECT n AS id, n % 10000 AS a FROM generate_series(1, 50000) n; ANALYZE busy"); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		changed := make(chan int)
		go func() {
			n := 0
			for ; ctx.Err() == nil; n++ {
				_, _ = pool.Exec(ctx, "ALTER TABLE busy SET (fillfactor = "+strconv.Itoa(50+n%50)+")")
				time.Sleep(2 * time.Millisecond)
			}
			changed <- n
		}()
		for range 100 {
			out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new("DELETE FROM busy WHERE a = $1")}.Build()})
			if len(out.GetFindings()) != 1 {
				t.Errorf("suggested %v", out)
				break
			}
		}
		stop()
		if n := <-changed; n < 20 {
			t.Errorf("the table was altered %d times", n)
		}
	})
}
