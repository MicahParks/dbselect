package folder

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// The files of testdata are what version 1 of the formats writes. Every later version reads them and, where nothing
// changed, writes the same bytes: a change that fails here breaks the folders of everyone who has one.
func TestFixtures(t *testing.T) {
	t.Parallel()
	fixture := func(p string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	t.Run("query", func(t *testing.T) {
		t.Parallel()
		data := fixture("queries/finance/monthly-revenue.sql")
		q := parse("queries/finance/monthly-revenue.sql", data).(Query)
		if q.State != Read || q.Name != "Monthly revenue" || q.Kind != "billing" || q.Engine != dbselectv1.Engine_ENGINE_POSTGRESQL {
			t.Errorf("read %+v", q)
		}
		if !strings.HasPrefix(q.SQL, "-- Refunds are negative") || !strings.HasSuffix(q.SQL, "ORDER BY 1;") {
			t.Errorf("read the SQL %q", q.SQL)
		}
		if got := (queryText{name: q.Name, engine: "postgresql", kind: q.Kind, sql: q.SQL}).bytes("monthly-revenue"); !bytes.Equal(got, data) {
			t.Errorf("wrote\n%s\nwant\n%s", got, data)
		}
	})
	t.Run("query with no head", func(t *testing.T) {
		t.Parallel()
		data := fixture("queries/by-hand.sql")
		q := parse("queries/by-hand.sql", data).(Query)
		if q.State != Read || q.Name != "by-hand" || q.Kind != "" || q.Engine != 0 || q.SQL != "SELECT count(*) FROM payments;" {
			t.Errorf("read %+v", q)
		}
		if got := (queryText{name: q.Name, sql: q.SQL}).bytes("by-hand"); !bytes.Equal(got, data) {
			t.Errorf("wrote\n%s\nwant\n%s", got, data)
		}
	})
	t.Run("chart", func(t *testing.T) {
		t.Parallel()
		data := fixture("charts/monthly-revenue.json")
		c := parse("charts/monthly-revenue.json", data).(Chart)
		if c.State != Read || c.Title != "Monthly revenue" || c.Kind != "billing" || c.Type != config.ChartBar || *c.Columns[0].Format.Decimals != 0 || *c.References[0].To != 120000 {
			t.Errorf("read %+v", c)
		}
		if lines := strings.Split(c.SQL, "\n"); len(lines) != 7 || lines[4] != "WHERE amount <> 0" {
			t.Errorf("read the SQL %q", c.SQL)
		}
		got, err := chartBytes(c.Chart, "postgresql", c.Kind, nil)
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("wrote\n%s\nwant\n%s\n%v", got, data, err)
		}
	})
	t.Run("dashboard", func(t *testing.T) {
		t.Parallel()
		data := fixture("dashboards/billing.json")
		d := parse("dashboards/billing.json", data).(Dashboard)
		if d.State != Read || d.Title != "Billing" || d.Refresh != "5m" || len(d.Tiles) != 2 || d.Tiles[1].Chart != "charts/finance/refunds.json" {
			t.Errorf("read %+v", d)
		}
		got, err := dashboardBytes(d.Dashboard, "postgresql", d.Kind, nil)
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("wrote\n%s\nwant\n%s\n%v", got, data, err)
		}
	})
}

