package sqlserver

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	aTable     = dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE
	aView      = dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW
	aKey       = dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	anIndex    = dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
	aFunction  = dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION
	aProcedure = dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE
	aSequence  = dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE
	aType      = dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE
	aTrigger   = dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER
)

// dropDependencies drops the two schemas and what is in them, in an order nothing stands in the way of. A batch with a
// variable has no semicolon, at which a console would end it.
var dropDependencies = []string{
	`DECLARE @drop NVARCHAR(MAX)
SELECT @drop = STRING_AGG(CAST(statement AS NVARCHAR(MAX)), N';') WITHIN GROUP (ORDER BY step) FROM (
  SELECT 0, N'DROP SECURITY POLICY ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name), schema_id FROM sys.security_policies
  UNION ALL
  SELECT 1, N'ALTER TABLE ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name) + N' SET (SYSTEM_VERSIONING = OFF)', schema_id FROM sys.tables WHERE temporal_type = 2
  UNION ALL
  SELECT 2, N'ALTER TABLE ' + QUOTENAME(OBJECT_SCHEMA_NAME(parent_object_id)) + N'.' + QUOTENAME(OBJECT_NAME(parent_object_id)) + N' DROP CONSTRAINT ' + QUOTENAME(name), schema_id FROM sys.foreign_keys
  UNION ALL
  SELECT CASE WHEN type = 'U' THEN 4 WHEN type = 'SO' OR name = 'doubled' THEN 5 ELSE 3 END,
         N'DROP ' + CASE type WHEN 'P' THEN N'PROCEDURE' WHEN 'V' THEN N'VIEW' WHEN 'SN' THEN N'SYNONYM' WHEN 'U' THEN N'TABLE' WHEN 'SO' THEN N'SEQUENCE' ELSE N'FUNCTION' END + N' ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name), schema_id
  FROM sys.objects WHERE type IN ('P', 'V', 'SN', 'U', 'SO', 'FN', 'IF', 'TF')
  UNION ALL
  SELECT CASE is_table_type WHEN 1 THEN 6 ELSE 7 END, N'DROP TYPE ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name), schema_id FROM sys.types
) d (step, statement, schema_id) WHERE SCHEMA_NAME(schema_id) IN (N'deps', N'deps2')
EXEC (@drop)`,
	"DROP PARTITION SCHEME deps_halves",
	"DROP PARTITION FUNCTION deps_halves",
	"DROP SCHEMA IF EXISTS deps",
	"DROP SCHEMA IF EXISTS deps2",
}

