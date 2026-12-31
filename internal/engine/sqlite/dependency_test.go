package sqlite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	usedBy = dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY
	uses   = dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USES
)

var dependencySetup = []string{
	"BEGIN",
	"CREATE TABLE customers (id INTEGER CONSTRAINT customers_pk PRIMARY KEY, code TEXT CONSTRAINT code_key UNIQUE, name TEXT, badge TEXT)",
	`CREATE TABLE orders (
		id INTEGER PRIMARY KEY, customer_id INT NOT NULL CONSTRAINT orders_customer REFERENCES customers (id),
		parent_id INT CONSTRAINT orders_parent REFERENCES orders (id), amount INT CONSTRAINT amount_positive CHECK (amount > 0),
		tax INT, status TEXT, note TEXT, total INT AS (amount + tax), CONSTRAINT tax_below CHECK (tax < amount))`,
	"CREATE INDEX by_status ON orders (status)",
	"CREATE INDEX by_amount_status ON orders (amount, status)",
	"CREATE INDEX open_orders ON orders (customer_id) WHERE status = 'open'",
	"CREATE INDEX by_half ON orders (amount / 2)",
	"CREATE TABLE order_lines (id INTEGER PRIMARY KEY, order_id INT CONSTRAINT lines_order REFERENCES orders ON DELETE CASCADE, item INT)",
	"CREATE TABLE contacts (id INTEGER PRIMARY KEY, customer_code TEXT CONSTRAINT contacts_customer REFERENCES customers (code))",
	"CREATE UNIQUE INDEX badge_once ON customers (badge)",
	"CREATE TABLE badges (badge TEXT CONSTRAINT badges_customer REFERENCES customers (badge))",
	"CREATE TABLE orders_archive (id INT, amount INT)",
	"CREATE TABLE audit (id INTEGER PRIMARY KEY, order_id INT, what TEXT)",
	`CREATE TABLE "Mixed Case" ("Id" INTEGER PRIMARY KEY, "select" INT)`,
	"CREATE TABLE cycle_a (id INTEGER PRIMARY KEY, b INT CONSTRAINT a_to_b REFERENCES cycle_b (id))",
	"CREATE TABLE cycle_b (id INTEGER PRIMARY KEY, a INT CONSTRAINT b_to_a REFERENCES cycle_a (id))",
	`CREATE TABLE plain (id INTEGER PRIMARY KEY, a INT CONSTRAINT a_own CHECK (a < 100), b INT, c INT, w INT, g INT AS (b * 2),
		CONSTRAINT b_or_c CHECK (b IS NOT NULL OR c IS NOT NULL))`,
	"CREATE INDEX some_c ON plain (id) WHERE c > 0",

	"CREATE VIEW big_orders AS SELECT id, amount FROM orders WHERE amount > 100",
	"CREATE VIEW all_orders AS SELECT * FROM orders",
	"CREATE VIEW over_big AS SELECT id FROM big_orders",
	"CREATE VIEW counted AS SELECT count(*) AS n FROM Orders",
	"CREATE VIEW named_only AS SELECT 'orders' AS what, id /* orders */ FROM audit -- orders",
	"CREATE VIEW shadowed AS WITH orders AS (SELECT 1 AS amount) SELECT amount, (SELECT count(*) FROM orders) AS n FROM orders",
	`CREATE VIEW joined AS SELECT o.status, "c".[name] FROM orders o JOIN customers c ON c.id = o.customer_id`,
	`CREATE VIEW tree AS WITH RECURSIVE t (id) AS (SELECT id FROM orders WHERE parent_id IS NULL
		UNION ALL SELECT o.id FROM orders o JOIN t ON o.parent_id = t.id) SELECT id FROM t`,
	"CREATE VIEW matched AS SELECT l.item FROM order_lines l JOIN audit USING (order_id)",
	"CREATE VIEW over_tree AS WITH t AS MATERIALIZED (SELECT id FROM tree) SELECT id FROM t",
	"CREATE VIEW star AS SELECT * FROM plain",
	"CREATE VIEW reads_w AS SELECT w FROM star",
	"CREATE VIEW reads_a AS SELECT a FROM plain",

	"CREATE TRIGGER orders_log AFTER UPDATE OF status ON orders WHEN NEW.amount > 0 BEGIN INSERT INTO audit (order_id, what) VALUES (NEW.id, 'orders'); END",
	"CREATE TRIGGER audit_close AFTER INSERT ON audit BEGIN UPDATE orders SET status = 'seen' WHERE id = NEW.order_id; END",
	"CREATE TRIGGER big_insert INSTEAD OF INSERT ON big_orders BEGIN INSERT INTO orders (id, customer_id, amount, status) VALUES (NEW.id, 1, NEW.amount, 'new'); END",
	"CREATE TRIGGER archive_in AFTER INSERT ON orders_archive BEGIN INSERT INTO order_lines VALUES (NULL, NULL, NEW.amount); UPDATE plain SET a = 1 WHERE id = NEW.id; END",
	"CREATE TRIGGER archive_out AFTER DELETE ON orders_archive BEGIN DELETE FROM plain WHERE c = OLD.id; END",
	"CREATE TRIGGER plain_log AFTER UPDATE OF a, b ON plain BEGIN INSERT INTO audit (what) VALUES ('plain'); END",
	`CREATE TRIGGER "Odd trigger" AFTER DELETE ON "Mixed Case" BEGIN DELETE FROM "Mixed Case" WHERE "Id" = OLD."select"; END`,

	"INSERT INTO customers VALUES (1, 'c1', 'Ada', 'b1')",
	"INSERT INTO plain (id, a, b, c) VALUES (1, 1, 1, 1)",
}

