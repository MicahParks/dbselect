package oracle

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	depTable     = dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE
	depView      = dbselectv1.DependencyKind_DEPENDENCY_KIND_VIEW
	depMatView   = dbselectv1.DependencyKind_DEPENDENCY_KIND_MATERIALIZED_VIEW
	depKey       = dbselectv1.DependencyKind_DEPENDENCY_KIND_KEY
	depIndex     = dbselectv1.DependencyKind_DEPENDENCY_KIND_INDEX
	depTrigger   = dbselectv1.DependencyKind_DEPENDENCY_KIND_TRIGGER
	depSequence  = dbselectv1.DependencyKind_DEPENDENCY_KIND_SEQUENCE
	depType      = dbselectv1.DependencyKind_DEPENDENCY_KIND_TYPE
	depFunction  = dbselectv1.DependencyKind_DEPENDENCY_KIND_FUNCTION
	depProcedure = dbselectv1.DependencyKind_DEPENDENCY_KIND_PROCEDURE
	depPackage   = dbselectv1.DependencyKind_DEPENDENCY_KIND_PACKAGE
	depSynonym   = dbselectv1.DependencyKind_DEPENDENCY_KIND_OTHER

	usedBy = dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY
)

var depsDrop = []string{"DROP USER deps2 CASCADE", "DROP USER deps CASCADE"}

var depsSetup = []string{
	"CREATE USER deps IDENTIFIED BY \"" + enginetest.LoginPassword + "\"",
	"CREATE USER deps2 IDENTIFIED BY \"" + enginetest.LoginPassword + "\"",
	"GRANT CREATE TABLE, CREATE MATERIALIZED VIEW, UNLIMITED TABLESPACE TO deps, deps2",
	"CREATE TYPE deps.money AS OBJECT (amount NUMBER, currency VARCHAR2(3))",
	"CREATE SEQUENCE deps.tickets",
	"CREATE FUNCTION deps.tax (n IN NUMBER) RETURN NUMBER DETERMINISTIC IS BEGIN RETURN n * 0.2; END;",
	"CREATE TABLE deps.customers (id NUMBER CONSTRAINT customers_pk PRIMARY KEY, name VARCHAR2(40))",
	"CREATE UNIQUE INDEX deps.customers_name_ix ON deps.customers (name)",
	"ALTER TABLE deps.customers ADD CONSTRAINT customers_name_key UNIQUE (name) USING INDEX deps.customers_name_ix",
	`CREATE TABLE deps.orders (
		id NUMBER CONSTRAINT orders_pk PRIMARY KEY,
		customer_id NUMBER CONSTRAINT orders_customer_fk REFERENCES deps.customers (id),
		parent_id NUMBER CONSTRAINT orders_parent_fk REFERENCES deps.orders (id),
		code VARCHAR2(20) CONSTRAINT orders_code_key UNIQUE,
		total NUMBER(10, 2) CONSTRAINT orders_total_check CHECK (total >= 0),
		discount NUMBER(10, 2),
		ticket NUMBER DEFAULT deps.tickets.NEXTVAL,
		price deps.money,
		note VARCHAR2(40) CONSTRAINT orders_note_nn NOT NULL,
		"Mixed Case" VARCHAR2(20),
		taxed NUMBER GENERATED ALWAYS AS (deps.tax(total)) VIRTUAL,
		CONSTRAINT orders_range_check CHECK (discount < total)
	)`,
	"CREATE INDEX deps.orders_total_idx ON deps.orders (customer_id, total)",
	"CREATE INDEX deps.orders_lower_idx ON deps.orders (LOWER(code), parent_id)",
	"CREATE INDEX deps.orders_taxed_idx ON deps.orders (taxed)",
	"CREATE INDEX deps.orders_tax_idx ON deps.orders (deps.tax(discount))",
	"CREATE TRIGGER deps.orders_touch BEFORE INSERT ON deps.orders FOR EACH ROW BEGIN :new.total := NVL(:new.total, 0); END;",
	"CREATE TABLE deps.order_lines (id NUMBER PRIMARY KEY, order_id NUMBER CONSTRAINT lines_order_fk REFERENCES deps.orders (id) ON DELETE CASCADE, note VARCHAR2(40))",
	"CREATE TRIGGER deps.lines_total AFTER INSERT ON deps.order_lines BEGIN UPDATE orders SET total = 0; END;",
	"GRANT REFERENCES, SELECT, UPDATE ON deps.orders TO deps2",
	"GRANT REFERENCES ON deps.customers TO deps2",
	`CREATE TABLE deps2.invoices (
		id NUMBER PRIMARY KEY,
		order_code VARCHAR2(20) CONSTRAINT invoices_order_fk REFERENCES deps.orders (code),
		customer_name VARCHAR2(40) CONSTRAINT invoices_customer_fk REFERENCES deps.customers (name)
	)`,
	"CREATE SYNONYM deps.order_syn FOR deps.orders",
	"CREATE VIEW deps.order_totals AS SELECT id, total FROM deps.orders",
	"CREATE VIEW deps.all_orders AS SELECT * FROM deps.orders",
	"CREATE VIEW deps.monthly_report AS SELECT SUM(total) AS total FROM deps.order_totals",
	"CREATE VIEW deps.order_names AS SELECT id, code FROM deps.order_syn",
	"CREATE MATERIALIZED VIEW LOG ON deps.customers",
	"CREATE MATERIALIZED VIEW deps.customer_copy AS SELECT * FROM deps.customers",
	"CREATE MATERIALIZED VIEW deps.order_stats AS SELECT customer_id, COUNT(*) AS n FROM deps.orders GROUP BY customer_id",
	"CREATE VIEW deps.stats_v AS SELECT n FROM deps.order_stats",
	"CREATE FUNCTION deps.report_total RETURN NUMBER IS n NUMBER; BEGIN SELECT SUM(o.Total) INTO n FROM Orders o; RETURN n; END;",
	"CREATE FUNCTION deps.first_order RETURN NUMBER IS BEGIN FOR r IN (SELECT * FROM orders) LOOP RETURN 1; END LOOP; RETURN 0; END;",
	"CREATE TYPE deps.basket AS OBJECT (id NUMBER, MEMBER FUNCTION amount RETURN NUMBER)",
	"CREATE TYPE BODY deps.basket AS MEMBER FUNCTION amount RETURN NUMBER IS n NUMBER; BEGIN SELECT MAX(o.total) INTO n FROM orders o WHERE o.id = SELF.id; RETURN n; END; END;",
	"CREATE PACKAGE deps.billing AS PROCEDURE close_month; PROCEDURE reopen; END;",
	`CREATE PACKAGE BODY deps.billing AS
		PROCEDURE close_month IS n NUMBER; BEGIN UPDATE orders SET code = LOWER(code); n := report_total + tickets.NEXTVAL; END;
		PROCEDURE reopen IS BEGIN NULL; END;
	END;`,
	"CREATE PROCEDURE deps.close_all IS BEGIN billing.close_month; END;",
	// Names in a comment, in a string, and within a longer name are no use of orders.
	"CREATE TABLE deps.orders_archive (id NUMBER, total NUMBER)",
	`CREATE PROCEDURE deps.commented IS n NUMBER;
	BEGIN
		-- deps.orders keeps the total
		DBMS_OUTPUT.PUT_LINE('deps.orders total');
		DELETE FROM orders_archive WHERE total = 0;
	END;`,
	"CREATE PROCEDURE deps.countdown (n IN NUMBER) IS BEGIN IF n > 0 THEN countdown(n - 1); END IF; END;",
	"CREATE PROCEDURE deps2.nightly_sync IS BEGIN UPDATE deps.orders SET discount = 0; DELETE FROM invoices; END;",
	`CREATE TABLE deps."Order Notes" ("Id" NUMBER, "Text" VARCHAR2(20))`,
	`CREATE PROCEDURE deps.clear_notes IS BEGIN DELETE FROM "Order Notes" WHERE "Text" IS NULL; END;`,
	"CREATE TABLE deps.a (id NUMBER CONSTRAINT a_pk PRIMARY KEY, b_id NUMBER)",
	"CREATE TABLE deps.b (id NUMBER PRIMARY KEY, a_id NUMBER CONSTRAINT b_a_fk REFERENCES deps.a (id))",
	"ALTER TABLE deps.a ADD CONSTRAINT a_b_fk FOREIGN KEY (b_id) REFERENCES deps.b (id)",
}

