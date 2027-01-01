package postgres

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	depTable    = dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE
	depView     = dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW
	depKey      = dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	depIndex    = dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
	depTrigger  = dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER
	depSequence = dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE
	depType     = dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE
	depFunction = dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
)

var depsDrop = []string{"DROP PUBLICATION IF EXISTS deps_pub", "DROP SCHEMA IF EXISTS deps2 CASCADE", "DROP SCHEMA IF EXISTS deps CASCADE"}

var depsSetup = []string{
	"CREATE SCHEMA deps",
	"CREATE SCHEMA deps2",
	"CREATE TYPE deps.state AS ENUM ('new', 'paid')",
	"CREATE SEQUENCE deps.ticket_seq",
	"CREATE FUNCTION deps.tax(n numeric) RETURNS numeric LANGUAGE sql IMMUTABLE AS $$ SELECT n * 0.2 $$",
	"CREATE FUNCTION deps.touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.total := coalesce(NEW.total, 0); RETURN NEW; END $$",
	"CREATE TABLE deps.customers (id int PRIMARY KEY, name text)",
	"CREATE UNIQUE INDEX customers_name_idx ON deps.customers (name)",
	`CREATE TABLE deps.orders (
		id int PRIMARY KEY,
		customer_id int CONSTRAINT orders_customer_fk REFERENCES deps.customers (id),
		parent_id int CONSTRAINT orders_parent_fk REFERENCES deps.orders (id),
		code varchar(20) CONSTRAINT orders_code_key UNIQUE,
		total numeric(10, 2) CONSTRAINT orders_total_check CHECK (total >= 0),
		state deps.state DEFAULT 'new',
		ticket int DEFAULT nextval('deps.ticket_seq'),
		"Mixed Case" text,
		taxed numeric GENERATED ALWAYS AS (deps.tax(total)) STORED,
		CONSTRAINT orders_range_check CHECK (total < 1000000 OR code IS NOT NULL))`,
	"CREATE INDEX orders_total_idx ON deps.orders (customer_id, total)",
	"CREATE INDEX orders_lower_idx ON deps.orders (lower(code)) WHERE total > 0",
	"CREATE TRIGGER orders_touch BEFORE UPDATE OF total ON deps.orders FOR EACH ROW EXECUTE FUNCTION deps.touch()",
	"CREATE TRIGGER orders_new BEFORE INSERT ON deps.orders FOR EACH ROW EXECUTE FUNCTION deps.touch()",
	"CREATE POLICY orders_own ON deps.orders USING (customer_id > 0)",
	"CREATE TABLE deps.order_lines (id int PRIMARY KEY, order_id int CONSTRAINT lines_order_fk REFERENCES deps.orders (id) ON DELETE CASCADE, note text)",
	`CREATE TABLE deps2.invoices (id int PRIMARY KEY, order_code varchar(20) CONSTRAINT invoices_order_fk REFERENCES deps.orders (code),
		customer_name text CONSTRAINT invoices_customer_fk REFERENCES deps.customers (name))`,
	"CREATE VIEW deps.order_totals AS SELECT id, total FROM deps.orders",
	"CREATE VIEW deps.all_orders AS SELECT * FROM deps.orders",
	"CREATE VIEW deps.monthly_report AS SELECT sum(total) AS total FROM deps.order_totals",
	"CREATE MATERIALIZED VIEW deps.order_stats AS SELECT customer_id, count(*) AS n FROM deps.orders GROUP BY customer_id",
	"CREATE FUNCTION deps.order_count() RETURNS bigint LANGUAGE sql RETURN (SELECT count(o.total) FROM deps.orders o)",
	"CREATE FUNCTION deps.report_totals() RETURNS numeric LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT sum(o.Total) FROM deps.Orders o); END $$",
	`CREATE FUNCTION deps.commented() RETURNS void LANGUAGE plpgsql AS $$ BEGIN
		-- deps.orders keeps the total
		RAISE NOTICE 'deps.orders total %', (SELECT count(*) FROM deps.order_lines);
	END $$`,
	"CREATE FUNCTION deps.countdown(n int) RETURNS int LANGUAGE plpgsql AS $$ BEGIN IF n > 0 THEN RETURN deps.countdown(n - 1); END IF; RETURN 0; END $$",
	"CREATE FUNCTION deps.first_order() RETURNS deps.orders LANGUAGE plpgsql AS $$ DECLARE r deps.orders; BEGIN SELECT * INTO r FROM deps.orders LIMIT 1; RETURN r; END $$",
	"CREATE PROCEDURE deps2.nightly_sync() LANGUAGE plpgsql AS $$ BEGIN UPDATE deps.orders SET code = lower(code); DELETE FROM deps2.invoices; END $$",
	// The name stands in deps2 for another table, so what names it bare there does not mean deps.orders.
	"CREATE TABLE deps2.orders (total int)",
	"CREATE FUNCTION deps2.other_total() RETURNS int LANGUAGE sql AS $$ SELECT sum(total)::int FROM deps2.orders $$",
	// No table of deps2 is order_lines, so which one this means is the caller's search_path to say; the next one's is set.
	"CREATE FUNCTION deps2.bare_notes() RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT count(note) FROM order_lines); END $$",
	"CREATE FUNCTION deps2.pathed_notes() RETURNS bigint LANGUAGE plpgsql SET search_path = deps2 AS $$ BEGIN RETURN (SELECT count(note) FROM order_lines); END $$",
	"CREATE FUNCTION deps2.bare_orders() RETURNS int LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT count(total) FROM orders); END $$",
	"CREATE TABLE deps.events (id int, amount int, day int) PARTITION BY RANGE (day)",
	"CREATE TABLE deps.events_1 PARTITION OF deps.events FOR VALUES FROM (1) TO (10)",
	"CREATE INDEX events_1_amount ON deps.events_1 (amount)",
	"CREATE VIEW deps.first_events AS SELECT amount FROM deps.events_1",
	"CREATE TABLE deps.tracked (id int PRIMARY KEY, a int, b int)",
	"CREATE TABLE deps.track_log (a int)",
	"CREATE STATISTICS deps.tracked_stats ON a, b FROM deps.tracked",
	"CREATE RULE tracked_log AS ON INSERT TO deps.tracked DO ALSO INSERT INTO deps.track_log (a) VALUES (NEW.a)",
	"CREATE TABLE deps.a (id int PRIMARY KEY, b_id int)",
	"CREATE TABLE deps.b (id int PRIMARY KEY, a_id int CONSTRAINT b_a_fk REFERENCES deps.a (id))",
	"ALTER TABLE deps.a ADD CONSTRAINT a_b_fk FOREIGN KEY (b_id) REFERENCES deps.b (id)",
}

