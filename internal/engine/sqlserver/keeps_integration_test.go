package sqlserver

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// SQL Server drops a text's time of day, its offset, and its last digits without a word. An edit refuses such a value,
// and an import, which keeps what the column does, says which columns lost some of theirs.
func TestKeepsLess(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		const drop = "DROP TABLE IF EXISTS rare_values"
		enginetest.Exec(t, db, drop, `CREATE TABLE rare_values (id INT PRIMARY KEY, d DATE, dt2 DATETIME2(3), dt DATETIME, sdt SMALLDATETIME, tm TIME(0),
			dto DATETIMEOFFSET(2), n DECIMAL(5,2), m MONEY)`, "INSERT INTO rare_values (id) VALUES (1)")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		edit := func(column, text string) error {
			return commit(t.Context(), db, "rare_values", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
				Key: key("1"), Changes: []*dbselectv1.CellChange{change(column, cell(text))},
			}.Build()}})
		}
		for column, texts := range map[string]struct{ lost, kept []string }{
			"d": {
				lost: []string{"2026-12-31 10:20:30", "2026-12-31T10:20:30Z", "12/31/2026 10:20 PM", "Dec 31 2026 12PM", "2026-12-31 00:00:00 +05:00"},
				kept: []string{"2026-12-31", "2026-12-31 00:00:00.000", "2026-12-31T00:00:00Z", "12/31/2026 12:00 AM"},
			},
			"dt2": {
				lost: []string{"2026-12-31 10:20:30 +05:00", "2026-12-31T10:20:30Z", "2026-12-31 10:20:30.1234"},
				kept: []string{"2026-12-31 10:20:30.1230000", "2026-12-31"},
			},
			"dt":  {lost: []string{"2026-12-31 10:20:30.125", "2026-12-31T10:20:30Z"}, kept: []string{"2026-12-31 10:20:30.127", "2026-12-31 10:20:30.120"}},
			"sdt": {lost: []string{"2026-12-31 10:20:30"}, kept: []string{"2026-12-31 10:20:00"}},
			"tm":  {lost: []string{"10:20:30.5", "2026-12-31 10:20:30", "10:20:30 +05:00"}, kept: []string{"10:20:30", "10:20 PM"}},
			"dto": {lost: []string{"2026-12-31 10:20:30.123 +05:00"}, kept: []string{"2026-12-31 10:20:30.12 +05:00"}},
			"n":   {lost: []string{"1.239", "0.001"}, kept: []string{"1.230", "-12"}},
			"m":   {lost: []string{"$1,234.56789"}, kept: []string{"$1,234.5678"}},
		} {
			for _, text := range texts.lost {
				var kept *engine.ValueError
				if err := edit(column, text); !errors.As(err, &kept) {
					t.Errorf("an edit wrote %q in %s as %s: %v", text, column, one(t, db, "SELECT CONVERT(NVARCHAR(50), "+column+", 121) FROM rare_values WHERE id = 1"), err)
				}
			}
			for _, text := range texts.kept {
				if err := edit(column, text); err != nil {
					t.Errorf("an edit of %q in %s: %v", text, column, err)
				}
			}
			imp, err := db.BeginImport(t.Context(), "dbo", "rare_values", []string{"id", column})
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
			cut := imp.(engine.Cutter).Cut()
			imp.Rollback()
			if len(cut) != 1 || cut[0].GetColumn() != column || cut[0].GetCount() != uint64(len(texts.lost)) || cut[0].GetFirstRow() != uint64(len(texts.kept)+1) {
				t.Errorf("an import of %d values %s cuts says %v", len(texts.lost), column, cut)
			}
		}
	})
}

