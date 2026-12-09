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

func TestWords(t *testing.T) {
	got := Words("CREATE /* x */ DEFINER = `a`@`%` TRIGGER t AFTER", MySQL, 4)
	if want := []string{"CREATE", "DEFINER", "TRIGGER", "t"}; !slices.Equal(got, want) {
		t.Errorf("Words = %q, want %q", got, want)
	}
}
