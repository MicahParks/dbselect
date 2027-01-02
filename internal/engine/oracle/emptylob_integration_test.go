package oracle

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestEmptyLOB holds an empty CLOB, NCLOB, and BLOB apart from NULL wherever one is read or written.
func TestEmptyLOB(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const drop = "DROP TABLE empty_lobs PURGE"
		enginetest.Try(t, db, drop)
		t.Cleanup(func() { enginetest.Try(t, db, drop) })
		enginetest.Exec(t, db, "CREATE TABLE empty_lobs (id NUMBER(9) PRIMARY KEY, c CLOB, n NCLOB, b BLOB)")
		reset := func(t *testing.T) {
			t.Helper()
			enginetest.ExecCommitted(t, db, "DELETE FROM empty_lobs")
			for _, values := range []string{"1, EMPTY_CLOB(), EMPTY_CLOB(), EMPTY_BLOB()", "2, NULL, NULL, NULL", "3, 'x', 'é', HEXTORAW('00')"} {
				enginetest.ExecCommitted(t, db, "INSERT INTO empty_lobs VALUES ("+values+")")
			}
		}
		// held is each row's lengths, a dash for NULL.
		held := func(t *testing.T, want string) {
			t.Helper()
			length := func(column string) string { return "NVL(TO_CHAR(DBMS_LOB.GETLENGTH(" + column + ")), '-')" }
			got := enginetest.Answer(t, db, "SELECT LISTAGG(id || ':' || "+length("c")+" || ',' || "+length("n")+" || ',' || "+length("b")+", ' ') WITHIN GROUP (ORDER BY id) FROM empty_lobs")
			if got != want {
				t.Errorf("the table holds\n%s\nwant\n%s", got, want)
			}
		}
		cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
		null := dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		shown := func(row *dbselectv1.Row) string {
			out := make([]string, len(row.GetCells()))
			for i, c := range row.GetCells() {
				if out[i] = "'" + c.GetText() + "'"; c.GetIsNull() {
					out[i] = "NULL"
				}
			}
			return strings.Join(out, " ")
		}
		page := func(t *testing.T, filters ...*dbselectv1.ColumnFilter) string {
			t.Helper()
			rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "EMPTY_LOBS", Limit: 10, Filters: filters})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, row := range rows.GetRows() {
				out = append(out, shown(row))
			}
			return strings.Join(out, "\n")
		}
		t.Run("read", func(t *testing.T) {
			reset(t)
			const first = `'1' '' '' '\x'`
			if got, want := page(t), first+"\n'2' NULL NULL NULL\n"+`'3' 'x' 'é' '\x00'`; got != want {
				t.Errorf("the page is\n%s\nwant\n%s", got, want)
			}
			for column, value := range map[string]string{"C": "", "N": "", "B": `\x`} {
				filter := dbselectv1.ColumnFilter_builder{Column: proto.String(column), Equals: proto.String(value)}.Build()
				if got := page(t, filter); got != first {
					t.Errorf("%s equal to empty finds\n%s\nwant\n%s", column, got, first)
				}
			}
			for column, want := range map[string]string{"C": "'' 'x' NULL", "N": "'' 'é' NULL", "B": `'\x' '\x00' NULL`} {
				values, _, err := db.DistinctValues(t.Context(), schema, "EMPTY_LOBS", column, 5)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, v := range values {
					got = append(got, shown(dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{v.GetValue()}}.Build()))
				}
				if slices.Sort(got); strings.Join(got, " ") != want {
					t.Errorf("the distinct values of %s are %s, want %s", column, got, want)
				}
			}
			events, err := run(t.Context(), db, engine.ExecParams{SQL: "SELECT c, n, b, TO_CLOB(c), (SELECT EMPTY_CLOB() FROM dual) FROM empty_lobs ORDER BY id", MaxRows: 10})
			if err != nil {
				t.Fatal(err)
			}
			if f := events.failed(); f != nil {
				t.Fatal(f.GetMessage())
			}
			var got []string
			for _, e := range events {
				for _, row := range e.GetRows().GetRows() {
					got = append(got, shown(row))
				}
			}
			if want := `'' '' '\x' '' ''` + "\nNULL NULL NULL NULL ''\n" + `'x' 'é' '\x00' 'x' ''`; strings.Join(got, "\n") != want {
				t.Errorf("the query gives\n%s\nwant\n%s", strings.Join(got, "\n"), want)
			}
		})
		t.Run("edit", func(t *testing.T) {
			reset(t)
			set := func(c, n, b *dbselectv1.Cell) []*dbselectv1.CellChange {
				var out []*dbselectv1.CellChange
				for i, v := range []*dbselectv1.Cell{c, n, b} {
					out = append(out, dbselectv1.CellChange_builder{Column: proto.String([]string{"C", "N", "B"}[i]), Value: v}.Build())
				}
				return out
			}
			id := func(text string) *dbselectv1.CellChange {
				return dbselectv1.CellChange_builder{Column: proto.String("ID"), Value: cell(text)}.Build()
			}
			key := func(text string) *dbselectv1.RowKey {
				return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
			}
			stmts, err := db.Plan(t.Context(), schema, "EMPTY_LOBS", engine.Changes{
				Updates: []*dbselectv1.RowUpdate{
					dbselectv1.RowUpdate_builder{Key: key("1"), Changes: set(null, null, null)}.Build(),
					dbselectv1.RowUpdate_builder{Key: key("3"), Changes: set(cell(""), cell(""), cell(`\x`))}.Build(),
				},
				Inserts: []*dbselectv1.NewRow{
					dbselectv1.NewRow_builder{Values: append(set(cell(""), cell(""), cell(`\x`)), id("4"))}.Build(),
					dbselectv1.NewRow_builder{Values: append(set(cell("ab"), null, cell(`\x0102`)), id("5"))}.Build(),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Apply(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			held(t, "1:-,-,- 2:-,-,- 3:0,0,0 4:0,0,0 5:2,-,2")
		})
		t.Run("import", func(t *testing.T) {
			reset(t)
			in, err := db.BeginImport(t.Context(), schema, "EMPTY_LOBS", []string{"ID", "C", "N", "B"})
			if err != nil {
				t.Fatal(err)
			}
			defer in.Rollback()
			row := func(cells ...*dbselectv1.Cell) *dbselectv1.Row { return dbselectv1.Row_builder{Cells: cells}.Build() }
			long := strings.Repeat("é", 20000)
			for _, rows := range [][]*dbselectv1.Row{
				{row(cell("4"), cell(""), cell("ab"), cell(`\x`)), row(cell("5"), null, cell(""), null), row(cell("6"), cell("x"), null, cell(`\x0102`))},
				{row(cell("7"), cell(""), cell(""), cell(`\x`))},
				{row(cell("8"), cell(""), null, null), row(cell("9"), cell(long), cell(""), cell(`\x`))},
				{row(cell("10"), cell(long), cell(long), cell(`\x01`)), row(cell("11"), cell("x"), null, null)},
				{row(cell("12"), cell(long), cell(long), cell(`\x01`))},
			} {
				if err := in.Insert(t.Context(), rows); err != nil {
					t.Fatal(err)
				}
			}
			if err := in.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			held(t, "1:0,0,0 2:-,-,- 3:1,1,1 4:0,2,0 5:-,0,- 6:1,-,2 7:0,0,0 8:0,-,- 9:20000,0,0 10:20000,20000,1 11:1,-,- 12:20000,20000,1")
		})
		t.Run("load", func(t *testing.T) {
			reset(t)
			table, err := db.DataTable(t.Context(), schema, "EMPTY_LOBS")
			if err != nil {
				t.Fatal(err)
			}
			load, err := db.BulkLoad(t.Context(), schema, "EMPTY_LOBS", table.Columns)
			if err != nil {
				t.Fatal(err)
			}
			defer load.Rollback()
			long, empty := []byte(strings.Repeat("é", 20000)), []byte{}
			for _, rows := range [][][][]byte{
				{{[]byte("4"), empty, []byte("ab"), empty}, {[]byte("5"), nil, empty, nil}, {[]byte("6"), []byte("x"), nil, {1, 2}}},
				{{[]byte("7"), long, empty, empty}, {[]byte("8"), empty, empty, long}},
				{{[]byte("9"), empty, empty, empty}},
			} {
				if err := load.Load(t.Context(), rows); err != nil {
					t.Fatal(err)
				}
			}
			if err := load.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			held(t, "1:0,0,0 2:-,-,- 3:1,1,1 4:0,2,0 5:-,0,- 6:1,-,2 7:20000,0,0 8:0,0,40000 9:0,0,0")
		})
	})
}
