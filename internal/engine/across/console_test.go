package across

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// distant is a SQLite database as one that is read over a network, whose tables are asked for what they are read for.
type distant struct{ *sqlite.DB }

const manyNumbers = 20_000

// DataTable tells how many rows the numbers are, as a server does, and nothing of a view's.
func (d distant) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	t, err := d.DB.DataTable(ctx, schema, name)
	if name == "numbers" {
		t.Rows = manyNumbers
	}
	return t, err
}

func (d distant) Info() engine.Info {
	info := d.DB.Info()
	info.SSHHost = "bastion"
	return info
}

// numbers has the connection far, whose table has more rows than a statement may read of it unasked.
func numbers(t *testing.T) *connections {
	t.Helper()
	c := shop(t)
	c.add(t, "far", distant{lite(t,
		"CREATE TABLE numbers (id INTEGER PRIMARY KEY, part INTEGER, words TEXT)",
		fmt.Sprintf("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) INSERT INTO numbers SELECT i, i %% 100, 'row ' || i FROM n", manyNumbers),
		"CREATE INDEX by_part ON numbers (part)",
		"CREATE VIEW seen AS SELECT id, words FROM numbers",
	).(*sqlite.DB)})
	return c
}

// limits sets a limit for a test, no other of which runs beside it.
func limits(t *testing.T, limit *int64, to int64) {
	t.Helper()
	was := *limit
	*limit = to
	t.Cleanup(func() { *limit = was })
}

func with(t *testing.T, c *connections, p engine.ExecParams) (*outcome, error) {
	t.Helper()
	console, err := Open(c).Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return answer(t.Context(), console, p)
}

func TestLargeReads(t *testing.T) {
	limits(t, &unaskedRows, 10_000)
	c := numbers(t)
	tests := map[string]struct {
		sql string
		// all reads the answer to its last row.
		all  bool
		asks bool
		rows int
	}{
		"its first rows":        {sql: "SELECT id FROM far.numbers", rows: 100},
		"every row":             {sql: "SELECT id FROM far.numbers", all: true, asks: true},
		"a few of all":          {sql: "SELECT id FROM far.numbers LIMIT 5", all: true, rows: 5},
		"a count":               {sql: "SELECT count(*) FROM far.numbers", asks: true},
		"a count of a few":      {sql: "SELECT count(*) FROM far.numbers WHERE part = 3", rows: 1},
		"a sort":                {sql: "SELECT id FROM far.numbers ORDER BY words LIMIT 1", asks: true},
		"by the keys of others": {sql: "SELECT n.words FROM shop.customers c JOIN far.numbers n ON n.id = c.id", rows: 4},
		"a table of this machine's": {
			sql: "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000) SELECT count(*) FROM n JOIN shop.customers c ON c.id = i", rows: 1,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := engine.ExecParams{SQL: tt.sql, MaxRows: 100}
			if tt.all {
				p.MaxRows = 2 * manyNumbers
			}
			out, err := with(t, c, p)
			var large *LargeRead
			if asks := errors.As(err, &large); asks != tt.asks || !asks && (err != nil || len(out.rows) != tt.rows) {
				t.Fatalf("got %d rows, %v", len(out.rows), err)
			}
			if !tt.asks {
				return
			}
			if large.Label != "far.numbers" || large.Rows != manyNumbers || !slices.Equal(large.FilterBy, []string{"id", "part"}) || len(large.Reads) == 0 || len(out.rows) != 0 {
				t.Errorf("it asks %+v, after %d rows", large, len(out.rows))
			}
			planned, err := Open(c).Plan(t.Context(), tt.sql, nil)
			if err != nil || (planned.TooLarge == nil) != tt.all {
				t.Errorf("its plan asks %v, %v", planned.TooLarge, err)
			}
			p.LargeReads = true
			if out, err := with(t, c, p); err != nil || len(out.rows) == 0 {
				t.Errorf("agreed to, it gives %d rows, %v", len(out.rows), err)
			}
		})
	}
}

