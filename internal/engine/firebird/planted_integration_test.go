package firebird

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestOwnHex filters and edits a column of bytes beside a function of the database's own that has a built-in one's name.
func TestOwnHex(t *testing.T) {
	db := open(t)
	drop := []string{"DROP FUNCTION HEX_ENCODE", "DROP TABLE own_hex"}
	enginetest.Try(t, db, drop...)
	enginetest.Exec(t, db, "CREATE TABLE own_hex (id INTEGER NOT NULL PRIMARY KEY, b VARCHAR(8) CHARACTER SET OCTETS)", "INSERT INTO own_hex VALUES (1, x'00FF')")
	t.Cleanup(func() { enginetest.Try(t, db, drop...) })
	read := func(filters ...*dbselectv1.ColumnFilter) (int, error) {
		rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: db.Info().DefaultSchema, Name: "OWN_HEX", Limit: 5, Filters: filters})
		return len(rows.GetRows()), err
	}
	contains := dbselectv1.ColumnFilter_builder{Column: proto.String("B"), Contains: proto.String("ff")}.Build()
	if n, err := read(contains); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
	enginetest.Exec(t, db, "CREATE FUNCTION HEX_ENCODE (a VARCHAR(100)) RETURNS VARCHAR(20) AS BEGIN RETURN 'ff'; END")
	if _, err := read(contains); err == nil || !strings.Contains(err.Error(), "of its own named HEX_ENCODE") {
		t.Errorf("beside a function of its own: %v", err)
	}
	if n, err := read(); err != nil || n != 1 {
		t.Errorf("without a filter: %d rows, %v", n, err)
	}
}