var makeDependencies = []string{
	"CREATE SCHEMA deps",
	"CREATE SCHEMA deps2",
	"CREATE SEQUENCE deps.numbers AS INT START WITH 1000",
	"CREATE TYPE deps.phone FROM NVARCHAR(20)",
	"CREATE TYPE deps.list AS TABLE (id INT, phone deps.phone)",
	"CREATE FUNCTION deps.doubled(@n DECIMAL(10, 2)) RETURNS DECIMAL(12, 2) WITH SCHEMABINDING AS BEGIN RETURN @n * 2 END",
	"CREATE TABLE deps.customers (id INT NOT NULL CONSTRAINT customers_pk PRIMARY KEY, name NVARCHAR(100) NOT NULL, phone deps.phone NULL, latest_id INT NULL)",
	`CREATE TABLE deps.orders (
  id INT NOT NULL CONSTRAINT orders_id_df DEFAULT (NEXT VALUE FOR deps.numbers) CONSTRAINT orders_pk PRIMARY KEY,
  customer_id INT NOT NULL CONSTRAINT orders_customer REFERENCES deps.customers (id),
  parent_id INT NULL CONSTRAINT orders_parent REFERENCES deps.orders (id),
  code VARCHAR(20) NOT NULL CONSTRAINT orders_code UNIQUE,
  total DECIMAL(10, 2) NOT NULL CONSTRAINT orders_total_df DEFAULT 0,
  note NVARCHAR(50) NULL,
  status VARCHAR(10) NOT NULL CONSTRAINT orders_status_df DEFAULT 'new',
  twice AS (deps.doubled(total)),
  CONSTRAINT orders_total CHECK (total >= 0)
)`,
	"ALTER TABLE deps.customers ADD CONSTRAINT customers_latest FOREIGN KEY (latest_id) REFERENCES deps.orders (id)",
	"CREATE INDEX orders_by_customer ON deps.orders (customer_id) INCLUDE (note)",
	"CREATE UNIQUE INDEX orders_pair ON deps.orders (customer_id, code)",
	"CREATE INDEX orders_open ON deps.orders (status) WHERE total > 100",
	"CREATE STATISTICS orders_notes ON deps.orders (note, status)",
	// A name inside another, and a column of the table's name.
	"CREATE TABLE deps.orders_archive (id INT NOT NULL, orders INT NULL, total DECIMAL(10, 2) NULL)",
	`CREATE TABLE deps.[Order Lines] (
  id INT IDENTITY CONSTRAINT lines_pk PRIMARY KEY,
  order_id INT NULL CONSTRAINT lines_order REFERENCES deps.orders (id) ON DELETE CASCADE,
  order_code VARCHAR(20) NULL CONSTRAINT lines_code REFERENCES deps.orders (code),
  [Unit Price] DECIMAL(10, 2) NULL
)`,
	"CREATE TABLE deps.log (id INT IDENTITY CONSTRAINT log_pk PRIMARY KEY, note NVARCHAR(100) NULL)",
	`CREATE TABLE deps2.refunds (id INT NOT NULL CONSTRAINT refunds_pk PRIMARY KEY, customer_id INT NULL, code VARCHAR(20) NULL,
  CONSTRAINT refunds_order FOREIGN KEY (customer_id, code) REFERENCES deps.orders (customer_id, code))`,
	"CREATE PARTITION FUNCTION deps_halves (INT) AS RANGE LEFT FOR VALUES (10)",
	"CREATE PARTITION SCHEME deps_halves AS PARTITION deps_halves ALL TO ([PRIMARY])",
	"CREATE TABLE deps.parted (id INT NOT NULL, region INT NOT NULL) ON deps_halves (region)",
	`CREATE TABLE deps.prices (id INT NOT NULL CONSTRAINT prices_pk PRIMARY KEY, amount INT NULL,
  since DATETIME2 GENERATED ALWAYS AS ROW START NOT NULL, until DATETIME2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (since, until))
WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = deps.prices_old))`,
	"CREATE INDEX prices_old_amount ON deps.prices_old (amount)",

	// A name with no schema is of the view's own.
	"CREATE VIEW deps.open_orders AS SELECT id, total FROM orders WHERE status = 'new'",
	"CREATE VIEW deps.big_open AS SELECT id FROM deps.open_orders WHERE total > 100",
	"CREATE VIEW deps.all_orders AS SELECT * FROM deps.orders",
	"CREATE VIEW deps.bound_orders WITH SCHEMABINDING AS SELECT id, total FROM deps.orders",
	"CREATE UNIQUE CLUSTERED INDEX bound_orders_id ON deps.bound_orders (id)",
	"CREATE VIEW deps.order_count AS SELECT COUNT(*) AS n FROM deps.orders",
	"CREATE VIEW deps.archived AS SELECT orders, total FROM deps.orders_archive",

	"CREATE FUNCTION deps.spent(@customer INT) RETURNS DECIMAL(12, 2) AS BEGIN RETURN (SELECT SUM(total) FROM deps.orders WHERE customer_id = @customer) END",
	"CREATE FUNCTION deps.orders_of(@customer INT) RETURNS TABLE AS RETURN (SELECT * FROM deps.orders WHERE customer_id = @customer)",
	"CREATE FUNCTION deps.bound_total() RETURNS DECIMAL(12, 2) WITH SCHEMABINDING AS BEGIN RETURN (SELECT SUM(total) FROM deps.orders) END",
	"CREATE FUNCTION deps.sees(@id INT) RETURNS TABLE WITH SCHEMABINDING AS RETURN (SELECT 1 AS ok WHERE @id > 0)",
	"CREATE SECURITY POLICY deps.own_rows ADD FILTER PREDICATE deps.sees(id) ON deps.log",

	"CREATE PROCEDURE deps.mark_paid @id INT AS UPDATE deps.orders SET status = 'paid' WHERE id = @id",
	"CREATE PROCEDURE deps.list_all AS SELECT * FROM DEPS.Orders",
	"CREATE PROCEDURE deps.add_log AS INSERT INTO deps.log VALUES (N'added')",
	// Recorded by its table alone, since what #t holds is not known until it runs.
	"CREATE PROCEDURE deps.staged AS BEGIN CREATE TABLE #t (i INT, s VARCHAR(20)); INSERT INTO #t SELECT id, status FROM deps.orders; SELECT i FROM #t; END",
	// Not recorded at all.
	"CREATE PROCEDURE deps.reindex AS BEGIN CREATE INDEX orders_note ON deps.orders (note); DROP INDEX orders_note ON deps.orders; END",
	"CREATE PROCEDURE deps.hidden WITH ENCRYPTION AS SELECT code FROM deps.orders",
	"CREATE PROCEDURE deps.countdown @n INT AS BEGIN IF @n > 0 BEGIN SET @n -= 1; EXEC countdown @n; END END",
	"CREATE PROCEDURE deps.run_all AS BEGIN EXEC list_all; EXEC deps.countdown 3; END",
	// Its own schema has no list_all, and neither has dbo.
	"CREATE PROCEDURE deps2.lost AS EXEC list_all",
	"CREATE PROCEDURE deps.no_use AS BEGIN /* ALTER TABLE deps.orders */ SELECT N'UPDATE deps.orders SET total = 0' AS orders; -- FROM deps.orders\nEXEC (N'SELECT total FROM deps.orders'); END",
	"CREATE PROCEDURE deps2.report AS SELECT o.note, l.[Unit Price] FROM deps.orders o JOIN deps.[Order Lines] l ON l.order_id = o.id",
	"CREATE PROCEDURE deps.takes @rows deps.list READONLY, @phone deps.phone = NULL AS SELECT COUNT(*) AS n FROM @rows",
	"CREATE SYNONYM deps.sales FOR deps.orders",
	"CREATE PROCEDURE deps.by_synonym AS SELECT total FROM deps.sales",

	`CREATE TRIGGER deps.orders_audit ON deps.orders AFTER UPDATE AS IF UPDATE(status) INSERT INTO deps.log (note) SELECT CONCAT(i.code, N' ', i.status) FROM inserted i`,
	`CREATE TRIGGER deps.lines_total ON deps.[Order Lines] AFTER INSERT AS UPDATE o SET o.total = o.total + i.[Unit Price] FROM deps.orders o JOIN inserted i ON i.order_id = o.id`,
}

const everyColumn = "(code, customer_id, id, note, parent_id, status, total, twice)"

// ofOrders is what uses deps.orders.
var ofOrders = []string{
	"key deps.orders.orders_pk (id) recorded",
	"key deps.orders.orders_code (code) recorded",
	"foreign key deps.orders.orders_customer (customer_id) recorded",
	"foreign key deps.orders.orders_parent (id, parent_id) recorded",
	"check deps.orders.orders_total (total) recorded",
	"index deps.orders.orders_by_customer (customer_id, note) recorded",
	"index deps.orders.orders_pair (code, customer_id) recorded",
	"index deps.orders.orders_open (status, total) recorded",
	"trigger deps.orders.orders_audit (code, status) recorded",
	"generated column deps.orders.twice (total) recorded",
	"foreign key deps.customers.customers_latest (id) recorded",
	"foreign key deps.Order Lines.lines_order (id) recorded",
	"foreign key deps.Order Lines.lines_code (code) recorded",
	"foreign key deps2.refunds.refunds_order (code, customer_id) recorded",
	"view deps.open_orders (id, status, total) recorded",
	"view deps.all_orders " + everyColumn + " recorded",
	"view deps.bound_orders (id, total) recorded",
	"view deps.order_count recorded",
	"function deps.spent (customer_id, total) recorded",
	"function deps.orders_of " + everyColumn + " recorded",
	"function deps.bound_total (total) recorded",
	"procedure deps.mark_paid (id, status) recorded",
	"procedure deps.list_all " + everyColumn + " recorded",
	"procedure deps.staged recorded",
	"procedure deps.reindex (note) named",
	"procedure deps.hidden (code) recorded",
	"procedure deps2.report (id, note) recorded",
	"synonym deps.sales recorded",
	"trigger deps.Order Lines.lines_total (id, total) recorded",
}

