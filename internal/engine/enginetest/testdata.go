package enginetest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/testdata"
)

// Filling is a database for the test data suite.
type Filling struct {
	DB     engine.DB
	Schema string
	// File is SQLite's, which a process of its own opens too.
	File string
	Fold func(string) string
	// Drop drops the schema, each statement run and let refuse, and Setup makes it. {schema} is its name.
	Drop, Setup []string
	// Words are the engine's own for what the suite's tables are made of: {identity}, {int}, {varchar}, {number},
	// {moment}, {wide}.
	Words map[string]string
	// Types are the columns of a table that has one of every type a fill writes.
	Types []string
	// Extra makes more tables, and Trigger a trigger that adds the name of each row of fill_tags to fill_log.
	Extra, Trigger []string
	// Unsafe makes a table, fill_unsafe, whose storage engine holds no transaction.
	Unsafe string
}

// fillTables are the suite's own: a shop, a key to the table itself, two tables that point at each other, two keys of a
// tenant's that share its column, and the two of a widely reported failure, a key of three columns inside one of four.
var fillTables = []string{
	`CREATE TABLE {schema}.fill_customers (id {identity}, first_name {varchar}(40) NOT NULL, last_name {varchar}(40) NOT NULL, email {varchar}(60) NOT NULL,
		city {varchar}(40), country {varchar}(40), created_at {moment} NOT NULL, updated_at {moment}, credit {number}(10,2) DEFAULT 0,
		CONSTRAINT fill_credit CHECK (credit >= 0),
		CONSTRAINT fill_customers_pk PRIMARY KEY (id), CONSTRAINT fill_email UNIQUE (email))`,
	`CREATE TABLE {schema}.fill_products (sku CHAR(9) NOT NULL, name {varchar}(60) NOT NULL, price {number}(8,2) NOT NULL, status {varchar}(10) DEFAULT 'draft' NOT NULL,
		CONSTRAINT fill_products_pk PRIMARY KEY (sku), CONSTRAINT fill_price CHECK (price > 0), CONSTRAINT fill_status CHECK (status IN ('draft', 'live')))`,
	`CREATE TABLE {schema}.fill_orders (id {identity}, customer_id {int} NOT NULL, state {varchar}(20) NOT NULL, ordered_on DATE NOT NULL, shipped_on DATE,
		CONSTRAINT fill_orders_pk PRIMARY KEY (id), CONSTRAINT fill_shipped CHECK (shipped_on >= ordered_on),
		CONSTRAINT fill_orders_customer FOREIGN KEY (customer_id) REFERENCES {schema}.fill_customers (id))`,
	`CREATE TABLE {schema}.fill_items (order_id {int} NOT NULL, line_no {int} NOT NULL, sku CHAR(9) NOT NULL, quantity {int} NOT NULL,
		CONSTRAINT fill_items_pk PRIMARY KEY (order_id, line_no), CONSTRAINT fill_quantity CHECK (quantity * 2 <= 10000),
		CONSTRAINT fill_items_order FOREIGN KEY (order_id) REFERENCES {schema}.fill_orders (id),
		CONSTRAINT fill_items_product FOREIGN KEY (sku) REFERENCES {schema}.fill_products (sku))`,
	`CREATE TABLE {schema}.fill_tags (id {identity}, name {varchar}(30) NOT NULL, CONSTRAINT fill_tags_pk PRIMARY KEY (id), CONSTRAINT fill_tag_name UNIQUE (name))`,
	`CREATE TABLE {schema}.fill_item_tags (order_id {int} NOT NULL, line_no {int} NOT NULL, tag_id {int} NOT NULL,
		CONSTRAINT fill_item_tags_pk PRIMARY KEY (order_id, line_no, tag_id),
		CONSTRAINT fill_item_tags_item FOREIGN KEY (order_id, line_no) REFERENCES {schema}.fill_items (order_id, line_no),
		CONSTRAINT fill_item_tags_tag FOREIGN KEY (tag_id) REFERENCES {schema}.fill_tags (id))`,
	`CREATE TABLE {schema}.fill_profiles (customer_id {int} NOT NULL, bio {varchar}(200), CONSTRAINT fill_profiles_pk PRIMARY KEY (customer_id),
		CONSTRAINT fill_profiles_customer FOREIGN KEY (customer_id) REFERENCES {schema}.fill_customers (id))`,
	`CREATE TABLE {schema}.fill_staff (id {identity}, name {varchar}(60) NOT NULL, manager_id {int}, CONSTRAINT fill_staff_pk PRIMARY KEY (id),
		CONSTRAINT fill_staff_manager FOREIGN KEY (manager_id) REFERENCES {schema}.fill_staff (id))`,
	`CREATE TABLE {schema}.fill_teams (id {identity}, name {varchar}(60) NOT NULL, lead_id {int}, CONSTRAINT fill_teams_pk PRIMARY KEY (id))`,
	`CREATE TABLE {schema}.fill_members (id {identity}, name {varchar}(60) NOT NULL, team_id {int} NOT NULL, CONSTRAINT fill_members_pk PRIMARY KEY (id),
		CONSTRAINT fill_members_team FOREIGN KEY (team_id) REFERENCES {schema}.fill_teams (id))`,
	`ALTER TABLE {schema}.fill_teams ADD CONSTRAINT fill_teams_lead FOREIGN KEY (lead_id) REFERENCES {schema}.fill_members (id)`,
	`CREATE TABLE {schema}.fill_tenants (id {int} NOT NULL, name {varchar}(60) NOT NULL, CONSTRAINT fill_tenants_pk PRIMARY KEY (id))`,
	`CREATE TABLE {schema}.fill_users (tenant_id {int} NOT NULL, id {int} NOT NULL, name {varchar}(60), CONSTRAINT fill_users_pk PRIMARY KEY (tenant_id, id),
		CONSTRAINT fill_users_tenant FOREIGN KEY (tenant_id) REFERENCES {schema}.fill_tenants (id))`,
	`CREATE TABLE {schema}.fill_projects (tenant_id {int} NOT NULL, id {int} NOT NULL, title {varchar}(60), CONSTRAINT fill_projects_pk PRIMARY KEY (tenant_id, id),
		CONSTRAINT fill_projects_tenant FOREIGN KEY (tenant_id) REFERENCES {schema}.fill_tenants (id))`,
	`CREATE TABLE {schema}.fill_grants (tenant_id {int} NOT NULL, user_id {int} NOT NULL, project_id {int} NOT NULL, granted_at {moment},
		CONSTRAINT fill_grants_pk PRIMARY KEY (tenant_id, user_id, project_id),
		CONSTRAINT fill_grants_tenant FOREIGN KEY (tenant_id) REFERENCES {schema}.fill_tenants (id),
		CONSTRAINT fill_grants_user FOREIGN KEY (tenant_id, user_id) REFERENCES {schema}.fill_users (tenant_id, id),
		CONSTRAINT fill_grants_project FOREIGN KEY (tenant_id, project_id) REFERENCES {schema}.fill_projects (tenant_id, id))`,
	`CREATE TABLE {schema}.fill_a (col_1 {wide} NOT NULL, col_2 {wide} NOT NULL, col_3 {wide} NOT NULL, CONSTRAINT fill_a_pk PRIMARY KEY (col_1, col_2, col_3))`,
	`CREATE TABLE {schema}.fill_b (col_1 {wide} NOT NULL, col_2 {wide} NOT NULL, col_3 {wide} NOT NULL, col_4 {wide} NOT NULL, col_5 {wide},
		CONSTRAINT fill_b_pk PRIMARY KEY (col_1, col_2, col_3, col_4),
		CONSTRAINT fill_b_a FOREIGN KEY (col_1, col_2, col_3) REFERENCES {schema}.fill_a (col_1, col_2, col_3))`,
}