// depsGraph is a property graph, which 23ai has.
const depsGraph = "CREATE PROPERTY GRAPH deps.customer_graph VERTEX TABLES (deps.customers KEY (id) PROPERTIES (name))"

func depPart(kind dbselectv1.DependencyKind, table, name string) *dbselectv1.DependencyObject {
	return engine.PartObject(kind, "DEPS", table, name)
}

func depObject(kind dbselectv1.DependencyKind, name string) *dbselectv1.DependencyObject {
	return enginetest.Object(kind, "DEPS", name)
}

// TestDependencies runs beside no other test: what uses an object is looked for in every invalid one of the database,
// and one that another test drops meanwhile is an object it cannot read.
func TestDependencies(t *testing.T) {
	eachEnd(t, testDependencies)
}

func testDependencies(t *testing.T, s server) {
	setup := depsSetup
	// only is what a release with property graphs lists too.
	only := func(lines ...string) []string { return nil }
	if s.major >= 23 {
		setup = append(slices.Clone(setup), depsGraph)
		only = func(lines ...string) []string { return lines }
	}
	orders, customers := depObject(depTable, "ORDERS"), depObject(depTable, "CUSTOMERS")
	synonym := depObject(depSynonym, "ORDER_SYN")
	synonym.SetType("synonym")
	ping := depObject(depProcedure, "CLOSE_MONTH")
	ping.SetId("BILLING/CLOSE_MONTH/1")

	uses := map[string]string{
		"DEPS.ORDER_TOTALS":     "SELECT COUNT(total) FROM deps.order_totals",
		"DEPS.ALL_ORDERS":       "SELECT COUNT(id) FROM deps.all_orders",
		"DEPS.ORDER_NAMES":      "SELECT COUNT(code) FROM deps.order_names",
		"DEPS.ORDER_SYN":        "SELECT COUNT(id) FROM deps.order_syn",
		"DEPS.ORDER_STATS":      "BEGIN DBMS_MVIEW.REFRESH('DEPS.ORDER_STATS'); END;",
		"DEPS.CUSTOMER_COPY":    "BEGIN DBMS_MVIEW.REFRESH('DEPS.CUSTOMER_COPY'); END;",
		"DEPS.CUSTOMER_GRAPH":   "SELECT COUNT(*) FROM GRAPH_TABLE (deps.customer_graph MATCH (c) COLUMNS (c.name))",
		"DEPS.MONTHLY_REPORT":   "SELECT total FROM deps.monthly_report",
		"DEPS.REPORT_TOTAL":     "SELECT deps.report_total FROM dual",
		"DEPS.FIRST_ORDER":      "SELECT deps.first_order FROM dual",
		"DEPS.BASKET":           "SELECT deps.basket(1).amount() FROM dual",
		"DEPS.BILLING":          "BEGIN deps.billing.reopen; END;",
		"DEPS2.NIGHTLY_SYNC":    "BEGIN deps2.nightly_sync; END;",
		"DEPS.LINES_TOTAL":      "INSERT INTO deps.order_lines (id) VALUES (1)",
		"DEPS.ORDERS_TOUCH":     "INSERT INTO deps.orders (id, note) VALUES (1, 'x')",
		"DEPS.ORDERS_NOTE_NN":   "INSERT INTO deps.orders (id, note) VALUES (1, '2')",
		"DEPS.ORDERS_TOTAL_IDX": "INSERT INTO deps.orders (id, customer_id, note) VALUES (1, NULL, '2')",
	}
	use := func(names ...string) map[string]string {
		out := map[string]string{}
		for _, name := range names {
			if uses[name] == "" {
				t.Fatalf("nothing uses %s", name)
			}
			out[name] = uses[name]
		}
		return out
	}

	enginetest.DependencySuite(t, enginetest.Depending{
		DB:    enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")),
		Drop:  depsDrop,
		Setup: setup,
		Lists: []enginetest.DependencyList{
			{Of: orders, Want: []string{
				"key DEPS.ORDERS.ORDERS_PK (ID) recorded",
				"key DEPS.ORDERS.ORDERS_CODE_KEY (CODE) recorded",
				"foreign key DEPS.ORDERS.ORDERS_CUSTOMER_FK (CUSTOMER_ID) recorded",
				"foreign key DEPS.ORDERS.ORDERS_PARENT_FK (ID, PARENT_ID) recorded",
				"foreign key DEPS.ORDER_LINES.LINES_ORDER_FK (ID) recorded",
				"foreign key DEPS2.INVOICES.INVOICES_ORDER_FK (CODE) recorded",
				"check DEPS.ORDERS.ORDERS_TOTAL_CHECK (TOTAL) recorded",
				"check DEPS.ORDERS.ORDERS_RANGE_CHECK (DISCOUNT, TOTAL) recorded",
				"check DEPS.ORDERS.ORDERS_NOTE_NN (NOTE) recorded",
				"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded",
				"index DEPS.ORDERS.ORDERS_LOWER_IDX (CODE, PARENT_ID) recorded",
				"index DEPS.ORDERS.ORDERS_TAXED_IDX (TAXED, TOTAL) recorded",
				"index DEPS.ORDERS.ORDERS_TAX_IDX (DISCOUNT) recorded",
				"trigger DEPS.ORDERS.ORDERS_TOUCH (TOTAL) recorded",
				"trigger DEPS.ORDER_LINES.LINES_TOTAL recorded",
				"generated column DEPS.ORDERS.TAXED (TOTAL) recorded",
				"synonym DEPS.ORDER_SYN recorded",
				"view DEPS.ORDER_TOTALS recorded",
				"view DEPS.ALL_ORDERS recorded",
				"view DEPS.ORDER_NAMES recorded",
				"materialized view DEPS.ORDER_STATS recorded",
				"function DEPS.REPORT_TOTAL recorded",
				"function DEPS.FIRST_ORDER recorded",
				"type DEPS.BASKET recorded",
				"package DEPS.BILLING recorded",
				"procedure DEPS2.NIGHTLY_SYNC recorded",
			}},
			{Of: orders, Column: "TOTAL", Want: []string{
				"check DEPS.ORDERS.ORDERS_TOTAL_CHECK (TOTAL) recorded",
				"check DEPS.ORDERS.ORDERS_RANGE_CHECK (DISCOUNT, TOTAL) recorded",
				"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded",
				"index DEPS.ORDERS.ORDERS_TAXED_IDX (TAXED, TOTAL) recorded",
				"generated column DEPS.ORDERS.TAXED (TOTAL) recorded",
				"trigger DEPS.ORDERS.ORDERS_TOUCH (TOTAL) named",
				"trigger DEPS.ORDER_LINES.LINES_TOTAL (TOTAL) named",
				"view DEPS.ORDER_TOTALS (TOTAL) named",
				"view DEPS.ALL_ORDERS (TOTAL) named",
				"function DEPS.REPORT_TOTAL (TOTAL) named",
				"type DEPS.BASKET (TOTAL) named",
			}},
			{Of: orders, Column: "ID", Want: []string{
				"key DEPS.ORDERS.ORDERS_PK (ID) recorded",
				"foreign key DEPS.ORDERS.ORDERS_PARENT_FK (ID) recorded",
				"foreign key DEPS.ORDER_LINES.LINES_ORDER_FK (ID) recorded",
				"view DEPS.ORDER_TOTALS (ID) named",
				"view DEPS.ALL_ORDERS (ID) named",
				"view DEPS.ORDER_NAMES (ID) named",
				"type DEPS.BASKET (ID) named",
			}},
			{Of: orders, Column: "Mixed Case", Want: []string{"view DEPS.ALL_ORDERS (Mixed Case) named"}},
			{Of: customers, Want: slices.Concat([]string{
				"key DEPS.CUSTOMERS.CUSTOMERS_PK (ID) recorded",
				"key DEPS.CUSTOMERS.CUSTOMERS_NAME_KEY (NAME) recorded",
				"index DEPS.CUSTOMERS.CUSTOMERS_NAME_IX (NAME) recorded",
				"foreign key DEPS.ORDERS.ORDERS_CUSTOMER_FK (ID) recorded",
				"foreign key DEPS2.INVOICES.INVOICES_CUSTOMER_FK (NAME) recorded",
				"materialized view DEPS.CUSTOMER_COPY recorded",
				"materialized view log DEPS.CUSTOMERS.MLOG$_CUSTOMERS recorded",
			}, only("property graph DEPS.CUSTOMER_GRAPH recorded"))},
			{Of: depObject(depTable, "Order Notes"), Column: "Text", Want: []string{"procedure DEPS.CLEAR_NOTES (Text) named"}},
			{Of: depObject(depTable, "A"), Want: []string{
				"key DEPS.A.A_PK (ID) recorded",
				"foreign key DEPS.A.A_B_FK (B_ID) recorded",
				"foreign key DEPS.B.B_A_FK (ID) recorded",
			}},
			{Of: depObject(depView, "ORDER_TOTALS"), Want: []string{"view DEPS.MONTHLY_REPORT recorded"}},
			{Of: depObject(depView, "ORDER_TOTALS"), Column: "TOTAL", Want: []string{"view DEPS.MONTHLY_REPORT (TOTAL) named"}},
			{Of: depObject(depView, "ORDER_TOTALS"), Column: "ID"},
			{Of: depObject(depView, "MONTHLY_REPORT")},
			{Of: synonym, Want: []string{"view DEPS.ORDER_NAMES recorded"}},
			{Of: depObject(depMatView, "ORDER_STATS"), Column: "N", Want: []string{"view DEPS.STATS_V (N) named"}},
			{Of: depObject(depFunction, "REPORT_TOTAL"), Want: []string{"package DEPS.BILLING recorded"}},
			{Of: depObject(depPackage, "BILLING"), Want: []string{"procedure DEPS.CLOSE_ALL recorded"}},
			{Of: ping, Want: []string{"procedure DEPS.CLOSE_ALL named"}},
			{Of: depObject(depProcedure, "COUNTDOWN")},
			{Of: depObject(depSequence, "TICKETS"), Want: []string{"default DEPS.ORDERS.TICKET named", "package DEPS.BILLING recorded"}},
			{Of: depObject(depType, "MONEY"), Want: []string{
				"column DEPS.ORDERS.PRICE recorded", "view DEPS.ALL_ORDERS recorded",
				// It selects every column.
				"function DEPS.FIRST_ORDER recorded",
			}},
			{Of: depPart(depKey, "ORDERS", "ORDERS_CODE_KEY"), Want: []string{"foreign key DEPS2.INVOICES.INVOICES_ORDER_FK (CODE) recorded"}},
			{Of: depPart(depIndex, "CUSTOMERS", "CUSTOMERS_NAME_IX"), Want: []string{
				"key DEPS.CUSTOMERS.CUSTOMERS_NAME_KEY (NAME) recorded",
				"foreign key DEPS2.INVOICES.INVOICES_CUSTOMER_FK (NAME) recorded",
			}},
			{Of: orders, Uses: true, Want: []string{
				"table DEPS.CUSTOMERS (ID) recorded",
				"function DEPS.TAX recorded",
				"sequence DEPS.TICKETS named",
				"type DEPS.MONEY recorded",
			}},
			{Of: enginetest.Object(depTable, "DEPS2", "INVOICES"), Uses: true, Want: []string{"table DEPS.ORDERS (CODE) recorded", "table DEPS.CUSTOMERS (NAME) recorded"}},
			{Of: depObject(depView, "STATS_V"), Uses: true, Want: []string{"materialized view DEPS.ORDER_STATS recorded"}},
			{Of: depObject(depMatView, "CUSTOMER_COPY"), Uses: true, Want: []string{"table DEPS.CUSTOMERS recorded"}},
			{Of: depPart(depTrigger, "ORDER_LINES", "LINES_TOTAL"), Uses: true, Want: []string{"table DEPS.ORDERS recorded", "table DEPS.ORDER_LINES recorded"}},
			{Of: depObject(depPackage, "BILLING"), Uses: true, Want: []string{
				"table DEPS.ORDERS recorded", "function DEPS.REPORT_TOTAL recorded", "sequence DEPS.TICKETS recorded",
			}},
			{Of: depObject(depProcedure, "COMMENTED"), Uses: true, Want: []string{"table DEPS.ORDERS_ARCHIVE recorded"}},
			{Of: enginetest.Object(depProcedure, "DEPS2", "NIGHTLY_SYNC"), Uses: true, Want: []string{"table DEPS.ORDERS recorded", "table DEPS2.INVOICES recorded"}},
		},
		Changes: []enginetest.DependencyChange{
			{
				Of: orders,
				Want: []string{
					"key DEPS.ORDERS.ORDERS_PK (ID) recorded goes",
					"key DEPS.ORDERS.ORDERS_CODE_KEY (CODE) recorded goes",
					"foreign key DEPS.ORDERS.ORDERS_CUSTOMER_FK (CUSTOMER_ID) recorded goes",
					"foreign key DEPS.ORDERS.ORDERS_PARENT_FK (ID, PARENT_ID) recorded goes",
					"foreign key DEPS.ORDER_LINES.LINES_ORDER_FK (ID) recorded stops",
					"foreign key DEPS2.INVOICES.INVOICES_ORDER_FK (CODE) recorded stops",
					"check DEPS.ORDERS.ORDERS_TOTAL_CHECK (TOTAL) recorded goes",
					"check DEPS.ORDERS.ORDERS_RANGE_CHECK (DISCOUNT, TOTAL) recorded goes",
					"check DEPS.ORDERS.ORDERS_NOTE_NN (NOTE) recorded goes",
					"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded goes",
					"index DEPS.ORDERS.ORDERS_LOWER_IDX (CODE, PARENT_ID) recorded goes",
					"index DEPS.ORDERS.ORDERS_TAXED_IDX (TAXED, TOTAL) recorded goes",
					"index DEPS.ORDERS.ORDERS_TAX_IDX (DISCOUNT) recorded goes",
					"trigger DEPS.ORDERS.ORDERS_TOUCH (TOTAL) recorded goes",
					"trigger DEPS.ORDER_LINES.LINES_TOTAL recorded breaks",
					"generated column DEPS.ORDERS.TAXED (TOTAL) recorded goes",
					"synonym DEPS.ORDER_SYN recorded breaks",
					"view DEPS.ORDER_TOTALS recorded breaks",
					"view DEPS.ALL_ORDERS recorded breaks",
					"view DEPS.ORDER_NAMES recorded breaks",
					"materialized view DEPS.ORDER_STATS recorded breaks",
					"function DEPS.REPORT_TOTAL recorded breaks",
					"function DEPS.FIRST_ORDER recorded breaks",
					"type DEPS.BASKET recorded breaks",
					"package DEPS.BILLING recorded breaks",
					"procedure DEPS2.NIGHTLY_SYNC recorded breaks",
				},
				Unblock: [][]string{{"ALTER TABLE deps.order_lines DROP CONSTRAINT lines_order_fk"}, {"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_order_fk"}},
				Use: use("DEPS.LINES_TOTAL", "DEPS.ORDER_SYN", "DEPS.ORDER_TOTALS", "DEPS.ALL_ORDERS", "DEPS.ORDER_NAMES", "DEPS.ORDER_STATS",
					"DEPS.REPORT_TOTAL", "DEPS.FIRST_ORDER", "DEPS.BASKET", "DEPS.BILLING", "DEPS2.NIGHTLY_SYNC"),
			},
			{
				Of: orders, Column: "TOTAL",
				Want: []string{
					"check DEPS.ORDERS.ORDERS_TOTAL_CHECK (TOTAL) recorded goes",
					"check DEPS.ORDERS.ORDERS_RANGE_CHECK (DISCOUNT, TOTAL) recorded stops",
					"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded goes",
					"index DEPS.ORDERS.ORDERS_TAXED_IDX (TAXED, TOTAL) recorded goes",
					"generated column DEPS.ORDERS.TAXED (TOTAL) recorded stops",
					"trigger DEPS.ORDERS.ORDERS_TOUCH (TOTAL) named breaks",
					"trigger DEPS.ORDER_LINES.LINES_TOTAL (TOTAL) named breaks",
					"view DEPS.ORDER_TOTALS (TOTAL) named breaks",
					"view DEPS.ALL_ORDERS (TOTAL) named breaks",
					"function DEPS.REPORT_TOTAL (TOTAL) named breaks",
					"type DEPS.BASKET (TOTAL) named breaks",
				},
				Unblock: [][]string{{"ALTER TABLE deps.orders DROP CONSTRAINT orders_range_check"}, {"ALTER TABLE deps.orders DROP COLUMN taxed"}},
				Use:     use("DEPS.ORDERS_TOUCH", "DEPS.LINES_TOTAL", "DEPS.ORDER_TOTALS", "DEPS.ALL_ORDERS", "DEPS.REPORT_TOTAL", "DEPS.BASKET"),
			},
			{
				Of: orders, Column: "CUSTOMER_ID",
				Want: []string{
					"foreign key DEPS.ORDERS.ORDERS_CUSTOMER_FK (CUSTOMER_ID) recorded goes",
					"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded goes",
					"view DEPS.ALL_ORDERS (CUSTOMER_ID) named breaks",
					"materialized view DEPS.ORDER_STATS (CUSTOMER_ID) named breaks",
				},
				Use: use("DEPS.ALL_ORDERS", "DEPS.ORDER_STATS"),
			},
			{
				Of: customers, Column: "NAME",
				Want: []string{
					"key DEPS.CUSTOMERS.CUSTOMERS_NAME_KEY (NAME) recorded goes",
					"index DEPS.CUSTOMERS.CUSTOMERS_NAME_IX (NAME) recorded goes",
					"foreign key DEPS2.INVOICES.INVOICES_CUSTOMER_FK (NAME) recorded stops",
					"materialized view DEPS.CUSTOMER_COPY (NAME) named breaks",
				},
				Unblock: [][]string{{"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_customer_fk"}},
				Use:     use("DEPS.CUSTOMER_COPY"),
			},
			{
				Of:   depObject(depView, "ORDER_TOTALS"),
				Want: []string{"view DEPS.MONTHLY_REPORT recorded breaks"},
				Use:  use("DEPS.MONTHLY_REPORT"),
			},
			{
				Of:      depPart(depKey, "ORDERS", "ORDERS_CODE_KEY"),
				Want:    []string{"foreign key DEPS2.INVOICES.INVOICES_ORDER_FK (CODE) recorded stops"},
				Unblock: [][]string{{"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_order_fk"}},
			},
			{
				Of: depPart(depIndex, "CUSTOMERS", "CUSTOMERS_NAME_IX"),
				Want: []string{
					"key DEPS.CUSTOMERS.CUSTOMERS_NAME_KEY (NAME) recorded stops",
					"foreign key DEPS2.INVOICES.INVOICES_CUSTOMER_FK (NAME) recorded stops",
				},
				Unblock: [][]string{{"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_customer_fk"}, {"ALTER TABLE deps.customers DROP CONSTRAINT customers_name_key KEEP INDEX"}},
			},
			{
				// A wider number stops at the generated column and its index alone.
				Of: orders, Column: "TOTAL", DataType: "NUMBER(12, 2)",
				Want: []string{
					"check DEPS.ORDERS.ORDERS_TOTAL_CHECK (TOTAL) recorded",
					"check DEPS.ORDERS.ORDERS_RANGE_CHECK (DISCOUNT, TOTAL) recorded",
					"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded",
					"index DEPS.ORDERS.ORDERS_TAXED_IDX (TAXED, TOTAL) recorded stops",
					"generated column DEPS.ORDERS.TAXED (TOTAL) recorded stops",
					"trigger DEPS.ORDERS.ORDERS_TOUCH (TOTAL) named unknown",
					"trigger DEPS.ORDER_LINES.LINES_TOTAL (TOTAL) named unknown",
					"view DEPS.ORDER_TOTALS (TOTAL) named",
					"view DEPS.ALL_ORDERS (TOTAL) named",
					"function DEPS.REPORT_TOTAL (TOTAL) named unknown",
					"type DEPS.BASKET (TOTAL) named unknown",
				},
				Unblock: [][]string{{"DROP INDEX deps.orders_taxed_idx"}, {"ALTER TABLE deps.orders DROP COLUMN taxed"}},
				Use:     use("DEPS.ORDER_TOTALS", "DEPS.ORDERS_TOTAL_IDX"),
			},
			{
				// A text for a number stops at the checks too.
				Of: depObject(depTable, "ORDERS"), Column: "TOTAL", DataType: "VARCHAR2(20)",
				Want: []string{
					"check DEPS.ORDERS.ORDERS_TOTAL_CHECK (TOTAL) recorded stops",
					"check DEPS.ORDERS.ORDERS_RANGE_CHECK (DISCOUNT, TOTAL) recorded stops",
					"index DEPS.ORDERS.ORDERS_TOTAL_IDX (CUSTOMER_ID, TOTAL) recorded",
					"index DEPS.ORDERS.ORDERS_TAXED_IDX (TAXED, TOTAL) recorded stops",
					"generated column DEPS.ORDERS.TAXED (TOTAL) recorded stops",
					"trigger DEPS.ORDERS.ORDERS_TOUCH (TOTAL) named unknown",
					"trigger DEPS.ORDER_LINES.LINES_TOTAL (TOTAL) named unknown",
					"view DEPS.ORDER_TOTALS (TOTAL) named unknown",
					"view DEPS.ALL_ORDERS (TOTAL) named unknown",
					"function DEPS.REPORT_TOTAL (TOTAL) named unknown",
					"type DEPS.BASKET (TOTAL) named unknown",
				},
				Unblock: [][]string{
					{"DROP INDEX deps.orders_taxed_idx"}, {"ALTER TABLE deps.orders DROP COLUMN taxed"},
					{"ALTER TABLE deps.orders DROP CONSTRAINT orders_total_check"}, {"ALTER TABLE deps.orders DROP CONSTRAINT orders_range_check"},
				},
			},
			{
				Of: orders, Column: "CODE", DataType: "NUMBER(10)",
				Want: []string{
					"key DEPS.ORDERS.ORDERS_CODE_KEY (CODE) recorded",
					"foreign key DEPS2.INVOICES.INVOICES_ORDER_FK (CODE) recorded stops",
					"index DEPS.ORDERS.ORDERS_LOWER_IDX (CODE, PARENT_ID) recorded stops",
					"view DEPS.ALL_ORDERS (CODE) named unknown",
					"view DEPS.ORDER_NAMES (CODE) named unknown",
					"package DEPS.BILLING (CODE) named unknown",
				},
				Unblock: [][]string{{"DROP INDEX deps.orders_lower_idx"}, {"ALTER TABLE deps2.invoices DROP CONSTRAINT invoices_order_fk"}},
			},
			{
				Of: orders, Column: "NOTE", DataType: "NUMBER(5)",
				Want: []string{"check DEPS.ORDERS.ORDERS_NOTE_NN (NOTE) recorded", "view DEPS.ALL_ORDERS (NOTE) named unknown"},
				Use:  use("DEPS.ORDERS_NOTE_NN"),
			},
		},
	})
}

