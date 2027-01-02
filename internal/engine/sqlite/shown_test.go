package sqlite

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestShownAlike finds the rows of a column that holds values of every class by what a result shows of each: a filter
// finds all that are shown so, and a key its one row, or none where another is shown as it is.
func TestShownAlike(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()
	tests := map[string]struct {
		declared string
		values   []string
		// beside are texts that find a row shown as another.
		beside map[string]string
	}{
		"text":    {declared: "TEXT", values: []string{`'\x00ff'`, "x'00ff'", "x'41'", "'A'", "x''", "''", `'\x'`, "x'e9'", "CAST(x'e9' AS TEXT)", "'plain'"}},
		"a date":  {declared: "DATE", values: []string{"'2026-01-31'", "x'00ff'", "9e999", "'Inf'", "2460000.5", "x''", "''"}},
		"a whole": {declared: "INT", values: []string{"1", "x'31'", `'\x31'`, "9e999", "'Inf'", "-9e999", "'-Inf'", "2.5", "'n/a'", "x''", "''"}},
		"no type": {values: []string{"1", "'1'", "x'31'", "2.0", "'2.0'", "'2'", "1e23", "'1.0e+23'", "9e999", "'Inf'", "x''", "''", "'1.50'", "1.5", `'\x31'`}},
		"bytes": {
			declared: "BLOB", values: []string{"5", "'5'", "x'05'", "'hello'", "x'68'", "'1.50'", "1.5", "2.0", "'2'", "x''", "'{\"a\": 1}'", "1e23", "9e999", "x'42'", "42", `'\x05'`, "'abcd'"},
			beside: map[string]string{"42": `\x42`},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			made := []string{"DROP TABLE IF EXISTS alike_shown", "CREATE TABLE alike_shown (v " + tt.declared + " NOT NULL PRIMARY KEY, n INTEGER)"}
			for i, v := range tt.values {
				made = append(made, "INSERT INTO alike_shown VALUES ("+v+", "+strconv.Itoa(i+1)+")")
			}
			enginetest.ExecCommitted(t, db, made...)
			read := func(filters ...*dbselectv1.ColumnFilter) map[string]string {
				t.Helper()
				rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: Schema, Name: "alike_shown", Limit: 100, Filters: filters})
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]string{}
				for _, row := range rows.GetRows() {
					out[row.GetCells()[1].GetText()] = row.GetCells()[0].GetText()
				}
				return out
			}
			shown := read()
			if len(shown) != len(tt.values) {
				t.Fatalf("%d rows", len(shown))
			}
			listed, _, err := db.DistinctValues(ctx, Schema, "alike_shown", "v", 100)
			if err != nil {
				t.Fatal(err)
			}
			counts, rows := map[string]int{}, map[string]int{}
			for _, v := range listed {
				if _, twice := counts[v.GetValue().GetText()]; twice {
					t.Errorf("%q is listed twice", v.GetValue().GetText())
				}
				counts[v.GetValue().GetText()] = int(v.GetCount())
			}
			for _, text := range shown {
				rows[text]++
			}
			if !maps.Equal(counts, rows) {
				t.Errorf("the values are listed as %v, want %v", counts, rows)
			}
			for n, text := range shown {
				var alike []string
				for other, as := range shown {
					if also, ok := tt.beside[text]; as == text || ok && as == also {
						alike = append(alike, other)
					}
				}
				slices.Sort(alike)
				for what, f := range map[string]*dbselectv1.ColumnFilter{
					"equals":    dbselectv1.ColumnFilter_builder{Column: new("v"), Equals: new(text)}.Build(),
					"is one of": dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: []string{"other", text}}.Build()}.Build(),
				} {
					var found []string
					for other := range read(f) {
						found = append(found, other)
					}
					if slices.Sort(found); !slices.Equal(found, alike) {
						t.Errorf("%s %q finds the rows %v, want %v", what, text, found, alike)
					}
				}

				i, _ := strconv.Atoi(n)
				stored := "the value " + tt.values[i-1]
				key := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
				update := engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key, Changes: []*dbselectv1.CellChange{change("n", cell("1"+n+"00"))}}.Build()}}
				_, _, err := commit(ctx, db, "alike_shown", update)
				now := read()
				switch _, changed := now["1"+n+"00"]; {
				case len(alike) > 1 && (err == nil || changed):
					t.Errorf("%s: an edit of one row ran for the %d shown %q, %v", stored, len(alike), text, err)
				case len(alike) > 1 && !strings.Contains(err.Error(), "instead of one"):
					t.Errorf("%s: %v", stored, err)
				case len(alike) == 1 && (err != nil || now["1"+n+"00"] != text || len(now) != len(shown) || now[n] != ""):
					t.Errorf("%s: an edit by the key %q: %v, %v", stored, text, err, now)
				}
				enginetest.ExecCommitted(t, db, made...)
				deletes := engine.Changes{Deletes: []*dbselectv1.RowKey{key}}
				reached, _, _, err := db.ApplyCascade(ctx, Schema, "alike_shown", deletes)
				switch _, left := read()[n]; {
				case len(alike) > 1 && (err == nil || !left):
					t.Errorf("%s: a delete in cascade of one row ran for the %d shown %q: %v", stored, len(alike), text, err)
				case len(alike) == 1 && (err != nil || reached != 1 || left):
					t.Errorf("%s: a delete in cascade by the key %q: %d rows, %v", stored, text, reached, err)
				}
				enginetest.ExecCommitted(t, db, made...)
			}
		})
	}
}