var fillHeld = []string{
	"INSERT INTO {schema}.fill_products (sku, name, price, status) VALUES ('AAA-00001', 'Held', 2.50, 'live')",
	"INSERT INTO {schema}.fill_tags (name) VALUES ('furniture')",
	"INSERT INTO {schema}.fill_tenants (id, name) VALUES (40, 'Held')",
}

// fillChild is set in the process that is killed as it fills.
const fillChild = "DBSELECT_TEST_FILL_CHILD"

const (
	fillSeed, fillDay = "k3f9m2", "2026-06-30"
	fillRows          = 300
)

type filler struct {
	Filling
	db     engine.Filler
	tables []string
}

func (f *filler) name(s string) string {
	if f.Fold != nil {
		return f.Fold(s)
	}
	return s
}

func (f *filler) sql(statements []string) []string {
	out := make([]string, len(statements))
	for i, s := range statements {
		for word, own := range f.Words {
			s = strings.ReplaceAll(s, "{"+word+"}", own)
		}
		if f.File != "" {
			s = strings.ReplaceAll(s, "{schema}.", "")
		}
		out[i] = strings.ReplaceAll(s, "{schema}", f.Schema)
	}
	return out
}

func (f *filler) make(t *testing.T) {
	t.Helper()
	Try(t, f.db, f.sql(f.Drop)...)
	tables := fillTables
	if f.File != "" {
		// SQLite adds no key to a table, and lets one name a table that is not made yet.
		tables = nil
		for _, st := range fillTables {
			if !strings.HasPrefix(st, "ALTER") {
				tables = append(tables, strings.Replace(st, "lead_id {int}, ", "lead_id {int} REFERENCES fill_members (id), ", 1))
			}
		}
	}
	types := "CREATE TABLE {schema}.fill_types (" + strings.Join(f.Types, ", ") + ")"
	Exec(t, f.db, f.sql(slices.Concat(f.Setup, tables, []string{types}, f.Extra))...)
	Exec(t, f.db, f.sql(fillHeld)...)
}

