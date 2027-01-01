package clickhouse

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestFindsShown writes each value back by the text a result shows of it, and finds it by that text.
func TestFindsShown(t *testing.T) {
	const table = "finds_shown"
	tests := map[string]struct {
		declared, value, shown string
		// kept is what an import keeps in its place: a file's own characters.
		kept string
		// beside are other values of the type, which stand before it in a set.
		beside []string
	}{
		"bytes in a String":                {declared: "String", value: "unhex('fffe00')", shown: `\xfffe00`, kept: `\xfffe00`, beside: []string{"a", "b"}},
		"bytes in a Nullable String":       {declared: "Nullable(String)", value: "unhex('ff')", shown: `\xff`, kept: `\xff`},
		"text that begins as bytes do":     {declared: "String", value: `'\\x41'`, shown: `\x41`},
		"bytes in a FixedString":           {declared: "FixedString(4)", value: "unhex('00ff0102')", shown: `\x00ff0102`},
		"bytes that zeros fill":            {declared: "FixedString(4)", value: "unhex('00ff')", shown: `\x00ff`},
		"bytes in a LowCardinality":        {declared: "LowCardinality(FixedString(2))", value: "unhex('ffff')", shown: `\xffff`},
		"text of four in a FixedString(4)": {declared: "FixedString(4)", value: `'\\xff'`, shown: `\xff`},
		"a NaN":                            {declared: "Float64", value: "nan", shown: "nan", beside: []string{"1", "2.5"}},
		"a float":                          {declared: "Float32", value: "0.1", shown: "0.1"},
		"a JSON":                           {declared: "JSON", value: `'{"a":1,"b":["x"]}'`, shown: `{"a":1,"b":["x"]}`},
		"a time past the year 2262":        {declared: "DateTime64(3, 'UTC')", value: "toDateTime64('2299-12-31 23:59:59.999', 3, 'UTC')", shown: "2299-12-31 23:59:59.999"},
		"a time before the year 1677":      {declared: "DateTime64(6, 'UTC')", value: "toDateTime64('1653-02-10 06:13:20.000001', 6, 'UTC')", shown: "1653-02-10 06:13:20.000001"},
		"times in an Array":                {declared: "Array(DateTime64(3, 'UTC'))", value: "[toDateTime64('2299-12-31 23:59:59.999', 3, 'UTC')]", shown: "['2299-12-31 23:59:59.999']"},
		"an Array":                         {declared: "Array(String)", value: "['a', 'b,c']", shown: "['a','b,c']", beside: []string{"[]", "['a']"}},
		"a Tuple":                          {declared: "Tuple(Int8, String)", value: "(1, 'a')", shown: "(1,'a')", beside: []string{"(2,'a')", "(3,'a')"}},
		"a Map":                            {declared: "Map(String, Int8)", value: "map('a', 1)", shown: "{'a':1}", beside: []string{"{}", "{'b':1}"}},
		"a Dynamic":                        {declared: "Dynamic", value: "'2026-01-01'::Date", shown: "2026-01-01", beside: []string{"1", "b"}},
		"a Variant":                        {declared: "Variant(Int64, String)", value: "'a'::String", shown: "a", beside: []string{"1", "b"}},
		"an interval":                      {declared: "IntervalDay", value: "toIntervalDay(-3)", shown: "-3"},
	}
	db := open(t, "native")
	ctx := t.Context()
	do := func(t *testing.T, sql string) {
		t.Helper()
		ran, err := run(ctx, db, engine.ExecParams{SQL: sql, MaxRows: 1})
		if err != nil || ran.failed() != nil {
			t.Fatalf("%s: %v %v", sql, err, ran.failed())
		}
	}
	do(t, "DROP TABLE IF EXISTS "+table)
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			do(t, "CREATE TABLE "+table+" (id Int32, v "+tt.declared+") ENGINE = MergeTree ORDER BY id")
			defer do(t, "DROP TABLE "+table)
			do(t, "INSERT INTO "+table+" SELECT 1, "+tt.value)
			holds := func(t *testing.T, id string) string {
				t.Helper()
				var out string
				if err := db.db.QueryRowContext(ctx, "SELECT hex(toString(v)) FROM "+table+" WHERE id = "+id).Scan(&out); err != nil {
					t.Fatal(err)
				}
				return out
			}
			want := holds(t, "1")
			rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: table, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			v := rows.GetRows()[0].GetCells()[1]
			if v.GetText() != tt.shown {
				t.Fatalf("shown as %q, want %q", v.GetText(), tt.shown)
			}
			for what, f := range map[string]*dbselectv1.ColumnFilter{
				"equals":            dbselectv1.ColumnFilter_builder{Column: new("v"), Equals: new(v.GetText())}.Build(),
				"is one of several": dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: append(slices.Clone(tt.beside), v.GetText(), tt.shown)}.Build()}.Build(),
				"is one of":         dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: []string{v.GetText()}}.Build()}.Build(),
			} {
				if n, err := db.Count(ctx, "dbselect", table, []*dbselectv1.ColumnFilter{f}, ""); err != nil || n != 1 {
					t.Errorf("%s %q finds %d, err = %v", what, v.GetText(), n, err)
				}
			}
			stmts, err := db.Plan(ctx, "dbselect", table, engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
				dbselectv1.CellChange_builder{Column: new("id"), Value: cell("2")}.Build(), dbselectv1.CellChange_builder{Column: new("v"), Value: v}.Build(),
			}}.Build()}})
			if err == nil {
				err = db.Apply(ctx, stmts)
			}
			if err != nil {
				t.Errorf("inserted: %v", err)
			} else if got := holds(t, "2"); got != want {
				t.Errorf("inserted as %s, was %s", got, want)
			}
			if tt.kept != "" {
				want = strings.ToUpper(hexOf(tt.kept))
			}
			imported, err := db.BeginImport(ctx, "dbselect", table, []string{"id", "v"})
			if err != nil {
				t.Fatal(err)
			}
			if err = imported.Insert(ctx, []*dbselectv1.Row{row(cell("3"), v)}); err == nil {
				err = imported.Commit(ctx)
			}
			imported.Rollback()
			if err != nil {
				t.Errorf("imported: %v", err)
			} else if got := holds(t, "3"); got != want {
				t.Errorf("imported as %s, want %s", got, want)
			}
		})
	}
}

func hexOf(text string) string { return hex.EncodeToString([]byte(text)) }
