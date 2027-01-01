package sqlserver

import "testing"

func TestViewHead(t *testing.T) {
	for name, test := range map[string]struct{ definition, want string }{
		"none":               {"CREATE VIEW dbo.v AS SELECT 1 AS a", ""},
		"columns":            {"CREATE VIEW dbo.v (one, [two )]) AS SELECT 1, 2", " ([one], [two )])"},
		"options":            {"create view [v] with schemabinding, view_metadata as select 1 a", " WITH SCHEMABINDING, VIEW_METADATA"},
		"both, and comments": {"CREATE VIEW v -- AS\n (a /* , b */) WITH SCHEMABINDING AS WITH x AS (SELECT 1 a) SELECT a FROM x", " ([a]) WITH SCHEMABINDING"},
		"no view":            {"SELECT 1", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := viewHead(viewParts(test.definition)); got != test.want || err != nil {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestBatch(t *testing.T) {
	for name, test := range map[string]struct{ sql, want string }{
		"as it is":                       {"CREATE VIEW v AS\nSELECT 'it''s' AS a -- go\n", "CREATE VIEW v AS\nSELECT 'it''s' AS a -- go"},
		"a batch's end":                  {"CREATE VIEW v AS SELECT 1 AS\ngo", "EXEC (N'CREATE VIEW v AS SELECT 1 AS\n' + N'go');"},
		"a command, and a word like one": {"SELECT 'a'\n  :r b\nexits", "EXEC (N'SELECT ''a''\n' + N'  :r b\n' + N'exits');"},
		"a word like one":                {"SELECT 1 AS a,\nexits", "SELECT 1 AS a,\nexits"},
		"a variable":                     {"SELECT '$(x)'", "EXEC (N'SELECT ''$' + N'(x)''');"},
		"a line break a literal drops": {
			"SELECT 1 /* a\\\nb\\\r\n!!c */",
			"EXEC (N'SELECT 1 /* a\\\\\n' + N'\n' + N'b\\\\\r\n' + N'\r\n' + N'!!c */');",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := batch(test.sql); got != test.want {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}