// A table that says too little of its size is stopped once it is past the limit, and its rows are no answer.
func TestLargeReadFoundLate(t *testing.T) {
	limits(t, &unaskedRows, 10_000)
	c := numbers(t)
	out, err := with(t, c, engine.ExecParams{SQL: "SELECT count(*) FROM far.seen", MaxRows: 10})
	var large *LargeRead
	if !errors.As(err, &large) || large.Rows >= 0 || len(out.rows) != 0 {
		t.Errorf("got %v, %v", out.rows, err)
	}
}

func TestHeldLimit(t *testing.T) {
	limits(t, &heldMemory, 1<<10)
	out, err := with(t, numbers(t), engine.ExecParams{SQL: "SELECT count(*) FROM shop.customers c LEFT JOIN far.numbers n ON n.words = c.name", MaxRows: 10})
	if err == nil || !strings.Contains(err.Error(), "the rows kept of far.numbers and the other tables need more than") || len(out.rows) != 0 {
		t.Errorf("got %v, %v", out.rows, err)
	}
}

func TestReads(t *testing.T) {
	t.Parallel()
	part, words, from := `"part"`, `"words"`, ` FROM "main"."numbers"`
	c := numbers(t)
	tests := map[string]struct {
		sql string
		// sent are the statements of the tables that are asked for, in their order.
		sent []string
		// kept are the sentences that say why no less is asked for.
		kept   []string
		byKeys bool
		view   bool
	}{
		"the columns used": {sql: "SELECT words FROM far.numbers LIMIT 1", sent: []string{"SELECT " + words + from}},
		"no column":        {sql: "SELECT count(*) FROM far.numbers", sent: []string{"SELECT 1" + from}},
		"a number":         {sql: "SELECT words FROM far.numbers WHERE part = 3", sent: []string{"SELECT " + part + ", " + words + from + ` WHERE "part" = 3`}},
		"keys":             {sql: "SELECT n.words FROM shop.customers c JOIN far.numbers n ON n.id = c.id", byKeys: true},
		"text in some other way": {
			sql:  "SELECT count(*) FROM far.numbers WHERE words LIKE 'Row 1%' AND part <> 4 AND words <> 'it''s'",
			sent: []string{"SELECT " + part + ", " + words + from},
			kept: []string{
				"part <> 4 is checked by dbSelect: it leaves out few rows", "words <> 'it''s' is checked by dbSelect: databases differ on which texts are equal",
				"words LIKE 'Row 1%' is checked by dbSelect: databases match text differently",
			},
		},
		"a range of text": {
			sql:  "SELECT count(*) FROM far.numbers WHERE words BETWEEN 'a' AND 'b'",
			kept: []string{"words <= 'b' is checked by dbSelect: databases sort text differently", "words >= 'a' is checked by dbSelect: databases sort text differently"},
		},
		"a comparison with NULL": {sql: "SELECT count(*) FROM far.numbers WHERE part = NULL OR part IS NULL"},
		"no index": {
			sql:  "SELECT count(*) FROM shop.customers c LEFT JOIN far.numbers n ON n.words = c.name",
			kept: []string{"No index finds its rows by words, so it is read once and kept in memory."},
		},
		"a view": {
			sql:    "SELECT s.words FROM shop.customers c LEFT JOIN far.seen s ON s.id = c.id",
			sent:   []string{`SELECT "id", "words" FROM "main"."seen" WHERE "id" IN (…)`},
			kept:   []string{"No index is known to find its rows by id: if it is slow, or after 10 requests, it is read once and kept in memory."},
			byKeys: true, view: true,
		},
		"no equality": {
			sql:  "SELECT count(*) FROM shop.customers c LEFT JOIN far.numbers n ON n.part + 0 > c.id",
			kept: []string{"No column is compared for equality with another table's, so it is read once and kept in memory."},
		},
		"a subquery for all rows": {sql: "SELECT count(*) FROM shop.customers c WHERE c.id < (SELECT max(part) FROM far.numbers)"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := with(t, c, engine.ExecParams{SQL: tt.sql, MaxRows: 100, CountAll: true})
			if err != nil {
				t.Fatal(err)
			}
			var sent, kept []string
			keys := false
			for _, r := range out.reads {
				if r.GetConnection() == "far" {
					sent, keys = append(sent, r.GetSql()), keys || r.GetByKeys()
					kept = append(kept, r.GetKept()...)
					if says := slices.ContainsFunc(r.GetKept(), func(why string) bool { return strings.HasSuffix(why, "kept in memory.") }); says != (r.GetWhole() || tt.view) {
						t.Errorf("kept whole %v, it says %q", r.GetWhole(), r.GetKept())
					}
				}
			}
			if tt.sent != nil && !slices.Equal(sent, tt.sent) || keys != tt.byKeys {
				t.Errorf("it asks %q, by keys %v", sent, keys)
			}
			if slices.Sort(kept); !slices.Equal(kept, tt.kept) {
				t.Errorf("it says %q", kept)
			}
			planned, err := Open(c).Plan(t.Context(), tt.sql, nil)
			if err != nil {
				t.Fatal(err)
			}
			var told []string
			for _, r := range planned.Reads {
				if r.Source == "far" {
					told = append(told, r.SQL)
				}
			}
			if !slices.Equal(told, sent) {
				t.Errorf("it was to ask %q, and asks %q", told, sent)
			}
		})
	}
}

