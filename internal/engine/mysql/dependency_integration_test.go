package mysql

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var dependencySetup = []string{
	"CREATE DATABASE deps DEFAULT CHARACTER SET utf8mb4",
	"CREATE DATABASE deps2 DEFAULT CHARACTER SET utf8mb4",
	"CREATE TABLE deps.customers (id INT PRIMARY KEY, code VARCHAR(20), name VARCHAR(40), UNIQUE KEY code_key (code))",
	`CREATE TABLE deps.orders (
		id INT AUTO_INCREMENT PRIMARY KEY, customer_id INT NOT NULL, parent_id INT, amount INT, tax INT, status VARCHAR(20),
		total INT AS (amount + tax) STORED,
		KEY by_status (status), KEY by_amount_status (amount, status),
		CONSTRAINT orders_customer FOREIGN KEY (customer_id) REFERENCES deps.customers (id),
		CONSTRAINT orders_parent FOREIGN KEY (parent_id) REFERENCES deps.orders (id),
		CONSTRAINT amount_positive CHECK (amount > 0), CONSTRAINT tax_below CHECK (tax < amount))`,
	"CREATE TABLE deps.order_lines (id INT PRIMARY KEY, order_id INT, item INT, KEY by_order (order_id), KEY by_order_item (order_id, item), CONSTRAINT lines_order FOREIGN KEY (order_id) REFERENCES deps.orders (id))",
	"CREATE TABLE deps.contacts (id INT PRIMARY KEY, customer_code VARCHAR(20), KEY by_code (customer_code), CONSTRAINT contacts_customer FOREIGN KEY (customer_code) REFERENCES deps.customers (code))",
	"CREATE TABLE deps.orders_archive (id INT, amount INT)",
	"CREATE TABLE deps.audit (id INT AUTO_INCREMENT PRIMARY KEY, order_id INT, what VARCHAR(20))",
	"CREATE TABLE deps.seats (row_no INT, seat INT, step INT DEFAULT 1, next_step INT DEFAULT (step + 1), UNIQUE KEY seat_key (row_no, seat))",
	"CREATE TABLE deps.parts (made DATE, n INT) PARTITION BY RANGE (YEAR(made)) (PARTITION p0 VALUES LESS THAN (2020), PARTITION p1 VALUES LESS THAN MAXVALUE)",
	"CREATE TABLE deps.`Mixed Case` (`Id` INT PRIMARY KEY, `select` INT)",
	"CREATE TABLE deps.cycle_a (id INT PRIMARY KEY, b INT)",
	"CREATE TABLE deps.cycle_b (id INT PRIMARY KEY, a INT, CONSTRAINT b_to_a FOREIGN KEY (a) REFERENCES deps.cycle_a (id))",
	"ALTER TABLE deps.cycle_a ADD CONSTRAINT a_to_b FOREIGN KEY (b) REFERENCES deps.cycle_b (id)",
	"CREATE TABLE deps2.payments (id INT PRIMARY KEY, order_id INT, amount INT, CONSTRAINT payments_order FOREIGN KEY (order_id) REFERENCES deps.orders (id))",

	"CREATE FUNCTION deps.vat(a INT) RETURNS INT DETERMINISTIC RETURN a DIV 10",
	"CREATE FUNCTION deps.total_of(c INT) RETURNS INT READS SQL DATA BEGIN DECLARE s INT; SELECT SUM(amount) INTO s FROM orders WHERE customer_id = c; RETURN s; END",
	"CREATE PROCEDURE deps.log_it(n INT) INSERT INTO audit (order_id, what) VALUES (n, 'orders')",
	"CREATE PROCEDURE deps.close_order(o INT) BEGIN UPDATE `orders` SET Status = 'closed' WHERE id = o; CALL log_it(o); END",
	"CREATE PROCEDURE deps.quiet() BEGIN /* DELETE FROM orders */ SELECT 'orders', \"deps.orders\"; # orders\n END",
	"CREATE PROCEDURE deps.countdown(n INT) BEGIN IF n > 0 THEN CALL countdown(n - 1); END IF; END",
	"CREATE PROCEDURE deps.odd() SELECT `Id` FROM `Mixed Case`",
	"CREATE PROCEDURE deps2.sweep() DELETE FROM deps.orders WHERE id < 0",
	"CREATE PROCEDURE deps2.other() SELECT id FROM payments",

	"CREATE VIEW deps.order_totals AS SELECT o.id, o.amount AS gross FROM deps.orders o",
	"CREATE VIEW deps.big_orders AS SELECT id FROM deps.order_totals WHERE gross > 100",
	"CREATE VIEW deps.all_orders AS SELECT * FROM deps.orders",
	"CREATE VIEW deps.taxed AS SELECT id, deps.vat(amount) AS v FROM deps.orders",
	"CREATE VIEW deps.counted AS SELECT o.id, (SELECT COUNT(*) FROM deps.orders o WHERE o.customer_id = c.id) AS n FROM deps.customers c JOIN deps.order_lines o ON o.id = c.id",
	"CREATE VIEW deps.archived AS SELECT id, amount, 'orders' AS was FROM deps.orders_archive",
	"CREATE VIEW deps.mixed AS SELECT `select` FROM deps.`Mixed Case`",
	"CREATE VIEW deps2.elsewhere AS SELECT status FROM deps.orders",

	"CREATE TRIGGER deps.orders_log AFTER INSERT ON deps.orders FOR EACH ROW INSERT INTO audit (order_id, what) VALUES (NEW.id, NEW.status)",
	"CREATE TRIGGER deps.lines_touch BEFORE INSERT ON deps.order_lines FOR EACH ROW UPDATE orders SET amount = amount + 1 WHERE id = NEW.order_id",
	"CREATE EVENT deps.nightly ON SCHEDULE EVERY 1 DAY DISABLE DO DELETE FROM orders WHERE status = 'old'",

	"INSERT INTO deps.customers VALUES (1, 'one', 'One')",
	"INSERT INTO deps.orders (id, customer_id, amount, tax, status) VALUES (1, 1, 100, 10, 'new')",
}