func depPart(kind dbselectv1.DependencyKind, table, name string) *dbselectv1.DependencyObject {
	return engine.PartObject(kind, "deps", table, name)
}

// published is the publication of deps.tracked, which from PostgreSQL 15 on may choose its rows by a column.
func published(rows bool) (setup, line string) {
	if !rows {
		return "CREATE PUBLICATION deps_pub FOR TABLE deps.tracked", "publication relation deps.tracked in publication deps_pub recorded"
	}
	return "CREATE PUBLICATION deps_pub FOR TABLE deps.tracked WHERE (b > 0)", "publication relation deps.tracked in publication deps_pub (b) recorded"
}

func depsLists(rows bool) []enginetest.DependencyList {
	_, publication := published(rows)
	orders := enginetest.Object(depTable, "deps", "orders")
	routine := func(schema, name, id string) *dbselectv1.DependencyObject {
		return engine.RoutineObject(schema, name, id, depFunction)
	}
	return []enginetest.DependencyList{
		{Of: orders, Want: []string{
			"key deps.orders.orders_pkey (id) recorded",
			"key deps.orders.orders_code_key (code) recorded",
			"foreign key deps.orders.orders_customer_fk (customer_id) recorded",
			"foreign key deps.orders.orders_parent_fk (id, parent_id) recorded",
			"foreign key deps.order_lines.lines_order_fk (id) recorded",
			"foreign key deps2.invoices.invoices_order_fk (code) recorded",
			"check deps.orders.orders_total_check (total) recorded",
			"check deps.orders.orders_range_check (code, total) recorded",
			"index deps.orders.orders_total_idx (customer_id, total) recorded",
			"index deps.orders.orders_lower_idx (code, total) recorded",
			"trigger deps.orders.orders_touch (total) recorded",
			"trigger deps.orders.orders_new recorded",
			"generated column deps.orders.taxed (total) recorded",
			"policy deps.orders.orders_own (customer_id) recorded",
			"view deps.order_totals (id, total) recorded",
			"view deps.all_orders (Mixed Case, code, customer_id, id, parent_id, state, taxed, ticket, total) recorded",
			"materialized view deps.order_stats (customer_id) recorded",
			"function deps.order_count() (total) recorded",
			"function deps.first_order() recorded",
			"function deps.report_totals() (total) named",
			"procedure deps2.nightly_sync() (code) named",
		}},
		{Of: orders, Column: "total", Want: []string{
			"check deps.orders.orders_total_check (total) recorded",
			"check deps.orders.orders_range_check (total) recorded",
			"index deps.orders.orders_total_idx (total) recorded",
			"index deps.orders.orders_lower_idx (total) recorded",
			"trigger deps.orders.orders_touch (total) recorded",
			"generated column deps.orders.taxed (total) recorded",
			"view deps.order_totals (total) recorded",
			"view deps.all_orders (total) recorded",
			"function deps.order_count() (total) recorded",
			"function deps.report_totals() (total) named",
			"function deps.touch() (total) named",
		}},
		{Of: orders, Column: "id", Want: []string{
			"key deps.orders.orders_pkey (id) recorded",
			"foreign key deps.orders.orders_parent_fk (id) recorded",
			"foreign key deps.order_lines.lines_order_fk (id) recorded",
			"view deps.order_totals (id) recorded",
			"view deps.all_orders (id) recorded",
		}},
		{Of: orders, Column: "Mixed Case", Want: []string{"view deps.all_orders (Mixed Case) recorded"}},
		{Of: enginetest.Object(depView, "deps", "order_totals"), Want: []string{"view deps.monthly_report (total) recorded"}},
		{Of: enginetest.Object(depView, "deps", "monthly_report")},
		{Of: routine("deps", "tax", "tax(numeric)"), Want: []string{"generated column deps.orders.taxed recorded"}},
		{Of: routine("deps", "touch", "touch()"), Want: []string{"trigger deps.orders.orders_touch recorded", "trigger deps.orders.orders_new recorded"}},
		{Of: routine("deps", "countdown", "countdown(integer)")},
		{Of: enginetest.Object(depSequence, "deps", "ticket_seq"), Want: []string{"default deps.orders.ticket recorded"}},
		{Of: enginetest.Object(depType, "deps", "state"), Want: []string{"column deps.orders.state recorded", "default deps.orders.state recorded", "view deps.all_orders recorded"}},
		{Of: depPart(depKey, "orders", "orders_code_key"), Want: []string{"foreign key deps2.invoices.invoices_order_fk recorded"}},
		{Of: depPart(depIndex, "customers", "customers_name_idx"), Want: []string{"foreign key deps2.invoices.invoices_customer_fk recorded"}},
		{Of: enginetest.Object(depTable, "deps2", "orders"), Want: []string{"function deps2.other_total() (total) named", "function deps2.bare_orders() (total) named"}},
		{Of: enginetest.Object(depTable, "deps", "order_lines"), Column: "note", Want: []string{"function deps2.bare_notes() (note) named"}},
		{Of: enginetest.Object(depTable, "deps", "tracked"), Want: []string{
			"key deps.tracked.tracked_pkey (id) recorded", "statistics object deps.tracked_stats (a, b) recorded", "rule deps.tracked.tracked_log (a) recorded", publication,
		}},
		{Of: enginetest.Object(depTable, "deps", "track_log"), Column: "a", Want: []string{"rule deps.tracked.tracked_log (a) recorded"}},
		{Of: enginetest.Object(depTable, "deps", "events"), Column: "amount"},
		{Of: enginetest.Object(depTable, "deps", "events"), Column: "day", Want: []string{"partition key deps.events.events (day) recorded"}},
		{Of: orders, Uses: true, Want: []string{
			"table deps.customers (id) recorded",
			"type deps.state recorded",
			"sequence deps.ticket_seq recorded",
			"function deps.tax(numeric) recorded",
			"function deps.touch() recorded",
		}},
		{Of: enginetest.Object(depView, "deps", "monthly_report"), Uses: true, Want: []string{"view deps.order_totals (total) recorded"}},
		{Of: enginetest.Object(depTable, "deps", "a"), Uses: true, Want: []string{"table deps.b (id) recorded"}},
		{Of: enginetest.Object(depTable, "deps", "b"), Uses: true, Want: []string{"table deps.a (id) recorded"}},
		{Of: enginetest.Object(depTable, "deps", "customers"), Uses: true},
		{Of: depPart(depTrigger, "orders", "orders_touch"), Uses: true, Want: []string{"table deps.orders (total) recorded", "function deps.touch() recorded"}},
		{Of: routine("deps", "order_count", "order_count()"), Uses: true, Want: []string{"table deps.orders (total) recorded"}},
		{Of: routine("deps", "report_totals", "report_totals()"), Uses: true, Want: []string{"table deps.orders (total) named"}},
		{Of: routine("deps2", "nightly_sync", "nightly_sync()"), Uses: true, Want: []string{"table deps.orders (code) named", "table deps2.invoices named"}},
		{Of: routine("deps", "commented", "commented()"), Uses: true, Want: []string{"table deps.order_lines named"}},
	}
}

