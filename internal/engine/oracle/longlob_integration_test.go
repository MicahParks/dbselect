package oracle

import (
	"encoding/hex"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLongLOB reads LOBs of more than comes with their row, which is 1,048,576 characters or bytes, in characters of
// one to four bytes: one cut there would look whole.
func TestLongLOB(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const drop = "DROP TABLE long_lobs PURGE"
		enginetest.Try(t, db, drop)
		t.Cleanup(func() { enginetest.Try(t, db, drop) })
		enginetest.Exec(t, db, "CREATE TABLE long_lobs (id NUMBER(9) PRIMARY KEY, c CLOB, n NCLOB, b BLOB)")
		table, err := db.DataTable(t.Context(), schema, "LONG_LOBS")
		if err != nil {
			t.Fatal(err)
		}
		load, err := db.BulkLoad(t.Context(), schema, "LONG_LOBS", table.Columns)
		if err != nil {
			t.Fatal(err)
		}
		defer load.Rollback()
		values := map[string]string{
			"1": strings.Repeat("x", 1<<20) + "y", "2": strings.Repeat("é", 1_300_000) + "y", "3": strings.Repeat("日", 1_300_000) + "y", "4": strings.Repeat("😀", 1<<20) + "y",
		}
		for id, v := range values {
			if err := load.Load(t.Context(), [][][]byte{{[]byte(id), []byte(v), []byte(v), []byte(v)}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := load.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		// same compares a row with what was loaded, each column's value between what its query puts about it.
		same := func(t *testing.T, row *dbselectv1.Row, about ...[2]string) {
			t.Helper()
			cells := row.GetCells()
			want := values[cells[0].GetText()]
			for i, a := range about {
				want, got := a[0]+want+a[1], cells[i+1].GetText()
				if hexed, ok := strings.CutPrefix(got, `\x`); ok {
					b, err := hex.DecodeString(hexed)
					if err != nil {
						t.Fatal(err)
					}
					got = string(b)
				}
				if got != want {
					t.Errorf("row %s, column %d: %d bytes that end in %q, want %d", cells[0].GetText(), i+1, len(got), got[max(0, len(got)-8):], len(want))
				}
			}
		}
		plain := [2]string{}
		t.Run("page", func(t *testing.T) {
			rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "LONG_LOBS", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows.GetRows()) != len(values) {
				t.Fatalf("the page has %d rows", len(rows.GetRows()))
			}
			for _, row := range rows.GetRows() {
				same(t, row, plain, plain, plain)
			}
		})
		for name, test := range map[string]struct {
			sql   string
			about [][2]string
		}{
			"stored":   {"SELECT id, c, n, b FROM long_lobs", [][2]string{plain, plain, plain}},
			"joined":   {"SELECT id, TO_CLOB(c) || 'é', TO_NCLOB(n) || N'é' FROM long_lobs", [][2]string{{"", "é"}, {"", "é"}}},
			"function": {"WITH FUNCTION f(c CLOB) RETURN CLOB IS r CLOB; BEGIN DBMS_LOB.CREATETEMPORARY(r, TRUE); DBMS_LOB.APPEND(r, c); RETURN r; END;\nSELECT id, f(c) FROM long_lobs", [][2]string{plain}},
			"xml":      {`SELECT id, XMLSERIALIZE(CONTENT XMLELEMENT("a", c) AS CLOB) FROM long_lobs`, [][2]string{{"<a>", "</a>"}}},
			"json":     {"SELECT id, JSON_ARRAYAGG(c RETURNING CLOB) FROM (SELECT id, c FROM long_lobs) GROUP BY id", [][2]string{{`["`, `"]`}}},
		} {
			t.Run(name, func(t *testing.T) {
				events, err := run(t.Context(), db, engine.ExecParams{SQL: test.sql, MaxRows: 10})
				if err != nil {
					t.Fatal(err)
				}
				if f := events.failed(); f != nil {
					t.Fatal(f.GetMessage())
				}
				n := 0
				for _, e := range events {
					for _, row := range e.GetRows().GetRows() {
						same(t, row, test.about...)
						n++
					}
				}
				if n != len(values) {
					t.Errorf("%d rows", n)
				}
			})
		}
	})
}
