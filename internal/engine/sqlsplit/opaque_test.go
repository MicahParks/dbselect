package sqlsplit

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode"
)

// TestOpaque holds the reading of comments, strings, and quoted names to the cases the window's own reader is held to
// (frontend/app/editor/reading.test.ts), so what is colored as a comment is one.
func TestOpaque(t *testing.T) {
	syntaxes := map[string]Syntax{
		"PostgreSQL": PostgreSQL, "MySQL": MySQL, "MariaSQL": MySQL, "SQLite": SQLite, "MSSQL": TSQL, "PLSQL": Oracle, "ClickHouse": ClickHouse,
		"Trino": Trino, "Firebird": Firebird, "PartiQL": {}, "Elasticsearch": Elasticsearch, "OpenSearch": OpenSearch,
	}
	data, err := os.ReadFile("../testdata/opaque.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, Dialect, SQL, Code string }
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tt := range cases {
		t.Run(tt.Name+" "+tt.Dialect, func(t *testing.T) {
			syntax, ok := syntaxes[tt.Dialect]
			if !ok {
				t.Fatalf("no syntax for %s", tt.Dialect)
			}
			r := []rune(tt.SQL)
			var code strings.Builder
			for i := 0; i < len(r); {
				next := skipOpaque(r, i, syntax)
				switch {
				case next > i+1:
					code.WriteString("·")
				case r[i] == '_' || unicode.IsLetter(r[i]):
					next = wordEnd(r, i, syntax)
					code.WriteString(string(r[i:next]))
				default:
					next = i + 1
					code.WriteRune(r[i])
				}
				i = next
			}
			if got := code.String(); got != tt.Code {
				t.Errorf("code = %q, want %q", got, tt.Code)
			}
		})
	}
}

func TestHidesCode(t *testing.T) {
	for name, tt := range map[string]struct {
		sql    string
		syntax Syntax
		want   bool
	}{
		"MySQL's comment":                    {sql: "SELECT 1 /*!50000 , 2 */", syntax: MySQL, want: true},
		"MariaDB's comment":                  {sql: "SELECT 1 /*M! , 2 */", syntax: MySQL, want: true},
		"TiDB's comment":                     {sql: "SELECT 1 /*T! , 2 */", syntax: MySQL, want: true},
		"TiDB's comment of a feature":        {sql: "SELECT 1 /*T![ttl] , 2 */", syntax: MySQL, want: true},
		"one in a string":                    {sql: "SELECT '/*! a */', `/*! b */`", syntax: MySQL},
		"another database's":                 {sql: "SELECT 1 /*! , 2 */", syntax: PostgreSQL},
		"a carriage return alone":            {sql: "SELECT 1 -- a\r; DELETE FROM b", syntax: PostgreSQL, want: true},
		"a carriage return alone in T-SQL":   {sql: "SELECT 1 -- a\rDELETE FROM b", syntax: TSQL, want: true},
		"one with a line feed":               {sql: "SELECT 1 -- a\r\n, 2 --\r\n", syntax: PostgreSQL},
		"one that ends the text":             {sql: "SELECT 1 -- a\r", syntax: PostgreSQL},
		"one outside a comment":              {sql: "SELECT 1\r, 2 -- a", syntax: PostgreSQL},
		"one after a string that holds more": {sql: "SELECT E'\\' -- ', 2 -- a\r, 3", syntax: PostgreSQL, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := HidesCode(tt.sql, tt.syntax); got != tt.want {
				t.Errorf("HidesCode = %v, want %v", got, tt.want)
			}
		})
	}
}