func emptyFile(t *testing.T) *DB {
	t.Helper()
	file := filepath.Join(t.TempDir(), "deps.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return open(t, file, false)
}

// fileOf is a new file that the statements made, in one transaction: each alone would wait for the disk.
func fileOf(t *testing.T, statements ...string) *DB {
	t.Helper()
	db := emptyFile(t)
	enginetest.ExecCommitted(t, db, append([]string{"BEGIN"}, statements...)...)
	return db
}

func dependencyDrop() []string {
	out := []string{"PRAGMA foreign_keys = OFF", "BEGIN"}
	for _, kind := range []string{"VIEW", "TABLE"} {
		for _, s := range dependencySetup {
			if rest, ok := strings.CutPrefix(s, "CREATE "+kind+" "); ok {
				name := strings.Fields(rest)[0]
				if strings.HasPrefix(rest, `"`) {
					name = rest[:strings.Index(rest[1:], `"`)+2]
				}
				out = append(out, "DROP "+kind+" "+name)
			}
		}
	}
	return append(out, "COMMIT", "PRAGMA foreign_keys = ON")
}

func TestDependencies(t *testing.T) {
	db := emptyFile(t)
	table := func(name string) *dbselectv1.DependencyObject { return enginetest.Object(kindTable, Schema, name) }
	view := func(name string) *dbselectv1.DependencyObject { return enginetest.Object(kindView, Schema, name) }
	trigger := func(on, name string) *dbselectv1.DependencyObject {
		return engine.PartObject(kindTrigger, Schema, on, name)
	}
	use := map[string]string{
		"main.lines_order": "DELETE FROM order_lines",
		"main.all_orders":  "SELECT * FROM all_orders",
		"main.big_orders":  "SELECT * FROM big_orders",
		"main.counted":     "SELECT * FROM counted",
		"main.joined":      "SELECT * FROM joined",
		"main.tree":        "SELECT * FROM tree",
		"main.audit_close": "INSERT INTO audit (what) VALUES ('x')",
		"main.big_insert":  "INSERT INTO big_orders (id, amount) VALUES (7, 101)",
	}
	only := func(names ...string) map[string]string {
		out := map[string]string{}
		for _, n := range names {
			out[n] = use[n]
		}
		return out
	}
	enginetest.DependencySuite(t, enginetest.Depending{
		DB:    db,
		Drop:  dependencyDrop(),
		Setup: dependencySetup,
		Lists: []enginetest.DependencyList{
			{Of: table("orders"), Want: []string{
				"key main.orders.orders_pkey (id) recorded",
				"foreign key main.orders.orders_customer (customer_id) recorded",
				"foreign key main.orders.orders_parent (id, parent_id) recorded",
				"foreign key main.order_lines.lines_order (id) recorded",
				"check main.orders.amount_positive (amount) recorded",
				"check main.orders.tax_below (amount, tax) recorded",
				"index main.orders.by_status (status) recorded",
				"index main.orders.by_amount_status (amount, status) recorded",
				"index main.orders.open_orders (customer_id, status) recorded",
				"index main.orders.by_half (amount) recorded",
				"generated column main.orders.total (amount, tax) recorded",
				"view main.all_orders (amount, customer_id, id, note, parent_id, status, tax, total) recorded",
				"view main.big_orders (amount, id) recorded",
				"view main.counted recorded",
				"view main.joined (customer_id, status) recorded",
				"view main.tree (id, parent_id) recorded",
				"trigger main.orders.orders_log (amount, id, status) recorded",
				"trigger main.audit.audit_close (id, status) recorded",
				"trigger main.big_orders.big_insert (amount, customer_id, id, status) recorded",
			}},
			{Of: table("orders"), Column: "status", Want: []string{
				"index main.orders.by_status (status) recorded",
				"index main.orders.by_amount_status (amount, status) recorded",
				"index main.orders.open_orders (customer_id, status) recorded",
				"view main.all_orders (status) recorded",
				"view main.joined (status) recorded",
				"trigger main.orders.orders_log (status) named",
				"trigger main.audit.audit_close (status) recorded",
				"trigger main.big_orders.big_insert (status) named",
			}},
			{Of: table("orders"), Column: "id", Want: []string{
				"key main.orders.orders_pkey (id) recorded",
				"foreign key main.orders.orders_parent (id) recorded",
				"foreign key main.order_lines.lines_order (id) recorded",
				"view main.all_orders (id) recorded",
				"view main.big_orders (id) recorded",
				"view main.tree (id) recorded",
				"trigger main.orders.orders_log (id) recorded",
				"trigger main.audit.audit_close (id) recorded",
				"trigger main.big_orders.big_insert (id) named",
			}},
			{Of: table("orders"), Column: "tax", Want: []string{
				"check main.orders.tax_below (amount, tax) recorded",
				"generated column main.orders.total (amount, tax) recorded",
				"view main.all_orders (tax) recorded",
			}},
			{Of: table("audit"), Want: []string{
				"key main.audit.audit_pkey (id) recorded",
				"view main.named_only (id) recorded",
				"view main.matched (order_id) named",
				"trigger main.audit.audit_close (order_id) recorded",
				"trigger main.orders.orders_log (order_id, what) recorded",
				"trigger main.plain.plain_log (what) recorded",
			}},
			{Of: table("order_lines"), Column: "item", Want: []string{
				"view main.matched (item) recorded",
				"trigger main.orders_archive.archive_in (item) named",
			}},
			{Of: table("orders_archive"), Want: []string{
				"trigger main.orders_archive.archive_in (amount, id) recorded",
				"trigger main.orders_archive.archive_out (id) recorded",
			}},
			{Of: table("Mixed Case"), Want: []string{
				"key main.Mixed Case.Mixed Case_pkey (Id) recorded",
				"trigger main.Mixed Case.Odd trigger (Id, select) recorded",
			}},
			{Of: table("cycle_a"), Want: []string{
				"key main.cycle_a.cycle_a_pkey (id) recorded",
				"foreign key main.cycle_a.a_to_b (b) recorded",
				"foreign key main.cycle_b.b_to_a (id) recorded",
			}},
			{Of: view("big_orders"), Want: []string{
				"view main.over_big (id) recorded",
				"trigger main.big_orders.big_insert (amount, id) recorded",
			}},
			{Of: view("big_orders"), Column: "amount", Want: []string{"trigger main.big_orders.big_insert (amount) recorded"}},
			{Of: view("star"), Column: "w", Want: []string{"view main.reads_w (w) recorded"}},
			{Of: view("tree"), Want: []string{"view main.over_tree (id) recorded"}},
			{Of: engine.PartObject(kindKey, Schema, "orders", "orders_pkey"), Want: []string{
				"foreign key main.orders.orders_parent (id) recorded",
				"foreign key main.order_lines.lines_order (id) recorded",
			}},
			{Of: engine.PartObject(kindKey, Schema, "customers", "code_key"), Want: []string{"foreign key main.contacts.contacts_customer (code) recorded"}},
			{Of: engine.PartObject(kindIndex, Schema, "customers", "badge_once"), Want: []string{"foreign key main.badges.badges_customer (badge) recorded"}},
			{Of: engine.PartObject(kindIndex, Schema, "orders", "by_status")},

			{Of: table("orders"), Uses: true, Want: []string{"table main.customers (id) recorded"}},
			{Of: table("order_lines"), Uses: true, Want: []string{"table main.orders (id) recorded"}},
			{Of: table("audit"), Uses: true},
			{Of: view("over_big"), Uses: true, Want: []string{"view main.big_orders (id) recorded"}},
			{Of: view("joined"), Uses: true, Want: []string{"table main.customers (id, name) recorded", "table main.orders (customer_id, status) recorded"}},
			{Of: view("counted"), Uses: true, Want: []string{"table main.orders recorded"}},
			{Of: view("tree"), Uses: true, Want: []string{"table main.orders (id, parent_id) recorded"}},
			{Of: view("matched"), Uses: true, Want: []string{"table main.audit (order_id) named", "table main.order_lines (item, order_id) recorded"}},
			{Of: view("over_tree"), Uses: true, Want: []string{"view main.tree (id) recorded"}},
			{Of: view("shadowed"), Uses: true},
			{Of: view("named_only"), Uses: true, Want: []string{"table main.audit (id) recorded"}},
			{Of: trigger("orders", "orders_log"), Uses: true, Want: []string{
				"table main.audit (order_id, what) recorded",
				"table main.orders (amount, id, status) recorded",
			}},
			{Of: trigger("big_orders", "big_insert"), Uses: true, Want: []string{
				"view main.big_orders (amount, id) recorded",
				"table main.orders (amount, customer_id, id, status) recorded",
			}},
			{Of: trigger("orders_archive", "archive_in"), Uses: true, Want: []string{
				"table main.order_lines (id, item, order_id) recorded",
				"table main.orders_archive (amount, id) recorded",
				"table main.plain (a, id) recorded",
			}},
		},
		Changes: []enginetest.DependencyChange{
			{Of: table("orders"), Use: use, Want: []string{
				"key main.orders.orders_pkey (id) recorded goes",
				"foreign key main.orders.orders_customer (customer_id) recorded goes",
				"foreign key main.orders.orders_parent (id, parent_id) recorded goes",
				"foreign key main.order_lines.lines_order (id) recorded breaks",
				"check main.orders.amount_positive (amount) recorded goes",
				"check main.orders.tax_below (amount, tax) recorded goes",
				"index main.orders.by_status (status) recorded goes",
				"index main.orders.by_amount_status (amount, status) recorded goes",
				"index main.orders.open_orders (customer_id, status) recorded goes",
				"index main.orders.by_half (amount) recorded goes",
				"generated column main.orders.total (amount, tax) recorded goes",
				"view main.all_orders (amount, customer_id, id, note, parent_id, status, tax, total) recorded breaks",
				"view main.big_orders (amount, id) recorded breaks",
				"view main.counted recorded breaks",
				"view main.joined (customer_id, status) recorded breaks",
				"view main.tree (id, parent_id) recorded breaks",
				"trigger main.orders.orders_log (amount, id, status) recorded goes",
				"trigger main.audit.audit_close (id, status) recorded breaks",
				"trigger main.big_orders.big_insert (amount, customer_id, id, status) recorded breaks",
			}},
			// A column of an index: the app makes the table again.
			{Of: table("orders"), Column: "status", Use: only("main.all_orders", "main.audit_close", "main.big_insert"), Want: []string{
				"index main.orders.by_status (status) recorded goes",
				"index main.orders.by_amount_status (amount, status) recorded goes",
				"index main.orders.open_orders (customer_id, status) recorded stops",
				"view main.all_orders (status) recorded",
				"view main.joined (status) recorded stops",
				"trigger main.orders.orders_log (status) named stops",
				"trigger main.audit.audit_close (status) recorded breaks",
				"trigger main.big_orders.big_insert (status) named breaks",
			}, Unblock: [][]string{{"DROP INDEX open_orders"}, {"DROP VIEW joined"}, {"DROP TRIGGER orders_log"}}},
			// A column of no key and no index: SQLite's own DROP COLUMN.
			{Of: table("plain"), Column: "a", Use: map[string]string{
				"main.star":       "SELECT * FROM star",
				"main.archive_in": "INSERT INTO orders_archive VALUES (1, 1)",
				"main.plain_log":  "UPDATE plain SET b = 2",
			}, Want: []string{
				"check main.plain.a_own (a) recorded goes",
				"view main.star (a) recorded",
				"view main.reads_a (a) recorded stops",
				"trigger main.orders_archive.archive_in (a) recorded breaks",
				"trigger main.plain.plain_log (a) named",
			}, Unblock: [][]string{{"DROP VIEW reads_a"}}},
			{Of: table("plain"), Column: "w", Want: []string{"view main.star (w) recorded stops"}, Unblock: [][]string{{"DROP VIEW reads_w"}}},
			{Of: table("plain"), Column: "c", Refused: true, Want: []string{
				"check main.plain.b_or_c (b, c) recorded stops",
				"index main.plain.some_c (c, id) recorded stops",
				"view main.star (c) recorded",
				"trigger main.orders_archive.archive_out (c) recorded stops",
			}},
			{Of: table("customers"), Column: "code", Want: []string{
				"key main.customers.code_key (code) recorded goes",
				"foreign key main.contacts.contacts_customer (code) recorded stops",
			}, Unblock: [][]string{{"DROP TABLE contacts"}}},
			{Of: view("big_orders"), Use: map[string]string{"main.over_big": "SELECT * FROM over_big"}, Want: []string{
				"view main.over_big (id) recorded breaks",
				"trigger main.big_orders.big_insert (amount, id) recorded goes",
			}},
			{Of: engine.PartObject(kindKey, Schema, "customers", "code_key"), Want: []string{
				"foreign key main.contacts.contacts_customer (code) recorded stops",
			}, Unblock: [][]string{{"DROP TABLE contacts"}}},
			{Of: engine.PartObject(kindIndex, Schema, "customers", "badge_once"), Use: map[string]string{"main.badges_customer": "INSERT INTO badges VALUES ('b1')"}, Want: []string{
				"foreign key main.badges.badges_customer (badge) recorded breaks",
			}},
			{Of: table("orders"), Column: "amount", DataType: "TEXT", Use: only("main.all_orders", "main.big_orders"), Want: []string{
				"check main.orders.amount_positive (amount) recorded unknown",
				"check main.orders.tax_below (amount, tax) recorded unknown",
				"index main.orders.by_amount_status (amount, status) recorded",
				"index main.orders.by_half (amount) recorded",
				"generated column main.orders.total (amount, tax) recorded",
				"view main.all_orders (amount) recorded",
				"view main.big_orders (amount) recorded",
				"trigger main.orders.orders_log (amount) recorded",
				"trigger main.big_orders.big_insert (amount) named",
			}},
			{Of: table("customers"), Column: "id", DataType: "TEXT", Use: only("main.joined"), Want: []string{
				"key main.customers.customers_pk (id) recorded",
				"foreign key main.orders.orders_customer (id) recorded",
				"view main.joined (id) recorded",
			}},
		},
	})
}

// dependencyEffect asks what a change does to one dependent, by its kind and name.
func dependencyEffect(t *testing.T, db *DB, q engine.DependencyQuery, of string) (*dbselectv1.Dependency, *dbselectv1.DependencyLevel) {
	t.Helper()
	q.Direction = usedBy
	level, err := engine.ListDependencies(t.Context(), db, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range level.GetDependencies() {
		if d.GetObject().GetName() == of {
			return d, level
		}
	}
	t.Fatalf("%s is not among %q", of, enginetest.DependencyLines(level))
	return nil, nil
}

// TestDependencyEffects makes each change on a file of its own that holds one dependent, whose effect alone then
// tells whether SQLite, or the app, makes the change, and what it leaves.
func TestDependencyEffects(t *testing.T) {
	const (
		plain   = "CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT)"
		indexed = "CREATE INDEX t_a ON t (a)"
		log     = "CREATE TABLE l (x)"
		row     = "INSERT INTO t VALUES (1, 1, 1)"
	)
	child := func(x string) string { return "CREATE TABLE c (id INTEGER PRIMARY KEY, x " + x + ")" }
	tests := map[string]struct {
		setup            []string
		column, dataType string
		of               string
		want             dbselectv1.DependencyEffect
		// use is refused after the change for one left broken, and works for one left alone. count is 0 after it.
		use, count string
	}{
		"table, foreign key, no rows":        {setup: []string{plain, child("INT REFERENCES t (id)"), row}, of: "c_x_fkey", want: breaks, use: "INSERT INTO c VALUES (1, NULL)"},
		"table, foreign key, rows of NULL":   {setup: []string{plain, child("INT REFERENCES t (id)"), row, "INSERT INTO c VALUES (1, NULL)"}, of: "c_x_fkey", want: breaks, use: "DELETE FROM c"},
		"table, foreign key, rows":           {setup: []string{plain, child("INT REFERENCES t (id)"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: stops},
		"table, foreign key, RESTRICT":       {setup: []string{plain, child("INT REFERENCES t (id) ON DELETE RESTRICT"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: stops},
		"table, foreign key, deferred":       {setup: []string{plain, child("INT REFERENCES t (id) DEFERRABLE INITIALLY DEFERRED"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: stops},
		"table, foreign key, CASCADE":        {setup: []string{plain, child("INT REFERENCES t ON DELETE CASCADE"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: breaks, use: "DELETE FROM c", count: "SELECT count(*) FROM c"},
		"table, foreign key, SET NULL":       {setup: []string{plain, child("INT REFERENCES t ON DELETE SET NULL"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: breaks, use: "DELETE FROM c", count: "SELECT count(x) FROM c"},
		"table, foreign key, SET NOT NULL":   {setup: []string{plain, child("INT NOT NULL REFERENCES t ON DELETE SET NULL"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: stops},
		"table, foreign key, SET DEFAULT":    {setup: []string{plain, child("INT DEFAULT 1 REFERENCES t ON DELETE SET DEFAULT"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: stops},
		"table, foreign key, no DEFAULT":     {setup: []string{plain, child("INT REFERENCES t ON DELETE SET DEFAULT"), row, "INSERT INTO c VALUES (1, 1)"}, of: "c_x_fkey", want: breaks, use: "DELETE FROM c", count: "SELECT count(x) FROM c"},
		"table, foreign key, CASCADE, kept":  {setup: []string{plain, child("INT REFERENCES t ON DELETE CASCADE"), "CREATE TABLE d (y INT REFERENCES c (id))", row, "INSERT INTO c VALUES (1, 1)", "INSERT INTO d VALUES (1)"}, of: "c_x_fkey", want: stops},
		"table, foreign key, CASCADE twice":  {setup: []string{plain, child("INT REFERENCES t ON DELETE CASCADE"), "CREATE TABLE d (y INT REFERENCES c (id) ON DELETE CASCADE)", row, "INSERT INTO c VALUES (1, 1)", "INSERT INTO d VALUES (1)"}, of: "c_x_fkey", want: breaks, use: "DELETE FROM c", count: "SELECT count(*) FROM d"},
		"table, foreign key, CASCADE, other": {setup: []string{plain, child("INT REFERENCES t ON DELETE CASCADE"), "CREATE TABLE d (y INT REFERENCES c (id))", row, "INSERT INTO c VALUES (1, 1), (2, NULL)", "INSERT INTO d VALUES (2)"}, of: "c_x_fkey", want: breaks, use: "INSERT INTO c VALUES (3, NULL)"},
		"table, trigger of its view":         {setup: []string{plain, "CREATE VIEW v AS SELECT a FROM t", "CREATE TRIGGER r INSTEAD OF INSERT ON v BEGIN INSERT INTO t (a) VALUES (NEW.a); END"}, of: "r", want: breaks, use: "INSERT INTO v VALUES (1)"},

		"column, index":                      {setup: []string{plain, indexed}, column: "a", of: "t_a", want: goes},
		"column, index of two":               {setup: []string{plain, "CREATE INDEX two ON t (b, a)"}, column: "a", of: "two", want: goes},
		"column, index's condition":          {setup: []string{plain, "CREATE INDEX part ON t (b) WHERE a > 1"}, column: "a", of: "part", want: stops},
		"column, index's condition, rebuilt": {setup: []string{plain, indexed, "CREATE INDEX part ON t (b) WHERE a > 1"}, column: "a", of: "part", want: stops},
		"column, index's expression":         {setup: []string{plain, "CREATE INDEX expr ON t (a + 1)"}, column: "a", of: "expr", want: stops},
		"column, key of two":                 {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT, CONSTRAINT two UNIQUE (a, b))"}, column: "a", of: "two", want: goes},
		"column, primary key":                {setup: []string{"CREATE TABLE t (a INT, b INT, CONSTRAINT two PRIMARY KEY (a, b))"}, column: "a", of: "two", want: goes},
		"column, its own check":              {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT CONSTRAINT own CHECK (a > b), b INT)"}, column: "a", of: "own", want: goes},
		"column, another's check":            {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT CONSTRAINT other CHECK (a > 0))"}, column: "a", of: "other", want: stops},
		"column, the table's check":          {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT, CONSTRAINT whole CHECK (a > 0))"}, column: "a", of: "whole", want: stops},
		"column, the table's check, rebuilt": {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT, CONSTRAINT whole CHECK (a > b))", indexed}, column: "a", of: "whole", want: goes},
		"column, generated":                  {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT, g INT AS (a + 1))"}, column: "a", of: "g", want: stops},
		"column, generated, rebuilt":         {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT, g INT AS (a + 1) STORED)", indexed}, column: "a", of: "g", want: stops},
		"column, its foreign key":            {setup: []string{"CREATE TABLE p (id INTEGER PRIMARY KEY)", "CREATE TABLE t (id INTEGER PRIMARY KEY, a INT REFERENCES p, b INT)"}, column: "a", of: "t_a_fkey", want: goes},
		"column, a foreign key at it":        {setup: []string{plain, child("INT REFERENCES t")}, column: "id", of: "c_x_fkey", want: stops},
		"column, the table's own key at it":  {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT UNIQUE, b INT REFERENCES t (a))"}, column: "a", of: "t_b_fkey", want: stops},

		"column, view":                        {setup: []string{plain, "CREATE VIEW v AS SELECT a FROM t"}, column: "a", of: "v", want: stops},
		"column, view, rebuilt":               {setup: []string{plain, indexed, "CREATE VIEW v AS SELECT a FROM t"}, column: "a", of: "v", want: stops},
		"column, view of all":                 {setup: []string{plain, "CREATE VIEW v AS SELECT * FROM t"}, column: "a", of: "v", want: works, use: "SELECT * FROM v"},
		"column, view of all, rebuilt":        {setup: []string{plain, indexed, "CREATE VIEW v AS SELECT * FROM t"}, column: "a", of: "v", want: works, use: "SELECT * FROM v"},
		"column, view of all and another's":   {setup: []string{plain, "CREATE TABLE o (a INT)", "CREATE VIEW v AS SELECT t.*, o.a AS oa FROM t, o"}, column: "a", of: "v", want: works, use: "SELECT * FROM v"},
		"column, view that joins by it":       {setup: []string{plain, "CREATE TABLE o (a INT)", "CREATE VIEW v AS SELECT o.a FROM o JOIN t USING (a)"}, column: "a", of: "v", want: stops},
		"column, view that joins by all":      {setup: []string{plain, "CREATE TABLE o (a INT)", "CREATE VIEW v AS SELECT o.a FROM o NATURAL JOIN t"}, column: "a", of: "v", want: works, use: "SELECT * FROM v"},
		"column, view over one that joins":    {setup: []string{plain, "CREATE TABLE o (b INT, x INT)", "CREATE VIEW j AS SELECT o.x FROM o JOIN t USING (b)", "CREATE VIEW v AS SELECT j.x, t.* FROM j, t"}, column: "a", of: "v", want: works, use: "SELECT * FROM v"},
		"column, trigger of a view of all":    {setup: []string{plain, "CREATE VIEW v AS SELECT * FROM t", log, "CREATE TRIGGER r INSTEAD OF INSERT ON v BEGIN INSERT INTO l VALUES (NEW.a); END"}, column: "a", of: "v", want: stops},
		"column, its trigger":                 {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON t BEGIN INSERT INTO l VALUES (NEW.a); END"}, column: "a", of: "r", want: stops},
		"column, its trigger, rebuilt":        {setup: []string{plain, indexed, log, "CREATE TRIGGER r AFTER INSERT ON t BEGIN INSERT INTO l VALUES (NEW.a); END"}, column: "a", of: "r", want: stops},
		"column, its trigger's own a":         {setup: []string{plain, indexed, "CREATE TABLE l (a)", "CREATE TRIGGER r AFTER INSERT ON t BEGIN INSERT INTO l (a) VALUES (NEW.b); END"}, column: "a", of: "r", want: stops},
		"column, trigger that reads":          {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN DELETE FROM t WHERE a = NEW.x; END"}, column: "a", of: "r", want: stops},
		"column, trigger that reads, rebuilt": {setup: []string{plain, indexed, log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN DELETE FROM t WHERE a = NEW.x; END"}, column: "a", of: "r", want: breaks, use: "INSERT INTO l VALUES (1)"},
		"column, trigger that sets":           {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN UPDATE t SET a = 1; END"}, column: "a", of: "r", want: breaks, use: "INSERT INTO l VALUES (1)"},
		"column, trigger that sets by it":     {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN UPDATE t SET a = a + 1; END"}, column: "a", of: "r", want: stops},
		"column, trigger that inserts":        {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN INSERT INTO t (a) VALUES (1); END"}, column: "a", of: "r", want: breaks, use: "INSERT INTO l VALUES (1)"},
		"column, trigger that inserts whole":  {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN INSERT INTO t VALUES (NULL, 1, 1); END"}, column: "a", of: "r", want: breaks, use: "INSERT INTO l VALUES (1)"},
		"column, trigger that upserts":        {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT UNIQUE)", log, "CREATE TRIGGER r AFTER INSERT ON l BEGIN INSERT INTO t (b) VALUES (1) ON CONFLICT (b) DO UPDATE SET a = 2; END"}, column: "a", of: "r", want: breaks, use: "INSERT INTO l VALUES (1)"},

		"type, check":                {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT CONSTRAINT low CHECK (a < 100), b INT)", "INSERT INTO t VALUES (1, 5, 1)"}, column: "a", dataType: "TEXT", of: "low", want: unknown},
		"type, check, alike":         {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT CONSTRAINT low CHECK (a < 100), b INT)", "INSERT INTO t VALUES (1, 5, 1)"}, column: "a", dataType: "BIGINT", of: "low", want: works, use: "INSERT INTO t (a) VALUES (5)"},
		"type, view":                 {setup: []string{plain, "CREATE VIEW v AS SELECT a + 1 FROM t"}, column: "a", dataType: "BLOB", of: "v", want: works, use: "SELECT * FROM v"},
		"type, trigger":              {setup: []string{plain, log, "CREATE TRIGGER r AFTER INSERT ON t BEGIN INSERT INTO l VALUES (NEW.a); END"}, column: "a", dataType: "TEXT", of: "r", want: works, use: "INSERT INTO t (a) VALUES (1)"},
		"type, a foreign key at it":  {setup: []string{plain, child("INT REFERENCES t"), row, "INSERT INTO c VALUES (1, 1)"}, column: "id", dataType: "TEXT", of: "c_x_fkey", want: works, use: "INSERT INTO c VALUES (2, 1)"},
		"type, a text key at it":     {setup: []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT UNIQUE, b INT)", child("TEXT REFERENCES t (a)"), "INSERT INTO t VALUES (1, 1, 1)", "INSERT INTO c VALUES (1, '01')"}, column: "a", dataType: "TEXT", of: "c_x_fkey", want: unknown},
		"type, its foreign key":      {setup: []string{"CREATE TABLE p (id TEXT PRIMARY KEY)", "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT REFERENCES p, b INT)", "INSERT INTO p VALUES ('01')", "INSERT INTO t VALUES (1, '01', 1)"}, column: "a", dataType: "INT", of: "t_a_fkey", want: unknown},
		"type, its foreign key, any": {setup: []string{"CREATE TABLE p (id TEXT PRIMARY KEY)", "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT REFERENCES p, b INT)", "INSERT INTO p VALUES ('01')", "INSERT INTO t VALUES (1, '01', 1)"}, column: "a", dataType: "BLOB", of: "t_a_fkey", want: works, use: "INSERT INTO t (a) VALUES ('01')"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := fileOf(t, tc.setup...)
			q := engine.DependencyQuery{
				Object: enginetest.Object(kindTable, Schema, "t"), Column: tc.column,
				Change: engine.DependencyChange{Drop: tc.dataType == "", DataType: tc.dataType},
			}
			d, level := dependencyEffect(t, db, q, tc.of)
			if d.GetEffect() != tc.want {
				t.Errorf("%s: %s, %q", tc.of, d.GetEffect(), d.GetNote())
			}
			if tc.want != works && slices.ContainsFunc(level.GetDependencies(), func(o *dbselectv1.Dependency) bool {
				return o != d && o.GetEffect() == stops
			}) {
				t.Errorf("more than %s stops the change: %q", tc.of, enginetest.DependencyLines(level))
			}
			err := alterForDependency(t.Context(), db, tc.column, tc.dataType)
			switch {
			case tc.want == unknown:
				if err == nil {
					t.Error("the change that may be refused was made: its rows were to refuse it")
				}
				return
			case (err != nil) != (tc.want == stops):
				t.Fatalf("the change: %v", err)
			case err != nil:
				return
			}
			if tc.count != "" {
				var left int
				if err := db.db.QueryRowContext(t.Context(), tc.count).Scan(&left); err != nil || left != 0 {
					t.Errorf("%s: %d, %v", tc.count, left, err)
				}
			}
			if tc.use != "" {
				if _, err := db.db.ExecContext(t.Context(), tc.use); (err != nil) != (tc.want == breaks) {
					t.Errorf("%s after the change: %v", tc.use, err)
				}
			}
			if tc.want == goes {
				var left int
				if err := db.db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE name = ?1 OR name = 't' AND instr(sql, ?1) > 0", tc.of).Scan(&left); err != nil || left != 0 {
					t.Errorf("%s was said to go, and is there: %v", tc.of, err)
				}
			}
		})
	}
}

func alterForDependency(ctx context.Context, db *DB, column, dataType string) error {
	stmts, err := db.PlanDrop(Schema, "t")
	if column != "" {
		change := dbselectv1.TableChange_builder{DropColumn: proto.String(column)}.Build()
		if dataType != "" {
			change = dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String(column), DataType: proto.String(dataType)}.Build()}.Build()
		}
		stmts, err = db.PlanAlter(ctx, Schema, "t", []*dbselectv1.TableChange{change})
	}
	if err != nil {
		return err
	}
	_, err = db.ApplyDDL(ctx, stmts)
	return err
}

// TestDependencyNeverFires drops the one column a trigger waits for: SQLite keeps the trigger, which no write runs.
func TestDependencyNeverFires(t *testing.T) {
	db := fileOf(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT)", "CREATE TABLE l (x)",
		"CREATE TRIGGER r AFTER UPDATE OF a ON t BEGIN INSERT INTO l VALUES (1); END", "INSERT INTO t VALUES (1, 1, 1)")
	d, _ := dependencyEffect(t, db, engine.DependencyQuery{Object: enginetest.Object(kindTable, Schema, "t"), Column: "a", Change: engine.DependencyChange{Drop: true}}, "r")
	if d.GetEffect() != breaks || !strings.Contains(d.GetNote(), "never runs again") {
		t.Errorf("%s, %q", d.GetEffect(), d.GetNote())
	}
	if err := alterForDependency(t.Context(), db, "a", ""); err != nil {
		t.Fatal(err)
	}
	enginetest.ExecCommitted(t, db, "UPDATE t SET b = 2")
	var n int
	if err := db.db.QueryRowContext(t.Context(), "SELECT count(*) FROM l").Scan(&n); err != nil || n != 0 {
		t.Errorf("the trigger ran %d times, %v", n, err)
	}
}

// TestDependenciesBroken lists a view and a trigger over a table that is gone by their text, and says why.
func TestDependenciesBroken(t *testing.T) {
	db := fileOf(t,
		"CREATE TABLE t (id INTEGER PRIMARY KEY, a INT, b INT)", "CREATE TABLE z (q)", "CREATE TABLE l (x)",
		"CREATE VIEW bad AS SELECT q, a FROM z, t", "CREATE VIEW elsewhere AS SELECT q FROM z /* t */",
		"CREATE TRIGGER r AFTER INSERT ON l BEGIN INSERT INTO z SELECT a FROM t; END", "DROP TABLE z",
	)
	table := enginetest.Object(kindTable, Schema, "t")
	level, err := engine.ListDependencies(t.Context(), db, engine.DependencyQuery{Object: table, Direction: usedBy})
	if err != nil {
		t.Fatal(err)
	}
	enginetest.SameLines(t, "used by t", enginetest.DependencyLines(level), []string{
		"key main.t.t_pkey (id) recorded", "view main.bad (a) named", "trigger main.l.r (a) named",
	})
	want := "These views and triggers do not compile, so what they use is taken from their text: bad (no such table: main.z), r (no such table: main.z)."
	if unread := level.GetUnread(); len(unread) != 1 || unread[0] != want {
		t.Errorf("unread: %q", unread)
	}
	level, err = engine.ListDependencies(t.Context(), db, engine.DependencyQuery{Object: engine.PartObject(kindTrigger, Schema, "l", "r"), Direction: uses})
	if err != nil {
		t.Fatal(err)
	}
	enginetest.SameLines(t, "uses r", enginetest.DependencyLines(level), []string{"table main.l named", "table main.t (a) named"})
	if len(level.GetUnread()) != 1 {
		t.Errorf("unread: %q", level.GetUnread())
	}
	d, _ := dependencyEffect(t, db, engine.DependencyQuery{Object: table, Column: "a", Change: engine.DependencyChange{Drop: true}}, "bad")
	if d.GetEffect() != stops {
		t.Errorf("bad: %s", d.GetEffect())
	}
	if err := alterForDependency(t.Context(), db, "b", ""); err == nil {
		t.Error("SQLite dropped a column beside a view that does not compile")
	}
}

// TestDependenciesMany times a level of a file of 5,000 objects.
func TestDependenciesMany(t *testing.T) {
	if testing.Short() {
		t.Skip("makes 5,000 objects")
	}
	statements := []string{"CREATE TABLE hot (id INTEGER PRIMARY KEY, a INT, b INT, note TEXT)"}
	for i := range 3000 {
		statements = append(statements, fmt.Sprintf("CREATE TABLE t%d (id INTEGER PRIMARY KEY, hot_id INT REFERENCES hot (id), a INT, note TEXT)", i))
	}
	for i := range 1000 {
		statements = append(statements,
			fmt.Sprintf("CREATE VIEW v%d AS SELECT h.*, t.a AS ta, t.note AS tn FROM hot h JOIN t%d t ON t.hot_id = h.id", i, i),
			fmt.Sprintf("CREATE TRIGGER r%d AFTER INSERT ON t%d BEGIN UPDATE hot SET a = NEW.a WHERE id = NEW.hot_id; END", i, i))
	}
	db := fileOf(t, statements...)
	hot := enginetest.Object(kindTable, Schema, "hot")
	drop := engine.DependencyChange{Drop: true}
	enginetest.DependencyTime(t, db, 3*time.Second,
		engine.DependencyQuery{Object: hot, Direction: usedBy},
		engine.DependencyQuery{Object: hot, Column: "a", Direction: usedBy},
		engine.DependencyQuery{Object: hot, Direction: usedBy, Change: drop},
		engine.DependencyQuery{Object: hot, Column: "note", Direction: usedBy, Change: drop},
		engine.DependencyQuery{Object: enginetest.Object(kindTable, Schema, "t7"), Direction: usedBy},
		engine.DependencyQuery{Object: enginetest.Object(kindView, Schema, "v7"), Direction: uses},
		engine.DependencyQuery{Object: engine.PartObject(kindTrigger, Schema, "t7", "r7"), Direction: uses},
	)
}