func synonym(schema, name string) *dbselectv1.DependencyObject {
	return otherObject("synonym", schema, "", name)
}

func dependencyLists() []enginetest.DependencyList {
	object, part := enginetest.Object, engine.PartObject
	orders := object(aTable, "deps", "orders")
	return []enginetest.DependencyList{
		{Of: orders, Want: ofOrders},
		{Of: orders, Column: "total", Want: []string{
			"check deps.orders.orders_total (total) recorded",
			"index deps.orders.orders_open (status, total) recorded",
			"generated column deps.orders.twice (total) recorded",
			"view deps.open_orders (total) recorded",
			"view deps.all_orders (total) recorded",
			"view deps.bound_orders (total) recorded",
			"function deps.spent (total) recorded",
			"function deps.orders_of (total) recorded",
			"function deps.bound_total (total) recorded",
			"procedure deps.list_all (total) recorded",
			"synonym deps.sales recorded",
			"trigger deps.Order Lines.lines_total (total) recorded",
		}},
		{Of: orders, Column: "id", Want: []string{
			"key deps.orders.orders_pk (id) recorded",
			"foreign key deps.orders.orders_parent (id, parent_id) recorded",
			"foreign key deps.customers.customers_latest (id) recorded",
			"foreign key deps.Order Lines.lines_order (id) recorded",
			"view deps.open_orders (id) recorded",
			"view deps.all_orders (id) recorded",
			"view deps.bound_orders (id) recorded",
			"function deps.orders_of (id) recorded",
			"procedure deps.mark_paid (id) recorded",
			"procedure deps.list_all (id) recorded",
			"procedure deps.staged (id) named",
			"procedure deps2.report (id) recorded",
			"synonym deps.sales recorded",
			"trigger deps.Order Lines.lines_total (id) recorded",
		}},
		{Of: orders, Column: "status", Want: []string{
			"index deps.orders.orders_open (status, total) recorded",
			"trigger deps.orders.orders_audit (status) recorded",
			"view deps.open_orders (status) recorded",
			"view deps.all_orders (status) recorded",
			"function deps.orders_of (status) recorded",
			"procedure deps.mark_paid (status) recorded",
			"procedure deps.list_all (status) recorded",
			"procedure deps.staged (status) named",
			"synonym deps.sales recorded",
		}},
		{Of: object(aTable, "deps", "customers"), Want: []string{
			"key deps.customers.customers_pk (id) recorded",
			"foreign key deps.customers.customers_latest (latest_id) recorded",
			"foreign key deps.orders.orders_customer (id) recorded",
		}},
		{Of: object(aTable, "deps", "orders_archive"), Want: []string{"view deps.archived (orders, total) recorded"}},
		{Of: object(aTable, "deps", "Order Lines"), Want: []string{
			"key deps.Order Lines.lines_pk (id) recorded",
			"foreign key deps.Order Lines.lines_order (order_id) recorded",
			"foreign key deps.Order Lines.lines_code (order_code) recorded",
			"trigger deps.Order Lines.lines_total (Unit Price, order_id) recorded",
			"procedure deps2.report (Unit Price, order_id) recorded",
		}},
		{Of: object(aTable, "deps", "log"), Want: []string{
			"key deps.log.log_pk (id) recorded",
			"trigger deps.orders.orders_audit (note) recorded",
			"procedure deps.add_log (note) recorded",
			"security policy deps.own_rows (id) recorded",
		}},
		{Of: object(aTable, "deps", "prices"), Want: []string{
			"key deps.prices.prices_pk (id) recorded",
			"table deps.prices_old recorded",
		}},
		{Of: object(aTable, "deps", "prices_old"), Want: []string{
			"index deps.prices_old.ix_prices_old (since, until) recorded",
			"index deps.prices_old.prices_old_amount (amount) recorded",
			"table deps.prices recorded",
		}},
		{Of: object(aView, "deps", "open_orders"), Want: []string{"view deps.big_open (id, total) recorded"}},
		{Of: object(aView, "deps", "open_orders"), Column: "total", Want: []string{"view deps.big_open (total) recorded"}},
		{Of: object(aView, "deps", "bound_orders"), Want: []string{"index deps.bound_orders.bound_orders_id (id) recorded"}},
		{Of: object(aFunction, "deps", "doubled"), Want: []string{"generated column deps.orders.twice recorded"}},
		{Of: object(aFunction, "deps", "sees"), Want: []string{"security policy deps.own_rows recorded"}},
		{Of: object(aProcedure, "deps", "list_all"), Want: []string{"procedure deps.run_all recorded"}},
		{Of: object(aProcedure, "deps", "countdown"), Want: []string{"procedure deps.run_all recorded"}},
		{Of: object(aSequence, "deps", "numbers"), Want: []string{"default deps.orders.orders_id_df recorded"}},
		{Of: object(aType, "deps", "phone"), Want: []string{
			"table deps.customers (phone) recorded",
			"type deps.list (phone) recorded",
			"procedure deps.takes recorded",
		}},
		{Of: object(aType, "deps", "list"), Want: []string{"procedure deps.takes recorded"}},
		{Of: synonym("deps", "sales"), Want: []string{"procedure deps.by_synonym recorded"}},
		{Of: part(aKey, "deps", "orders", "orders_pk"), Want: []string{
			"foreign key deps.orders.orders_parent (id) recorded",
			"foreign key deps.customers.customers_latest (id) recorded",
			"foreign key deps.Order Lines.lines_order (id) recorded",
		}},
		{Of: part(aKey, "deps", "orders", "orders_code"), Want: []string{"foreign key deps.Order Lines.lines_code (code) recorded"}},
		{Of: part(anIndex, "deps", "orders", "orders_pair"), Want: []string{"foreign key deps2.refunds.refunds_order (code, customer_id) recorded"}},
		{Of: part(anIndex, "deps", "orders", "orders_open")},

		{Of: orders, Uses: true, Want: []string{
			"table deps.customers (id) recorded",
			"function deps.doubled recorded",
			"sequence deps.numbers recorded",
		}},
		{Of: orders, Column: "twice", Uses: true, Want: []string{"function deps.doubled recorded"}},
		{Of: orders, Column: "id", Uses: true, Want: []string{"sequence deps.numbers recorded"}},
		{Of: orders, Column: "customer_id", Uses: true, Want: []string{"table deps.customers (id) recorded"}},
		{Of: orders, Column: "note", Uses: true},
		{Of: object(aTable, "deps", "customers"), Uses: true, Want: []string{"table deps.orders (id) recorded", "type deps.phone recorded"}},
		{Of: object(aTable, "deps", "Order Lines"), Uses: true, Want: []string{"table deps.orders (code, id) recorded"}},
		{Of: object(aView, "deps", "open_orders"), Uses: true, Want: []string{"table deps.orders (id, status, total) recorded"}},
		{Of: object(aView, "deps", "big_open"), Uses: true, Want: []string{"view deps.open_orders (id, total) recorded"}},
		{Of: object(aFunction, "deps", "spent"), Uses: true, Want: []string{"table deps.orders (customer_id, total) recorded"}},
		{Of: object(aProcedure, "deps2", "report"), Uses: true, Want: []string{
			"table deps.orders (id, note) recorded",
			"table deps.Order Lines (Unit Price, order_id) recorded",
		}},
		{Of: object(aProcedure, "deps", "run_all"), Uses: true, Want: []string{"procedure deps.list_all recorded", "procedure deps.countdown recorded"}},
		{Of: object(aProcedure, "deps", "countdown"), Uses: true},
		{Of: object(aProcedure, "deps2", "lost"), Uses: true},
		{Of: object(aProcedure, "deps", "no_use"), Uses: true},
		{Of: object(aProcedure, "deps", "reindex"), Uses: true, Want: []string{"table deps.orders named"}},
		{Of: object(aProcedure, "deps", "takes"), Uses: true, Want: []string{"type deps.list recorded", "type deps.phone recorded"}},
		{Of: object(aProcedure, "deps", "by_synonym"), Uses: true, Want: []string{"synonym deps.sales recorded"}},
		{Of: synonym("deps", "sales"), Uses: true, Want: []string{"table deps.orders recorded"}},
		{Of: object(aType, "deps", "list"), Uses: true, Want: []string{"type deps.phone recorded"}},
		{Of: part(aTrigger, "deps", "orders", "orders_audit"), Uses: true, Want: []string{
			"table deps.log (note) recorded",
			"table deps.orders (code, status) recorded",
		}},
	}
}