var dependencyDrop = []string{"DROP DATABASE IF EXISTS deps2", "DROP DATABASE IF EXISTS deps"}

func part(kind dbselectv1.DependencyKind, table, name string) *dbselectv1.DependencyObject {
	return engine.PartObject(kind, "deps", table, name)
}

func TestDependencies(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			raw := asRoot(t, server.env)
			t.Parallel()
			testDependencies(t, enginetest.OpenURL(t, Driver{}, raw), server.want == dbselectv1.Engine_ENGINE_MARIADB)
		})
	}
}

func testDependencies(t *testing.T, db engine.DB, mariaDB bool) {
	setup := dependencySetup
	// MariaDB records no view, and MySQL alone indexes an expression.
	view := func(line string) string { return "view " + line + " recorded" }
	either := func(mysql, _ []string) []string { return mysql }
	if mariaDB {
		setup = append(slices.Clone(setup),
			"CREATE SEQUENCE deps.ticket_no",
			"CREATE TABLE deps.tickets (id INT PRIMARY KEY DEFAULT (NEXT VALUE FOR deps.ticket_no))",
			"CREATE VIEW deps.next_ticket AS SELECT NEXT VALUE FOR deps.ticket_no AS n",
			"CREATE PROCEDURE deps.take() SELECT NEXTVAL(ticket_no)",
		)
		view = func(line string) string { return "view " + line + " named" }
		either = func(_, mariadb []string) []string { return mariadb }
	} else {
		setup = append(slices.Clone(setup), "CREATE INDEX by_half ON deps.orders ((amount * 2))")
	}
	table := func(name string) *dbselectv1.DependencyObject { return enginetest.Object(kindTable, "deps", name) }
	of := func(kind dbselectv1.DependencyKind, name string) *dbselectv1.DependencyObject {
		return enginetest.Object(kind, "deps", name)
	}
	with := func(lines []string, more ...string) []string { return append(slices.Clone(lines), more...) }
	const allColumns = "(amount, customer_id, id, parent_id, status, tax, total)"

	lists := []enginetest.DependencyList{
		{Of: table("orders"), Want: with([]string{
			"key deps.orders.PRIMARY (id) recorded",
			"foreign key deps.orders.orders_customer (customer_id) recorded",
			"foreign key deps.orders.orders_parent (id, parent_id) recorded",
			"check deps.orders.amount_positive (amount) recorded",
			"check deps.orders.tax_below (amount, tax) recorded",
			"index deps.orders.by_status (status) recorded",
			"index deps.orders.by_amount_status (amount, status) recorded",
			"index deps.orders.orders_customer (customer_id) recorded",
			"index deps.orders.orders_parent (parent_id) recorded",
			"generated column deps.orders.total (amount, tax) recorded",
			"trigger deps.orders.orders_log (id, status) recorded",
			"foreign key deps.order_lines.lines_order (id) recorded",
			"foreign key deps2.payments.payments_order (id) recorded",
			"trigger deps.order_lines.lines_touch (amount, id) named",
			view("deps.order_totals (amount, id)"),
			view("deps.all_orders " + allColumns),
			view("deps.taxed (amount, id)"),
			view("deps.counted (customer_id)"),
			view("deps2.elsewhere (status)"),
			"function deps.FUNCTION total_of (amount, customer_id) named",
			"procedure deps.PROCEDURE close_order (id, status) named",
			"procedure deps2.PROCEDURE sweep (id) named",
			"event deps.nightly (status) named",
		}, either([]string{"index deps.orders.by_half (amount) recorded"}, nil)...)},
		{Of: table("orders"), Column: "amount", Want: with([]string{
			"check deps.orders.amount_positive (amount) recorded",
			"check deps.orders.tax_below (amount, tax) recorded",
			"index deps.orders.by_amount_status (amount, status) recorded",
			"generated column deps.orders.total (amount, tax) recorded",
			"trigger deps.order_lines.lines_touch (amount) named",
			"view deps.order_totals (amount) named",
			"view deps.all_orders (amount) named",
			"view deps.taxed (amount) named",
			"function deps.FUNCTION total_of (amount) named",
		}, either([]string{"index deps.orders.by_half (amount) recorded"}, nil)...)},
		{Of: table("orders"), Column: "id", Want: []string{
			"key deps.orders.PRIMARY (id) recorded",
			"foreign key deps.orders.orders_parent (id) recorded",
			"foreign key deps.order_lines.lines_order (id) recorded",
			"foreign key deps2.payments.payments_order (id) recorded",
			"trigger deps.orders.orders_log (id) named",
			"trigger deps.order_lines.lines_touch (id) named",
			"view deps.order_totals (id) named",
			"view deps.all_orders (id) named",
			"view deps.taxed (id) named",
			"procedure deps.PROCEDURE close_order (id) named",
			"procedure deps2.PROCEDURE sweep (id) named",
		}},
		{Of: table("customers"), Want: []string{
			"key deps.customers.PRIMARY (id) recorded",
			"key deps.customers.code_key (code) recorded",
			"foreign key deps.orders.orders_customer (id) recorded",
			"foreign key deps.contacts.contacts_customer (code) recorded",
			view("deps.counted (id)"),
		}},
		{Of: table("customers"), Column: "name"},
		{Of: table("orders_archive"), Want: []string{view("deps.archived (amount, id)")}},
		{Of: table("Mixed Case"), Want: []string{
			"key deps.Mixed Case.PRIMARY (Id) recorded",
			view("deps.mixed (select)"),
			"procedure deps.PROCEDURE odd (Id) named",
		}},
		{Of: table("audit"), Want: []string{
			"key deps.audit.PRIMARY (id) recorded",
			"trigger deps.orders.orders_log (order_id, what) named",
			"procedure deps.PROCEDURE log_it (order_id, what) named",
		}},
		{Of: table("cycle_a"), Want: []string{
			"key deps.cycle_a.PRIMARY (id) recorded",
			"index deps.cycle_a.a_to_b (b) recorded",
			"foreign key deps.cycle_a.a_to_b (b) recorded",
			"foreign key deps.cycle_b.b_to_a (id) recorded",
		}},
		{Of: table("seats"), Column: "step", Want: []string{"default deps.seats.next_step (step) recorded"}},
		{Of: table("parts"), Column: "made", Want: []string{"partitioning deps.parts.RANGE (year(`made`)) (made) recorded"}},
		{Of: of(kindView, "order_totals"), Want: []string{view("deps.big_orders (gross, id)")}},
		{Of: of(kindView, "order_totals"), Column: "gross", Want: []string{"view deps.big_orders (gross) named"}},
		{Of: of(kindView, "big_orders")},
		{Of: routineObject("FUNCTION", "deps", "vat"), Want: []string{view("deps.taxed")}},
		{Of: routineObject("PROCEDURE", "deps", "log_it"), Want: []string{"procedure deps.PROCEDURE close_order named"}},
		{Of: routineObject("PROCEDURE", "deps", "countdown")},
		{Of: part(kindKey, "customers", "code_key"), Want: []string{"foreign key deps.contacts.contacts_customer (code) recorded"}},
		{Of: part(kindIndex, "contacts", "by_code"), Want: []string{"foreign key deps.contacts.contacts_customer (customer_code) recorded"}},
		{Of: part(kindIndex, "orders", "by_status")},

		{Of: table("orders"), Uses: true, Want: []string{"table deps.customers (id) recorded"}},
		{Of: table("order_lines"), Uses: true, Want: []string{"table deps.orders (id) recorded"}},
		{Of: table("cycle_a"), Uses: true, Want: []string{"table deps.cycle_b (id) recorded"}},
		{Of: table("audit"), Uses: true},
		{Of: of(kindView, "counted"), Uses: true, Want: []string{
			"table deps.customers (id)" + strings.TrimPrefix(view(""), "view "),
			"table deps.orders (customer_id)" + strings.TrimPrefix(view(""), "view "),
			"table deps.order_lines (id)" + strings.TrimPrefix(view(""), "view "),
		}},
		{Of: of(kindView, "taxed"), Uses: true, Want: []string{
			"table deps.orders (amount, id)" + strings.TrimPrefix(view(""), "view "),
			"function deps.FUNCTION vat" + strings.TrimPrefix(view(""), "view "),
		}},
		{Of: of(kindView, "big_orders"), Uses: true, Want: []string{view("deps.order_totals (gross, id)")}},
		{Of: routineObject("PROCEDURE", "deps", "close_order"), Uses: true, Want: []string{
			"table deps.orders (id, status) named",
			"procedure deps.PROCEDURE log_it named",
		}},
		{Of: routineObject("PROCEDURE", "deps", "countdown"), Uses: true},
		{Of: routineObject("PROCEDURE", "deps", "quiet"), Uses: true},
		{Of: routineObject("PROCEDURE", "deps", "odd"), Uses: true, Want: []string{"table deps.Mixed Case (Id) named"}},
		{Of: routineObject("PROCEDURE", "deps2", "sweep"), Uses: true, Want: []string{"table deps.orders (id) named"}},
		{Of: part(kindTrigger, "orders", "orders_log"), Uses: true, Want: []string{"table deps.audit (order_id, what) named"}},
		{Of: of(kindEvent, "nightly"), Uses: true, Want: []string{"table deps.orders (status) named"}},
	}
	if mariaDB {
		lists = append(lists,
			enginetest.DependencyList{Of: of(kindSequence, "ticket_no"), Want: []string{
				"default deps.tickets.id recorded", "view deps.next_ticket named", "procedure deps.PROCEDURE take named",
			}},
			enginetest.DependencyList{Of: table("tickets"), Uses: true, Want: []string{"sequence deps.ticket_no recorded"}},
			enginetest.DependencyList{Of: of(kindView, "next_ticket"), Uses: true, Want: []string{"sequence deps.ticket_no named"}},
			enginetest.DependencyList{Of: routineObject("PROCEDURE", "deps", "take"), Uses: true, Want: []string{"sequence deps.ticket_no named"}},
		)
	}

	use := map[string]string{
		"deps.order_totals": "SELECT * FROM deps.order_totals",
		"deps.big_orders":   "SELECT * FROM deps.big_orders",
		"deps.all_orders":   "SELECT * FROM deps.all_orders",
		"deps.taxed":        "SELECT * FROM deps.taxed",
		"deps.counted":      "SELECT * FROM deps.counted",
		"deps2.elsewhere":   "SELECT * FROM deps2.elsewhere",
		"deps.total_of":     "SELECT deps.total_of(1)",
		"deps.close_order":  "CALL deps.close_order(1)",
		"deps2.sweep":       "CALL deps2.sweep()",
		"deps.lines_touch":  "INSERT INTO deps.order_lines (id, order_id) VALUES (7, 1)",
		"deps.orders_log":   "INSERT INTO deps.orders (customer_id, tax) VALUES (1, 1)",
		// An event runs by its clock alone, so its own statement stands for it.
		"deps.nightly": "DELETE FROM deps.orders WHERE status = 'old'",
	}
	drop := func(statements ...string) [][]string {
		out := make([][]string, len(statements))
		for i, s := range statements {
			out[i] = []string{s}
		}
		return out
	}
	changes := []enginetest.DependencyChange{
		{Of: table("orders"), Use: use, Want: with([]string{
			"key deps.orders.PRIMARY (id) recorded goes",
			"foreign key deps.orders.orders_customer (customer_id) recorded goes",
			"foreign key deps.orders.orders_parent (id, parent_id) recorded goes",
			"check deps.orders.amount_positive (amount) recorded goes",
			"check deps.orders.tax_below (amount, tax) recorded goes",
			"index deps.orders.by_status (status) recorded goes",
			"index deps.orders.by_amount_status (amount, status) recorded goes",
			"index deps.orders.orders_customer (customer_id) recorded goes",
			"index deps.orders.orders_parent (parent_id) recorded goes",
			"generated column deps.orders.total (amount, tax) recorded goes",
			"trigger deps.orders.orders_log (id, status) recorded goes",
			"foreign key deps.order_lines.lines_order (id) recorded stops",
			"foreign key deps2.payments.payments_order (id) recorded stops",
			"trigger deps.order_lines.lines_touch (amount, id) named breaks",
			view("deps.order_totals (amount, id)") + " breaks",
			view("deps.all_orders "+allColumns) + " breaks",
			view("deps.taxed (amount, id)") + " breaks",
			view("deps.counted (customer_id)") + " breaks",
			view("deps2.elsewhere (status)") + " breaks",
			"function deps.FUNCTION total_of (amount, customer_id) named breaks",
			"procedure deps.PROCEDURE close_order (id, status) named breaks",
			"procedure deps2.PROCEDURE sweep (id) named breaks",
			"event deps.nightly (status) named breaks",
		}, either([]string{"index deps.orders.by_half (amount) recorded goes"}, nil)...),
			Unblock: drop("ALTER TABLE deps.order_lines DROP FOREIGN KEY lines_order", "ALTER TABLE deps2.payments DROP FOREIGN KEY payments_order")},
		{Of: table("orders"), Column: "amount", Use: use, Want: with([]string{
			"check deps.orders.amount_positive (amount) recorded goes",
			"check deps.orders.tax_below (amount, tax) recorded stops",
			"index deps.orders.by_amount_status (amount, status) recorded",
			"generated column deps.orders.total (amount, tax) recorded stops",
			"trigger deps.order_lines.lines_touch (amount) named breaks",
			"view deps.order_totals (amount) named breaks",
			"view deps.all_orders (amount) named breaks",
			"view deps.taxed (amount) named breaks",
			"function deps.FUNCTION total_of (amount) named breaks",
		}, either([]string{"index deps.orders.by_half (amount) recorded stops"}, nil)...),
			Unblock: append(drop("ALTER TABLE deps.orders DROP CONSTRAINT tax_below", "ALTER TABLE deps.orders DROP COLUMN total"), drop(either([]string{"DROP INDEX by_half ON deps.orders"}, nil)...)...)},
		{Of: table("orders"), Column: "customer_id", Use: use, Want: []string{
			"foreign key deps.orders.orders_customer (customer_id) recorded stops",
			"index deps.orders.orders_customer (customer_id) recorded goes",
			"view deps.all_orders (customer_id) named breaks",
			"view deps.counted (customer_id) named breaks",
			"function deps.FUNCTION total_of (customer_id) named breaks",
		}, Unblock: drop("ALTER TABLE deps.orders DROP FOREIGN KEY orders_customer")},
		{Of: table("orders"), Column: "id", Use: use, Want: []string{
			"key deps.orders.PRIMARY (id) recorded goes",
			"foreign key deps.orders.orders_parent (id) recorded stops",
			"foreign key deps.order_lines.lines_order (id) recorded stops",
			"foreign key deps2.payments.payments_order (id) recorded stops",
			"trigger deps.orders.orders_log (id) named breaks",
			"trigger deps.order_lines.lines_touch (id) named breaks",
			"view deps.order_totals (id) named breaks",
			"view deps.all_orders (id) named breaks",
			"view deps.taxed (id) named breaks",
			"procedure deps.PROCEDURE close_order (id) named breaks",
			"procedure deps2.PROCEDURE sweep (id) named breaks",
		}, Unblock: drop("ALTER TABLE deps.orders DROP FOREIGN KEY orders_parent", "ALTER TABLE deps.order_lines DROP FOREIGN KEY lines_order", "ALTER TABLE deps2.payments DROP FOREIGN KEY payments_order")},
		{Of: table("seats"), Column: "row_no", Want: either(
			[]string{"key deps.seats.seat_key (row_no, seat) recorded"},
			[]string{"key deps.seats.seat_key (row_no, seat) recorded stops"},
		), Unblock: drop(either(nil, []string{"ALTER TABLE deps.seats DROP INDEX seat_key"})...)},
		{Of: table("seats"), Column: "step", Want: []string{"default deps.seats.next_step (step) recorded stops"}, Unblock: drop("ALTER TABLE deps.seats ALTER COLUMN next_step DROP DEFAULT")},
		{Of: table("parts"), Column: "made", Want: []string{"partitioning deps.parts.RANGE (year(`made`)) (made) recorded stops"}, Unblock: drop("ALTER TABLE deps.parts REMOVE PARTITIONING")},
		{Of: of(kindView, "order_totals"), Use: map[string]string{"deps.big_orders": use["deps.big_orders"]}, Want: []string{view("deps.big_orders (gross, id)") + " breaks"}},
		{Of: part(kindKey, "customers", "code_key"), Want: []string{"foreign key deps.contacts.contacts_customer (code) recorded stops"}, Unblock: drop("ALTER TABLE deps.contacts DROP FOREIGN KEY contacts_customer")},
		{Of: part(kindIndex, "contacts", "by_code"), Want: []string{"foreign key deps.contacts.contacts_customer (customer_code) recorded stops"}, Unblock: drop("ALTER TABLE deps.contacts DROP FOREIGN KEY contacts_customer")},
		{Of: part(kindIndex, "order_lines", "by_order"), Want: []string{"foreign key deps.order_lines.lines_order (order_id) recorded"}},

		{Of: table("orders"), Column: "amount", DataType: "bigint", Use: use, Want: with([]string{
			"check deps.orders.amount_positive (amount) recorded",
			"check deps.orders.tax_below (amount, tax) recorded",
			"index deps.orders.by_amount_status (amount, status) recorded",
			"generated column deps.orders.total (amount, tax) recorded",
			"trigger deps.order_lines.lines_touch (amount) named unknown",
			"view deps.order_totals (amount) named",
			"view deps.all_orders (amount) named",
			"view deps.taxed (amount) named",
			"function deps.FUNCTION total_of (amount) named unknown",
		}, either([]string{"index deps.orders.by_half (amount) recorded"}, nil)...)},
		{Of: table("orders"), Column: "status", DataType: "text", Use: use, Want: with([]string{
			"trigger deps.orders.orders_log (status) named unknown",
			"view deps.all_orders (status) named",
			"view deps2.elsewhere (status) named",
			"procedure deps.PROCEDURE close_order (status) named unknown",
			"event deps.nightly (status) named unknown",
		}, either(
			[]string{"index deps.orders.by_status (status) recorded stops", "index deps.orders.by_amount_status (amount, status) recorded stops"},
			[]string{"index deps.orders.by_status (status) recorded", "index deps.orders.by_amount_status (amount, status) recorded stops"},
		)...), Unblock: drop(either([]string{"DROP INDEX by_status ON deps.orders", "DROP INDEX by_amount_status ON deps.orders"}, []string{"DROP INDEX by_amount_status ON deps.orders"})...)},
		{Of: table("customers"), Column: "id", DataType: "bigint", Use: map[string]string{"deps.counted": use["deps.counted"]}, Want: []string{
			"key deps.customers.PRIMARY (id) recorded",
			"foreign key deps.orders.orders_customer (id) recorded stops",
			"view deps.counted (id) named",
		}, Unblock: drop("ALTER TABLE deps.orders DROP FOREIGN KEY orders_customer")},
		{Of: table("customers"), Column: "code", DataType: "varchar(30)", Want: either(
			[]string{"key deps.customers.code_key (code) recorded", "foreign key deps.contacts.contacts_customer (code) recorded"},
			[]string{"key deps.customers.code_key (code) recorded", "foreign key deps.contacts.contacts_customer (code) recorded stops"},
		), Unblock: drop(either(nil, []string{"ALTER TABLE deps.contacts DROP FOREIGN KEY contacts_customer"})...)},
		{Of: table("contacts"), Column: "customer_code", DataType: "varchar(200)", Want: []string{
			"index deps.contacts.by_code (customer_code) recorded",
			"foreign key deps.contacts.contacts_customer (customer_code) recorded stops",
		}, Unblock: drop("ALTER TABLE deps.contacts DROP FOREIGN KEY contacts_customer")},
	}
	enginetest.DependencySuite(t, enginetest.Depending{DB: db, Drop: dependencyDrop, Setup: setup, Lists: lists, Changes: changes})
}

