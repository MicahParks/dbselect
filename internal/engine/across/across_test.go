package across

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// connections are a test's.
type connections struct {
	open  []Source
	saved []string
}

func (c *connections) Open() []Source  { return c.open }
func (c *connections) Saved() []string { return c.saved }

func (c *connections) add(t testing.TB, name string, db engine.DB) {
	t.Helper()
	t.Cleanup(db.Close)
	c.open = append(c.open, Source{ID: fmt.Sprintf("id-%d", len(c.open)), Name: name, DB: db, Engine: db.Info().Engine})
}

// lite opens a SQLite file that some statements made.
func lite(t testing.TB, statements ...string) engine.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := (sqlite.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_SQLITE, File: path})
	if err != nil {
		t.Fatal(err)
	}
	execute(t, db, statements...)
	return db
}

func execute(t testing.TB, db engine.DB, statements ...string) {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	for _, s := range statements {
		if _, err := answer(t.Context(), console, engine.ExecParams{SQL: s, MaxRows: 1}); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// csv opens files of some contents, by their names.
func csv(t testing.TB, contents map[string]string) engine.DB {
	t.Helper()
	dir := t.TempDir()
	var of []*dbselectv1.DataFile
	for name, content := range contents {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		of = append(of, dbselectv1.DataFile_builder{Path: &path}.Build())
	}
	db, err := (files.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_FILES, Files: of})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// outcome is what a statement answered.
type outcome struct {
	columns []string
	kinds   []dbselectv1.TypeCategory
	// rows are the values of each row, NULL where there is none.
	rows    []string
	reads   []*dbselectv1.SourceRead
	notices []string
	plan    *dbselectv1.Plan
	failed  *dbselectv1.QueryError
	capped  bool
}

func (o *outcome) sorted() []string { return slices.Sorted(slices.Values(o.rows)) }

func answer(ctx context.Context, console engine.Console, p engine.ExecParams) (*outcome, error) {
	out := &outcome{}
	err := console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch e.WhichEvent() {
		case dbselectv1.ExecuteQueryResponse_Columns_case:
			for _, c := range e.GetColumns().GetColumns() {
				out.columns, out.kinds = append(out.columns, c.GetName()), append(out.kinds, c.GetCategory())
			}
		case dbselectv1.ExecuteQueryResponse_Rows_case:
			for _, r := range e.GetRows().GetRows() {
				cells := make([]string, len(r.GetCells()))
				for i, c := range r.GetCells() {
					if cells[i] = "NULL"; !c.GetIsNull() {
						cells[i] = c.GetText()
					}
				}
				out.rows = append(out.rows, strings.Join(cells, "|"))
			}
		case dbselectv1.ExecuteQueryResponse_Reads_case:
			out.reads, out.notices = e.GetReads().GetReads(), e.GetReads().GetNotices()
		case dbselectv1.ExecuteQueryResponse_Done_case:
			out.plan, out.capped = e.GetDone().GetPlan(), e.GetDone().GetRowCountCapped()
		case dbselectv1.ExecuteQueryResponse_Failed_case:
			out.failed = e.GetFailed().GetError()
		}
		return nil
	})
	if err == nil && out.failed != nil {
		err = fmt.Errorf("refused: %s", out.failed.GetMessage())
	}
	return out, err
}

// ask runs one statement across connections.
func ask(t testing.TB, c *connections, sql string) (*outcome, error) {
	t.Helper()
	console, err := Open(c).Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return answer(t.Context(), console, engine.ExecParams{SQL: sql, MaxRows: 100_000, CountAll: true})
}

