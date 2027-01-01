package convert_test

import (
	"context"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func named(t *testing.T, name string) server {
	t.Helper()
	for _, s := range servers {
		if s.name == name {
			if !s.set() {
				t.Skipf("%s is not set", s.env)
			}
			return s
		}
	}
	t.Fatalf("no server is called %s", name)
	return server{}
}

// two are a schema on each of two servers.
func two(t *testing.T, from, to, name string) (place, place) {
	t.Helper()
	a, b := named(t, from), named(t, to)
	turn(t, a, b)
	return a.place(t, name+"_"+to+"_s"), b.place(t, name+"_"+from+"_t")
}

// by is the place as another login reads it.
func (p place) by(t *testing.T, login, password string) convert.Source {
	t.Helper()
	return convert.Source{DB: p.open(t, enginetest.As(t, p.url, login, password), false), Schema: p.schema}
}

// A login that the database shows fewer rows than the table holds, or other values, converts nothing.
func TestHiddenRows(t *testing.T) {
	problems := func(t *testing.T, source convert.Source) (string, string) {
		t.Helper()
		plan, err := convert.NewPlan(t.Context(), source, named(t, "sqlite").place(t, "hidden").side(), convert.Spec{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, table := range plan.Tables {
			out = append(out, table.Problems...)
		}
		return strings.Join(out, "\n"), strings.Join(plan.Notes, "\n")
	}
	const rows = `INSERT INTO {s}.invoices SELECT 1, 1 UNION ALL SELECT 2, 2`
	t.Run("postgres", func(t *testing.T) {
		s := named(t, "postgres").place(t, "hidden")
		const reader = "dbselect_cv_reader"
		_ = s.try(t.Context(), `DROP OWNED BY `+reader)
		s.run(t, `DROP ROLE IF EXISTS `+reader, `CREATE ROLE `+reader+` LOGIN PASSWORD 'dbselect'`)
		t.Cleanup(func() { _ = s.try(context.WithoutCancel(t.Context()), `DROP OWNED BY `+reader, `DROP ROLE `+reader) })
		s.run(t, `CREATE TABLE {s}.invoices (id integer PRIMARY KEY, tenant integer)`, rows,
			`ALTER TABLE {s}.invoices ENABLE ROW LEVEL SECURITY`, `CREATE POLICY own ON {s}.invoices USING (tenant = 1)`,
			`GRANT USAGE ON SCHEMA {s} TO `+reader, `GRANT SELECT ON ALL TABLES IN SCHEMA {s} TO `+reader)
		if got, _ := problems(t, s.by(t, reader, "dbselect")); !strings.Contains(got, "row-level security") {
			t.Errorf("a policy hides a row, and the plan says %q", got)
		}
		if got, _ := problems(t, s.source()); got != "" {
			t.Errorf("the owner sees every row, and the plan says %q", got)
		}
		s.run(t, `CREATE POLICY reads ON {s}.invoices FOR SELECT TO `+reader+` USING (true)`)
		if got, _ := problems(t, s.by(t, reader, "dbselect")); got != "" {
			t.Errorf("a policy shows every row, and the plan says %q", got)
		}
		s.run(t, `CREATE POLICY less ON {s}.invoices AS RESTRICTIVE USING (tenant = 1)`)
		if got, _ := problems(t, s.by(t, reader, "dbselect")); got == "" {
			t.Error("a restrictive policy hides a row, and the plan has no problem")
		}
	})
	t.Run("sqlserver", func(t *testing.T) {
		a := named(t, "sqlserver")
		turn(t, a)
		a.admin, a.password = "sa", "Dbselect-sa-1"
		s := a.place(t, "hidden")
		const reader = "dbselect_cv_reader"
		clean := []string{`DROP SECURITY POLICY IF EXISTS {s}.own`, `DROP TABLE IF EXISTS {s}.invoices`, `DROP TABLE IF EXISTS {s}.people`, `DROP FUNCTION IF EXISTS {s}.mine`,
			`DROP USER IF EXISTS ` + reader, `IF SUSER_ID('` + reader + `') IS NOT NULL DROP LOGIN ` + reader}
		_ = s.try(t.Context(), clean...)
		t.Cleanup(func() {
			if err := s.try(context.WithoutCancel(t.Context()), clean...); err != nil {
				t.Error(err)
			}
		})
		s.run(t, `CREATE LOGIN `+reader+` WITH PASSWORD = 'dbSelect-1'`, `CREATE USER `+reader+` FOR LOGIN `+reader, `GRANT SELECT ON SCHEMA::{s} TO `+reader,
			`CREATE TABLE {s}.invoices (id int PRIMARY KEY, tenant int)`, rows)
		got, notes := problems(t, s.by(t, reader, "dbSelect-1"))
		if got != "" || !strings.Contains(notes, "security policy") {
			t.Errorf("a login that may see no policy is told %q, %q", got, notes)
		}
		if got, notes := problems(t, s.source()); got != "" || strings.Contains(notes, "security policy") {
			t.Errorf("no policy is there, and the plan says %q, %q", got, notes)
		}
		s.run(t, `CREATE TABLE {s}.people (id int PRIMARY KEY, email varchar(50) MASKED WITH (FUNCTION = 'email()'))`)
		if got, _ := problems(t, s.by(t, reader, "dbSelect-1")); !strings.Contains(got, "masked") {
			t.Errorf("a column is masked, and the plan says %q", got)
		}
		s.run(t, `GRANT UNMASK TO `+reader)
		if got, _ := problems(t, s.by(t, reader, "dbSelect-1")); got != "" {
			t.Errorf("a login that is shown a masked column's values is told %q", got)
		}
		s.run(t, `CREATE FUNCTION {s}.mine(@tenant int) RETURNS TABLE WITH SCHEMABINDING AS RETURN SELECT 1 AS ok WHERE @tenant = 1`,
			`CREATE SECURITY POLICY {s}.own ADD FILTER PREDICATE {s}.mine(tenant) ON {s}.invoices WITH (STATE = ON)`)
		if got, _ := problems(t, s.source()); !strings.Contains(got, "security policy") {
			t.Errorf("a security policy hides a row, and the plan says %q", got)
		}
	})
	t.Run("oracle", func(t *testing.T) {
		a := named(t, "oracle")
		turn(t, a)
		s := a.place(t, "hidden")
		s.run(t, `CREATE TABLE {s}.invoices (id NUMBER(9) PRIMARY KEY, tenant NUMBER(9))`, `GRANT CREATE SESSION TO {s}`,
			`CREATE FUNCTION {s}.mine(o VARCHAR2, n VARCHAR2) RETURN VARCHAR2 AS BEGIN RETURN 'tenant = 1'; END;`)
		if got, _ := problems(t, s.by(t, s.schema, "dbselect")); got != "" {
			t.Errorf("no policy is there, and the plan says %q", got)
		}
		s.run(t, `BEGIN DBMS_RLS.ADD_POLICY('`+s.schema+`', 'INVOICES', 'OWN', '`+s.schema+`', 'MINE', 'SELECT'); END;`)
		if got, _ := problems(t, s.by(t, s.schema, "dbselect")); !strings.Contains(got, "Virtual Private Database") {
			t.Errorf("a policy hides a row, and the plan says %q", got)
		}
	})
}

// whole converts every table as it is planned, and fails unless the proof finds each the same.
func whole(t *testing.T, s, d place, spec convert.Spec) *convert.Outcome {
	t.Helper()
	plan, err := convert.NewPlan(t.Context(), s.source(), d.side(), spec)
	if err != nil {
		t.Fatal(err)
	}
	out, err := plan.Run(t.Context(), func(int, convert.Stage, uint64) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range prove(t, out).Tables {
		if p == nil || !p.Same() {
			t.Errorf("%s is not the same: %v, %+v", plan.Tables[i].Source, out.Tables[i].Err, p)
		}
	}
	return out
}

// why is the reason a thing of a table was left behind, empty where it was not.
func why(out *convert.Outcome, kind, name string) string {
	for i, m := range out.Tables {
		left := out.Plan.Tables[i].Left
		if m != nil {
			left = append(left[:len(left):len(left)], m.Left...)
		}
		for _, l := range left {
			if l.Kind == kind && l.Name == name {
				return l.Why
			}
		}
	}
	return ""
}

// A partitioned table is one table, and its partitions are none. One whose table is in another schema is its own.
func TestPartitionedTable(t *testing.T) {
	s, d := two(t, "postgres", "sqlite", "parts")
	o := named(t, "postgres").place(t, "parts_other")
	s.run(t, `CREATE TABLE {s}.sales (id integer NOT NULL, day date NOT NULL, PRIMARY KEY (id, day)) PARTITION BY RANGE (day)`,
		`CREATE TABLE {s}.sales_2026 PARTITION OF {s}.sales FOR VALUES FROM ('2026-01-01') TO ('2027-01-01') PARTITION BY RANGE (day)`,
		`CREATE TABLE {s}.sales_2026_a PARTITION OF {s}.sales_2026 FOR VALUES FROM ('2026-01-01') TO ('2026-07-01')`,
		`CREATE TABLE {s}.sales_rest PARTITION OF {s}.sales DEFAULT`,
		`CREATE TABLE `+o.schema+`.far PARTITION OF {s}.sales FOR VALUES FROM ('2030-01-01') TO ('2031-01-01')`,
		`INSERT INTO {s}.sales VALUES (1, '2026-05-05'), (2, '2027-05-05'), (3, '2030-05-05')`)
	out := whole(t, s, d, convert.Spec{})
	if len(out.Tables) != 1 || out.Tables[0].Rows != 3 || why(out, "partitions", "sales") == "" {
		t.Errorf("%d tables were made, the first of %d rows, and %v is left", len(out.Tables), out.Tables[0].Rows, lefts(out))
	}
	if out = whole(t, o, named(t, "sqlite").place(t, "parts_far"), convert.Spec{}); len(out.Tables) != 1 || out.Tables[0].Rows != 1 {
		t.Errorf("a partition of another schema's table is %d tables", len(out.Tables))
	}
}

// Text holds all of a value of a type the target lacks.
func TestTextHoldsAll(t *testing.T) {
	t.Run("variant", func(t *testing.T) {
		s, d := two(t, "sqlserver", "sqlite", "variant")
		want := map[string]string{
			`CAST(3.14159265358979 AS float)`: "3.1415926535897900e+000", `CAST(1.5 AS float)`: "1.5", `CAST(1.2345 AS money)`: "1.2345",
			`CAST('2026-07-04T12:34:56.790' AS datetime)`: "2026-07-04 12:34:56.790", `CAST('2026-07-04T12:34:56.7890001' AS datetime2)`: "2026-07-04 12:34:56.7890001",
			`0x0102`: "0x0102", `N'é'`: "é", `CAST(123456789012345678901234567890.12 AS decimal(38,2))`: "123456789012345678901234567890.12",
		}
		s.run(t, `CREATE TABLE {s}.settings (id int IDENTITY PRIMARY KEY, v sql_variant, was nvarchar(100))`)
		for value, text := range want {
			s.run(t, `INSERT INTO {s}.settings (v, was) VALUES (`+value+`, N'`+text+`')`)
		}
		whole(t, s, d, convert.Spec{})
		if got := d.text(t, `SELECT COALESCE(group_concat(was || ' is ' || v, ', '), '') FROM settings WHERE v <> was`); got != "" {
			t.Error(got)
		}
	})
	t.Run("vector", func(t *testing.T) {
		s, d := two(t, "mariadb", "postgres", "vector")
		s.run(t, `CREATE TABLE {s}.embeddings (id int PRIMARY KEY, e vector(4) NOT NULL)`,
			`INSERT INTO {s}.embeddings VALUES (1, VEC_FromText('[0.123456789, 0.000123456789, 16777215, -1e-20]'))`)
		whole(t, s, d, convert.Spec{})
		if got := d.text(t, `SELECT e FROM {s}.embeddings`); got != "[0.12345679,0.00012345679,16777215,-1e-20]" {
			t.Errorf("the vector's text is %s", got)
		}
	})
}

// A check whose meaning is another database's own is left behind, and a NULL passes a length as it did.
func TestChecksKept(t *testing.T) {
	create := `CREATE TABLE {s}.shifts (id integer PRIMARY KEY, began timestamp, ended timestamp, status varchar(10), code varchar(10),
		CONSTRAINT one_day CHECK (began::date = ended::date), CONSTRAINT known CHECK (status IN ('', 'open')), CONSTRAINT coded CHECK (length(code) > 1))`
	for to, left := range map[string][]string{"oracle": {"one_day", "known"}, "sqlserver": {"one_day"}} {
		t.Run(to, func(t *testing.T) {
			s, d := two(t, "postgres", to, "checks")
			s.run(t, create, `INSERT INTO {s}.shifts (id, status) VALUES (1, 'open')`)
			out := whole(t, s, d, convert.Spec{})
			for _, name := range []string{"one_day", "known", "coded"} {
				if is := why(out, "check", name); (is != "") != strings.Contains(strings.Join(left, " "), name) {
					t.Errorf("%s is left since %q", name, is)
				}
			}
		})
	}
}

// SQLite's clock is in UTC, whatever the session of a new row says its own is.
func TestClockInUTC(t *testing.T) {
	s, d := two(t, "sqlite", "postgres", "clock")
	s.run(t, `CREATE TABLE notes (id INTEGER PRIMARY KEY, at DATETIME DEFAULT CURRENT_TIMESTAMP, day DATE DEFAULT CURRENT_DATE)`, `INSERT INTO notes (id) VALUES (1)`)
	out := whole(t, s, d, convert.Spec{})
	d.run(t, `SET LOCAL TIME ZONE 'America/New_York'`, `INSERT INTO {s}.notes (id) VALUES (2)`)
	if got := d.text(t, `SELECT (max(at) - min(at) < interval '5 minutes')::text FROM {s}.notes`); got != "true" {
		t.Error("a new row's moment is hours from the one before it")
	}
	if why(out, "default", "day") == "" {
		t.Error("the day in UTC became the session's own")
	}
}

// Every foreign key the target lacks, or holds and its rows break, is named.
func TestForeignKeysLeft(t *testing.T) {
	tables := []string{
		`CREATE TABLE {s}.customers (id integer PRIMARY KEY, amount double precision)`,
		`CREATE TABLE {s}.orders (id integer PRIMARY KEY, customer integer CONSTRAINT bought REFERENCES {s}.customers (id))`,
		`INSERT INTO {s}.customers VALUES (1, 1), (2, 'NaN')`, `INSERT INTO {s}.orders VALUES (10, 1), (11, 2)`,
	}
	run := func(t *testing.T, ctx context.Context, s, d place, spec convert.Spec, done func(table int, m *convert.Made) error) *convert.Outcome {
		t.Helper()
		plan, err := convert.NewPlan(t.Context(), s.source(), d.side(), spec)
		if err != nil {
			t.Fatal(err)
		}
		out, err := plan.Run(ctx, func(int, convert.Stage, uint64) {}, done)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Run("a cancel", func(t *testing.T) {
		s, d := two(t, "postgres", "mysql", "keys")
		s.run(t, tables[0], tables[1], `CREATE TABLE {s}.last (id integer PRIMARY KEY, its integer REFERENCES {s}.orders (id))`)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		n := 0
		out := run(t, ctx, s, d, convert.Spec{}, func(int, *convert.Made) error {
			if n++; n == 2 {
				stop()
			}
			return nil
		})
		if why(out, "foreign key", "bought") == "" {
			t.Errorf("the key is not made, and no one says so: %v", lefts(out))
		}
	})
	t.Run("a table that failed", func(t *testing.T) {
		s, d := two(t, "postgres", "sqlite", "keys")
		s.run(t, tables...)
		out := run(t, t.Context(), s, d, convert.Spec{}, nil)
		if out.Tables[0].Created || why(out, "foreign key", "bought") == "" {
			t.Errorf("customers was made, or its key is not named: %v", lefts(out))
		}
		d.run(t, `INSERT INTO orders VALUES (12, 1)`)
	})
	t.Run("rows left out", func(t *testing.T) {
		s, d := two(t, "postgres", "sqlite", "some")
		s.run(t, tables...)
		out := run(t, t.Context(), s, d, convert.Spec{Tables: []convert.TableSpec{{Source: "customers", Where: "id = 1"}, {Source: "orders"}}}, nil)
		if got := why(out, "foreign key", "bought"); !strings.HasPrefix(got, "1 row here has none in customers") {
			t.Errorf("a row breaks the key, and it says %q", got)
		}
	})
}

// A number that names no row is compared too, where the target could not update it.
func TestIdentityCompared(t *testing.T) {
	s, d := two(t, "postgres", "sqlserver", "identity")
	s.run(t, `CREATE TABLE {s}.orders (ref uuid PRIMARY KEY, number integer GENERATED BY DEFAULT AS IDENTITY)`,
		`INSERT INTO {s}.orders VALUES ('00000000-0000-0000-0000-000000000001', 1001), ('00000000-0000-0000-0000-000000000002', 5)`)
	out := whole(t, s, d, convert.Spec{})
	s.run(t, `UPDATE {s}.orders SET number = 6 WHERE number = 5`)
	if prove(t, out).Tables[0].Same() {
		t.Error("a number differs, and the proof says the same")
	}
}
