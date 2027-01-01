package across

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// fixed resolves names of the connections a and b, whose tables are any.
type fixed struct {
	sources   map[string]*source
	relations map[string]*relation
}

func (f *fixed) connection(name string) *source { return f.sources[strings.ToLower(name)] }

func (f *fixed) relation(_ context.Context, parts []string) (*relation, error) {
	s := f.connection(parts[0])
	if s == nil || len(parts) < 2 || len(parts) > 3 {
		return nil, fmt.Errorf("no %s", strings.Join(parts, "."))
	}
	schema := "public"
	if len(parts) == 3 {
		schema = parts[1]
	}
	id := s.Name + "." + schema + "." + parts[len(parts)-1]
	if f.relations[id] == nil {
		f.relations[id] = &relation{source: s, schema: schema, name: parts[len(parts)-1], label: id}
	}
	return f.relations[id], nil
}

func TestResolve(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ sql, want string }{
		"an alias":           {"SELECT x.id FROM a.t x", `SELECT x.id FROM "dbselect_0" x`},
		"as an alias":        {"SELECT x.id FROM a.t AS x", `SELECT x.id FROM "dbselect_0" AS x`},
		"its own name":       {"SELECT t.id, a.t.id FROM a.t", `SELECT t.id, "t"."id" FROM "dbselect_0" AS "t"`},
		"a schema":           {"SELECT a.s.t.id FROM a.s.t", `SELECT "t"."id" FROM "dbselect_0" AS "t"`},
		"a star":             {"SELECT a.t.* FROM a.t", `SELECT "t".* FROM "dbselect_0" AS "t"`},
		"two of a name":      {"SELECT a.t.id, b.t.id FROM a.t, b.t", `SELECT "a.public.t"."id", "b.public.t"."id" FROM "dbselect_0" AS "a.public.t", "dbselect_1" AS "b.public.t"`},
		"two schemas":        {"SELECT a.s.t.id FROM a.s.t, a.r.t", `SELECT "a.s.t"."id" FROM "dbselect_0" AS "a.s.t", "dbselect_1" AS "a.r.t"`},
		"an alias of a name": {"SELECT t.id, a.t.id FROM a.t JOIN b.u t ON 1", `SELECT t.id, "a.public.t"."id" FROM "dbselect_0" AS "a.public.t" JOIN "dbselect_1" t ON 1`},
		"in a list":          {"SELECT 1 WHERE 1 IN a.t", `SELECT 1 WHERE 1 IN "dbselect_0"`},
		"in parentheses":     {"SELECT * FROM (a.t x JOIN b.u y ON x.i = y.i)", `SELECT * FROM ("dbselect_0" x JOIN "dbselect_1" y ON x.i = y.i)`},
		"a subquery":         {"SELECT (SELECT max(i) FROM b.u) FROM a.t", `SELECT (SELECT max(i) FROM "dbselect_0" AS "u") FROM "dbselect_1" AS "t"`},
		"a comment":          {"SELECT * FROM /* a.t */ a.t -- b.u", `SELECT * FROM /* a.t */ "dbselect_0" AS "t" -- b.u`},
		"a string":           {"SELECT 'FROM a.t' FROM a.t", `SELECT 'FROM a.t' FROM "dbselect_0" AS "t"`},
		"a name we use":      {"SELECT 1 AS dbselect_0 FROM a.t", `SELECT 1 AS dbselect_0 FROM "dbselect_t_0" AS "t"`},
		"extract's from":     {"SELECT substr(x, 1) FROM a.t WHERE p IS NOT DISTINCT FROM q", `SELECT substr(x, 1) FROM "dbselect_0" AS "t" WHERE p IS NOT DISTINCT FROM q`},
		"with":               {"WITH t AS (SELECT * FROM a.t) SELECT * FROM t JOIN b.u USING (i)", `WITH t AS (SELECT * FROM "dbselect_0" AS "a.public.t") SELECT * FROM t JOIN "dbselect_1" AS "u" USING (i)`},
		"with columns":       {"WITH RECURSIVE n(i) AS (SELECT 1 UNION SELECT i+1 FROM n WHERE i < 3), m AS MATERIALIZED (SELECT i FROM n) SELECT * FROM m, a.t", `WITH RECURSIVE n(i) AS (SELECT 1 UNION SELECT i+1 FROM n WHERE i < 3), m AS MATERIALIZED (SELECT i FROM n) SELECT * FROM m, "dbselect_0" AS "t"`},
		"quoted":             {`SELECT "a"."t"."I d" FROM "a"."t" ORDER BY "a"."t"."I d"`, `SELECT "t"."I d" FROM "dbselect_0" AS "t" ORDER BY "t"."I d"`},
		"a set after a from": {"SELECT i FROM a.t GROUP BY i, j ORDER BY i, j", `SELECT i FROM "dbselect_0" AS "t" GROUP BY i, j ORDER BY i, j`},
		"a function's rows":  {"SELECT * FROM a.t, json_each(a.t.j) e, b.u", `SELECT * FROM "dbselect_0" AS "t", json_each("t"."j") e, "dbselect_1" AS "u"`},
		"a union":            {"SELECT i FROM a.t WHERE i IN (1, 2) UNION ALL SELECT i FROM a.t", `SELECT i FROM "dbselect_0" AS "t" WHERE i IN (1, 2) UNION ALL SELECT i FROM "dbselect_0" AS "t"`},
		"not indexed":        {"SELECT * FROM a.t NOT INDEXED WHERE i", `SELECT * FROM "dbselect_0" AS "t" NOT INDEXED WHERE i`},
		"a window":           {"SELECT sum(i) OVER w FROM a.t WINDOW w AS (PARTITION BY j, k)", `SELECT sum(i) OVER w FROM "dbselect_0" AS "t" WINDOW w AS (PARTITION BY j, k)`},
		"wide characters":    {"SELECT 'é🦀', a.t.é FROM a.t", `SELECT 'é🦀', "t"."é" FROM "dbselect_0" AS "t"`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			by := &fixed{sources: map[string]*source{"a": {Source: Source{Name: "a"}}, "b": {Source: Source{Name: "b"}}}, relations: map[string]*relation{}}
			got, err := resolve(t.Context(), tt.sql, by)
			if err != nil {
				t.Fatal(err)
			}
			if got.sql != tt.want {
				t.Errorf("\n got %s\nwant %s", got.sql, tt.want)
			}
		})
	}
}
