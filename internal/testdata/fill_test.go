package testdata

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// lite is a SQLite file with the statements run in it.
func lite(t *testing.T, statements ...string) engine.Filler {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: file, PoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	f := db.(engine.Filler)
	exec(t, f, statements...)
	return f
}

func exec(t *testing.T, db engine.Filler, statements ...string) {
	t.Helper()
	w, err := db.DataWriter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Rollback()
	for _, st := range statements {
		if _, err := w.ExecData(t.Context(), []engine.DataStatement{{SQL: st}}); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	if err := w.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, db engine.Filler, query string) string {
	t.Helper()
	r, err := db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var out []string
	err = r.ReadData(t.Context(), engine.DataStatement{SQL: query}, []engine.DataColumn{{}}, func(values [][]byte) error {
		out = append(out, string(values[0]))
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return strings.Join(out, "\n")
}

func facts(t *testing.T, db engine.Filler) *Facts {
	t.Helper()
	f, err := Read(t.Context(), db, "main")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func planOf(t *testing.T, f *Facts, r Recipe) *Plan {
	t.Helper()
	var names []string
	for _, s := range r.Tables {
		names = append(names, s.Table)
	}
	p, err := NewPlan(t.Context(), f, func(ctx context.Context) (engine.DataReader, error) { return f.DB.DataReader(ctx, false) }, r, names)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const today = "2026-06-30"

func recipe(rows uint64, tables ...string) Recipe {
	r := Recipe{Seed: "k3f9m2", Today: today}
	for _, name := range tables {
		r.Tables = append(r.Tables, TableSpec{Table: name, Rows: new(rows)})
	}
	return r
}

var shop = []string{
	`CREATE TABLE customers (id INTEGER PRIMARY KEY, first_name TEXT NOT NULL, last_name TEXT NOT NULL, email VARCHAR(60) NOT NULL UNIQUE, phone TEXT,
		address TEXT, city TEXT, postal_code TEXT, country TEXT, created_at DATETIME NOT NULL, updated_at DATETIME, credit DECIMAL(10,2) CHECK (credit >= 0))`,
	`CREATE TABLE products (sku CHAR(9) PRIMARY KEY, name TEXT NOT NULL UNIQUE, price DECIMAL(8,2) NOT NULL CHECK (price > 0), status TEXT NOT NULL CHECK (status IN ('draft', 'live')))`,
	`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers (id), status TEXT NOT NULL, ordered_at DATE NOT NULL, shipped_at DATE)`,
	`CREATE TABLE order_items (order_id INTEGER NOT NULL REFERENCES orders (id), line_no INTEGER NOT NULL, sku CHAR(9) NOT NULL REFERENCES products (sku), quantity INTEGER NOT NULL, PRIMARY KEY (order_id, line_no))`,
	`CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE)`,
	`CREATE TABLE product_tags (sku CHAR(9) NOT NULL REFERENCES products (sku), tag_id INTEGER NOT NULL REFERENCES tags (id), PRIMARY KEY (sku, tag_id))`,
	`CREATE TABLE profiles (customer_id INTEGER PRIMARY KEY REFERENCES customers (id), bio TEXT)`,
	`CREATE TABLE employees (id INTEGER PRIMARY KEY, name TEXT NOT NULL, manager_id INTEGER REFERENCES employees (id))`,
	`CREATE TABLE teams (id INTEGER PRIMARY KEY, name TEXT NOT NULL, lead_id INTEGER REFERENCES members (id))`,
	`CREATE TABLE members (id INTEGER PRIMARY KEY, name TEXT NOT NULL, team_id INTEGER NOT NULL REFERENCES teams (id))`,
	`CREATE TABLE a (col_1 VARCHAR(255), col_2 VARCHAR(255), col_3 VARCHAR(255), PRIMARY KEY (col_1, col_2, col_3))`,
	`CREATE TABLE b (col_1 VARCHAR(255), col_2 VARCHAR(255), col_3 VARCHAR(255), col_4 VARCHAR(255), col_5 VARCHAR(255),
		PRIMARY KEY (col_1, col_2, col_3, col_4), FOREIGN KEY (col_1, col_2, col_3) REFERENCES a (col_1, col_2, col_3))`,
}

var shopTables = []string{"customers", "products", "orders", "order_items", "tags", "product_tags", "profiles", "employees", "teams", "members", "a", "b"}

func TestFill(t *testing.T) {
	db := lite(t, shop...)
	f := facts(t, db)
	r := recipe(500, shopTables...)
	p := planOf(t, f, r)
	for _, problem := range p.Problems() {
		t.Error(problem)
	}
	for _, table := range p.Tables {
		if len(table.UnreadChecks) > 0 || table.Refusal != "" {
			t.Errorf("%s has checks unread, %q, or is refused: %s", table.Name, table.UnreadChecks, table.Refusal)
		}
	}
	for fill := range 2 {
		counts, err := Fill(t.Context(), f, r, Watch{})
		if err != nil {
			t.Fatal(err)
		}
		if len(counts) != len(shopTables) {
			t.Errorf("%d tables were filled", len(counts))
		}
		// Rows added to an order that has some go on from the highest line of all.
		const skipping = "SELECT COUNT(*) FROM (SELECT MIN(line_no) AS low, MAX(line_no) AS high, COUNT(*) AS n FROM order_items GROUP BY order_id) WHERE low <> 1 OR high <> n"
		if got := text(t, db, skipping); fill == 0 && got != "0" {
			t.Errorf("%s orders have lines that are not numbered from 1", got)
		}
	}
	for name, test := range map[string]struct{ query, want string }{
		"every table was filled twice":          {"SELECT (SELECT COUNT(*) FROM order_items) || ' ' || (SELECT COUNT(*) FROM b)", "1000 1000"},
		"no key points at nothing":              {"SELECT COUNT(*) FROM pragma_foreign_key_check", "0"},
		"an email is its row's name":            {"SELECT COUNT(*) FROM customers WHERE email NOT LIKE LOWER(SUBSTR(first_name, 1, 1)) || '%@%example.%'", "0"},
		"a row changes after it was made":       {"SELECT COUNT(*) FROM customers WHERE updated_at < created_at", "0"},
		"an order ships after it was made":      {"SELECT COUNT(*) FROM orders WHERE shipped_at < ordered_at", "0"},
		"a city is in one country":              {"SELECT COUNT(*) FROM (SELECT city FROM customers GROUP BY city HAVING COUNT(DISTINCT country) > 1 AND city NOT IN ('Richmond', 'Birmingham', 'London'))", "0"},
		"an employee's manager came before it":  {"SELECT COUNT(*) FROM employees WHERE manager_id >= id", "0"},
		"an employee has no manager":            {"SELECT COUNT(*) > 0 FROM employees WHERE manager_id IS NULL", "1"},
		"a circle is closed":                    {"SELECT COUNT(*) > 400 FROM teams WHERE lead_id IS NOT NULL", "1"},
		"a profile is one customer's":           {"SELECT COUNT(DISTINCT customer_id) FROM profiles", "1000"},
		"a product costs what its check allows": {"SELECT COUNT(*) FROM products WHERE price <= 0 OR status NOT IN ('draft', 'live')", "0"},
	} {
		if got := text(t, db, test.query); got != test.want {
			t.Errorf("%s: %s, not %s", name, got, test.want)
		}
	}
}

// TestProblems plans what cannot be filled, and reads what the plan says and how to go on.
func TestProblems(t *testing.T) {
	db := lite(t,
		"CREATE TABLE parents (id INTEGER PRIMARY KEY, code CHAR(1) NOT NULL UNIQUE)",
		"CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES parents (id), day DATE, amount DECIMAL(4,2) NOT NULL, note VARCHAR(5) NOT NULL)",
		"CREATE TABLE pairs (a_id INTEGER REFERENCES parents (id), b_id INTEGER REFERENCES parents (id), PRIMARY KEY (a_id, b_id))",
		"CREATE TABLE one (left_id INTEGER NOT NULL REFERENCES other (id), id INTEGER PRIMARY KEY)",
		"CREATE TABLE other (id INTEGER PRIMARY KEY, one_id INTEGER NOT NULL REFERENCES one (id))",
	)
	f := facts(t, db)
	with := func(rows uint64, table, column string, g Generator) Recipe {
		r := recipe(rows, table)
		if table != "parents" {
			r = recipe(rows, "parents", table)
			r.Tables[0].Rows = new(uint64(5))
		}
		r.Tables[len(r.Tables)-1].Columns = []ColumnSpec{{Column: column, Generator: &g}}
		return r
	}
	for name, test := range map[string]struct {
		recipe  Recipe
		says    string
		setting string
		most    uint64
		add     string
	}{
		"a parent left out and empty":     {recipe: recipe(10, "children"), says: "parents", add: "parents"},
		"a unique column of few values":   {recipe: with(100, "parents", "code", Generator{ID: "pattern", Pattern: "[a-f]"}), says: "at most 6 more values", most: 6},
		"a unique column of one value":    {recipe: with(2, "parents", "code", Generator{ID: "fixed", Value: "x"}), says: "at most 1 more", most: 1},
		"a key of two parents":            {recipe: with(26, "pairs", "a_id", Generator{ID: "key"}), says: "at most 25 more pairs", most: 25},
		"a number too large":              {recipe: with(5, "children", "amount", Generator{ID: "number", From: "1", To: "100"}), says: "amount", setting: "to"},
		"a range that is no range":        {recipe: with(5, "children", "amount", Generator{ID: "number", From: "9", To: "1"}), says: "From is after To", setting: "from"},
		"a number that is no number":      {recipe: with(5, "children", "amount", Generator{ID: "number", From: "x", To: "1"}), says: "From", setting: "from"},
		"a pattern that cannot be read":   {recipe: with(5, "children", "note", Generator{ID: "pattern", Pattern: "("}), says: "", setting: "pattern"},
		"a pattern longer than the text":  {recipe: with(5, "children", "note", Generator{ID: "pattern", Pattern: "[a-z]{9}"}), says: "", setting: "pattern"},
		"a fixed value too long":          {recipe: with(5, "children", "note", Generator{ID: "fixed", Value: "too long"}), says: "note", setting: "value"},
		"a NULL that is refused":          {recipe: with(5, "children", "note", Generator{ID: "null"}), says: "NOT NULL"},
		"a generator of another kind":     {recipe: with(5, "children", "amount", Generator{ID: "email"}), says: "amount"},
		"a generator there is none of":    {recipe: with(5, "children", "note", Generator{ID: "poem"}), says: "poem"},
		"a column of a table there isn't": {recipe: with(5, "children", "note", Generator{ID: "column", Table: "none", Column: "x"}), says: "none.x", setting: "table"},
	} {
		t.Run(name, func(t *testing.T) {
			p := planOf(t, f, test.recipe)
			var found []*Problem
			for _, table := range p.Tables {
				if !table.Filled {
					continue
				}
				if table.Problem != nil {
					found = append(found, table.Problem)
				}
				for _, c := range table.Columns {
					if c.Problem != nil {
						found = append(found, c.Problem)
					}
				}
			}
			if len(found) != 1 {
				t.Fatalf("the plan has problems %+v", p.Problems())
			}
			got := found[0]
			if got.Message == "" || !strings.Contains(p.Problems()[0], test.says) || got.Setting != test.setting || got.Most != test.most || got.AddTable != test.add {
				t.Errorf("the problem is %+v", *got)
			}
			var notReady *NotReady
			if _, err := Fill(t.Context(), f, test.recipe, Watch{}); !errors.As(err, &notReady) {
				t.Errorf("the fill ended with %v", err)
			}
		})
	}
	t.Run("a circle no key can wait in", func(t *testing.T) {
		// SQLite holds its keys to the commit, so this one is filled.
		if problems := planOf(t, f, recipe(5, "one", "other")).Problems(); len(problems) > 0 {
			t.Errorf("the plan has problems %q", problems)
		}
	})
	if got := text(t, db, "SELECT (SELECT COUNT(*) FROM parents) + (SELECT COUNT(*) FROM children) + (SELECT COUNT(*) FROM pairs)"); got != "0" {
		t.Errorf("fills that were refused left %s rows", got)
	}
}
