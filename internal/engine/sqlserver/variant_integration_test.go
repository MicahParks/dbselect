package sqlserver

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// variantProperties is all a sql_variant says of its value, and the value's own bytes.
const variantProperties = `SELECT CONCAT_WS(' ', CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(v, 'BaseType')), CONVERT(NVARCHAR(10), SQL_VARIANT_PROPERTY(v, 'Precision')),
	CONVERT(NVARCHAR(10), SQL_VARIANT_PROPERTY(v, 'Scale')), CONVERT(NVARCHAR(MAX), CONVERT(VARBINARY(8000), v), 2)) FROM variant_grid WHERE id = 1`

// TestVariantGrid: the grid shows each value of a sql_variant as its own type's, and an edit to the text shown writes the
// same value.
func TestVariantGrid(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		const drop = "DROP TABLE IF EXISTS variant_grid"
		enginetest.Exec(t, db, drop, "CREATE TABLE variant_grid (id INT PRIMARY KEY, v SQL_VARIANT, note VARCHAR(20))")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		for value, want := range map[string]string{
			"CONVERT(VARBINARY(4), 0x01)":                                           `\x01`,
			"CONVERT(VARBINARY(4), 0x3132)":                                         `\x3132`,
			"CONVERT(BINARY(3), 0xFF)":                                              `\xff0000`,
			"CONVERT(VARBINARY(8000), REPLICATE(CONVERT(VARCHAR(MAX), 'a'), 8000))": `\x` + strings.Repeat("61", 8000),
			"CONVERT(VARBINARY(4), 0x)":                                             `\x`,
			"CONVERT(UNIQUEIDENTIFIER, '6F9619FF-8B86-D011-B42D-00C04FC964FF')":     "6F9619FF-8B86-D011-B42D-00C04FC964FF",
			"CONVERT(DATE, '2026-12-30')":                                           "2026-12-30",
			"CONVERT(TIME(3), '10:20:30.5')":                                        "10:20:30.500",
			"CONVERT(DATETIME, '2026-12-30T10:20:30.123')":                          "2026-12-30 10:20:30.123",
			"CONVERT(SMALLDATETIME, '2026-12-30T10:20:00')":                         "2026-12-30 10:20:00.000",
			"CONVERT(DATETIME2(0), '2026-12-30 10:20:30')":                          "2026-12-30 10:20:30",
			"CONVERT(DATETIME2(7), '2026-12-30 10:20:30.1234567')":                  "2026-12-30 10:20:30.1234567",
			"CONVERT(DATETIMEOFFSET(2), '2026-12-30 10:20:30.12 -07:00')":           "2026-12-30 10:20:30.12 -07:00",
			"CONVERT(DATETIMEOFFSET(0), '2026-12-30 10:20:30 +00:00')":              "2026-12-30 10:20:30 +00:00",
			"CONVERT(DECIMAL(9,3), 1.25)":                                           "1.250",
			"CONVERT(MONEY, 1.5)":                                                   "1.5000",
			"CONVERT(REAL, 0.1)":                                                    "0.1",
			"CONVERT(FLOAT, 0.1)":                                                   "0.1",
			"CONVERT(BIT, 1)":                                                       "1",
			"CONVERT(BIGINT, 9007199254740993)":                                     "9007199254740993",
			"N'日本'":                                                                 "日本",
			"CONVERT(CHAR(4), 'ab')":                                                "ab  ",
			"N''":                                                                   "",
		} {
			enginetest.Exec(t, db, "DELETE FROM variant_grid", "INSERT INTO variant_grid VALUES (1, "+value+", 'a'), (2, NULL, NULL)")
			before := one(t, db, variantProperties)
			rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "dbo", Name: "variant_grid", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if n := len(rows.GetColumns()); n != 3 || len(rows.GetRows()[0].GetCells()) != 3 || !rows.GetRows()[1].GetCells()[1].GetIsNull() {
				t.Fatalf("the page has %d columns: %v", n, rows)
			}
			shown := rows.GetRows()[0].GetCells()[1].GetText()
			if shown != want {
				t.Errorf("%s is shown as %q, want %q", value, engine.Clip(shown), engine.Clip(want))
			}
			if err := commit(t.Context(), db, "variant_grid", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
				Key: key("1"), Changes: []*dbselectv1.CellChange{change("v", cell(shown))},
			}.Build()}}); err != nil {
				t.Errorf("an edit of %s to what it is shown as: %v", value, err)
				continue
			}
			if after := one(t, db, variantProperties); after != before {
				t.Errorf("an edit of %s to what it is shown as made\n%s\nof\n%s", value, engine.Clip(after), engine.Clip(before))
			}
			if len(shown) > variantChars {
				continue
			}
			found := dbselectv1.ColumnFilter_builder{Column: proto.String("v"), Equals: proto.String(shown)}.Build()
			if n, err := db.Count(t.Context(), "dbo", "variant_grid", []*dbselectv1.ColumnFilter{found}, ""); err != nil || n != 1 {
				t.Errorf("%s is found %d times by what it is shown as: %v", value, n, err)
			}
		}
	})
}