func usersNow(t *testing.T, db engine.DB, q engine.DependencyQuery) *dbselectv1.DependencyLevel {
	t.Helper()
	q.Direction = usedBy
	level, err := engine.ListDependencies(t.Context(), db, q)
	if err != nil {
		t.Fatal(err)
	}
	return level
}

func TestDependenciesUnseen(t *testing.T) {
	eachServer(t, testDependenciesUnseen)
}

// testDependenciesUnseen is what the record leaves out: a table made again, whose users Oracle no longer records, a
// source that cannot be read, and what a login has no rights to.
func testDependenciesUnseen(t *testing.T, s server) {
	const owner, reader = "DEPS_UNSEEN", "DEPS_READER"
	system := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	drop := []string{"DROP USER " + reader + " CASCADE", "DROP USER " + owner + " CASCADE"}
	enginetest.Try(t, system, drop...)
	t.Cleanup(func() { enginetest.Try(t, system, drop...) })
	enginetest.Exec(t, system,
		"CREATE USER "+owner+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
		"GRANT CREATE TABLE, CREATE MATERIALIZED VIEW, UNLIMITED TABLESPACE TO "+owner,
		"CREATE USER "+reader+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
		"GRANT CREATE SESSION TO "+reader,
		"CREATE TABLE deps_unseen.jobs (id NUMBER, state NUMBER)",
		"CREATE VIEW deps_unseen.open_jobs AS SELECT id FROM deps_unseen.jobs WHERE state = 0",
		"CREATE VIEW deps_unseen.long_jobs AS SELECT '"+strings.Repeat("x", 3000)+"' AS a, '"+strings.Repeat("y", 3000)+"' AS b, state FROM deps_unseen.jobs",
		"CREATE MATERIALIZED VIEW deps_unseen.job_copy AS SELECT * FROM deps_unseen.jobs",
		"CREATE SYNONYM deps_unseen.work FOR deps_unseen.jobs",
		"CREATE FUNCTION deps_unseen.job_count RETURN NUMBER IS n NUMBER; BEGIN SELECT COUNT(state) INTO n FROM jobs; RETURN n; END;",
		"CREATE PACKAGE deps_unseen.queue AS PROCEDURE drain; END;",
		"CREATE PACKAGE BODY deps_unseen.queue AS PROCEDURE drain IS BEGIN DELETE FROM jobs WHERE state = 1; END; END;",
		"BEGIN DBMS_DDL.CREATE_WRAPPED('CREATE PROCEDURE deps_unseen.hidden IS BEGIN DELETE FROM jobs WHERE state = 2; END;'); END;",
		"GRANT SELECT ON deps_unseen.jobs TO "+reader,
		"GRANT SELECT ON deps_unseen.open_jobs TO "+reader,
		"GRANT EXECUTE ON deps_unseen.job_count TO "+reader,
		"GRANT EXECUTE ON deps_unseen.queue TO "+reader,
	)
	jobs := engine.DependencyQuery{Object: enginetest.Object(depTable, owner, "JOBS")}
	state := engine.DependencyQuery{Object: jobs.Object, Column: "STATE"}
	mine := func(level *dbselectv1.DependencyLevel, words string) bool {
		return slices.ContainsFunc(level.GetUnread(), func(u string) bool { return strings.Contains(u, words) })
	}
	all := []string{
		"view DEPS_UNSEEN.OPEN_JOBS %s", "view DEPS_UNSEEN.LONG_JOBS %s", "materialized view DEPS_UNSEEN.JOB_COPY %s",
		"function DEPS_UNSEEN.JOB_COUNT %s", "package DEPS_UNSEEN.QUEUE %s",
	}
	with := func(rest string, more ...string) []string {
		out := slices.Clone(more)
		for _, line := range all {
			out = append(out, fmt.Sprintf(line, rest))
		}
		return out
	}

	level := usersNow(t, system, jobs)
	enginetest.SameLines(t, "the record", enginetest.DependencyLines(level), with("recorded", "synonym DEPS_UNSEEN.WORK recorded", "procedure DEPS_UNSEEN.HIDDEN recorded"))
	level = usersNow(t, system, state)
	enginetest.SameLines(t, "a column", enginetest.DependencyLines(level), with("(STATE) named"))
	if !mine(level, "1 routine,") {
		t.Errorf("a wrapped procedure is not said to be unread: %q", level.GetUnread())
	}

	plain := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), reader, enginetest.LoginPassword))
	level = usersNow(t, plain, jobs)
	enginetest.SameLines(t, "a login of few rights", enginetest.DependencyLines(level), []string{
		"view DEPS_UNSEEN.OPEN_JOBS recorded", "function DEPS_UNSEEN.JOB_COUNT recorded",
		// Oracle shows a synonym to whoever may read what it stands for.
		"synonym DEPS_UNSEEN.WORK recorded",
	})
	if !mine(level, "package") || !strings.Contains(level.GetNotSeen(), "SELECT_CATALOG_ROLE") {
		t.Errorf("a login of few rights is told %q and %q", level.GetUnread(), level.GetNotSeen())
	}
	if _, err := engine.ListDependencies(t.Context(), plain, engine.DependencyQuery{Object: enginetest.Object(depTable, owner, "NONE"), Direction: usedBy}); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Errorf("a table that is not there: %v", err)
	}
	if _, err := engine.ListDependencies(t.Context(), system, engine.DependencyQuery{Object: engine.RoutineObject(owner, "NONE", "NONE", dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION), Direction: usedBy}); !errors.Is(err, engine.ErrRoutineNotFound) {
		t.Errorf("a function that is not there: %v", err)
	}
	if _, err := engine.ListDependencies(t.Context(), system, engine.DependencyQuery{Object: engine.PartObject(dbselectv1.DependencyKind_DEPENDENCY_KIND_CHECK, owner, "JOBS", "C"), Direction: usedBy}); !errors.Is(err, engine.ErrUnsupported) {
		t.Errorf("what uses a check: %v", err)
	}

	enginetest.Exec(t, system, "DROP TABLE deps_unseen.jobs", "CREATE TABLE deps_unseen.jobs (id NUMBER, state NUMBER)")
	level = usersNow(t, system, jobs)
	enginetest.SameLines(t, "a table made again", enginetest.DependencyLines(level), with("named", "synonym DEPS_UNSEEN.WORK recorded"))
	if !mine(level, "routine") {
		t.Errorf("a wrapped procedure of a table made again is not said to be unread: %q", level.GetUnread())
	}
	enginetest.SameLines(t, "a column made again", enginetest.DependencyLines(usersNow(t, system, state)), with("(STATE) named"))
	uses, err := engine.ListDependencies(t.Context(), system, engine.DependencyQuery{
		Object: enginetest.Object(depPackage, owner, "QUEUE"), Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES,
	})
	if err != nil {
		t.Fatal(err)
	}
	enginetest.SameLines(t, "what a package left invalid uses", enginetest.DependencyLines(uses), []string{"table DEPS_UNSEEN.JOBS named"})
}