// TestDependenciesUnread is a login that may read the tables and call one routine: it is told what it cannot see.
func TestDependenciesUnread(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := asRoot(t, server.env)
			t.Parallel()
			root := enginetest.OpenURL(t, Driver{}, raw)
			drop := []string{"DROP DATABASE IF EXISTS deps_unread", "DROP USER IF EXISTS 'deps_reader'@'%'"}
			enginetest.Try(t, root, drop...)
			t.Cleanup(func() { enginetest.Try(t, root, drop...) })
			enginetest.Exec(t, root,
				"CREATE DATABASE deps_unread",
				"CREATE TABLE deps_unread.t (id INT PRIMARY KEY, a INT)",
				"CREATE VIEW deps_unread.v AS SELECT id, a FROM deps_unread.t",
				"CREATE PROCEDURE deps_unread.p() SELECT a FROM t",
				"CREATE PROCEDURE deps_unread.unseen() SELECT a FROM t",
				"CREATE TRIGGER deps_unread.tr BEFORE INSERT ON deps_unread.t FOR EACH ROW SET NEW.a = 1",
				"CREATE EVENT deps_unread.e ON SCHEDULE EVERY 1 DAY DISABLE DO DELETE FROM t WHERE a = 1",
				"CREATE USER 'deps_reader'@'%' IDENTIFIED BY 'deps_Reader1'",
				"GRANT SELECT ON `deps\\_unread`.* TO 'deps_reader'@'%'",
				"GRANT EXECUTE ON PROCEDURE deps_unread.p TO 'deps_reader'@'%'",
			)
			u, err := url.Parse(enginetest.As(t, os.Getenv(server.env), "deps_reader", "deps_Reader1"))
			if err != nil {
				t.Fatal(err)
			}
			u.Path = "/deps_unread"
			reader := enginetest.OpenURL(t, Driver{}, u.String())
			check := func(what string, db engine.DB, column string, want, unread []string) {
				t.Helper()
				level, err := engine.ListDependencies(t.Context(), db, engine.DependencyQuery{
					Object: enginetest.Object(kindTable, "deps_unread", "t"), Column: column, Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY,
				})
				if err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				enginetest.SameLines(t, what, enginetest.DependencyLines(level), want)
				if !slices.Equal(level.GetUnread(), unread) {
					t.Errorf("%s: unread %q, not %q", what, level.GetUnread(), unread)
				}
			}
			const (
				routine  = "deps_reader can't read the source of 1 routine, so what it uses is not known."
				view     = "deps_reader can't read the source of 1 view, so what it uses is not known."
				triggers = "deps_reader has no TRIGGER right on deps_unread, so its triggers are not listed."
				events   = "deps_reader has no EVENT right on deps_unread, so its events are not listed."
			)
			want, unread := []string{"key deps_unread.t.PRIMARY (id) recorded"}, []string{routine, view, triggers, events}
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				want, unread = nil, append(unread, "deps_reader has only the SELECT right on deps_unread, so the keys and checks of its tables are not listed.")
			}
			check("the table", reader, "", want, unread)
			check("its column", reader, "a", nil, unread)
			hidden, err := engine.ListDependencies(t.Context(), reader, engine.DependencyQuery{
				Object: enginetest.Object(kindView, "deps_unread", "v"), Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY,
			})
			if err != nil || hidden.GetSourceUnreadable() == "" {
				t.Errorf("a view whose text is hidden: %v, %v", hidden, err)
			}
			enginetest.Exec(t, root, "GRANT SHOW VIEW, TRIGGER, EVENT ON `deps\\_unread`.* TO 'deps_reader'@'%'")
			reader = enginetest.OpenURL(t, Driver{}, u.String())
			check("with more rights", reader, "a", []string{
				"view deps_unread.v (a) named", "trigger deps_unread.t.tr (a) named", "event deps_unread.e (a) named",
			}, []string{routine})
		})
	}
}

