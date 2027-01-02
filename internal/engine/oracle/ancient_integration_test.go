package oracle

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestAncientDates shows, finds, edits, and imports dates before Christ and the last ones Oracle holds.
func TestAncientDates(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const drop = "DROP TABLE ancient PURGE"
		enginetest.Try(t, db, drop)
		t.Cleanup(func() { enginetest.Try(t, db, drop) })
		enginetest.Exec(t, db, "CREATE TABLE ancient (id NUMBER(9) PRIMARY KEY, d DATE, ts TIMESTAMP(3), z TIMESTAMP(3) WITH TIME ZONE, l TIMESTAMP(3) WITH LOCAL TIME ZONE)")
		const form = "'SYYYY-MM-DD HH24:MI:SS.FF3"
		for _, row := range []string{"1|-0044-03-15 12:30:01", "2|-4712-01-02 00:00:00", "3|9999-12-30 23:59:59", "4|0001-01-02 00:00:00"} {
			id, at, _ := strings.Cut(row, "|")
			enginetest.ExecCommitted(t, db, "INSERT INTO ancient VALUES ("+id+", TO_DATE('"+at+"', 'SYYYY-MM-DD HH24:MI:SS'), TO_TIMESTAMP('"+at+".5', "+form+"'), TO_TIMESTAMP_TZ('"+at+".5 +02:00', "+form+" TZH:TZM'), TO_TIMESTAMP_TZ('"+at+".5 +00:00', "+form+" TZH:TZM'))")
		}
		const last = "'9999-12-31 23:00:00.5 -05:00', " + form + " TZH:TZM'"
		enginetest.ExecCommitted(t, db, "INSERT INTO ancient VALUES (5, TO_DATE('9999-12-31 23:00:00', 'SYYYY-MM-DD HH24:MI:SS'), TO_TIMESTAMP('9999-12-31 23:00:00.5', "+form+"'), TO_TIMESTAMP_TZ("+last+"), TO_TIMESTAMP_TZ("+last+"))")
		cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
		page := func(t *testing.T, filters ...*dbselectv1.ColumnFilter) []*dbselectv1.Row {
			t.Helper()
			rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "ANCIENT", Limit: 100, Filters: filters})
			if err != nil {
				t.Errorf("the page with %v: %v", filters, err)
				return nil
			}
			return rows.GetRows()
		}
		shown := func(rows []*dbselectv1.Row) string {
			var out []string
			for _, row := range rows {
				var cells []string
				for _, c := range row.GetCells() {
					cells = append(cells, c.GetText())
				}
				out = append(out, strings.Join(cells, " | "))
			}
			return strings.Join(out, "\n")
		}
		rows := page(t)
		first := shown(rows)
		want := `1 | -0044-03-15 12:30:01 | -0044-03-15 12:30:01.5 | -0044-03-15 12:30:01.5 +02:00 | -0044-03-15 12:30:01.5 +00:00
2 | -4712-01-02 00:00:00 | -4712-01-02 00:00:00.5 | -4712-01-02 00:00:00.5 +02:00 | -4712-01-02 00:00:00.5 +00:00
3 | 9999-12-30 23:59:59 | 9999-12-30 23:59:59.5 | 9999-12-30 23:59:59.5 +02:00 | 9999-12-30 23:59:59.5 +00:00
4 | 0001-01-02 00:00:00 | 0001-01-02 00:00:00.5 | 0001-01-02 00:00:00.5 +02:00 | 0001-01-02 00:00:00.5 +00:00
5 | 9999-12-31 23:00:00 | 9999-12-31 23:00:00.5 | 9999-12-31 23:00:00.5 -05:00 | 9999-12-31 16:00:00.5 -12:00`
		if first != want {
			t.Errorf("the page is\n%s\nwant\n%s", first, want)
		}
		columns := []string{"ID", "D", "TS", "Z", "L"}
		for _, row := range rows {
			for i, column := range columns[1:] {
				text := row.GetCells()[i+1].GetText()
				filter := dbselectv1.ColumnFilter_builder{Column: proto.String(column), Equals: proto.String(text)}.Build()
				if got := page(t, filter); len(got) != 1 || got[0].GetCells()[0].GetText() != row.GetCells()[0].GetText() {
					t.Errorf("%s equal to %s finds %v", column, text, shown(got))
				}
			}
		}
		var changes engine.Changes
		for _, row := range rows {
			id := row.GetCells()[0].GetText()
			copied := dbselectv1.NewRow_builder{}
			update := dbselectv1.RowUpdate_builder{Key: dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(id)}}.Build()}
			for i, column := range columns {
				c := row.GetCells()[i]
				if i == 0 {
					c = cell("1" + id)
				} else {
					update.Changes = append(update.Changes, dbselectv1.CellChange_builder{Column: proto.String(column), Value: c}.Build())
				}
				copied.Values = append(copied.Values, dbselectv1.CellChange_builder{Column: proto.String(column), Value: c}.Build())
			}
			changes.Inserts, changes.Updates = append(changes.Inserts, copied.Build()), append(changes.Updates, update.Build())
		}
		stmts, err := db.Plan(t.Context(), schema, "ANCIENT", changes)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Apply(t.Context(), stmts); err != nil {
			t.Errorf("the edit: %v", err)
		}
		in, err := db.BeginImport(t.Context(), schema, "ANCIENT", columns)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Rollback()
		var given []*dbselectv1.Row
		for _, row := range rows {
			given = append(given, dbselectv1.Row_builder{Cells: append([]*dbselectv1.Cell{cell("2" + row.GetCells()[0].GetText())}, row.GetCells()[1:]...)}.Build())
		}
		if err := in.Insert(t.Context(), given); err != nil {
			t.Errorf("the import: %v", err)
		} else if err := in.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := shown(page(t))
		for _, tens := range []string{"1", "2"} {
			for line := range strings.Lines(want) {
				if line = tens + strings.TrimSpace(line); !strings.Contains(got, line) {
					t.Errorf("the table lacks %s", line)
				}
			}
		}
	})
}