// A sql_variant keeps the type of each value, and text sent for one is text: an edit writes the type that was there.
func TestVariantEdit(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		const drop = "DROP TABLE IF EXISTS rare_variants"
		enginetest.Exec(t, db, drop, "CREATE TABLE rare_variants (id INT PRIMARY KEY, v SQL_VARIANT, note VARCHAR(10))")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		for name, tt := range map[string]struct {
			was, text string
			// want is the type and the value, and refused the words of a refusal.
			want, refused string
		}{
			"a whole number":             {was: "CONVERT(INT, 5)", text: "6", want: "int 6"},
			"text for a number":          {was: "CONVERT(INT, 5)", text: "six", refused: "converting"},
			"no text for a number":       {was: "CONVERT(INT, 5)", text: "", refused: "no digit"},
			"a decimal":                  {was: "CONVERT(DECIMAL(5,2), 1.25)", text: "2.5", want: "decimal 2.50"},
			"a decimal of more decimals": {was: "CONVERT(DECIMAL(5,2), 1.25)", text: "12345.678", want: "decimal 12345.678"},
			"a date":                     {was: "CONVERT(DATE, '2026-12-30')", text: "2026-12-31", want: "date 2026-12-31"},
			"a time for a date":          {was: "CONVERT(DATE, '2026-12-30')", text: "2026-12-31 10:20", refused: "time of day"},
			"a moment":                   {was: "CONVERT(DATETIME2(0), '2026-12-30')", text: "2026-12-31 10:20:30.5", want: "datetime2 2026-12-31 10:20:30.5"},
			"a float":                    {was: "CONVERT(FLOAT, 1.5)", text: "2.5", want: "float 2.5"},
			"a bit":                      {was: "CONVERT(BIT, 0)", text: "1", want: "bit 1"},
			"bytes":                      {was: "CONVERT(VARBINARY(2), 0x01)", text: `\x35003600`, want: "varbinary 56"},
			"no hex for bytes":           {was: "CONVERT(VARBINARY(2), 0x01)", text: `\x123`, refused: "hex"},
			"text of one byte each":      {was: "CONVERT(VARCHAR(4), 'five')", text: "sixteen é", want: "varchar sixteen é"},
			"text of two bytes each":     {was: "CONVERT(VARCHAR(4), 'five')", text: "六", want: "nvarchar 六"},
			"no text":                    {was: "CONVERT(NVARCHAR(4), 'five')", text: "", want: "nvarchar "},
			"more than it holds":         {was: "NULL", text: strings.Repeat("x", 4001), refused: "holds 4000"},
			"text":                       {was: "N'five'", text: "6", want: "nvarchar 6"},
			"nothing":                    {was: "NULL", text: "6", want: "nvarchar 6"},
		} {
			enginetest.Exec(t, db, "DELETE FROM rare_variants", "INSERT INTO rare_variants VALUES (1, "+tt.was+", 'a')", "INSERT INTO rare_variants (id) VALUES (2)")
			err := commit(t.Context(), db, "rare_variants", engine.Changes{
				Deletes: []*dbselectv1.RowKey{key("2")},
				Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
					Key: key("1"), Changes: []*dbselectv1.CellChange{change("v", cell(tt.text)), change("note", cell("new"))},
				}.Build()},
				Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("id", cell("3"))}}.Build()},
			})
			if tt.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tt.refused) {
					t.Errorf("%s: err = %v, want one that says %q", name, err, tt.refused)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if got := one(t, db, `SELECT CONCAT(CONVERT(NVARCHAR(50), SQL_VARIANT_PROPERTY(v, 'BaseType')), ' ', IIF(SQL_VARIANT_PROPERTY(v, 'BaseType') = 'varbinary', CONVERT(NVARCHAR(50), CONVERT(VARBINARY(50), v)), CONVERT(NVARCHAR(50), v, 121)), ' ', note,
				(SELECT SUM(id) FROM rare_variants)) FROM rare_variants WHERE id = 1`); got != tt.want+" new4" {
				t.Errorf("%s: the value is %q, want %q", name, got, tt.want+" new4")
			}
		}
	})
}