// depsChanges are what each change does. PostgreSQL 14 (generatedGoes) drops a generated column with the column it is
// made from, so that what uses that one is in the way too; from 15 on it refuses.
func depsChanges(generatedGoes bool) []enginetest.DependencyChange {
	orders := enginetest.Object(depTable, "deps", "orders")
	taxed, all, taxedAway := "generated column deps.orders.taxed (total) recorded stops", "view deps.all_orders (total) recorded stops", [][]string{{"ALTER TABLE deps.orders DROP COLUMN taxed"}}
	if generatedGoes {
		taxed, all, taxedAway = "generated column deps.orders.taxed (total) recorded goes", "view deps.all_orders (taxed, total) recorded stops", nil
	}
	totals := []string{"DROP VIEW deps.monthly_report", "DROP VIEW deps.order_totals"}
	report, sync := "SELECT deps.report_totals()", "CALL deps2.nightly_sync()"
	tracked := enginetest.Object(depTable, "deps", "tracked")
	_, publication := published(!generatedGoes)
	changes := []enginetest.DependencyChange{
		{Of: enginetest.Object(depTable, "deps", "order_lines"), Column: "note", Want: []string{"function deps2.bare_notes() (note) named unknown"}},
		{Of: tracked, Want: []string{
			"key deps.tracked.tracked_pkey (id) recorded goes", "statistics object deps.tracked_stats (a, b) recorded goes", "rule deps.tracked.tracked_log (a) recorded goes", publication + " goes",
		}},
		{Of: tracked, Column: "a", Want: []string{"statistics object deps.tracked_stats (a) recorded goes", "rule deps.tracked.tracked_log (a) recorded stops"},
			Unblock: [][]string{{"DROP RULE tracked_log ON deps.tracked"}}},
		{Of: tracked, Column: "a", DataType: "bigint", Want: []string{"statistics object deps.tracked_stats (a) recorded", "rule deps.tracked.tracked_log (a) recorded stops"},
			Unblock: [][]string{{"DROP RULE tracked_log ON deps.tracked"}}},
		{Of: orders, Want: []string{
			"key deps.orders.orders_pkey (id) recorded goes",
			"key deps.orders.orders_code_key (code) recorded goes",
			"foreign key deps.orders.orders_customer_fk (customer_id) recorded goes",
			"foreign key deps.orders.orders_parent_fk (id, parent_id) recorded goes",
			"foreign key deps.order_lines.lines_order_fk (id) recorded stops",
			"foreign key deps2.invoices.invoices_order_fk (code) recorded stops",
			"check deps.orders.orders_total_check (total) recorded goes",
			"check deps.orders.orders_range_check (code, total) recorded goes",
			"index deps.orders.orders_total_idx (customer_id, total) recorded goes",
			"index deps.orders.orders_lower_idx (code, total) recorded goes",
			"trigger deps.orders.orders_touch (total) recorded goes",
			"trigger deps.orders.orders_new recorded goes",
			"generated column deps.orders.taxed (total) recorded goes",
			"policy deps.orders.orders_own (customer_id) recorded goes",
			"view deps.order_totals (id, total) recorded stops",
			"view deps.all_orders (Mixed Case, code, customer_id, id, parent_id, state, taxed, ticket, total) recorded stops",
			"materialized view deps.order_stats (customer_id) recorded stops",
			"function deps.order_count() (total) recorded stops",
			"function deps.first_order() recorded stops",
			"function deps.report_totals() (total) named breaks",
			"procedure deps2.nightly_sync() (code) named breaks",
		}, Unblock: [][]string{
			{"ALTER TABLE deps.order_lines DROP CONSTRAINT lines_order_fk"},
			{"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_order_fk"},
			totals, {"DROP VIEW deps.all_orders"}, {"DROP MATERIALIZED VIEW deps.order_stats"},
			{"DROP FUNCTION deps.order_count()"}, {"DROP FUNCTION deps.first_order()"},
		}, Use: map[string]string{"deps.report_totals": report, "deps2.nightly_sync": sync}},
		{Of: orders, Column: "total", Want: []string{
			"check deps.orders.orders_total_check (total) recorded goes",
			"check deps.orders.orders_range_check (total) recorded goes",
			"index deps.orders.orders_total_idx (total) recorded goes",
			"index deps.orders.orders_lower_idx (total) recorded goes",
			"trigger deps.orders.orders_touch (total) recorded stops",
			taxed,
			"view deps.order_totals (total) recorded stops",
			all,
			"function deps.order_count() (total) recorded stops",
			"function deps.report_totals() (total) named breaks",
			"function deps.touch() (total) named breaks",
		}, Unblock: append([][]string{
			{"DROP TRIGGER orders_touch ON deps.orders"}, totals, {"DROP VIEW deps.all_orders"}, {"DROP FUNCTION deps.order_count()"},
		}, taxedAway...), Use: map[string]string{"deps.report_totals": report, "deps.touch": "INSERT INTO deps.orders (id) VALUES (99) ON CONFLICT DO NOTHING"}},
		{Of: orders, Column: "customer_id", Want: []string{
			"foreign key deps.orders.orders_customer_fk (customer_id) recorded goes",
			"index deps.orders.orders_total_idx (customer_id) recorded goes",
			"policy deps.orders.orders_own (customer_id) recorded stops",
			"view deps.all_orders (customer_id) recorded stops",
			"materialized view deps.order_stats (customer_id) recorded stops",
		}, Unblock: [][]string{{"DROP POLICY orders_own ON deps.orders"}, {"DROP VIEW deps.all_orders"}, {"DROP MATERIALIZED VIEW deps.order_stats"}}},
		{Of: orders, Column: "total", DataType: "numeric(14, 2)", Want: []string{
			"check deps.orders.orders_total_check (total) recorded",
			"check deps.orders.orders_range_check (total) recorded",
			"index deps.orders.orders_total_idx (total) recorded",
			"index deps.orders.orders_lower_idx (total) recorded",
			"trigger deps.orders.orders_touch (total) recorded stops",
			"generated column deps.orders.taxed (total) recorded stops",
			"view deps.order_totals (total) recorded stops",
			"view deps.all_orders (total) recorded stops",
			"function deps.order_count() (total) recorded stops",
			"function deps.report_totals() (total) named unknown",
			"function deps.touch() (total) named unknown",
		}, Unblock: [][]string{
			{"DROP TRIGGER orders_touch ON deps.orders"}, totals, {"DROP VIEW deps.all_orders"}, {"DROP FUNCTION deps.order_count()"}, {"ALTER TABLE deps.orders DROP COLUMN taxed"},
		}},
		{Of: orders, Column: "id", DataType: "text", Want: []string{
			"key deps.orders.orders_pkey (id) recorded",
			"foreign key deps.orders.orders_parent_fk (id) recorded stops",
			"foreign key deps.order_lines.lines_order_fk (id) recorded stops",
			"view deps.order_totals (id) recorded stops",
			"view deps.all_orders (id) recorded stops",
		}, Unblock: [][]string{
			{"ALTER TABLE deps.orders DROP CONSTRAINT orders_parent_fk"}, {"ALTER TABLE deps.order_lines DROP CONSTRAINT lines_order_fk"}, totals, {"DROP VIEW deps.all_orders"},
		}},
		{Of: orders, Column: "code", DataType: "text", Want: []string{
			"key deps.orders.orders_code_key (code) recorded",
			"check deps.orders.orders_range_check (code) recorded",
			"index deps.orders.orders_lower_idx (code) recorded",
			"foreign key deps2.invoices.invoices_order_fk (code) recorded",
			"view deps.all_orders (code) recorded stops",
			"procedure deps2.nightly_sync() (code) named unknown",
		}, Unblock: [][]string{{"DROP VIEW deps.all_orders"}}},
		{Of: enginetest.Object(depTable, "deps", "events"), Column: "amount", Want: []string{"index deps.events_1.events_1_amount recorded goes", "view deps.first_events recorded stops"},
			Unblock: [][]string{{"DROP VIEW deps.first_events"}}},
		{Of: enginetest.Object(depTable, "deps", "events"), Column: "amount", DataType: "bigint", Want: []string{"index deps.events_1.events_1_amount recorded", "view deps.first_events recorded stops"},
			Unblock: [][]string{{"DROP VIEW deps.first_events"}}},
		{Of: enginetest.Object(depTable, "deps", "events"), Column: "day", DataType: "bigint", Want: []string{"partition key deps.events.events (day) recorded stops"}, Refused: true},
		{Of: enginetest.Object(depTable, "deps", "events"), Want: []string{
			"table deps.events_1 recorded goes", "index deps.events_1.events_1_amount recorded goes", "view deps.first_events recorded stops",
		}, Unblock: [][]string{{"DROP VIEW deps.first_events"}}},
		{Of: enginetest.Object(depView, "deps", "order_totals"), Want: []string{"view deps.monthly_report (total) recorded stops"}, Unblock: [][]string{{"DROP VIEW deps.monthly_report"}}},
		{Of: depPart(depKey, "orders", "orders_code_key"), Want: []string{"foreign key deps2.invoices.invoices_order_fk recorded stops"},
			Unblock: [][]string{{"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_order_fk"}}},
		{Of: depPart(depIndex, "customers", "customers_name_idx"), Want: []string{"foreign key deps2.invoices.invoices_customer_fk recorded stops"},
			Unblock: [][]string{{"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_customer_fk"}}},
	}
	if !generatedGoes {
		unpublish := [][]string{{"ALTER PUBLICATION deps_pub DROP TABLE deps.tracked"}}
		changes = append(changes,
			enginetest.DependencyChange{Of: tracked, Column: "b", Want: []string{"statistics object deps.tracked_stats (b) recorded goes", publication + " stops"}, Unblock: unpublish},
			enginetest.DependencyChange{Of: tracked, Column: "b", DataType: "bigint", Want: []string{"statistics object deps.tracked_stats (b) recorded", publication + " stops"}, Unblock: unpublish})
	}
	return changes
}