func TestNotOpen(t *testing.T) {
	t.Parallel()
	c := shop(t)
	_, err := with(t, c, engine.ExecParams{SQL: "SELECT * FROM shop.customers JOIN closed_one.x USING (id) JOIN \"Closed one\".y USING (id)", MaxRows: 1})
	var closed *NotOpen
	if !errors.As(err, &closed) || !slices.Equal(closed.Names, []string{"Closed one"}) {
		t.Errorf("got %v", err)
	}
	// Each statement of a run is refused at its own turn, once those before it have answered.
	out, err := with(t, c, engine.ExecParams{SQL: "SELECT 1; SELECT * FROM closed_one.x", MaxRows: 1})
	if !errors.As(err, &closed) || len(out.rows) != 1 {
		t.Errorf("got %v, %v", out.rows, err)
	}
}

// What was true of a connection when its tables were listed is not when they are read.
func TestChanges(t *testing.T) {
	t.Parallel()
	c := shop(t)
	d := Open(c)
	ask := func(sql string) (*outcome, error) {
		console, err := d.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return answer(t.Context(), console, engine.ExecParams{SQL: sql, MaxRows: 100})
	}
	refused := func(sql, want string) {
		t.Helper()
		if out, err := ask(sql); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, %v, want %q", sql, out, err, want)
		}
	}
	if out, err := ask("SELECT * FROM shop.customers WHERE id = 1"); err != nil || out.rows[0] != "1|Ann|SE" {
		t.Fatal(out, err)
	}
	refused("SELECT id FROM shop.later", "Shop has no table or view later")
	execute(t, c.open[0].DB, "CREATE TABLE later (id INTEGER)", "INSERT INTO later VALUES (5)", "ALTER TABLE customers DROP COLUMN country", "ALTER TABLE customers ADD COLUMN age INTEGER DEFAULT 30")
	if out, err := ask("SELECT * FROM shop.later, shop.customers c WHERE c.id = 1"); err != nil || out.rows[0] != "5|1|Ann|30" {
		t.Error(out, err)
	}
	refused("SELECT c.country FROM shop.customers c", "no such column: c.country")
	execute(t, c.open[0].DB, "DROP TABLE later")
	refused("SELECT * FROM shop.later", "Shop.later: ")
	c.open[0].DB.Close()
	refused("SELECT * FROM shop.customers, countries.countries", "Shop.customers: ")
	c.open = c.open[1:]
	refused("SELECT * FROM shop.customers", "the connection Shop is not open")
}

