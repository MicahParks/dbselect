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