func TestDependencies(t *testing.T) { eachServer(t, testDependencies) }

func testDependencies(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("the server's own run covers dependencies")
	}
	old := serverOf(url).version == "14"
	publication, _ := published(!old)
	enginetest.DependencySuite(t, enginetest.Depending{
		DB: testDB(t, url).wrap(), Drop: depsDrop, Setup: append(slices.Clone(depsSetup), publication), Lists: depsLists(!old), Changes: depsChanges(old),
	})
}

func TestDependenciesMany(t *testing.T) {
	t.Parallel()
	eachServer(t, testDependenciesMany)
}

// testDependenciesMany times the lists in a schema of 5,000 objects.
func testDependenciesMany(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("the server's own run covers dependencies")
	}
	db := openDB(t, url).wrap()
	drop := []string{"DROP SCHEMA IF EXISTS deps_many CASCADE"}
	enginetest.Try(t, db, drop...)
	t.Cleanup(func() { enginetest.Try(t, db, drop...) })
	batch := func(n int, each func(i int) string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(each(i))
		}
		return "DO $do$ BEGIN\n" + b.String() + "END $do$"
	}
	enginetest.Exec(t, db, "CREATE SCHEMA deps_many", "CREATE TABLE deps_many.hot (id int PRIMARY KEY, total int)")
	for part := range 6 {
		enginetest.Exec(t, db, batch(500, func(i int) string {
			reference := ""
			if i%50 == 0 {
				reference = " REFERENCES deps_many.hot (id)"
			}
			return fmt.Sprintf("CREATE TABLE deps_many.t%d (id int PRIMARY KEY, hot_id int%s);\n", part*500+i, reference)
		}))
	}
	enginetest.Exec(t, db, batch(1000, func(i int) string {
		from := fmt.Sprintf("deps_many.t%d", i)
		if i%50 == 0 {
			from = "deps_many.hot"
		}
		return fmt.Sprintf("CREATE VIEW deps_many.v%d AS SELECT id FROM %s;\n", i, from)
	}), batch(1000, func(i int) string {
		from := fmt.Sprintf("deps_many.t%d", i)
		if i%50 == 0 {
			from = "deps_many.hot"
		}
		return fmt.Sprintf("CREATE FUNCTION deps_many.f%d() RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT count(id) FROM %s); END $$;\n", i, from)
	}))
	hot := enginetest.Object(depTable, "deps_many", "hot")
	used, uses := dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY, dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
	enginetest.DependencyTime(t, db, 3*time.Second,
		engine.DependencyQuery{Object: hot, Direction: used},
		engine.DependencyQuery{Object: hot, Column: "id", Direction: used},
		engine.DependencyQuery{Object: hot, Direction: used, Change: engine.DependencyChange{Drop: true}},
		engine.DependencyQuery{Object: engine.RoutineObject("deps_many", "f50", "f50()", depFunction), Direction: uses},
	)
}