func TestNotices(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", lite(t, "CREATE TABLE t (at TEXT)", "INSERT INTO t VALUES ('2026-01-31T00:00:00')"))
	c.add(t, "b", csv(t, map[string]string{"days.csv": "day\n2026-01-31\n2026-02-01\n"}))
	for sql, want := range map[string]int{
		"SELECT count(*) FROM a.t JOIN b.days ON days.day = t.at":               1,
		"SELECT count(*) FROM a.t CROSS JOIN b.days ON t.at = days.day":         0,
		"SELECT count(*) FROM a.t CROSS JOIN b.days ON days.day = t.at AND 1=1": 1,
	} {
		out, err := ask(t, c, sql)
		if err != nil {
			t.Fatal(err)
		}
		if out.rows[0] != []string{"0", "1"}[want] || (len(out.notices) == 0) != (want == 1) {
			t.Errorf("%s: %v, %q", sql, out.rows, out.notices)
		}
	}
}

func TestParametersAndPlans(t *testing.T) {
	t.Parallel()
	c := numbers(t)
	number := dbselectv1.QueryParameter_builder{Name: proto.String("part"), Type: dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER.Enum(), Text: proto.String("3")}.Build()
	out, err := with(t, c, engine.ExecParams{SQL: "SELECT count(*) FROM far.numbers WHERE part = :part", MaxRows: 1, Parameters: []*dbselectv1.QueryParameter{number}, AskParameters: true})
	if err != nil || out.rows[0] != "200" {
		t.Errorf("got %v, %v", out.rows, err)
	}
	var needed *engine.ParametersNeeded
	if _, err := with(t, c, engine.ExecParams{SQL: "SELECT count(*) FROM far.numbers WHERE part = :part", MaxRows: 1, AskParameters: true}); !errors.As(err, &needed) {
		t.Errorf("with no value it says %v", err)
	}
	out, err = with(t, c, engine.ExecParams{SQL: "SELECT n.words FROM shop.customers c JOIN far.numbers n ON n.id = c.id", MaxRows: 1, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
	if err != nil || out.plan == nil || !strings.Contains(out.plan.GetRaw(), `FROM "main"."numbers" WHERE "id" IN (…)`) || strings.Contains(out.plan.GetRaw(), "VIRTUAL TABLE") || len(out.rows) != 0 {
		t.Errorf("the plan is %v, %v", out.plan, err)
	}
}

func TestBrowse(t *testing.T) {
	t.Parallel()
	c := shop(t)
	d := Open(c)
	schemas, err := d.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, s := range schemas {
		for _, r := range s.GetRelations() {
			listed = append(listed, s.GetName()+": "+r.GetName()+" "+strings.Join(r.GetColumns(), ","))
		}
	}
	slices.Sort(listed)
	want := []string{
		"Prod – Warehouse (EU): customers id,name", "Prod – Warehouse (EU): stock sku,customer_id,n", "Shop: customers id,name,country",
		"Shop: orders id,customer_id,total", "countries: countries code,country name,population",
	}
	if !slices.Equal(listed, want) {
		t.Errorf("listed %q", listed)
	}
	of, err := d.Relation(t.Context(), "Prod – Warehouse (EU)", "stock")
	if err != nil || of.GetSchema() != "Prod – Warehouse (EU)" || len(of.GetColumns()) != 3 || len(of.GetPrimaryKey()) != 1 {
		t.Errorf("the table is %v, %v", of, err)
	}
	rows, count, err := d.Rows(t.Context(), engine.RowsParams{Schema: "countries", Name: "countries", Limit: 2, ExactCountThreshold: 100})
	if err != nil || len(rows.GetRows()) != 2 || count.GetValue() != 3 {
		t.Errorf("its rows are %v, %v, %v", rows, count, err)
	}
	if _, err := d.Relation(t.Context(), "Shop", "nope"); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Errorf("a table of no one's: %v", err)
	}
}

func TestSums(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "m", csv(t, map[string]string{"money.csv": "n,amount,big\n1,0.10,9007199254740993.01\n2,0.20,1.01\n3,0.30,\n"}))
	tests := map[string]string{
		"SELECT sum(n), typeof(sum(n)) FROM m.money":                                                                 "6|integer",
		"SELECT sum(amount) = 0.6, avg(amount), total(amount) FROM m.money":                                          "1|0.2|0.6",
		"SELECT decimal_sum(big) FROM m.money":                                                                       "9007199254740994.02",
		"SELECT count(*) FROM m.money WHERE coalesce(amount, 0) > 0.15 AND n * 1.5 > amount":                         "2",
		"SELECT max(amount), min(amount) FROM m.money GROUP BY n HAVING max(amount) > 0.25":                          "0.3|0.3",
		"SELECT n FROM m.money ORDER BY amount DESC LIMIT 1":                                                         "3",
		"SELECT n / 2, n / 2.0 FROM m.money WHERE n = 3":                                                             "1|1.5",
		"SELECT sum(n) FROM m.money WHERE n > 5":                                                                     "NULL",
		"SELECT total(n), count(amount) FROM m.money WHERE n > 5":                                                    "0|0",
		"SELECT group_concat(s, ' ') FROM (SELECT sum(amount) OVER (ORDER BY n ROWS 1 PRECEDING) AS s FROM m.money)": "0.1 0.3 0.5",
	}
	for sql, row := range tests {
		t.Run(sql, func(t *testing.T) {
			t.Parallel()
			want(t, c, sql, row)
		})
	}
}