func TestDependenciesMany(t *testing.T) {
	t.Parallel()
	eachServer(t, testDependenciesMany)
}

func testDependenciesMany(t *testing.T, s server) {
	enginetest.Many(t)
	system := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	enginetest.Try(t, system, "DROP USER deps_many CASCADE")
	t.Cleanup(func() { enginetest.Try(t, system, "DROP USER deps_many CASCADE") })
	enginetest.Exec(t, system,
		"CREATE USER deps_many IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
		"GRANT CREATE SESSION, CREATE TABLE, UNLIMITED TABLESPACE TO deps_many",
		"CREATE TABLE deps_many.hot (id NUMBER PRIMARY KEY, amount NUMBER, note VARCHAR2(20))",
		`BEGIN
  FOR i IN 1 .. 3000 LOOP
    EXECUTE IMMEDIATE 'CREATE TABLE deps_many.t' || i || ' (id NUMBER, amount NUMBER, hot_id NUMBER' ||
      CASE WHEN MOD(i, 300) = 0 THEN ' CONSTRAINT t' || i || '_hot REFERENCES deps_many.hot (id)' END || ')';
  END LOOP;
  FOR i IN 1 .. 1000 LOOP
    EXECUTE IMMEDIATE 'CREATE VIEW deps_many.v' || i || ' AS SELECT id, amount FROM deps_many.' || CASE WHEN MOD(i, 50) = 0 THEN 'hot' ELSE 't' || i END;
    EXECUTE IMMEDIATE 'CREATE PROCEDURE deps_many.p' || i || ' IS n NUMBER; BEGIN SELECT SUM(amount) INTO n FROM ' ||
      CASE WHEN MOD(i, 50) = 0 THEN 'hot' ELSE 't' || i END || '; END;';
  END LOOP;
END;`,
	)
	hot := enginetest.Object(depTable, "DEPS_MANY", "HOT")
	p50 := engine.RoutineObject("DEPS_MANY", "P50", "P50", dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE)
	queries := []engine.DependencyQuery{
		{Object: hot, Direction: usedBy},
		{Object: hot, Column: "AMOUNT", Direction: usedBy},
		{Object: p50, Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES},
	}
	enginetest.DependencyTime(t, system, 3*time.Second, queries...)
	owner := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "deps_many", enginetest.LoginPassword))
	enginetest.DependencyTime(t, owner, 3*time.Second, queries...)
	if n := len(usersNow(t, owner, queries[1]).GetDependencies()); n != 40 {
		t.Errorf("%d objects use the column, and 40 were made to", n)
	}
}

