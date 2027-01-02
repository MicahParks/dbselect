package engine

import (
	"errors"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestInsertSQL(t *testing.T) {
	tests := map[string]struct {
		dialect Dialect
		rel     string
		columns []string
		rows    int
		want    string
	}{
		"one row, numbered parameters": {
			dialect: numbered, rel: `"s"."t"`, columns: []string{"a", "b c"}, rows: 1,
			want: `INSERT INTO "s"."t" ("a", "b c") VALUES ($1, $2)`,
		},
		"several rows number their parameters on": {
			dialect: numbered, rel: `"t"`, columns: []string{"a", "b"}, rows: 3,
			want: `INSERT INTO "t" ("a", "b") VALUES ($1, $2), ($3, $4), ($5, $6)`,
		},
		"positional parameters": {
			dialect: positional, rel: "`t`", columns: []string{"a"}, rows: 2,
			want: "INSERT INTO `t` (`a`) VALUES (?), (?)",
		},
		"each value cast to its column's type": {
			dialect: strict, rel: `"t"`, columns: []string{"a", "b"}, rows: 2,
			want: `INSERT INTO "t" ("a", "b") VALUES (CAST(? AS type_of_a), CAST(? AS type_of_b)), (CAST(? AS type_of_a), CAST(? AS type_of_b))`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tt.dialect.InsertSQL(tt.rel, tt.columns, tt.rows); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestImportWidth(t *testing.T) {
	row := func(n int) *dbselectv1.Row {
		return dbselectv1.Row_builder{Cells: make([]*dbselectv1.Cell, n)}.Build()
	}
	tests := map[string]struct {
		rows    []*dbselectv1.Row
		wantRow uint64
	}{
		"a cell per column":   {rows: []*dbselectv1.Row{row(2), row(2)}},
		"no rows":             {},
		"a short row":         {rows: []*dbselectv1.Row{row(2), row(1)}, wantRow: 42},
		"a long row is first": {rows: []*dbselectv1.Row{row(3), row(2)}, wantRow: 41},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := ImportWidth(tt.rows, 2, 41)
			var refused *RowError
			if got := errors.As(err, &refused); got != (tt.wantRow != 0) {
				t.Fatalf("err = %v", err)
			}
			if refused != nil && refused.Row != tt.wantRow {
				t.Errorf("row = %d, want %d", refused.Row, tt.wantRow)
			}
		})
	}
}

// TestInsertRowsWhole writes the rows of one statement in one type, where a value is not its parameter alone.
func TestInsertRowsWhole(t *testing.T) {
	whole := func(param string) string { return "WHOLE(" + param + ")" }
	d := numbered.WithLoose(map[string]Loose{
		"lob": {Empty: "EMPTY()", Whole: whole},
		"day": {Whole: whole, Value: func(param, text string) string {
			if text == "-1" {
				return "BEFORE(" + param + ")"
			}
			return param
		}},
	})
	null := dbselectv1.Cell_builder{IsNull: new(true)}.Build()
	row := func(cells ...*dbselectv1.Cell) *dbselectv1.Row { return dbselectv1.Row_builder{Cells: cells}.Build() }
	tests := map[string]struct {
		rows []*dbselectv1.Row
		want string
	}{
		"values like any": {rows: []*dbselectv1.Row{row(cell("a"), cell("1")), row(null, null)}, want: "($1, $2), ($3, $4)"},
		"an empty one": {
			rows: []*dbselectv1.Row{row(cell(""), cell("1")), row(null, cell("2")), row(cell("a"), null)},
			want: "(WHOLE(CASE WHEN $1 IS NULL THEN EMPTY() END), $2), (WHOLE($3), $4), (WHOLE($5), $6)",
		},
		"one of its own": {
			rows: []*dbselectv1.Row{row(cell("a"), cell("-1")), row(null, cell("2")), row(null, null)},
			want: "($1, BEFORE($2)), ($3, WHOLE($4)), ($5, WHOLE($6))",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got, want := d.InsertRowsSQL("t", []string{"lob", "day"}, tt.rows), `INSERT INTO t ("lob", "day") VALUES `+tt.want; got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
	stmts, err := d.Changes("t", nil, Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{
		Values: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: new("lob"), Value: cell("")}.Build()},
	}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `INSERT INTO t ("lob") VALUES (EMPTY())`; stmts[0].SQL != want || len(stmts[0].Args) != 0 {
		t.Errorf("got %s with %v, want %s", stmts[0].SQL, stmts[0].Args, want)
	}
}