func TestQueryRoundTrip(t *testing.T) {
	t.Parallel()
	for name, sql := range map[string]string{
		"one line":                  "SELECT 1",
		"blank lines at the end":    "SELECT 1\n\n",
		"blank lines at the start":  "\n\nSELECT 1",
		"begins with a comment":     "-- name: not a head\nSELECT 1",
		"begins like a head":        "-- dbselect: 1\n-- name: Other\n\nSELECT 1",
		"begins like a broken head": "-- dbselect: many\nSELECT 1",
		"tabs and trailing spaces":  "SELECT\t1  \n  ,2 ",
		"Unicode":                   "SELECT '売上', '\u2028', '🙂'",
		"a Redis command":           "HGETALL user:1",
	} {
		for head, q := range map[string]queryText{
			"no head": {name: "stem"},
			"a head":  {name: "A: name / with \\ all", engine: "mysql", kind: "billing", more: []property{{"tags", "a, b"}, {"empty", ""}}},
		} {
			t.Run(name+", "+head, func(t *testing.T) {
				t.Parallel()
				q.sql = sql
				data := q.bytes("stem")
				got, problem := parseQuery("stem", data)
				if problem != nil || got.sql != sql || got.name != q.name || got.engine != q.engine || got.kind != q.kind {
					t.Fatalf("read back %+v, %v from\n%s", got, problem, data)
				}
				if again := got.bytes("stem"); !bytes.Equal(again, data) {
					t.Errorf("wrote\n%s\nthen\n%s", data, again)
				}
				if !bytes.HasSuffix(data, []byte("\n")) || bytes.Contains(data, []byte("\r")) {
					t.Errorf("wrote %q", data)
				}
				// Git for Windows checks a file out with CRLF.
				crlf, problem := parseQuery("stem", bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n")))
				if problem != nil || crlf.sql != sql || crlf.name != q.name {
					t.Errorf("read %+v, %v from CRLF", crlf, problem)
				}
			})
		}
	}
}

// Whatever a file holds, what is read of it is written so that it reads the same, and writing it again changes no byte.
func FuzzQuery(f *testing.F) {
	for _, seed := range []string{
		"SELECT 1\n",
		"-- dbselect: 1\n-- name: A: b\n-- engine: mysql\n-- kind: billing\n-- owner: ana\n\n\nSELECT 1\n\n",
		"-- dbselect: 1\n--name:x\nSELECT 1",
		"\xef\xbb\xbf-- dbselect: 1\r\n\r\n-- dbselect: 1\r\nSELECT 1\r\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		q, problem := parseQuery("stem", data)
		if problem != nil || strings.TrimSpace(q.sql) == "" {
			return
		}
		once := q.bytes("stem")
		again, problem := parseQuery("stem", once)
		if problem != nil || !reflect.DeepEqual(again, q) {
			t.Fatalf("read %+v, wrote %q, read %+v, %v", q, once, again, problem)
		}
		if twice := again.bytes("stem"); !bytes.Equal(once, twice) {
			t.Errorf("wrote %q, then %q", once, twice)
		}
	})
}