func dependencyChanges() []enginetest.DependencyChange {
	object, part := enginetest.Object, engine.PartObject
	orders := object(aTable, "deps", "orders")
	drop := func(table, constraint string) []string {
		return []string{"ALTER TABLE " + table + " DROP CONSTRAINT " + constraint}
	}
	run := map[string]string{
		"deps.open_orders": "SELECT * FROM deps.open_orders",
		"deps.all_orders":  "SELECT * FROM deps.all_orders",
		"deps.order_count": "SELECT * FROM deps.order_count",
		"deps.spent":       "SELECT deps.spent(1) AS spent",
		"deps.orders_of":   "SELECT * FROM deps.orders_of(1)",
		"deps.mark_paid":   "EXEC deps.mark_paid 1",
		"deps.staged":      "EXEC deps.staged",
		"deps.hidden":      "EXEC deps.hidden",
		"deps.reindex":     "EXEC deps.reindex",
		"deps2.report":     "EXEC deps2.report",
		"deps.sales":       "SELECT * FROM deps.sales",
		"deps.lines_total": "INSERT INTO deps.[Order Lines] ([Unit Price]) VALUES (1)",
	}
	of := func(names ...string) map[string]string {
		out := map[string]string{}
		for _, name := range names {
			out[name] = run[name]
		}
		return out
	}
	everything := of("deps.open_orders", "deps.all_orders", "deps.order_count", "deps.spent", "deps.orders_of", "deps.mark_paid", "deps.staged", "deps.hidden", "deps.reindex", "deps2.report", "deps.sales", "deps.lines_total")
	everything["deps.list_all"] = "EXEC deps.list_all"
	fate := map[string]string{
		"key deps.orders": "goes", "foreign key deps.orders": "goes", "check deps.orders": "goes", "index deps.orders": "goes", "trigger deps.orders": "goes", "generated column deps.orders": "goes",
		"foreign key deps.customers": "stops", "foreign key deps.Order Lines": "stops", "foreign key deps2.refunds": "stops", "view deps.bound_orders": "stops", "function deps.bound_total": "stops",
	}
	var dropped []string
	for _, line := range ofOrders {
		effect := "breaks"
		for start, what := range fate {
			if strings.HasPrefix(line, start) {
				effect = what
			}
		}
		dropped = append(dropped, line+" "+effect)
	}
	boundView, boundFunction := []string{"DROP VIEW deps.bound_orders"}, []string{"DROP FUNCTION deps.bound_total"}
	return []enginetest.DependencyChange{
		{
			Of: orders, Want: dropped, Use: everything,
			Unblock: [][]string{drop("deps.customers", "customers_latest"), drop("deps.[Order Lines]", "lines_order"), drop("deps.[Order Lines]", "lines_code"), drop("deps2.refunds", "refunds_order"), boundView, boundFunction},
		},
		{
			Of: orders, Column: "total",
			Want: []string{
				"check deps.orders.orders_total (total) recorded stops",
				"default deps.orders.orders_total_df (total) recorded stops",
				"index deps.orders.orders_open (status, total) recorded stops",
				"generated column deps.orders.twice (total) recorded stops",
				"view deps.bound_orders (total) recorded stops",
				"function deps.bound_total (total) recorded stops",
				"view deps.open_orders (total) recorded breaks",
				"view deps.all_orders (total) recorded breaks",
				"function deps.spent (total) recorded breaks",
				"function deps.orders_of (total) recorded breaks",
				"trigger deps.Order Lines.lines_total (total) recorded breaks",
				"procedure deps.list_all (total) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{drop("deps.orders", "orders_total"), drop("deps.orders", "orders_total_df"), {"DROP INDEX orders_open ON deps.orders"}, {"ALTER TABLE deps.orders DROP COLUMN twice"}, boundView, boundFunction},
			Use:     of("deps.open_orders", "deps.all_orders", "deps.spent", "deps.orders_of", "deps.lines_total", "deps.sales"),
		},
		{
			Of: orders, Column: "note",
			Want: []string{
				"index deps.orders.orders_by_customer (customer_id, note) recorded stops",
				"statistic deps.orders.orders_notes (note, status) recorded stops",
				"view deps.all_orders (note) recorded breaks",
				"function deps.orders_of (note) recorded breaks",
				"procedure deps2.report (note) recorded breaks",
				"procedure deps.reindex (note) named breaks",
				"procedure deps.list_all (note) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{{"DROP INDEX orders_by_customer ON deps.orders"}, {"DROP STATISTICS deps.orders.orders_notes"}},
			Use:     of("deps.all_orders", "deps.orders_of", "deps2.report", "deps.reindex", "deps.sales"),
		},
		{
			Of: orders, Column: "id",
			Want: []string{
				"foreign key deps.orders.orders_parent (id, parent_id) recorded stops",
				"foreign key deps.customers.customers_latest (id) recorded stops",
				"foreign key deps.Order Lines.lines_order (id) recorded stops",
				"key deps.orders.orders_pk (id) recorded stops",
				"default deps.orders.orders_id_df (id) recorded stops",
				"view deps.bound_orders (id) recorded stops",
				"view deps.open_orders (id) recorded breaks",
				"view deps.all_orders (id) recorded breaks",
				"function deps.orders_of (id) recorded breaks",
				"procedure deps.mark_paid (id) recorded breaks",
				"procedure deps.staged (id) named breaks",
				"procedure deps2.report (id) recorded breaks",
				"trigger deps.Order Lines.lines_total (id) recorded breaks",
				"procedure deps.list_all (id) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{drop("deps.orders", "orders_parent"), drop("deps.customers", "customers_latest"), drop("deps.[Order Lines]", "lines_order"), drop("deps.orders", "orders_pk"), drop("deps.orders", "orders_id_df"), boundView},
			Use:     of("deps.open_orders", "deps.all_orders", "deps.orders_of", "deps.mark_paid", "deps.staged", "deps2.report", "deps.lines_total"),
		},
		{
			Of: object(aTable, "deps", "log"), Column: "note",
			Want: []string{
				"trigger deps.orders.orders_audit (note) recorded breaks",
				"procedure deps.add_log (note) recorded breaks",
			},
			Use: map[string]string{"deps.orders_audit": "UPDATE deps.orders SET status = 'x'", "deps.add_log": "EXEC deps.add_log"},
		},
		{
			Of: object(aTable, "deps", "log"),
			Want: []string{
				"key deps.log.log_pk (id) recorded goes",
				"trigger deps.orders.orders_audit (note) recorded breaks",
				"procedure deps.add_log (note) recorded breaks",
				"security policy deps.own_rows (id) recorded stops",
			},
			Unblock: [][]string{{"DROP SECURITY POLICY deps.own_rows"}},
			Use:     map[string]string{"deps.orders_audit": "UPDATE deps.orders SET status = 'x'", "deps.add_log": "EXEC deps.add_log"},
		},
		{
			Of:      object(aTable, "deps", "prices"),
			Want:    []string{"key deps.prices.prices_pk (id) recorded goes", "table deps.prices_old recorded stops"},
			Unblock: [][]string{{"ALTER TABLE deps.prices SET (SYSTEM_VERSIONING = OFF)"}},
		},
		{
			Of: object(aTable, "deps", "prices"), Column: "amount",
			Want:    []string{"index deps.prices_old.prices_old_amount (amount) recorded stops", "table deps.prices_old recorded"},
			Unblock: [][]string{{"DROP INDEX prices_old_amount ON deps.prices_old"}},
		},
		{
			Of: object(aTable, "deps", "parted"), Column: "region",
			Want:    []string{"partition scheme deps.parted.deps_halves (region) recorded stops"},
			Unblock: [][]string{{"CREATE CLUSTERED INDEX parted_whole ON deps.parted (id) ON [PRIMARY]"}},
		},

		{Of: object(aView, "deps", "open_orders"), Want: []string{"view deps.big_open (id, total) recorded breaks"}, Use: map[string]string{"deps.big_open": "SELECT * FROM deps.big_open"}},
		{Of: object(aView, "deps", "bound_orders"), Want: []string{"index deps.bound_orders.bound_orders_id (id) recorded goes"}},
		{
			Of: part(aKey, "deps", "orders", "orders_pk"),
			Want: []string{
				"foreign key deps.orders.orders_parent (id) recorded stops",
				"foreign key deps.customers.customers_latest (id) recorded stops",
				"foreign key deps.Order Lines.lines_order (id) recorded stops",
			},
			Unblock: [][]string{drop("deps.orders", "orders_parent"), drop("deps.customers", "customers_latest"), drop("deps.[Order Lines]", "lines_order")},
		},
		{
			Of:      part(anIndex, "deps", "orders", "orders_pair"),
			Want:    []string{"foreign key deps2.refunds.refunds_order (code, customer_id) recorded stops"},
			Unblock: [][]string{drop("deps2.refunds", "refunds_order")},
		},

		// More room: the unique key and the index stay, and a foreign key does not allow it on either side.
		{
			Of: orders, Column: "code", DataType: "varchar(40)",
			Want: []string{
				"key deps.orders.orders_code (code) recorded",
				"index deps.orders.orders_pair (code, customer_id) recorded",
				"foreign key deps.Order Lines.lines_code (code) recorded stops",
				"foreign key deps2.refunds.refunds_order (code, customer_id) recorded stops",
				"trigger deps.orders.orders_audit (code) recorded unknown",
				"view deps.all_orders (code) recorded unknown",
				"function deps.orders_of (code) recorded unknown",
				"procedure deps.list_all (code) recorded unknown",
				"procedure deps.hidden (code) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{drop("deps.[Order Lines]", "lines_code"), drop("deps2.refunds", "refunds_order")},
			Use:     of("deps.sales"),
		},
		{
			Of: orders, Column: "code", DataType: "nvarchar(40)",
			Want: []string{
				"key deps.orders.orders_code (code) recorded stops",
				"index deps.orders.orders_pair (code, customer_id) recorded stops",
				"foreign key deps.Order Lines.lines_code (code) recorded stops",
				"foreign key deps2.refunds.refunds_order (code, customer_id) recorded stops",
				"trigger deps.orders.orders_audit (code) recorded unknown",
				"view deps.all_orders (code) recorded unknown",
				"function deps.orders_of (code) recorded unknown",
				"procedure deps.list_all (code) recorded unknown",
				"procedure deps.hidden (code) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{drop("deps.[Order Lines]", "lines_code"), drop("deps2.refunds", "refunds_order"), drop("deps.orders", "orders_code"), {"DROP INDEX orders_pair ON deps.orders"}},
		},
		// A longer number leaves the check, but not an index filtered on it, a column computed of it, or what is bound to it.
		{
			Of: orders, Column: "total", DataType: "DECIMAL (12, 2)",
			Want: []string{
				"check deps.orders.orders_total (total) recorded",
				"index deps.orders.orders_open (status, total) recorded stops",
				"generated column deps.orders.twice (total) recorded stops",
				"view deps.bound_orders (total) recorded stops",
				"function deps.bound_total (total) recorded stops",
				"view deps.open_orders (total) recorded unknown",
				"view deps.all_orders (total) recorded unknown",
				"function deps.spent (total) recorded unknown",
				"function deps.orders_of (total) recorded unknown",
				"trigger deps.Order Lines.lines_total (total) recorded unknown",
				"procedure deps.list_all (total) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{{"DROP INDEX orders_open ON deps.orders"}, {"ALTER TABLE deps.orders DROP COLUMN twice"}, boundView, boundFunction},
		},
		{
			Of: orders, Column: "total", DataType: "float",
			Want: []string{
				"check deps.orders.orders_total (total) recorded stops",
				"index deps.orders.orders_open (status, total) recorded stops",
				"generated column deps.orders.twice (total) recorded stops",
				"view deps.bound_orders (total) recorded stops",
				"function deps.bound_total (total) recorded stops",
				"view deps.open_orders (total) recorded unknown",
				"view deps.all_orders (total) recorded unknown",
				"function deps.spent (total) recorded unknown",
				"function deps.orders_of (total) recorded unknown",
				"trigger deps.Order Lines.lines_total (total) recorded unknown",
				"procedure deps.list_all (total) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{drop("deps.orders", "orders_total"), {"DROP INDEX orders_open ON deps.orders"}, {"ALTER TABLE deps.orders DROP COLUMN twice"}, boundView, boundFunction},
		},
		{
			Of: orders, Column: "status", DataType: "varchar(20)",
			Want: []string{
				"index deps.orders.orders_open (status, total) recorded",
				"trigger deps.orders.orders_audit (status) recorded unknown",
				"view deps.open_orders (status) recorded unknown",
				"view deps.all_orders (status) recorded unknown",
				"function deps.orders_of (status) recorded unknown",
				"procedure deps.mark_paid (status) recorded unknown",
				"procedure deps.list_all (status) recorded unknown",
				"procedure deps.staged (status) named unknown",
				"synonym deps.sales recorded",
			},
		},
		{
			Of: orders, Column: "note", DataType: "nvarchar(30)",
			Want: []string{
				"index deps.orders.orders_by_customer (customer_id, note) recorded stops",
				"statistic deps.orders.orders_notes (note, status) recorded stops",
				"view deps.all_orders (note) recorded unknown",
				"function deps.orders_of (note) recorded unknown",
				"procedure deps2.report (note) recorded unknown",
				"procedure deps.reindex (note) named unknown",
				"procedure deps.list_all (note) recorded unknown",
				"synonym deps.sales recorded",
			},
			Unblock: [][]string{{"DROP INDEX orders_by_customer ON deps.orders"}, {"DROP STATISTICS deps.orders.orders_notes"}},
		},
		// The type it has.
		{
			Of: orders, Column: "customer_id", DataType: "integer",
			Want: []string{
				"foreign key deps.orders.orders_customer (customer_id) recorded",
				"foreign key deps2.refunds.refunds_order (code, customer_id) recorded",
				"index deps.orders.orders_by_customer (customer_id, note) recorded",
				"index deps.orders.orders_pair (code, customer_id) recorded",
				"view deps.all_orders (customer_id) recorded unknown",
				"function deps.spent (customer_id) recorded unknown",
				"function deps.orders_of (customer_id) recorded unknown",
				"procedure deps.list_all (customer_id) recorded unknown",
				"synonym deps.sales recorded",
			},
		},
		{
			Of: object(aTable, "deps", "prices"), Column: "amount", DataType: "bigint",
			Want:    []string{"index deps.prices_old.prices_old_amount (amount) recorded stops", "table deps.prices_old recorded"},
			Unblock: [][]string{{"DROP INDEX prices_old_amount ON deps.prices_old"}},
		},
	}
}

func TestDefined(t *testing.T) {
	for text, want := range map[string]string{
		"ALTER TABLE deps.orders REBUILD":                                "deps.orders",
		"TRUNCATE TABLE [Order Lines]":                                   "Order Lines",
		"DROP TABLE IF EXISTS orders":                                    "orders",
		"CREATE UNIQUE INDEX i ON deps.orders (id)":                      "deps.orders",
		"DROP INDEX i ON orders":                                         "orders",
		"DISABLE TRIGGER t ON orders":                                    "orders",
		"SET IDENTITY_INSERT deps.orders ON":                             "deps.orders",
		"ALTER TABLE a SWITCH PARTITION 2 TO deps.orders PARTITION 2":    "a deps.orders",
		"SELECT o.id FROM a JOIN b o ON o.id = a.id WHERE a.[table] = 1": "",
	} {
		chains := dependencyObject{}.scan().Chains(text)
		var got []string
		for _, i := range defined(chains) {
			var parts []string
			for _, n := range chains[i] {
				parts = append(parts, n.Text)
			}
			got = append(got, strings.Join(parts, "."))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q", text, got)
		}
	}
}

func TestDependencies(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		enginetest.DependencySuite(t, enginetest.Depending{
			DB: openAs(t, url, "dbselect"), Drop: dropDependencies, Setup: makeDependencies,
			Lists: dependencyLists(), Changes: dependencyChanges(),
		})
	})
}

// A login that may read the tables is told of the views and what is on the tables, and that it is not all.
func TestDependenciesUnread(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		enginetest.Try(t, db, dropDependencies...)
		t.Cleanup(func() { enginetest.Try(t, db, dropDependencies...) })
		enginetest.Exec(t, db, makeDependencies...)
		enginetest.Exec(t, db, "GRANT SELECT ON SCHEMA::deps TO dbselect_plain", "GRANT VIEW DEFINITION ON OBJECT::deps.reindex TO dbselect_plain")
		reader := openAs(t, url, "dbselect_plain")
		read := func(q engine.DependencyQuery) *dbselectv1.DependencyLevel {
			t.Helper()
			level, err := engine.ListDependencies(t.Context(), reader, q)
			if err != nil {
				t.Fatal(err)
			}
			return level
		}
		usedBy, uses := dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY, dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
		says := func(level *dbselectv1.DependencyLevel, want ...string) {
			t.Helper()
			for _, w := range want {
				if !slices.ContainsFunc(level.GetUnread(), func(s string) bool { return strings.Contains(s, w) }) {
					t.Errorf("%q is not said in %q", w, level.GetUnread())
				}
			}
		}
		orders := enginetest.Object(aTable, "deps", "orders")

		// The routines but the one granted, and the other schema, are not shown.
		shown := slices.DeleteFunc(slices.Clone(ofOrders), func(line string) bool {
			return strings.Contains(line, "deps2.") || strings.HasPrefix(line, "procedure") && !strings.Contains(line, "deps.reindex") ||
				strings.HasPrefix(line, "function") && !strings.Contains(line, "deps.orders_of")
		})
		at := slices.Index(shown, "index deps.orders.orders_open (status, total) recorded")
		shown[at] = "index deps.orders.orders_open (status) recorded"
		level := read(engine.DependencyQuery{Object: orders, Direction: usedBy})
		enginetest.SameLines(t, "what a reader is shown", enginetest.DependencyLines(level), shown)
		says(level, "dbselect_plain may not see 6 objects that use this.", "so what they use is not known", "doesn't hold VIEW DEFINITION")

		level = read(engine.DependencyQuery{Object: enginetest.Object(aView, "deps", "open_orders"), Direction: uses})
		enginetest.SameLines(t, "what a view uses, to a reader", enginetest.DependencyLines(level), []string{"table deps.orders (id, status, total) recorded"})
		says(level, "can't read the source of 1 view")

		enginetest.Exec(t, db, "GRANT VIEW DEFINITION ON SCHEMA::deps TO dbselect_plain", "GRANT VIEW DEFINITION ON SCHEMA::deps2 TO dbselect_plain")
		level = read(engine.DependencyQuery{Object: orders, Direction: usedBy})
		enginetest.SameLines(t, "what a login that may view definitions is shown", enginetest.DependencyLines(level), ofOrders)
		says(level, "doesn't hold VIEW DEFINITION")
	})
}

// An encrypted routine whose columns SQL Server could not follow either.
func TestDependenciesEncrypted(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := []string{"DROP PROCEDURE IF EXISTS deps3.sealed", "DROP TABLE IF EXISTS deps3.kept", "DROP SCHEMA IF EXISTS deps3"}
		enginetest.Try(t, db, drop...)
		t.Cleanup(func() { enginetest.Try(t, db, drop...) })
		enginetest.Exec(t, db, "CREATE SCHEMA deps3", "CREATE TABLE deps3.kept (id INT, note NVARCHAR(10))",
			"CREATE PROCEDURE deps3.sealed WITH ENCRYPTION AS BEGIN CREATE TABLE #t (i INT); INSERT INTO #t SELECT id FROM deps3.kept; SELECT i FROM #t; END")
		q := engine.DependencyQuery{Object: enginetest.Object(aTable, "deps3", "kept"), Column: "id", Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY}
		level, err := engine.ListDependencies(t.Context(), db, q)
		if err != nil {
			t.Fatal(err)
		}
		enginetest.SameLines(t, "the column's list", enginetest.DependencyLines(level), nil)
		if want := []string{"SQL Server holds 1 object that uses kept encrypted, and doesn't say which columns."}; !slices.Equal(level.GetUnread(), want) {
			t.Errorf("it says %q", level.GetUnread())
		}

		q.Column = "nothing"
		if _, err := engine.ListDependencies(t.Context(), db, q); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a column that is not there: %v", err)
		}
		q = engine.DependencyQuery{Object: enginetest.Object(aProcedure, "deps3", "nothing"), Direction: q.Direction}
		if _, err := engine.ListDependencies(t.Context(), db, q); !errors.Is(err, engine.ErrRoutineNotFound) {
			t.Errorf("a routine that is not there: %v", err)
		}
		q.Object = engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK, "deps3", "kept", "nothing")
		if _, err := engine.ListDependencies(t.Context(), db, q); !errors.Is(err, engine.ErrUnsupported) {
			t.Errorf("a check's users: %v", err)
		}
	})
}