// TestDependenciesReader is a login with no right to the schema: PostgreSQL shows every login its catalog, so the
// list is as long.
func TestDependenciesReader(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		if serverOf(url).pooler {
			t.Skip("the server's own run covers dependencies")
		}
		db := testDB(t, url).wrap()
		drop := []string{"DROP SCHEMA IF EXISTS deps_reader CASCADE", "DROP ROLE IF EXISTS deps_reader"}
		enginetest.Try(t, db, drop...)
		t.Cleanup(func() { enginetest.Try(t, db, drop...) })
		enginetest.Exec(t, db, "CREATE ROLE deps_reader LOGIN PASSWORD 'deps_reader'", "CREATE SCHEMA deps_reader",
			"CREATE TABLE deps_reader.t (id int)", "CREATE VIEW deps_reader.v AS SELECT id FROM deps_reader.t",
			"CREATE FUNCTION deps_reader.f() RETURNS bigint LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT count(id) FROM deps_reader.t); END $$")
		reader := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "deps_reader", "deps_reader"))
		level, err := engine.ListDependencies(t.Context(), reader, engine.DependencyQuery{
			Object: enginetest.Object(depTable, "deps_reader", "t"), Column: "id", Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY,
		})
		if err != nil {
			t.Fatal(err)
		}
		enginetest.SameLines(t, "a reader's list", enginetest.DependencyLines(level), []string{"view deps_reader.v (id) recorded", "function deps_reader.f() (id) named"})
		level, err = engine.ListDependencies(t.Context(), reader, engine.DependencyQuery{
			Object: engine.RoutineObject("deps_reader", "f", "f()", depFunction), Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(level.GetDependencies()[0].GetObject(), engine.RelationObject("deps_reader", "t", dbselectv1.RelationKind_RELATION_KIND_TABLE)) || !strings.Contains(level.GetSource(), "count(id)") {
			t.Errorf("what f uses: %v", level)
		}
	})
}