func TestBaseType(t *testing.T) {
	for dataType, want := range map[string]string{
		"varchar2(20 CHAR)":                 "VARCHAR2",
		"character  varying(20)":            "VARCHAR2",
		"NUMBER(10, 2)":                     "NUMBER",
		"double precision":                  "NUMBER",
		"TIMESTAMP(6) WITH TIME ZONE":       "TIMESTAMP WITH TIME ZONE",
		"INTERVAL DAY(2) TO SECOND(6)":      "INTERVAL DAY TO SECOND",
		"national character varying (10)":   "NVARCHAR2",
		"TIMESTAMP(3) WITH LOCAL TIME ZONE": "TIMESTAMP WITH LOCAL TIME ZONE",
	} {
		if got := baseType(dataType); got != want {
			t.Errorf("%s is %s, not %s", dataType, got, want)
		}
	}
}

func TestStar(t *testing.T) {
	for query, want := range map[string]bool{
		"SELECT * FROM t":                    true,
		"select distinct * from t":           true,
		"SELECT a.*, 1 AS n FROM t a":        true,
		"SELECT 1, a.* FROM t a":             true,
		"SELECT COUNT(*) FROM t":             false,
		"SELECT a * b FROM t":                false,
		"SELECT ' * ' /* SELECT * FROM */ x": false,
	} {
		if got := star(query); got != want {
			t.Errorf("%s: %t", query, got)
		}
	}
}
