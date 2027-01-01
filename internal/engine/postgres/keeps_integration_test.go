package postgres

import (
	"context"
	"errors"
	"strconv"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// PostgreSQL rounds a number to its column's scale and drops a text's time of day or its zone without a word. An edit
// refuses such a value, and an import, which keeps what the column does, says which columns lost some of theirs.
func TestKeepsLess(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := openDB(t, url)
		exec := func(statement string) {
			t.Helper()
			if _, err := db.pool.Exec(t.Context(), statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
		const schema, drop = "rare_values", "DROP SCHEMA IF EXISTS rare_values CASCADE"
		exec(drop)
		exec("CREATE SCHEMA rare_values")
		t.Cleanup(func() { _, _ = db.pool.Exec(context.Background(), drop) })
		exec("CREATE DOMAIN rare_values.price AS numeric(5,2)")
		exec(`CREATE TABLE rare_values.r (id int PRIMARY KEY, n numeric(5,2), whole numeric(5), free numeric, price rare_values.price, d date,
			ts timestamp(3), tz timestamptz(0), tm time)`)
		exec("INSERT INTO rare_values.r (id) VALUES (1)")
		for column, texts := range map[string]struct{ lost, kept []string }{
			"n":     {lost: []string{"1.239", "1e-3"}, kept: []string{"1.230", "-12", "NaN"}},
			"whole": {lost: []string{"1.5"}, kept: []string{"15"}},
			"free":  {kept: []string{"1.23456789"}},
			"price": {lost: []string{"1.239"}, kept: []string{"1.23"}},
			"d":     {lost: []string{"2026-12-31 10:20:30", "2026-12-31 00:00:00+05"}, kept: []string{"2026-12-31", "2026-12-31T00:00:00Z", "0044-03-15 BC"}},
			"ts": {
				lost: []string{"2026-12-31 10:20:30+05", "2026-12-31T10:20:30Z", "2026-12-31 10:20:30 America/Chicago", "2026-12-31 10:20:30.1234"},
				kept: []string{"2026-12-31 10:20:30.123", "infinity", "0044-03-15 10:20:30 BC"},
			},
			"tz": {lost: []string{"2026-12-31 10:20:30.5+00"}, kept: []string{"2026-12-31 10:20:30+05"}},
			"tm": {lost: []string{"2026-12-31 10:20:30", "10:20:30+05"}, kept: []string{"10:20:30.123456", "allballs"}},
		} {
			edit := func(text string) error {
				stmts, err := db.Plan(t.Context(), schema, "r", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
					Key:     dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1")}}.Build(),
					Changes: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: &column, Value: cell(text)}.Build()},
				}.Build()}})
				if err != nil {
					return err
				}
				return db.Apply(t.Context(), stmts)
			}
			for _, text := range texts.lost {
				var kept *engine.ValueError
				if err := edit(text); !errors.As(err, &kept) {
					var got string
					_ = db.pool.QueryRow(t.Context(), "SELECT "+column+"::text FROM rare_values.r WHERE id = 1").Scan(&got)
					t.Errorf("an edit wrote %q in %s as %s: %v", text, column, got, err)
				}
			}
			for _, text := range texts.kept {
				if err := edit(text); err != nil {
					t.Errorf("an edit of %q in %s: %v", text, column, err)
				}
			}
			imp, err := db.BeginImport(t.Context(), schema, "r", []string{"id", column})
			if err != nil {
				t.Fatal(err)
			}
			var rows []*dbselectv1.Row
			for i, text := range append(texts.kept, texts.lost...) {
				rows = append(rows, dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(strconv.Itoa(i + 2)), cell(text)}}.Build())
			}
			if err := imp.Insert(t.Context(), rows); err != nil {
				t.Errorf("an import into %s: %v", column, err)
				continue
			}
			imp.Rollback()
			cut := imp.(engine.Cutter).Cut()
			if len(texts.lost) == 0 && len(cut) == 0 {
				continue
			}
			if len(cut) != 1 || cut[0].GetColumn() != column || cut[0].GetCount() != uint64(len(texts.lost)) || cut[0].GetFirstRow() != uint64(len(texts.kept)+1) {
				t.Errorf("an import of %d values %s keeps less of says %v", len(texts.lost), column, cut)
			}
		}
	})
}
