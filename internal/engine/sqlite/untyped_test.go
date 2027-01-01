package sqlite

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestKeepsKind writes each value back by the text a result shows of it: it is stored as it was, and found.
func TestKeepsKind(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()
	one := func(t *testing.T, sql string) string {
		t.Helper()
		var out string
		if err := db.db.QueryRowContext(ctx, sql).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	do := func(t *testing.T, statements ...string) {
		t.Helper()
		for _, sql := range statements {
			if _, err := db.db.ExecContext(ctx, sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	const kind = "typeof(v) || ' ' || quote(v)"
	tests := map[string]struct {
		declared, value string
		// shown is the value in the statement an edit shows.
		shown string
	}{
		"a whole number":             {value: "42", shown: "42"},
		"the largest":                {value: "9223372036854775807", shown: "9223372036854775807"},
		"a decimal":                  {value: "1.5", shown: "1.5"},
		"a whole real":               {value: "2.0", shown: "2.0"},
		"a real with 17 digits":      {value: "0.1 + 0.2", shown: "0.30000000000000004"},
		"a real with an exponent":    {value: "1e23", shown: "1.0e+23"},
		"text":                       {value: "'it''s'", shown: "'it''s'"},
		"text with a leading zero":   {value: "'007'", shown: "'007'"},
		"text of a decimal":          {value: "'1.50'", shown: "'1.50'"},
		"text past the largest":      {value: "'9223372036854775808'", shown: "'9223372036854775808'"},
		"empty text":                 {value: "''", shown: "''"},
		"an infinity":                {declared: "REAL", value: "9e999", shown: "9e999"},
		"a negative infinity":        {declared: "NUMERIC", value: "-9e999", shown: "-9e999"},
		"empty text in a text":       {declared: "TEXT", value: "''", shown: "''"},
		"digits in a text":           {declared: "TEXT", value: "'42'", shown: "'42'"},
		"a real's digits in a text":  {declared: "TEXT", value: "'1.0'", shown: "'1.0'"},
		"a whole number in a number": {declared: "INTEGER", value: "42", shown: "42"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			do(t, "DROP TABLE IF EXISTS kinds", "CREATE TABLE kinds (v "+tt.declared+" NOT NULL PRIMARY KEY, n INTEGER)", "INSERT INTO kinds VALUES ("+tt.value+", 1)")
			want := one(t, "SELECT "+kind+" FROM kinds")
			rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: Schema, Name: "kinds", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			v := rows.GetRows()[0].GetCells()[0]
			if v.GetIsNull() {
				t.Fatal("it is shown as NULL")
			}

			values, _, err := db.DistinctValues(ctx, Schema, "kinds", "v", 10)
			if err != nil || len(values) != 1 || values[0].GetValue().GetIsNull() || values[0].GetValue().GetText() != v.GetText() {
				t.Errorf("distinct values %v, err = %v, want %q", values, err, v.GetText())
			}
			for what, f := range map[string]*dbselectv1.ColumnFilter{
				"equals":    dbselectv1.ColumnFilter_builder{Column: new("v"), Equals: new(v.GetText())}.Build(),
				"is one of": dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: []string{"other", v.GetText()}}.Build()}.Build(),
			} {
				if n, err := db.Count(ctx, Schema, "kinds", []*dbselectv1.ColumnFilter{f}, ""); err != nil || n != 1 {
					t.Errorf("%s %q finds %d, err = %v", what, v.GetText(), n, err)
				}
			}

			byKey := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{v}}.Build()
			if _, _, err := commit(ctx, db, "kinds", engine.Changes{Deletes: []*dbselectv1.RowKey{byKey}}); err != nil {
				t.Fatalf("found by its key: %v", err)
			}
			_, shown, err := commit(ctx, db, "kinds", engine.Changes{Inserts: []*dbselectv1.NewRow{
				dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: new("v"), Value: v}.Build()}}.Build(),
			}})
			if err != nil {
				t.Fatal(err)
			}
			if got := one(t, "SELECT "+kind+" FROM kinds"); got != want {
				t.Errorf("inserted as %s, was %s", got, want)
			}
			if w := `INSERT INTO "main"."kinds" ("v") VALUES (` + tt.shown + `);`; shown != w {
				t.Errorf("shown as %s, want %s", shown, w)
			}

			do(t, "DELETE FROM kinds")
			imported, err := db.BeginImport(ctx, Schema, "kinds", []string{"v"})
			if err != nil {
				t.Fatal(err)
			}
			if err := imported.Insert(ctx, []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{v}}.Build()}); err != nil {
				t.Fatal(err)
			}
			if err := imported.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if got := one(t, "SELECT "+kind+" FROM kinds"); got != want {
				t.Errorf("imported as %s, was %s", got, want)
			}
		})
	}
}
