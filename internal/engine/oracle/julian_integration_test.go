package oracle

import (
	"context"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestJulianDates holds the dates about a leap day that Oracle's calendar has and Go's has not to Oracle's own text,
// in a browse and in a conversion's read, and edits a row by one.
func TestJulianDates(t *testing.T) {
	const name, keyed = "JULIAN_DATES", "JULIAN_KEYS"
	days := []string{"1500-02-27", "1500-02-28", "1500-02-29", "1500-03-01", "1500-03-02", "0100-02-29", "1582-10-04", "1582-10-15", "1600-02-29", "1700-02-28", "2024-02-29"}
	var rows []string
	for _, day := range days {
		for _, clock := range []string{"00:00:00", "03:04:05", "21:22:23"} {
			for _, zone := range []string{"+05:00", "-05:00", "+00:00", "Europe/Paris"} {
				at := day + " " + clock
				rows = append(rows, "SELECT TO_DATE('"+at+"', 'YYYY-MM-DD HH24:MI:SS') d, TIMESTAMP '"+at+".5' ts, TIMESTAMP '"+at+" "+zone+"' tz FROM dual")
			}
		}
	}
	eachServer(t, func(t *testing.T, s server) {
		db, ctx := open(t, s), t.Context()
		drop := func() {
			for _, table := range []string{name, keyed} {
				_, _ = db.db.ExecContext(context.WithoutCancel(ctx), "DROP TABLE "+table+" PURGE")
			}
		}
		drop()
		t.Cleanup(drop)
		for _, statement := range []string{
			"CREATE TABLE " + name + " (d DATE, ts TIMESTAMP(3), tz TIMESTAMP(0) WITH TIME ZONE)",
			"INSERT INTO " + name + " " + strings.Join(rows, " UNION ALL "),
			"CREATE TABLE " + keyed + " (d DATE PRIMARY KEY, v VARCHAR2(10))",
			"INSERT INTO " + keyed + " SELECT DATE '1500-02-29', 'old' FROM dual UNION ALL SELECT DATE '1500-03-01', 'old' FROM dual",
		} {
			if _, err := db.db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		const query = `SELECT d, ts, tz, TO_CHAR(d, 'YYYY-MM-DD HH24:MI:SS'), TO_CHAR(ts, 'YYYY-MM-DD HH24:MI:SS') || '.5',
			TO_CHAR(tz, 'YYYY-MM-DD HH24:MI:SS') || CASE WHEN TO_CHAR(tz, 'TZR') LIKE '-%' THEN '.0' END || TO_CHAR(tz, ' TZR') FROM `
		result, err := db.ReadAll(ctx, db.db, query+name)
		if err != nil {
			t.Fatal(err)
		}
		var read [][]string
		for _, row := range result.GetRows() {
			var texts []string
			for _, c := range row.GetCells() {
				texts = append(texts, c.GetText())
			}
			read = append(read, texts)
		}
		reader, err := db.DataReader(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		// Not from the table: a snapshot refuses one made within seconds of it.
		selected := engine.DataStatement{SQL: query + "(" + strings.Join(rows, " UNION ALL ") + ")"}
		err = reader.ReadData(ctx, selected, make([]engine.DataColumn, 6), func(values [][]byte) error {
			var texts []string
			for _, v := range values {
				texts = append(texts, string(v))
			}
			read = append(read, texts)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(read) != 2*len(rows) {
			t.Fatalf("%d rows", len(read))
		}
		for _, texts := range read {
			// Oracle writes a region's name in capitals.
			if !slices.EqualFunc(texts[:3], texts[3:], strings.EqualFold) {
				t.Errorf("read as %q, want %q", texts[:3], texts[3:])
			}
		}

		keys, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: keyed, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		edit := dbselectv1.RowUpdate_builder{Key: key(keys.GetRows()[0].GetCells()[0].GetText()), Changes: []*dbselectv1.CellChange{change("V", cell("new"))}}.Build()
		if err := commit(ctx, db, keyed, engine.Changes{Updates: []*dbselectv1.RowUpdate{edit}}); err != nil {
			t.Fatal(err)
		}
		if count(t, db, keyed, "d = DATE '1500-02-29' AND v = 'new'") != 1 || count(t, db, keyed, "v = 'old'") != 1 {
			t.Error("the edit by a leap day reached another row")
		}
	})
}
