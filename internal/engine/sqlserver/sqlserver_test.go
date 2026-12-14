package sqlserver

import "testing"

func TestLoneQuery(t *testing.T) {
	tests := map[string]struct {
		query string
		want  bool
	}{
		"one":                        {query: "SELECT a FROM t", want: true},
		"a subquery":                 {query: "SELECT a FROM t WHERE b IN (SELECT b FROM u)", want: true},
		"a derived table":            {query: "SELECT a FROM (SELECT a FROM t) AS d", want: true},
		"a common table expression":  {query: "WITH c AS (SELECT a FROM t) SELECT a FROM c", want: true},
		"a union":                    {query: "SELECT a FROM t UNION SELECT a FROM u", want: true},
		"a union of all":             {query: "select a from t union all select a from u", want: true},
		"an except and an intersect": {query: "SELECT a FROM t EXCEPT SELECT a FROM u INTERSECT SELECT a FROM v", want: true},
		"the word in a string":       {query: "SELECT 'SELECT' FROM t", want: true},
		"the word as a name":         {query: "SELECT [select] FROM t", want: true},
		"the word in a comment":      {query: "SELECT a FROM t -- SELECT\n/* COMMIT */", want: true},
		"a statement's word in a string, a name, and a hint": {
			query: "SELECT 'COMMIT', [set] FROM t WITH (NOLOCK) ORDER BY a OFFSET 5 ROWS FETCH NEXT 5 ROWS ONLY OPTION (USE HINT('ENABLE_PARALLEL_PLAN_PREFERENCE'))",
			want:  true,
		},
		"a case":                 {query: "SELECT CASE WHEN a = 1 THEN 'x' ELSE 'y' END FROM t", want: true},
		"no query":               {query: "WAITFOR DELAY '00:00:01'", want: false},
		"two":                    {query: "SELECT a FROM t\nSELECT a FROM u", want: false},
		"two after a number":     {query: "SELECT 1 SELECT 2", want: false},
		"two after a union":      {query: "SELECT a FROM t UNION SELECT a FROM u SELECT 3", want: false},
		"two after a subquery":   {query: "SELECT a FROM t WHERE b IN (SELECT b FROM u) SELECT 3", want: false},
		"a commit after it":      {query: "SELECT a FROM t\nCOMMIT", want: false},
		"a rollback after it":    {query: "select a from t rollback transaction", want: false},
		"a setting after it":     {query: "SELECT a FROM t\nSET NOCOUNT ON", want: false},
		"a transaction begun":    {query: "SELECT a FROM t\nBEGIN TRANSACTION", want: false},
		"an impersonation ended": {query: "SELECT a FROM t\nREVERT", want: false},
		"a setting before it":    {query: "SET XACT_ABORT ON\nBEGIN TRANSACTION\nSELECT a FROM t", want: false},
		"a variable before it":   {query: "DECLARE @n int = 5\nSELECT a FROM t WHERE a > @n", want: false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := loneQuery(tt.query); got != tt.want {
				t.Errorf("loneQuery(%q) = %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}
