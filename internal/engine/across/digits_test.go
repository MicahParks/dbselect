package across

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// A number's digits are taken where they are compared as digits, and refused where SQLite would make a float of them.
func TestDigits(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", dump(t, "CREATE TABLE public.t (id integer, n numeric(30,4));\n\nCOPY public.t (id, n) FROM stdin;\n"+
		"1\t9007199254740993.5000\n2\t10.5000\n3\t9007199254740994.0000\n\\.\n"))
	c.add(t, "b", dump(t, "CREATE TABLE public.u (id integer, big bigint, m numeric(30,2));\n\nCOPY public.u (id, big, m) FROM stdin;\n"+
		"1\t9007199254740994\t9007199254740993.50\n2\t10\t10.50\n\\.\n"))
	const refused = "is a number's digits as text"
	tests := map[string]struct {
		sql  string
		rows []string
		want string
	}{
		"selected":                   {sql: `SELECT "n.text", t."n.text" AS d FROM a.t WHERE id = 1`, rows: []string{"9007199254740993.5000|9007199254740993.5000"}},
		"equal to a text":            {sql: `SELECT id FROM a.t WHERE "n.text" = '9007199254740993.5'`, rows: []string{"1"}},
		"the other way round":        {sql: `SELECT id FROM a.t WHERE '9007199254740993.5' <= t."n.text" AND id IS NOT NULL`, rows: []string{"1", "3"}},
		"equal to a number":          {sql: `SELECT id FROM a.t WHERE "n.text" = 10.5 OR -1 > "n.text"`, rows: []string{"2"}},
		"between and in":             {sql: `SELECT id FROM a.t WHERE "n.text" BETWEEN 10 AND '9007199254740993.5' AND "n.text" NOT IN ('10.5', 7, NULL) IS NULL`, rows: []string{"1"}},
		"two of them":                {sql: `SELECT t.id, u.id FROM a.t JOIN b.u ON t."n.text" = u."m.text"`, rows: []string{"1|1", "2|2"}},
		"between two of them":        {sql: `SELECT t.id FROM a.t, b.u WHERE u.id = 2 AND t."n.text" BETWEEN u."m.text" AND u."m.text"`, rows: []string{"2"}},
		"distinct from":              {sql: `SELECT t.id FROM a.t JOIN b.u USING (id) WHERE t."n.text" IS DISTINCT FROM u."m.text"`, rows: nil},
		"sorted, by its alias":       {sql: `SELECT id, "n.text" AS d FROM a.t ORDER BY d DESC LIMIT 1`, rows: []string{"3|9007199254740994.0000"}},
		"grouped":                    {sql: `SELECT "n.text", count(*) FROM a.t GROUP BY "n.text" ORDER BY "n.text" LIMIT 1`, rows: []string{"10.5000|1"}},
		"added":                      {sql: `SELECT decimal_sum("n.text") AS total, count(DISTINCT "n.text") FROM a.t`, rows: []string{"18014398509481998|3"}},
		"cast":                       {sql: `SELECT id FROM a.t WHERE CAST("n.text" AS REAL) > 11 AND CAST("n.text" AS REAL) * 2 > 5`, rows: []string{"1", "3"}},
		"a window's order":           {sql: `SELECT row_number() OVER (ORDER BY "n.text") FROM a.t WHERE id = 1`, rows: []string{"1"}},
		"in both of two":             {sql: `SELECT "n.text" FROM a.t EXCEPT SELECT "m.text" FROM b.u`, rows: []string{"9007199254740994.0000"}},
		"a parameter":                {sql: `SELECT id FROM a.t WHERE "n.text" = :n`, rows: []string{"1"}},
		"no digits at all":           {sql: `SELECT max(id) > 1, sum(id) s FROM b.u WHERE big > 5 AND id = 2 GROUP BY id ORDER BY s`, rows: []string{"1|2"}},
		"with an integer's":          {sql: `SELECT t.id, u.id FROM a.t JOIN b.u ON t."n.text" = u."big.text"`, rows: []string{"3|1"}},
		"with a number":              {sql: `SELECT t.id FROM a.t JOIN b.u ON u.big = t."n.text"`, want: refused},
		"with a number, before it":   {sql: `SELECT t.id FROM a.t JOIN b.u ON t."n.text" = u.big`, want: refused},
		"with a number of 17 digits": {sql: `SELECT id FROM a.t WHERE "n.text" = 9007199254740993.5`, want: refused},
		"with a sum":                 {sql: `SELECT id FROM a.t WHERE "n.text" = '9007199254740993' + 0.5`, want: refused},
		"in a sum":                   {sql: `SELECT id FROM a.t WHERE 1 + "n.text" = '11.5'`, want: refused},
		"in a function":              {sql: `SELECT max("n.text") FROM a.t`, want: refused},
		"in a subquery":              {sql: `SELECT id FROM b.u WHERE big IN (SELECT "n.text" FROM a.t)`, want: refused},
		"in a WITH":                  {sql: `WITH w AS (SELECT "n.text" AS d FROM a.t) SELECT * FROM w JOIN b.u ON d = big`, want: refused},
		"among others of a list":     {sql: `SELECT id FROM a.t WHERE "n.text" IN ('10.5', 9007199254740993.5)`, want: refused},
		"by its alias":               {sql: `SELECT u.id, "n.text" AS d FROM a.t, b.u WHERE d = big`, want: "d\" is a number's digits"},
		"beside a number":            {sql: `SELECT "n.text" FROM a.t UNION SELECT big FROM b.u`, want: "a number beside it in the other SELECT"},
		"under USING":                {sql: `SELECT 1 FROM a.t JOIN a.t AS o USING ("n.text")`, want: refused},
		"a sum of digits, compared":  {sql: `SELECT id FROM a.t GROUP BY id HAVING decimal_sum(n) > 100`, want: "decimal_sum() gives text"},
		"a sum of digits, sorted by": {sql: `SELECT id, decimal_sum(id) AS total FROM a.t GROUP BY id ORDER BY total`, want: "decimal_sum() gives text"},
		"half of a CASE":             {sql: `SELECT count(CASE "n.text" WHEN 1 THEN 1 END) FROM a.t`, want: refused},
		"a comparison's answer":      {sql: `SELECT t.id FROM a.t, b.u WHERE u.big = t."n.text" = '1'`, want: refused},
		"a BETWEEN's end":            {sql: `SELECT t.id FROM a.t, b.u WHERE u.big BETWEEN 1 AND t."n.text" = '1'`, want: refused},
		"a BETWEEN before it":        {sql: `SELECT id FROM a.t WHERE id BETWEEN 1 AND 2 AND "n.text" = '10.5'`, rows: []string{"2"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := with(t, c, engine.ExecParams{SQL: tt.sql, MaxRows: 100, CountAll: true, Parameters: []*dbselectv1.QueryParameter{
				dbselectv1.QueryParameter_builder{Name: proto.String("n"), Type: dbselectv1.ParameterType_PARAMETER_TYPE_TEXT.Enum(), Text: proto.String("9007199254740993.5")}.Build(),
			}})
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) || out.failed.GetPosition() == 0 && !strings.Contains(tt.want, "beside") {
					t.Errorf("%v at %d, rows %q", err, out.failed.GetPosition(), out.rows)
				}
				return
			}
			if err != nil || strings.Join(out.sorted(), "; ") != strings.Join(tt.rows, "; ") {
				t.Errorf("got %q, %v, want %q", out.rows, err, tt.rows)
			}
		})
	}
	number := dbselectv1.QueryParameter_builder{Name: proto.String("n"), Type: dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER.Enum(), Text: proto.String("9007199254740993.5")}.Build()
	if _, err := with(t, c, engine.ExecParams{SQL: `SELECT id FROM a.t WHERE "n.text" = :n`, MaxRows: 1, Parameters: []*dbselectv1.QueryParameter{number}}); err == nil || !strings.Contains(err.Error(), "give it the type Text") {
		t.Errorf("a parameter of 17 digits: %v", err)
	}
}

