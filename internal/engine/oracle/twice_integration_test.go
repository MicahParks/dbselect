package oracle

import (
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestTwice: both times of an hour that a region's clocks go through twice are shown, found, and copied as the one they are.
func TestTwice(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		drop := "DROP TABLE twice_t PURGE"
		enginetest.Try(t, db, drop)
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		enginetest.ExecCommitted(t, db, "CREATE TABLE twice_t (id NUMBER(5) PRIMARY KEY, at TIMESTAMP(9) WITH TIME ZONE)",
			"INSERT INTO twice_t VALUES (1, TIMESTAMP '2026-11-01 01:30:00 America/New_York EDT')", "INSERT INTO twice_t VALUES (2, TIMESTAMP '2026-11-01 01:30:00 America/New_York EST')")
		rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "TWICE_T", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{"2026-11-01 01:30:00 America/New_York EDT", "2026-11-01 01:30:00 America/New_York EST"} {
			cells := rows.GetRows()[i].GetCells()
			if got := cells[1].GetText(); got != want {
				t.Errorf("%q is shown as %q", want, got)
			}
			filter := dbselectv1.ColumnFilter_builder{Column: proto.String("AT"), Equals: proto.String(cells[1].GetText())}.Build()
			found, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "TWICE_T", Limit: 10, Filters: []*dbselectv1.ColumnFilter{filter}})
			if err != nil || len(found.GetRows()) != 1 || found.GetRows()[0].GetCells()[0].GetText() != cells[0].GetText() {
				t.Errorf("%q finds %v, %v", want, found.GetRows(), err)
			}
		}
	})
}