// TestDependenciesMany times a level in a database of 5,000 objects, on the newest server of each engine.
func TestDependenciesMany(t *testing.T) {
	enginetest.Many(t)
	for _, name := range []string{"MySQL", "MariaDB"} {
		t.Run(name, func(t *testing.T) {
			raw := asRoot(t, servers[name].env)
			t.Parallel()
			db := enginetest.OpenURL(t, Driver{}, raw)
			drop := "DROP DATABASE IF EXISTS deps_many"
			enginetest.Try(t, db, drop)
			t.Cleanup(func() { enginetest.Try(t, db, drop) })
			enginetest.Exec(t, db, "CREATE DATABASE deps_many", "CREATE TABLE deps_many.hot (id INT PRIMARY KEY, amount INT)")
			start := time.Now()
			// MyISAM makes and drops a table ten times as fast, and the catalog lists it the same.
			made(t, db, 3000, func(i int) string {
				if i < 20 {
					return fmt.Sprintf("CREATE TABLE deps_many.t%d (id INT PRIMARY KEY, hot_id INT, FOREIGN KEY (hot_id) REFERENCES deps_many.hot (id))", i)
				}
				return fmt.Sprintf("CREATE TABLE deps_many.t%d (id INT PRIMARY KEY, a INT, b VARCHAR(20), KEY k (a)) ENGINE=MyISAM", i)
			})
			made(t, db, 1000, func(i int) string {
				if i < 15 {
					return fmt.Sprintf("CREATE VIEW deps_many.v%d AS SELECT id, amount FROM deps_many.hot", i)
				}
				return fmt.Sprintf("CREATE VIEW deps_many.v%d AS SELECT x.id, y.b FROM deps_many.t%d x JOIN deps_many.t%d y ON x.id = y.a", i, i+20, i+21)
			})
			made(t, db, 1000, func(i int) string {
				if i < 15 {
					return fmt.Sprintf("CREATE PROCEDURE deps_many.p%d() SELECT SUM(amount) FROM hot", i)
				}
				return fmt.Sprintf("CREATE PROCEDURE deps_many.p%d(n INT) BEGIN UPDATE t%d SET a = n WHERE id = n; CALL p%d(n); END", i, i+20, i-1)
			})
			t.Logf("made in %s", time.Since(start).Round(time.Second))
			hot := enginetest.Object(kindTable, "deps_many", "hot")
			usedBy := dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY
			enginetest.DependencyTime(t, db, 3*time.Second,
				engine.DependencyQuery{Object: hot, Direction: usedBy},
				engine.DependencyQuery{Object: hot, Column: "amount", Direction: usedBy},
				engine.DependencyQuery{Object: routineObject("PROCEDURE", "deps_many", "p500"), Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES},
			)
		})
	}
}

// made runs n statements on many connections at once, since a server writes each one to disk before it answers.
func made(t *testing.T, db engine.DB, n int, statement func(i int) string) {
	t.Helper()
	const workers = 32
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			console, err := db.Console(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			defer console.Close()
			for i := w; i < n; i += workers {
				err := console.Execute(t.Context(), engine.ExecParams{SQL: statement(i), MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
					if e.HasFailed() {
						return fmt.Errorf("%s: %s", statement(i), e.GetFailed().GetError().GetMessage())
					}
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
}