const dumpText = `CREATE TABLE public.customers (
    id integer NOT NULL,
    name text,
    balance numeric(12,2),
    owed numeric(30,2)
);

COPY public.customers (id, name, balance, owed) FROM stdin;
1	Ann	10.50	9007199254740993.01
2	Bea	7.00	2.01
3	\N	0.00	2.01
\.

ALTER TABLE ONLY public.customers ADD CONSTRAINT customers_pkey PRIMARY KEY (id);
`

// dump opens a PostgreSQL dump of some statements.
func dump(t testing.TB, statements string) engine.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dump.sql")
	if err := os.WriteFile(path, []byte("--\n-- PostgreSQL database dump\n--\n\n"+statements), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := (files.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_FILES, Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// A dump's tables are joined with those of a live database, which is what lost rows are found by.
func TestDump(t *testing.T) {
	t.Parallel()
	c := shop(t)
	c.add(t, "yesterday", dump(t, dumpText))
	want(t, c, "SELECT now.id, old.name, now.name FROM shop.customers now JOIN yesterday.customers old ON old.id = now.id WHERE old.name IS DISTINCT FROM now.name", "2|Bea|Bo", "3|NULL|Cy")
	want(t, c, "SELECT now.id FROM shop.customers now LEFT JOIN yesterday.customers old ON old.id = now.id WHERE old.id IS NULL", "4")
	for sql, row := range map[string]string{
		"SELECT sum(balance) FROM yesterday.customers WHERE balance > 7":                                                           "10.5",
		"SELECT count(*) FROM yesterday.customers WHERE coalesce(balance, 0) > 9 AND balance + 1 < 100":                            "1",
		"SELECT max(balance) FROM yesterday.customers HAVING max(balance) > 9":                                                     "10.5",
		`SELECT "balance.text" FROM yesterday.customers WHERE "balance.text" = 10.5`:                                               "10.50",
		`SELECT decimal_sum("owed.text"), count(*) FROM yesterday.customers WHERE "owed.text" > 2`:                                 "9007199254740997.03|3",
		`SELECT id FROM yesterday.customers WHERE "balance.text" < 9 AND "balance.text" > 0`:                                       "2",
		`SELECT "balance.text" = '10.5', "balance.text" > 2, "balance.text" = 10.5 FROM yesterday.customers WHERE id = 1`:          "1|1|1",
		`SELECT group_concat(id, ' ') FROM (SELECT id FROM yesterday.customers ORDER BY "balance.text" DESC)`:                      "1 2 3",
		`SELECT count(*) FROM (SELECT DISTINCT balance FROM yesterday.customers UNION SELECT total FROM shop.orders)`:              "6",
		`SELECT a.id, b.id FROM yesterday.customers a JOIN yesterday.customers b ON a."owed.text" = b."owed.text" AND a.id < b.id`: "2|3",
	} {
		want(t, c, sql, row)
	}
	if out, err := ask(t, c, "SELECT owed FROM yesterday.customers"); err == nil || !strings.Contains(err.Error(), `read "owed.text" in its place`) {
		t.Errorf("a number too wide for SQLite: %v, %v", out.rows, err)
	}
}

// A view with no index that is slow to answer, or is asked too often, is read whole from then on, and the reads say so.
func TestKeysThenWhole(t *testing.T) {
	limits(t, &slowScans, 0)
	c := numbers(t)
	out, err := with(t, c, engine.ExecParams{SQL: "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 7 FROM n WHERE i < 10000) SELECT count(s.words) FROM n LEFT JOIN far.seen s ON s.id = n.i", MaxRows: 1})
	if err != nil || out.rows[0] != "1430" {
		t.Fatal(out.rows, err)
	}
	var said []string
	for _, r := range out.reads {
		said = append(said, fmt.Sprintf("keys %v, whole %v, times %d, ended %v", r.GetByKeys(), r.GetWhole(), r.GetTimes(), r.GetEnded()))
	}
	if want := []string{"keys true, whole false, times 1, ended false", "keys false, whole true, times 1, ended true"}; !slices.Equal(said, want) {
		t.Errorf("the reads were %q", said)
	}
}

// A file written over while a statement reads it is no answer's, even where the statement never comes to its end.
func TestFileChanged(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "log.csv")
	if err := os.WriteFile(path, []byte("n\n"+strings.Repeat("1\n", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := (files.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_FILES, Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	c := &connections{}
	c.add(t, "logs", db)
	console, err := Open(c).Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var failed string
	err = console.Execute(t.Context(), engine.ExecParams{SQL: "SELECT n FROM logs.log LIMIT 30000", MaxRows: 100_000}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasRows() {
			return os.WriteFile(path, []byte("n\n"+strings.Repeat("2\n", 1<<20)), 0o600)
		}
		failed += e.GetFailed().GetError().GetMessage()
		return nil
	})
	if err != nil || !strings.Contains(failed, "logs.log: ") || !strings.Contains(failed, "changed") {
		t.Errorf("it ends with %q, %v", failed, err)
	}
}

// A dump that ends too early has tables with rows missing, which a statement refuses to read.
func TestDumpCutShort(t *testing.T) {
	t.Parallel()
	cut := dumpText[:strings.Index(dumpText, "3\t\\N")]
	c := shop(t)
	c.add(t, "cut", dump(t, strings.Replace(cut, "COPY", "CREATE TABLE public.later (id integer);\n\nCOPY", 1)))
	for _, sql := range []string{"SELECT count(*) FROM cut.customers", "SELECT * FROM shop.customers c LEFT JOIN cut.customers o ON o.id = c.id LIMIT 1", "SELECT count(*) FROM cut.later"} {
		out, err := ask(t, c, sql)
		if err == nil || !strings.Contains(err.Error(), "the dump is cut short") || len(out.rows) != 0 {
			t.Errorf("%s: %v, %v", sql, out.rows, err)
		}
	}
}
