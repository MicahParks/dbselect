package postgres

import (
	"context"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestFindsShown finds the row of each value, and no other, by the text a result shows of it.
func TestFindsShown(t *testing.T) {
	const table = "finds_shown"
	tests := map[string]struct {
		declared, value, other string
		// keyed is a type a key may hold.
		keyed bool
	}{
		"json":                       {declared: "json", value: `'{"a": 1,  "b": [null]}'`, other: `'{"a": 1}'`},
		"a list of json":             {declared: "json[]", value: `ARRAY['{"a": 1}'::json]`, other: `'{}'`},
		"xml":                        {declared: "xml", value: "'<a>1</a>'", other: "'<a/>'"},
		"a path in JSON":             {declared: "jsonpath", value: "'$.a[*]'", other: "'$.b'"},
		"a point":                    {declared: "point", value: "'(1.5,-2)'", other: "'(1,2)'"},
		"a polygon":                  {declared: "polygon", value: "'((0,0),(1,1),(1,0))'", other: "'((0,0),(2,2),(2,0))'"},
		"a box beside one as large":  {declared: "box", value: "'(1,1),(0,0)'", other: "'(3,3),(2,2)'"},
		"a circle beside one":        {declared: "circle", value: "'<(0,0),1>'", other: "'<(5,5),1>'"},
		"a path beside one as long":  {declared: "path", value: "'((0,0),(1,1))'", other: "'((5,5),(6,6))'"},
		"a table's name":             {declared: "regclass", value: "'pg_class'", other: "'pg_type'", keyed: true},
		"a type's name":              {declared: "regtype", value: "'integer'", other: "'text'", keyed: true},
		"a segment beside one near":  {declared: "lseg", value: "'[(0,0),(1,1)]'", other: "'[(0,0),(1,1.0000001)]'"},
		"a list of segments":         {declared: "lseg[]", value: "ARRAY['[(0,0),(1,1)]'::lseg]", other: "'{}'"},
		"a composite":                {declared: `"Finds Pair"`, value: `ROW(1, 'a, b')`, other: `ROW(1, 'b')`, keyed: true},
		"a composite with a NULL":    {declared: `"Finds Pair"`, value: `ROW(1, NULL)`, other: `ROW(NULL, NULL)`, keyed: true},
		"a domain over a composite":  {declared: "finds_domain", value: `ROW(1, 'a')`, other: `ROW(2, 'a')`},
		"a list of composites":       {declared: `"Finds Pair"[]`, value: `ARRAY[ROW(1, 'a')::"Finds Pair"]`, other: `'{}'`},
		"a number with zeros at end": {declared: "numeric", value: "1.50", other: "1.51", keyed: true},
	}
	eachServer(t, func(t *testing.T, url string) {
		db := openDB(t, url)
		ctx := t.Context()
		do := func(t *testing.T, statements ...string) {
			t.Helper()
			for _, sql := range statements {
				if _, err := db.pool.Exec(ctx, sql); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
		}
		drop := "DROP TABLE IF EXISTS " + table + `; DROP DOMAIN IF EXISTS finds_domain; DROP TYPE IF EXISTS "Finds Pair"`
		do(t, drop, `CREATE TYPE "Finds Pair" AS (n int, "a text" text)`, `CREATE DOMAIN finds_domain AS "Finds Pair"`)
		t.Cleanup(func() { _, _ = db.pool.Exec(context.WithoutCancel(ctx), drop) })
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				key := ""
				if tt.keyed {
					key = " PRIMARY KEY"
				}
				do(t, "DROP TABLE IF EXISTS "+table, "CREATE TABLE "+table+" (v "+tt.declared+key+", n int)", "INSERT INTO "+table+" VALUES ("+tt.value+", 1), ("+tt.other+", 2)")
				rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: "public", Name: table, Limit: 10, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("n")}.Build()}})
				if err != nil {
					t.Fatal(err)
				}
				v := rows.GetRows()[0].GetCells()[0]
				for what, f := range map[string]*dbselectv1.ColumnFilter{
					"equals":    dbselectv1.ColumnFilter_builder{Column: new("v"), Equals: new(v.GetText())}.Build(),
					"is one of": dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: []string{v.GetText()}}.Build()}.Build(),
				} {
					filters := []*dbselectv1.ColumnFilter{f}
					if n, err := db.Count(ctx, "public", table, filters, ""); err != nil || n != 1 {
						t.Errorf("%s %q counts %d, err = %v", what, v.GetText(), n, err)
					}
					found, _, err := db.Rows(ctx, engine.RowsParams{Schema: "public", Name: table, Limit: 10, Filters: filters})
					if err != nil || len(found.GetRows()) != 1 || found.GetRows()[0].GetCells()[1].GetText() != "1" {
						t.Errorf("%s %q finds %v, err = %v", what, v.GetText(), found.GetRows(), err)
					}
				}
				if !tt.keyed {
					return
				}
				keys := []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{v}}.Build()}
				if _, err := db.PreviewDelete(ctx, "public", table, keys); err != nil {
					t.Errorf("found by its key in a cascade: %v", err)
				}
				stmts, err := db.Plan(ctx, "public", table, engine.Changes{Deletes: keys})
				if err == nil {
					err = db.Apply(ctx, stmts)
				}
				if err != nil {
					t.Errorf("found by its key: %v", err)
				}
			})
		}
	})
}
