package engine

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestPartOrders(t *testing.T) {
	for name, test := range map[string]struct {
		columns    []string
		definition string
		want       []string
	}{
		"ascending":                 {[]string{"a", "b"}, "CREATE INDEX i ON s.t USING btree (a, b)", []string{"", ""}},
		"said to be ascending":      {[]string{"a"}, "CREATE INDEX i ON t (a ASC)", []string{""}},
		"descending":                {[]string{"a", "b"}, "CREATE INDEX i ON s.t USING btree (a DESC, b)", []string{"DESC", ""}},
		"where the empty ones go":   {[]string{"a"}, "CREATE INDEX i ON s.t USING btree (a DESC NULLS LAST)", []string{"DESC NULLS LAST"}},
		"a quoted name":             {[]string{`a "b" DESC`}, `CREATE INDEX i ON t ("a ""b"" DESC" desc)`, []string{"DESC"}},
		"a name in brackets":        {[]string{"a]b"}, "CREATE INDEX [i] ON [t] ([a]]b] DESC)", []string{"DESC"}},
		"a name in back quotes":     {[]string{"a"}, "KEY `i` (`a` DESC)", []string{"DESC"}},
		"part of a column":          {[]string{"a"}, "KEY `i` (`a`(20))", []string{"(20)"}},
		"a collation and a class":   {[]string{"a"}, `CREATE INDEX i ON t USING btree (a COLLATE "C" text_pattern_ops)`, []string{`COLLATE "C" TEXT_PATTERN_OPS`}},
		"an expression":             {[]string{"lower(a)"}, "CREATE INDEX i ON t USING btree (lower(a) DESC)", []string{"DESC"}},
		"a longer name than it is":  {[]string{"a"}, "CREATE INDEX i ON t (ab DESC)", []string{"DESC"}},
		"a definition there is not": {[]string{"a"}, "", []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			got := partOrders(dbselectv1.Index_builder{Columns: test.columns, Definition: new(test.definition)}.Build())
			if !slices.Equal(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestCommentLines(t *testing.T) {
	for name, test := range map[string]struct {
		text string
		want []string
	}{
		"one line":                    {"a", []string{"a"}},
		"every end of a line":         {"a\nb\rc\r\nd\u0085e\u2028f\u2029g\vh\fi", []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}},
		"what would hide or reorder":  {"a\x00b\u202ec\u200bd", []string{"a b c d"}},
		"an indent, and an empty one": {"\n\ta  \n\nb", []string{"\ta", "", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := commentLines(test.text); !slices.Equal(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestTerminated(t *testing.T) {
	for name, test := range map[string]struct{ sql, want string }{
		"none":                    {"SELECT 1 ", "SELECT 1;\n"},
		"its own":                 {"SELECT 1;", "SELECT 1;\n"},
		"after a comment":         {"SELECT 1 -- one", "SELECT 1 -- one\n;\n"},
		"after a comment's own":   {"SELECT 1 -- one;", "SELECT 1 -- one;\n;\n"},
		"after another comment":   {"SELECT 1 # one", "SELECT 1 # one\n;\n"},
		"a comment on a line ago": {"SELECT -- one\n1", "SELECT -- one\n1;\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Terminated(test.sql); got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestGivenName(t *testing.T) {
	key := func(kind dbselectv1.ConstraintKind, check string, columns ...string) *dbselectv1.ConstraintSpec {
		return dbselectv1.ConstraintSpec_builder{Kind: kind.Enum(), Check: new(check), Columns: columns}.Build()
	}
	unique, check := dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
	if got := GivenName("t", key(unique, "", "a", "b")); got != "UQ_t_a_b" {
		t.Errorf("got %q", got)
	}
	if one, two := GivenName("t", key(check, "a > 0")), GivenName("t", key(check, "a > 1")); one == two {
		t.Errorf("two checks are both %q", one)
	}
	long := strings.Repeat("é", 100)
	one, two := GivenName(long, key(unique, "", "a")), GivenName(long, key(unique, "", "b"))
	if one == two || len(one) > 128 || !strings.HasPrefix(one, "UQ_é") {
		t.Errorf("a long table's are %q and %q", one, two)
	}
}