// A max() of moments is compared, and sorts, by the moment: +02 is before +00, and a half second after the whole.
func TestLatest(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", dump(t, "CREATE TABLE public.t (id integer, at timestamp with time zone, lo timestamp, key uuid, name text);\n\nCOPY public.t (id, at, lo, key, name) FROM stdin;\n"+
		"1\t2026-02-01 10:00:00+00\t2026-02-01 00:00:00\t6f9619ff-8b86-d011-b42d-00c04fc964ff\t2026-02-01\n"+
		"2\t2026-02-01 11:00:00+02\t2026-01-31 00:00:00\t6f9619ff-8b86-d011-b42d-00c04fc964fe\t2026-01-31\n\\.\n"))
	tests := map[string]struct {
		sql  string
		rows []string
	}{
		"by another offset":      {sql: `SELECT max(at) FROM a.t HAVING max(at) = '2026-02-01T12:00:00+02:00' AND '2026-02-01 09:00:00Z' = min(t.at)`, rows: []string{"2026-02-01 10:00:00+00"}},
		"by its day":             {sql: `SELECT max(lo) FROM a.t HAVING max(lo) > '2026-02-01'`},
		"by its day, equal":      {sql: `SELECT max(lo) FROM a.t HAVING max(lo) BETWEEN '2026-02-01' AND '2026-02-01'`, rows: []string{"2026-02-01 00:00:00"}},
		"sorted by":              {sql: `SELECT id FROM a.t GROUP BY id ORDER BY max(at) LIMIT 1`, rows: []string{"2"}},
		"sorted by its alias":    {sql: `SELECT id, max(at) AS last FROM a.t GROUP BY id ORDER BY last LIMIT 1`, rows: []string{"2|2026-02-01 11:00:00+02"}},
		"sorted by its place":    {sql: `SELECT max(at), id FROM a.t GROUP BY id ORDER BY 1 LIMIT 1`, rows: []string{"2026-02-01 11:00:00+02|2"}},
		"of an alias":            {sql: `SELECT max(x) FROM (SELECT at AS x FROM a.t) HAVING max(x) = '2026-02-01 12:00:00+02'`, rows: []string{"2026-02-01 10:00:00+00"}},
		"of a latest":            {sql: `WITH w AS (SELECT id, max(at) last FROM a.t GROUP BY id) SELECT min(last) FROM w HAVING min(last) = '2026-02-01 09:00:00Z'`, rows: []string{"2026-02-01 11:00:00+02"}},
		"in a window":            {sql: `SELECT id FROM (SELECT id, max(at) FILTER (WHERE id > 0) OVER (PARTITION BY id) AS last FROM a.t) WHERE last = '2026-02-01 09:00:00Z'`, rows: []string{"2"}},
		"in a named window":      {sql: `SELECT id FROM (SELECT id, max(at) OVER w AS last FROM a.t WINDOW w AS (PARTITION BY id)) WHERE last = '2026-02-01 09:00:00Z'`, rows: []string{"2"}},
		"of a subquery":          {sql: `SELECT id FROM a.t WHERE (SELECT max(at) FROM a.t) = '2026-02-01T10:00:00Z' AND '2026-02-01' < (SELECT at FROM a.t WHERE id = 2)`, rows: []string{"1", "2"}},
		"of a table's subquery":  {sql: `SELECT x.at FROM (SELECT at FROM a.t WHERE id = 2) AS x, (SELECT max(at) AS m FROM a.t) WHERE m > x.at`, rows: []string{"2026-02-01 11:00:00+02"}},
		"the later of two":       {sql: `SELECT id FROM a.t WHERE max(at, '2026-02-01 09:30:00Z') = '2026-02-01 11:30:00+02'`, rows: []string{"2"}},
		"of a UUID":              {sql: `SELECT max(key) = '{6F9619FF-8B86-D011-B42D-00C04FC964FF}' FROM a.t`, rows: []string{"1"}},
		"of a text":              {sql: `SELECT max(name) = '2026-02-01 00:00:00', max(name) AS at FROM a.t`, rows: []string{"0|2026-02-01"}},
		"with its own collation": {sql: `SELECT max(at) COLLATE NOCASE = '2026-02-01 12:00:00+02' FROM a.t`, rows: []string{"0"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := ask(t, c, tt.sql)
			if err != nil || strings.Join(out.rows, "; ") != strings.Join(tt.rows, "; ") {
				t.Errorf("got %q, %v, want %q", out.rows, err, tt.rows)
			}
		})
	}
	out, err := ask(t, c, `SELECT max(at), min( key ), max(lo) AS "last" FROM a.t`)
	if got := strings.Join(out.columns, "|"); err != nil || got != "max(at)|min( key )|last" {
		t.Errorf("the columns are called %q, %v", got, err)
	}
}
