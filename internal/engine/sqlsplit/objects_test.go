package sqlsplit

import (
	"slices"
	"testing"
)

func TestCutWord(t *testing.T) {
	tests := map[string]struct {
		sql, before, after string
		found              bool
	}{
		"view":     {sql: "CREATE VIEW v AS SELECT 1", before: "CREATE VIEW v ", after: " SELECT 1", found: true},
		"columns":  {sql: "CREATE VIEW v (a AS b) AS SELECT 1", before: "CREATE VIEW v (a AS b) ", after: " SELECT 1", found: true},
		"quoted":   {sql: `CREATE VIEW "as" /* as */ AS x`, before: `CREATE VIEW "as" /* as */ `, after: " x", found: true},
		"bracket":  {sql: "CREATE VIEW [as] AS x", before: "CREATE VIEW [as] ", after: " x", found: true},
		"not word": {sql: "CREATE VIEW vas", before: "CREATE VIEW vas"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			before, after, found := CutWord(tc.sql, TSQL, "AS")
			if before != tc.before || after != tc.after || found != tc.found {
				t.Errorf("CutWord = %q, %q, %v", before, after, found)
			}
		})
	}
}

// TestWordsAfterNumber finds the word that a server reads right after a number, where none needs a space between them.
func TestWordsAfterNumber(t *testing.T) {
	tests := map[string]struct {
		sql    string
		syntax Syntax
		want   []string
	}{
		"an exponent":           {sql: "SELECT 1e5INTO OUTFILE '/x'", syntax: MySQL, want: []string{"SELECT", "INTO", "OUTFILE"}},
		"a signed one":          {sql: "SELECT 1E-5INTO t", syntax: PostgreSQL, want: []string{"SELECT", "INTO", "t"}},
		"after a point":         {sql: "SELECT 1.e5INTO @x", syntax: MySQL, want: []string{"SELECT", "INTO", "x"}},
		"a fraction's":          {sql: "SELECT .5e5INTO @x", syntax: MySQL, want: []string{"SELECT", "INTO", "x"}},
		"another statement":     {sql: "SELECT n=1e5DELETE t", syntax: TSQL, want: []string{"SELECT", "n", "DELETE", "t"}},
		"an exponent of none":   {sql: "SELECT n=1eINTO t", syntax: TSQL, want: []string{"SELECT", "n", "INTO", "t"}},
		"hexadecimal":           {sql: "SELECT n=0x41INTO t", syntax: TSQL, want: []string{"SELECT", "n", "INTO", "t"}},
		"hexadecimal of none":   {sql: "SELECT n=0xINTO t", syntax: TSQL, want: []string{"SELECT", "n", "INTO", "t"}},
		"a name of a digit":     {sql: "SELECT * FROM 2eggs", syntax: MySQL, want: []string{"SELECT", "FROM", "eggs"}},
		"a name with an e":      {sql: "SELECT a1e5into FROM t1.e5", syntax: MySQL, want: []string{"SELECT", "a1e5into", "FROM", "t1", "e5"}},
		"numbers with no words": {sql: "SELECT 1e5, 0x41, 1.5E+3", syntax: PostgreSQL, want: []string{"SELECT"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Words(tt.sql, tt.syntax, 99); !slices.Equal(got, tt.want) {
				t.Errorf("Words(%q) = %q, want %q", tt.sql, got, tt.want)
			}
		})
	}
}

func TestWords(t *testing.T) {
	got := Words("CREATE /* x */ DEFINER = `a`@`%` TRIGGER t AFTER", MySQL, 4)
	if want := []string{"CREATE", "DEFINER", "TRIGGER", "t"}; !slices.Equal(got, want) {
		t.Errorf("Words = %q, want %q", got, want)
	}
}