func (f *filler) facts(t *testing.T) *testdata.Facts {
	t.Helper()
	facts, err := testdata.Read(t.Context(), f.db, f.Schema)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// recipe fills every table with as many rows, but for those given their own.
func (f *filler) recipe(rows uint64, own ...testdata.TableSpec) testdata.Recipe {
	r := testdata.Recipe{Seed: fillSeed, Today: fillDay}
	for _, name := range f.tables {
		if i := slices.IndexFunc(own, func(s testdata.TableSpec) bool { return s.Table == name }); i >= 0 {
			r.Tables = append(r.Tables, own[i])
			continue
		}
		count := rows
		switch {
		case name == f.name("fill_tenants"):
			// Few, so that each has many users and projects.
			count = min(rows, 20)
		case name == f.name("fill_types") && rows > fillRows:
			// Its unique column of two letters holds no more.
			count = 1
		}
		r.Tables = append(r.Tables, testdata.TableSpec{Table: name, Rows: &count})
	}
	return r
}

// held is what every table holds: its count, and a sum over its rows that no order of theirs changes.
func (f *filler) held(t *testing.T) string {
	t.Helper()
	rules, err := f.db.FillRules(t.Context(), f.Schema)
	if err != nil {
		t.Fatal(err)
	}
	for {
		out, err := f.read(t)
		if err == nil {
			return out
		}
		if rules.Young == nil || !rules.Young(err) {
			t.Fatal(err)
		}
		// The tables were made too short a time before the snapshot.
		time.Sleep(time.Second)
	}
}

func (f *filler) read(t *testing.T) (string, error) {
	t.Helper()
	r, err := f.db.DataReader(t.Context(), false)
	if err != nil {
		return "", err
	}
	defer r.Close()
	d := f.db.DataDialect()
	var out []string
	for _, name := range f.tables {
		table, err := f.db.DataTable(t.Context(), f.Schema, name)
		if err != nil {
			t.Fatal(err)
		}
		var columns []engine.DataColumn
		var selected []string
		for _, c := range table.Columns {
			if c.Type.Kind == engine.KindNone {
				continue
			}
			expr := d.Quote(c.Name)
			if c.Read != nil {
				expr = c.Read(expr)
			}
			columns, selected = append(columns, c), append(selected, expr)
		}
		var rows, sum uint64
		err = r.ReadData(t.Context(), engine.DataStatement{SQL: "SELECT " + strings.Join(selected, ", ") + " FROM " + d.Quote(f.Schema, name)}, columns, func(values [][]byte) error {
			h := uint64(0xcbf29ce484222325)
			for _, v := range values {
				if v == nil {
					h = (h ^ 0x1ff) * 0x100000001b3
				}
				for _, c := range v {
					h = (h ^ uint64(c)) * 0x100000001b3
				}
				h = (h ^ 0xff) * 0x100000001b3
			}
			rows, sum = rows+1, sum+h
			return nil
		})
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, fmt.Sprintf("%s %d %x", name, rows, sum))
	}
	return strings.Join(out, "\n"), nil
}