// A clustered columnstore index is the table itself, and holds whatever columns it has: nothing done to one is refused.
func TestDependenciesColumnstore(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := []string{"DROP TABLE IF EXISTS deps4.facts", "DROP SCHEMA IF EXISTS deps4"}
		enginetest.Try(t, db, drop...)
		t.Cleanup(func() { enginetest.Try(t, db, drop...) })
		enginetest.Exec(t, db, "CREATE SCHEMA deps4", "CREATE TABLE deps4.facts (id INT NOT NULL, amount INT NOT NULL)", "CREATE CLUSTERED COLUMNSTORE INDEX facts_all ON deps4.facts")
		for _, change := range []struct {
			engine.DependencyChange
			sql string
		}{
			{engine.DependencyChange{DataType: "bigint"}, "ALTER TABLE deps4.facts ALTER COLUMN amount bigint NOT NULL"},
			{engine.DependencyChange{Drop: true}, "ALTER TABLE deps4.facts DROP COLUMN amount"},
		} {
			level, err := engine.ListDependencies(t.Context(), db, engine.DependencyQuery{
				Object: enginetest.Object(aTable, "deps4", "facts"), Column: "amount", Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY, Change: change.DependencyChange,
			})
			if err != nil {
				t.Fatal(err)
			}
			enginetest.SameLines(t, change.sql, enginetest.DependencyLines(level), []string{"index deps4.facts.facts_all (amount, id) recorded"})
			enginetest.Exec(t, db, change.sql)
		}
		var left int
		if err := db.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sys.indexes WHERE object_id = OBJECT_ID('deps4.facts') AND name = 'facts_all'").Scan(&left); err != nil || left != 1 {
			t.Errorf("%d of the index is left: %v", left, err)
		}
	})
}

