package postgres

import (
	"fmt"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// A type's owner may cast it to text without a word, as some do for an ORM. Two values of the type are then compared as
// it, or as texts, and PostgreSQL refuses to choose where neither is a literal. Where the cast runs a function, that is
// another login's, and a filter or an edit by the column is not to run it.
func TestImplicitCast(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, url string) {
		db := openDB(t, url)
		must := func(sql string) {
			t.Helper()
			if _, err := db.pool.Exec(t.Context(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		for how, with := range map[string]string{"by its text": "INOUT", "by a function": "FUNCTION %s.tells(%s.%s)"} {
			t.Run(how, func(t *testing.T) {
				const schema = "casts"
				must("DROP SCHEMA IF EXISTS casts CASCADE")
				must("CREATE SCHEMA casts")
				must("CREATE TYPE casts.mood AS ENUM ('sad', 'ok', 'glad')")
				must("CREATE TYPE casts.pair AS (x int, y int)")
				must("CREATE TYPE casts.span AS RANGE (subtype = int4)")
				must("CREATE DOMAIN casts.feeling AS casts.mood")
				for _, name := range []string{"mood", "pair", "span", "_mood"} {
					must("CREATE FUNCTION casts.tells(casts." + name + ") RETURNS text IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RAISE EXCEPTION ''the cast ran''; END'")
					with := with
					if strings.Contains(with, "%") {
						with = fmt.Sprintf(with, schema, schema, name)
					}
					must("CREATE CAST (casts." + name + " AS text) WITH " + with + " AS IMPLICIT")
				}
				must("CREATE TABLE casts.t (id int PRIMARY KEY, mood casts.mood, pair casts.pair, span casts.span, feeling casts.feeling, moods casts.mood[], n int)")
				must("INSERT INTO casts.t VALUES (1, 'sad', '(1,2)', '[1,2)', 'sad', '{sad}', 0), (2, 'ok', '(3,4)', '[3,4)', 'ok', '{ok}', 0), (3, 'glad', '(5,6)', '[5,6)', 'glad', '{glad}', 0), (4, NULL, NULL, NULL, NULL, NULL, 0)")
				for column, values := range map[string][]string{"mood": {"sad", "ok"}, "pair": {"(1,2)", "(3,4)"}, "span": {"[1,2)", "[3,4)"}, "feeling": {"sad", "ok"}, "moods": {"{sad}", "{ok}"}} {
					filter := func(f dbselectv1.ColumnFilter_builder) *dbselectv1.ColumnFilter {
						f.Column = new(column)
						return f.Build()
					}
					for name, f := range map[string]struct {
						filter *dbselectv1.ColumnFilter
						found  uint64
					}{
						"one of two":   {filter(dbselectv1.ColumnFilter_builder{In: dbselectv1.ValueSet_builder{Values: values}.Build()}), 2},
						"one of one":   {filter(dbselectv1.ColumnFilter_builder{In: dbselectv1.ValueSet_builder{Values: values[:1]}.Build()}), 1},
						"equal":        {filter(dbselectv1.ColumnFilter_builder{Equals: new(values[0])}), 1},
						"holds a text": {filter(dbselectv1.ColumnFilter_builder{Contains: new(values[0])}), 1},
					} {
						if n, err := db.Count(t.Context(), schema, "t", []*dbselectv1.ColumnFilter{f.filter}, ""); err != nil || n != f.found {
							t.Errorf("%s, %s: counted %d, %v", column, name, n, err)
						}
					}
					if found, _, err := db.DistinctValues(t.Context(), schema, "t", column, 10); err != nil || len(found) != 4 {
						t.Errorf("%s has the values %v, %v", column, found, err)
					}
				}
			})
		}
	})
}