func (f *filler) fill(t *testing.T, r testdata.Recipe, watch testdata.Watch) []testdata.Count {
	t.Helper()
	counts, err := testdata.Fill(t.Context(), f.facts(t), r, watch)
	if err != nil {
		var refused *testdata.Refused
		if errors.As(err, &refused) {
			for _, v := range refused.Values {
				t.Logf("%s = %q", v.Column, v.Text)
			}
			t.Logf("row %d", refused.Row)
		}
		t.Fatal(err)
	}
	return counts
}

// FillSuite fills a schema of every shape and every type, twice over rows already there, and holds a fill to its word:
// the same recipe gives the same rows, and one that is refused, cancelled, or cut off leaves every table as it was.
func FillSuite(t *testing.T, given Filling) {
	db, ok := given.DB.(engine.Filler)
	if !ok {
		t.Fatal("the engine fills no tables")
	}
	f := &filler{Filling: given, db: db}
	named := regexp.MustCompile(`CREATE TABLE (?:\{schema\}\.)?(\w+)`)
	for _, st := range slices.Concat(fillTables, []string{"CREATE TABLE {schema}.fill_types"}, f.Extra) {
		if m := named.FindStringSubmatch(st); m != nil {
			f.tables = append(f.tables, f.name(m[1]))
		}
	}
	if FillsAgain() {
		f.child(t)
		return
	}
	f.make(t)
	t.Cleanup(func() { Try(t, f.db, f.sql(f.Drop)...) })
	const rows = fillRows
	facts := f.facts(t)
	plan, err := testdata.NewPlan(t.Context(), facts, func(ctx context.Context) (engine.DataReader, error) { return f.db.DataReader(ctx, false) }, f.recipe(rows), f.tables)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range plan.Problems() {
		t.Error(problem)
	}
	for _, table := range plan.Tables {
		if table.Refusal != "" {
			t.Errorf("%s is refused: %s", table.Name, table.Refusal)
		}
		if table.Name == f.name("fill_items") {
			if len(table.UnreadChecks) != 1 {
				t.Errorf("the plan read a check it cannot: %q", table.UnreadChecks)
			}
		} else if len(table.UnreadChecks) > 0 {
			t.Errorf("%s has checks the plan did not read: %q", table.Name, table.UnreadChecks)
		}
		if table.Name == f.name("fill_types") {
			for i, c := range table.Columns {
				t.Logf("%s %s: %s %q", c.Name, c.Type, c.Generator.ID, table.Samples[0][i])
			}
		}
	}
	if t.Failed() {
		return
	}
	first := f.fill(t, f.recipe(rows), testdata.Watch{Makers: 1})
	for _, c := range first {
		if c.Rows != rows && c.Table != f.name("fill_tenants") {
			t.Errorf("%s was given %d rows", c.Table, c.Rows)
		}
	}
	once := f.held(t)
	f.make(t)
	f.fill(t, f.recipe(rows), testdata.Watch{Makers: 8})
	if again := f.held(t); again != once {
		t.Errorf("the same recipe gave other rows:\n%s\nand\n%s", once, again)
	}
	f.fill(t, f.recipe(rows), testdata.Watch{})
	before := f.held(t)
	if !strings.Contains(before, f.name("fill_customers")+" 600 ") {
		t.Errorf("two fills left\n%s", before)
	}

	t.Run("per parent", func(t *testing.T) {
		facts := f.facts(t)
		key := ""
		plan, err := testdata.NewPlan(t.Context(), facts, func(ctx context.Context) (engine.DataReader, error) { return f.db.DataReader(ctx, false) }, f.recipe(rows), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range plan.Tables {
			for _, p := range table.Parents {
				if table.Name == f.name("fill_items") && p.Table == f.name("fill_orders") {
					key = p.ForeignKey
				}
			}
		}
		r := testdata.Recipe{Seed: "another", Today: fillDay, Tables: []testdata.TableSpec{
			{Table: f.name("fill_orders"), Rows: new(uint64(50))},
			{Table: f.name("fill_items"), PerParent: &testdata.PerParent{ForeignKey: key, From: 2, To: 2}, Columns: []testdata.ColumnSpec{
				{Column: f.name("order_id"), Generator: &testdata.Generator{ID: "key", Parents: testdata.ParentsNew}},
			}},
		}}
		counts := f.fill(t, r, testdata.Watch{})
		if len(counts) != 2 || counts[1].Rows != 100 {
			t.Errorf("filled %+v", counts)
		}
		before = f.held(t)
	})

	refused := func(t *testing.T, r testdata.Recipe, trying bool) *testdata.Refused {
		t.Helper()
		_, err := testdata.Fill(t.Context(), f.facts(t), r, testdata.Watch{})
		var out *testdata.Refused
		if !errors.As(err, &out) || out.Trying != trying || out.Unknown {
			t.Fatalf("the fill ended with %v", err)
		}
		if after := f.held(t); after != before {
			t.Errorf("a refused fill changed the tables:\n%s\nand\n%s", before, after)
		}
		return out
	}
	t.Run("refused trial", func(t *testing.T) {
		out := refused(t, f.recipe(2000, testdata.TableSpec{Table: f.name("fill_products"), Rows: new(uint64(2000)), Columns: []testdata.ColumnSpec{
			{Column: f.name("status"), Generator: &testdata.Generator{ID: "fixed", Value: "sold"}},
		}}), true)
		if out.Table != f.name("fill_products") || out.Row != 1 || len(out.Values) != 4 {
			t.Errorf("refused %+v", out)
		}
	})
	t.Run("refused without a trial", func(t *testing.T) {
		// A fill this small is not tried first, and its refused row is looked for all the same.
		out := refused(t, f.recipe(100, testdata.TableSpec{Table: f.name("fill_items"), Rows: new(uint64(100)), Columns: []testdata.ColumnSpec{
			{Column: f.name("quantity"), Generator: &testdata.Generator{ID: "sequence", Start: "4951", Step: "1"}},
		}}), false)
		if out.Table != f.name("fill_items") || out.Row != 51 || len(out.Values) != 4 {
			t.Errorf("refused %+v", out)
		}
	})
	t.Run("refused part way", func(t *testing.T) {
		out := refused(t, f.recipe(6000, testdata.TableSpec{Table: f.name("fill_items"), Rows: new(uint64(6000)), Columns: []testdata.ColumnSpec{
			{Column: f.name("quantity"), Generator: &testdata.Generator{ID: "sequence", Start: "1", Step: "1"}},
		}}), false)
		if out.Table != f.name("fill_items") {
			t.Errorf("refused %+v", out)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		written := false
		_, err := testdata.Fill(ctx, f.facts(t), f.recipe(3000), testdata.Watch{Progress: func(stage testdata.Stage, table int, rows uint64) {
			if stage == testdata.StageRows && table == 3 && rows > 0 {
				written = true
				cancel()
			}
		}})
		if !errors.Is(err, context.Canceled) || !written {
			t.Fatalf("the fill ended with %v", err)
		}
		if after := f.held(t); after != before {
			t.Errorf("a cancelled fill changed the tables:\n%s\nand\n%s", before, after)
		}
	})
	t.Run("cut off", func(t *testing.T) {
		f.cutOff(t)
		if after := f.held(t); after != before {
			t.Errorf("a fill cut off changed the tables:\n%s\nand\n%s", before, after)
		}
		// Nothing it held is still locked.
		f.fill(t, f.recipe(10), testdata.Watch{})
	})
	t.Run("script", func(t *testing.T) { f.script(t) })
	t.Run("trigger", func(t *testing.T) {
		Exec(t, f.db, f.sql(append([]string{"CREATE TABLE {schema}.fill_log (note {varchar}(60))"}, f.Trigger...))...)
		// More rows than are tried first, whose trigger's writes are rolled back with them.
		const rows = 150
		r := testdata.Recipe{Seed: fillSeed, Today: fillDay, Tables: []testdata.TableSpec{{Table: f.name("fill_tags"), Rows: new(uint64(rows))}}}
		table := f.plan(t, r, "fill_tags")
		if len(table.Triggers) != 1 || !strings.Contains(strings.ToLower(table.Triggers[0]), "fill_noted") {
			t.Errorf("the plan names the triggers %q", table.Triggers)
		}
		f.fill(t, r, testdata.Watch{})
		f.tables = []string{f.name("fill_log")}
		if got := f.held(t); !strings.HasPrefix(got, f.name("fill_log")+" "+strconv.Itoa(rows)+" ") {
			t.Errorf("the trigger wrote %s", got)
		}
	})
	if f.Unsafe != "" {
		t.Run("no transaction", func(t *testing.T) {
			Exec(t, f.db, f.sql([]string{f.Unsafe})...)
			r := testdata.Recipe{Seed: fillSeed, Today: fillDay, Tables: []testdata.TableSpec{{Table: f.name("fill_unsafe"), Rows: new(uint64(5))}}}
			if table := f.plan(t, r, "fill_unsafe"); !strings.Contains(table.Refusal, "can't roll back") {
				t.Errorf("the plan refuses the table with %q", table.Refusal)
			}
			var notReady *testdata.NotReady
			if _, err := testdata.Fill(t.Context(), f.facts(t), r, testdata.Watch{}); !errors.As(err, &notReady) {
				t.Errorf("the fill ended with %v", err)
			}
		})
	}
}

func (f *filler) plan(t *testing.T, r testdata.Recipe, name string) *testdata.Table {
	t.Helper()
	facts := f.facts(t)
	p, err := testdata.NewPlan(t.Context(), facts, func(ctx context.Context) (engine.DataReader, error) { return facts.DB.DataReader(ctx, false) }, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(p.Tables, func(table *testdata.Table) bool { return table.Name == f.name(name) })
	if i < 0 {
		t.Fatalf("the plan has no %s", name)
	}
	return p.Tables[i]
}

const filling = "FILLING"

// child fills until it is killed.
func (f *filler) child(t *testing.T) {
	_, err := testdata.Fill(t.Context(), f.facts(t), f.recipe(20_000), testdata.Watch{Progress: func(stage testdata.Stage, table int, rows uint64) {
		if stage == testdata.StageRows && table == 3 && rows > 0 {
			fmt.Println(filling)
			time.Sleep(time.Minute)
		}
	}})
	fmt.Println("the fill ended:", err)
}

// cutOff fills in a process of its own, which is killed as it writes.
func (f *filler) cutOff(t *testing.T) {
	parts := strings.Split(strings.TrimSuffix(t.Name(), "/cut_off"), "/")
	for i, part := range parts {
		parts[i] = "^" + regexp.QuoteMeta(part) + "$"
	}
	cmd := exec.Command(os.Args[0], "-test.run="+strings.Join(parts, "/"), "-test.v")
	cmd.Env = append(os.Environ(), fillChild+"="+f.File+" ")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var said []string
	lines := bufio.NewScanner(out)
	reached := false
	for lines.Scan() {
		said = append(said, lines.Text())
		if reached = strings.Contains(lines.Text(), filling); reached {
			break
		}
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if !reached {
		t.Fatalf("the process never filled:\n%s", strings.Join(said, "\n"))
	}
}

// FillsAgain reports the process the suite starts to cut a fill off, which finds the tables its parent made.
func FillsAgain() bool { return os.Getenv(fillChild) != "" }

// FillFile is the file a killed process fills, empty where this is not that process.
func FillFile() string { return strings.TrimSpace(os.Getenv(fillChild)) }

// script writes a recipe as SQL and runs it, and the tables hold what it names.
func (f *filler) script(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rows.sql")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	r := f.recipe(20)
	r.Tables = slices.DeleteFunc(r.Tables, func(s testdata.TableSpec) bool {
		return s.Table == f.name("fill_numbered") || s.Table == f.name("fill_numbers")
	})
	before := f.held(t)
	rows, err := testdata.Write(t.Context(), f.facts(t), r, file, func(int, uint64) {})
	if err = errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	if want := uint64(20 * len(r.Tables)); rows != want {
		t.Errorf("the script holds %d rows, not %d", rows, want)
	}
	if after := f.held(t); after != before {
		t.Error("writing the script changed the tables")
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	console, err := f.DB.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	if bad := refusal(t.Context(), console, string(text)); bad != nil {
		t.Fatalf("the script was refused: %s", bad.GetMessage())
	}
	want := fmt.Sprintf("%s %d ", f.name("fill_customers"), 630)
	if after := f.held(t); !strings.Contains(after, want) {
		t.Errorf("the script left\n%s", after)
	}
}