// manyObjects makes 5,000 objects in a database of their own: one that is being made holds up every other session's
// reading of the catalog.
var manyObjects = []string{
	`SET NOCOUNT ON
DECLARE @i INT = 0, @make NVARCHAR(MAX) = N'CREATE TABLE deps_many.hot (id INT PRIMARY KEY, total INT);'
WHILE @i < 3000
BEGIN
  SET @i += 1
  SET @make += CONCAT(N'CREATE TABLE deps_many.t', @i, N' (id INT PRIMARY KEY, total INT);')
  IF @i % 100 = 0 BEGIN BEGIN TRANSACTION EXEC (@make) COMMIT SET @make = N'' END
END`,
	`SET NOCOUNT ON
DECLARE @i INT = 0, @make NVARCHAR(MAX)
BEGIN TRANSACTION
WHILE @i < 1000
BEGIN
  SET @i += 1
  SET @make = CONCAT(N'CREATE VIEW deps_many.v', @i, N' AS SELECT id, total FROM deps_many.', IIF(@i % 40 = 0, N'hot', CONCAT(N't', @i)))
  EXEC (@make)
  SET @make = CONCAT(N'CREATE PROCEDURE deps_many.p', @i, N' AS BEGIN SELECT id, total FROM deps_many.', IIF(@i % 40 = 0, N'hot', CONCAT(N't', @i)), N'; UPDATE deps_many.t', @i + 1, N' SET total = 1; END')
  EXEC (@make)
END
COMMIT`,
}