// A chart's file keeps every key, known or not, through a save of what was read of it.
func FuzzChart(f *testing.F) {
	for _, seed := range []string{
		`{"dbselect": 1, "title": "A", "sql": ["SELECT 1", ""], "type": "bar", "x": "a", "y": ["b"], "later": {"deep": [1.50, null]}}`,
		`{"dbselect": 1, "title": "A", "sql": "SELECT 1", "type": "pie", "x": "a", "y": ["b"], "columns": [{"column": "b", "later": 1}]}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		c, problem := parseJSON[chartText](data)
		if problem != nil {
			return
		}
		// said is what is known of a chart: an empty list and none say the same.
		said := func(c chartText) string {
			known, err := formatJSON(c, nil)
			if err != nil {
				t.Fatal(err)
			}
			return string(known)
		}
		once, err := formatJSON(c, data)
		if err != nil {
			t.Fatalf("%q: %v", data, err)
		}
		again, problem := parseJSON[chartText](once)
		if problem != nil || said(again) != said(c) {
			t.Fatalf("read %+v, wrote %s, read %+v, %v", c, once, again, problem)
		}
		twice, err := formatJSON(again, once)
		if err != nil || !bytes.Equal(once, twice) {
			t.Errorf("wrote %s, then %s, %v", once, twice, err)
		}
	})
}

func TestParseQuery(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		file    string
		state   State
		problem string
		sql     string
	}{
		"a byte order mark":                {"\xef\xbb\xbf-- dbselect: 1\n-- name: A\n\nSELECT 1\n", Read, "", "SELECT 1"},
		"no blank line after the head":     {"-- dbselect: 1\nSELECT 1\n", Read, "", "SELECT 1"},
		"no final newline":                 {"SELECT 1", Read, "", "SELECT 1"},
		"another tool's comment":           {"-- name: GetAuthor :one\nSELECT 1\n", Read, "", "-- name: GetAuthor :one\nSELECT 1"},
		"no number":                        {"-- dbselect: x\n\nSELECT 1\n", Broken, `Line 1: "x" is not the number`, "-- dbselect: x\n\nSELECT 1"},
		"a line that is no property":       {"-- dbselect: 1\n-- name: A\n-- what it does\nSELECT 1\n", Broken, "Line 3: The head takes", ""},
		"a key twice":                      {"-- dbselect: 1\n-- name: A\n-- name: B\n\nSELECT 1\n", Broken, `Line 3: The head has "name" twice`, ""},
		"an engine there is not":           {"-- dbselect: 1\n-- engine: db3\n\nSELECT 1\n", Broken, `Line 2: This dbSelect knows no engine "db3"`, ""},
		"a host for a kind":                {"-- dbselect: 1\n-- kind: db.example.com\n\nSELECT 1\n", Broken, "Line 2:", ""},
		"a head alone":                     {"-- dbselect: 1\n-- name: A\n", Broken, "no statement", ""},
		"a later format":                   {"-- dbselect: 2\n-- name: A\n\nSELECT 1\n", Newer, "A newer dbSelect", "SELECT 1"},
		"a later format it cannot read":    {"-- dbselect: 2\n--- name = A\n\nSELECT 1\n", Newer, "A newer dbSelect", "-- dbselect: 2\n--- name = A\n\nSELECT 1"},
		"conflict marks in the statement":  {"-- dbselect: 1\n\n<<<<<<< HEAD\nSELECT 1\n=======\nSELECT 2\n>>>>>>> main\n", Conflict, "Line 3: Git's conflict marks", ""},
		"conflict marks in the head":       {"-- dbselect: 1\n<<<<<<< HEAD\n-- name: A\n=======\n-- name: B\n>>>>>>> main\n\nSELECT 1\n", Conflict, "Line 2: Git's conflict marks", ""},
		"a mark left behind":               {"SELECT 1\n>>>>>>> main\n", Conflict, "Line 2:", ""},
		"UTF-16":                           {"\xff\xfeS\x00E\x00L\x00", Broken, "not UTF-8", ""},
		"a statement that compares badly ": {"SELECT 1\n  <<<<<<< 2\n", Read, "", "SELECT 1\n  <<<<<<< 2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := parse("queries/stem.sql", []byte(test.file)).(Query)
			if q.State != test.state || !strings.Contains(q.Problem, test.problem) || (q.Problem == "") != (test.problem == "") {
				t.Errorf("state %d, problem %q", q.State, q.Problem)
			}
			if test.sql != "" && q.SQL != test.sql {
				t.Errorf("SQL %q, want %q", q.SQL, test.sql)
			}
		})
	}
}

func TestParseJSON(t *testing.T) {
	t.Parallel()
	const rest = `"title": "A", "sql": "SELECT 1", "type": "bar", "x": "a", "y": ["b"]`
	for name, test := range map[string]struct {
		file    string
		state   State
		problem string
	}{
		"one string of SQL":        {`{"dbselect": 1, ` + rest + `}`, Read, ""},
		"keys this version lacks":  {`{"dbselect": 1, ` + rest + `, "theme": {"a": 1}}`, Read, ""},
		"no format":                {`{` + rest + `}`, Broken, `no "dbselect" key`},
		"a format in words":        {`{"dbselect": "one", ` + rest + `}`, Broken, "dbselect"},
		"a later format":           {`{"dbselect": 2, ` + rest + `}`, Newer, "newer"},
		"a later format's own key": {`{"dbselect": 2, "title": "A", "type": "heatmap"}`, Newer, "newer"},
		"not JSON":                 {"{\n  \"dbselect\": 1,\n  \"title\": \"A\",,\n}", Broken, "Line 3:"},
		"nothing":                  {"", Broken, "JSON"},
		"a list":                   {"[]", Broken, "not a JSON object"},
		"more after the object":    {`{"dbselect": 1, ` + rest + `} {}`, Broken, "JSON"},
		"a key twice":              {`{"dbselect": 1, "title": "B", ` + rest + `}`, Broken, `"title" twice`},
		"another case":             {`{"dbselect": 1, "Title": "A", "sql": "SELECT 1", "type": "bar", "x": "a", "y": ["b"]}`, Broken, "title is required"},
		"a number for a title":     {`{"dbselect": 1, "title": 4}`, Broken, "title"},
		"a chart it cannot draw":   {`{"dbselect": 1, "title": "A", "sql": "SELECT 1", "type": "heatmap", "x": "a", "y": ["b"]}`, Broken, "heatmap"},
		"a login for a kind":       {`{"dbselect": 1, "kind": "me@db", ` + rest + `}`, Broken, "is not a kind"},
		"conflict marks":           {"{\n<<<<<<< HEAD\n\"dbselect\": 1\n=======\n>>>>>>> main\n}", Conflict, "Line 2: Git's conflict marks"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := parse("charts/stem.json", []byte(test.file)).(Chart)
			if c.State != test.state || !strings.Contains(c.Problem, test.problem) || (c.Problem == "") != (test.problem == "") {
				t.Errorf("state %d, problem %q", c.State, c.Problem)
			}
			if c.State == Read && c.SQL != "SELECT 1" {
				t.Errorf("SQL %q", c.SQL)
			}
		})
	}
}

// A later version's keys come back at every depth, after this version's own, byte for byte as a later version that
// adds its keys at the end wrote them.
func TestUnknownKeysAreKept(t *testing.T) {
	t.Parallel()
	const later = `{
  "dbselect": 1,
  "title": "Revenue",
  "sql": [
    "SELECT 1"
  ],
  "type": "bar",
  "x": "month",
  "y": [
    "a",
    "b"
  ],
  "columns": [
    {
      "column": "a",
      "rightAxis": true,
      "dash": [
        1,
        2.50
      ]
    }
  ],
  "leftAxis": {
    "min": 0,
    "grid": false
  },
  "description": "What <we> earn & owe",
  "big": 12345678901234567890
}
`
	c := parse("charts/a.json", []byte(later)).(Chart)
	if c.State != Read {
		t.Fatal(c.Problem)
	}
	same, err := chartBytes(c.Chart, "", "", []byte(later))
	if err != nil || string(same) != later {
		t.Errorf("wrote\n%s\n%v", same, err)
	}
	c.Title, c.Columns = "Income", append([]config.ChartColumn{{Column: "b", Type: "line"}}, c.Columns...)
	got, err := chartBytes(c.Chart, "", "", []byte(later))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(later, `"Revenue"`, `"Income"`, 1)
	want = strings.Replace(want, "\"columns\": [\n", "\"columns\": [\n    {\n      \"column\": \"b\",\n      \"type\": \"line\"\n    },\n", 1)
	if string(got) != want {
		t.Errorf("wrote\n%s\nwant\n%s", got, want)
	}
}

func TestStem(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Monthly revenue":           "monthly-revenue",
		"Q3: revenue/costs":         "q3-revenue-costs",
		"  --Spaces--  ":            "spaces",
		"../../etc/passwd":          "etc-passwd",
		"CON":                       "con-query",
		"lpt1":                      "lpt1-query",
		"Umsätze":                   "umsätze",
		"Umsa\u0308tze":             "umsätze",
		"売上":                        "売上",
		"!?":                        "",
		strings.Repeat("long ", 40): strings.TrimSuffix(strings.Repeat("long-", 12), "-"),
	} {
		got, err := stemOf(name, "query")
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%q is %q, %v, want %q", name, got, err, want)
		}
		if got != "" && unportable(got+queryExt) != "" {
			t.Errorf("%q cannot be a file everywhere: %s", got, unportable(got+queryExt))
		}
	}
}