func want(t testing.TB, c *connections, sql string, rows ...string) *outcome {
	t.Helper()
	out, err := ask(t, c, sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	slices.Sort(rows)
	if got := out.sorted(); !slices.Equal(got, rows) {
		t.Errorf("%s\n got %q\nwant %q", sql, got, rows)
	}
	return out
}

func shop(t testing.TB) *connections {
	c := &connections{saved: []string{"Shop", "Prod – Warehouse (EU)", "Closed one"}}
	c.add(t, "Shop", lite(t,
		"CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT, country TEXT)",
		"INSERT INTO customers VALUES (1, 'Ann', 'SE'), (2, 'Bo', 'SE'), (3, 'Cy', NULL), (4, 'Di', 'FR')",
		"CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER, total NUMERIC)",
		"INSERT INTO orders VALUES (10, 1, 10.5), (11, 1, 20), (12, 2, 0.1), (13, 9, 7), (14, NULL, 3)",
		"CREATE INDEX by_customer ON orders (customer_id)",
	))
	c.add(t, "Prod – Warehouse (EU)", lite(t,
		"CREATE TABLE stock (sku TEXT PRIMARY KEY, customer_id INTEGER, n INTEGER)",
		"INSERT INTO stock VALUES ('a', 1, 5), ('b', 2, 6), ('c', 3, 7), ('d', NULL, 8)",
		"CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT)",
		"INSERT INTO customers VALUES (1, 'ann'), (5, 'Eve')",
	))
	c.add(t, "", csv(t, map[string]string{"countries.csv": "code,country name,population\nSE,Sweden,10\nFR,France,68\nDE,Germany,83\n"}))
	return c
}

func TestAnswers(t *testing.T) {
	t.Parallel()
	c := shop(t)
	tests := map[string]struct {
		sql  string
		rows []string
	}{
		"one table":             {"SELECT id, name FROM shop.customers", []string{"1|Ann", "2|Bo", "3|Cy", "4|Di"}},
		"two connections":       {"SELECT c.name, s.sku FROM shop.customers c JOIN prod_warehouse_eu.stock s ON s.customer_id = c.id", []string{"Ann|a", "Bo|b", "Cy|c"}},
		"a quoted connection":   {`SELECT s.n FROM "Prod – Warehouse (EU)".stock s WHERE s.sku = 'b'`, []string{"6"}},
		"a file":                {`SELECT c.name, k."country name" FROM shop.customers c JOIN countries.countries k ON k.code = c.country`, []string{"Ann|Sweden", "Bo|Sweden", "Di|France"}},
		"left join":             {"SELECT c.id, o.id FROM shop.customers c LEFT JOIN shop.orders o ON o.customer_id = c.id", []string{"1|10", "1|11", "2|12", "3|NULL", "4|NULL"}},
		"right join":            {"SELECT c.id, o.id FROM shop.customers c RIGHT JOIN shop.orders o ON o.customer_id = c.id", []string{"1|10", "1|11", "2|12", "NULL|13", "NULL|14"}},
		"full join":             {"SELECT c.id, o.id FROM shop.customers c FULL JOIN shop.orders o ON o.customer_id = c.id", []string{"1|10", "1|11", "2|12", "3|NULL", "4|NULL", "NULL|13", "NULL|14"}},
		"full join of a file":   {"SELECT c.id, k.code FROM shop.customers c FULL JOIN countries.countries k ON k.code = c.country", []string{"1|SE", "2|SE", "3|NULL", "4|FR", "NULL|DE"}},
		"either of two":         {"SELECT id FROM shop.orders WHERE customer_id = 1 OR id > 11", []string{"10", "11", "12", "13", "14"}},
		"either, in a join":     {"SELECT c.id, o.id FROM shop.customers c JOIN shop.orders o ON o.customer_id = c.id OR o.id = c.id + 10", []string{"1|10", "1|11", "2|12", "3|13", "4|14"}},
		"column by its chain":   {"SELECT shop.customers.name FROM shop.customers JOIN shop.orders ON shop.orders.customer_id = shop.customers.id WHERE orders.id = 12", []string{"Bo"}},
		"one name, two places":  {"SELECT shop.customers.name, prod_warehouse_eu.customers.name FROM shop.customers JOIN prod_warehouse_eu.customers ON shop.customers.id = prod_warehouse_eu.customers.id", []string{"Ann|ann"}},
		"star of a chain":       {"SELECT prod_warehouse_eu.customers.* FROM shop.customers JOIN prod_warehouse_eu.customers USING (id)", []string{"1|ann"}},
		"a table in a with":     {"WITH orders AS (SELECT customer_id AS c FROM shop.orders WHERE total > 5) SELECT count(*) FROM orders", []string{"3"}},
		"a subquery":            {"SELECT name FROM shop.customers WHERE id IN (SELECT customer_id FROM prod_warehouse_eu.stock WHERE n > 5)", []string{"Bo", "Cy"}},
		"not in":                {"SELECT name FROM shop.customers WHERE id NOT IN (SELECT customer_id FROM prod_warehouse_eu.stock WHERE customer_id IS NOT NULL)", []string{"Di"}},
		"exists":                {"SELECT name FROM shop.customers c WHERE EXISTS (SELECT 1 FROM prod_warehouse_eu.stock s WHERE s.customer_id = c.id AND s.n = 7)", []string{"Cy"}},
		"a union":               {"SELECT name FROM shop.customers WHERE id < 3 UNION SELECT name FROM prod_warehouse_eu.customers", []string{"Ann", "Bo", "Eve", "ann"}},
		"in a table":            {"SELECT 1 IN countries.countries", nil},
		"comma join":            {"SELECT c.name, s.n FROM shop.customers c, prod_warehouse_eu.stock s WHERE c.id = s.customer_id AND s.n <> 6", []string{"Ann|5", "Cy|7"}},
		"is distinct from":      {"SELECT count(*) FROM shop.orders WHERE customer_id IS DISTINCT FROM 1", []string{"3"}},
		"sums are exact":        {"SELECT sum(total), total(total), avg(total) FROM shop.orders WHERE id > 11", []string{"10.1|10.1|3.3666666666666667"}},
		"text is exact":         {"SELECT a.name FROM shop.customers a JOIN prod_warehouse_eu.customers b ON a.name = b.name", nil},
		"text in any case":      {"SELECT a.name FROM shop.customers a JOIN prod_warehouse_eu.customers b ON a.name = b.name COLLATE NOCASE", []string{"Ann"}},
		"self join":             {"SELECT a.id, b.id FROM shop.customers a JOIN shop.customers b ON a.country = b.country AND a.id < b.id", []string{"1|2"}},
		"a group":               {"SELECT c.country, count(*) FROM shop.customers c GROUP BY c.country HAVING count(*) > 1", []string{"SE|2"}},
		"a window":              {"SELECT id, sum(total) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) FROM shop.orders", []string{"10|10.5", "11|30.5", "12|20.1", "13|7.1", "14|10"}},
		"json":                  {"SELECT value FROM json_each('[1,2]') JOIN shop.customers c ON c.id = value", []string{"1", "2"}},
		"a correlated subquery": {"SELECT name, (SELECT max(o.total) FROM shop.orders o WHERE o.customer_id = c.id) FROM shop.customers c", []string{"Ann|20", "Bo|0.1", "Cy|NULL", "Di|NULL"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "in a table" {
				if _, err := ask(t, c, tt.sql); err == nil {
					t.Fatal("one value was looked for among rows of three")
				}
				return
			}
			want(t, c, tt.sql, tt.rows...)
		})
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	c := shop(t)
	tests := map[string]struct{ sql, want string }{
		"no connection":        {"SELECT * FROM stock", "stock has no connection: a table is named connection.table"},
		"no such connection":   {"SELECT * FROM nope.stock", "there is no open or saved connection nope"},
		"no such table":        {"SELECT * FROM shop.nope", "Shop has no table or view nope in main"},
		"no such schema":       {"SELECT * FROM shop.other.customers", "Shop has no table or view other.customers: write shop.customers"},
		"too many parts":       {"SELECT * FROM a.b.c.d", "too many parts"},
		"a closed connection":  {"SELECT * FROM shop.customers, closed_one.x", "the connection Closed one is not open"},
		"two of one name":      {"SELECT customers.name FROM shop.customers JOIN prod_warehouse_eu.customers USING (id)", "customers is a table of Shop and of Prod – Warehouse (EU)"},
		"a write":              {"DELETE FROM shop.customers", "only reads"},
		"an insert":            {"INSERT INTO shop.customers VALUES (9, 'x', 'y')", "only reads"},
		"a new table":          {"CREATE TABLE x AS SELECT * FROM shop.customers", "only reads"},
		"another file":         {"ATTACH '/tmp/x.db' AS x", "only reads"},
		"a pragma":             {"PRAGMA temp_store = 1", "only reads"},
		"vacuum into":          {"VACUUM INTO '/tmp/x.db'", "only reads"},
		"a column of no one's": {"SELECT nope FROM shop.customers", "no such column: nope"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := ask(t, c, tt.sql)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
			if at := strings.Index(tt.sql, "nope"); name == "a column of no one's" && out.failed.GetPosition() != uint32(at+1) {
				t.Errorf("the error is at %d, want %d", out.failed.GetPosition(), at+1)
			}
		})
	}
	// The place of an error is the statement's as it was written, whatever stands for its tables.
	sql := "SELECT c.name\nFROM prod_warehouse_eu.stock s JOIN shop.customers c ON c.id = s.customer_id WHERE missing = 1"
	out, err := ask(t, c, sql)
	if err == nil || out.failed.GetPosition() != uint32(strings.Index(sql, "missing")+1) {
		t.Errorf("%v at %d, want it at %d", err, out.failed.GetPosition(), strings.Index(sql, "missing")+1)
	}
}

func contextFor(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