func TestDependenciesMany(t *testing.T) {
	enginetest.Many(t)
	eachServer(t, func(t *testing.T, _, url string) {
		admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "sa", "Dbselect-sa-1"))
		drop := []string{"IF DB_ID('dbselect_deps_many') IS NOT NULL ALTER DATABASE dbselect_deps_many SET SINGLE_USER WITH ROLLBACK IMMEDIATE", "DROP DATABASE IF EXISTS dbselect_deps_many"}
		enginetest.Exec(t, admin, drop...)
		enginetest.Exec(t, admin, "CREATE DATABASE dbselect_deps_many", "ALTER DATABASE dbselect_deps_many SET RECOVERY SIMPLE", "ALTER DATABASE dbselect_deps_many SET DELAYED_DURABILITY = FORCED")
		t.Cleanup(func() { enginetest.Exec(t, admin, drop...) })
		db := enginetest.OpenURL(t, Driver{}, strings.Replace(enginetest.As(t, url, "sa", "Dbselect-sa-1"), "database=dbselect", "database=dbselect_deps_many", 1))
		enginetest.Exec(t, db, append([]string{"CREATE SCHEMA deps_many"}, manyObjects...)...)

		hot := enginetest.Object(aTable, "deps_many", "hot")
		usedBy, uses := dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY, dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
		level, err := engine.ListDependencies(t.Context(), db, engine.DependencyQuery{Object: hot, Column: "total", Direction: usedBy})
		if err != nil {
			t.Fatal(err)
		}
		if n := len(level.GetDependencies()); n != 50 {
			t.Errorf("%d use the column", n)
		}
		enginetest.DependencyTime(t, db, 3*time.Second,
			engine.DependencyQuery{Object: hot, Direction: usedBy},
			engine.DependencyQuery{Object: hot, Column: "total", Direction: usedBy, Change: engine.DependencyChange{Drop: true}},
			engine.DependencyQuery{Object: enginetest.Object(aProcedure, "deps_many", "p1"), Direction: uses},
		)
	})
}
