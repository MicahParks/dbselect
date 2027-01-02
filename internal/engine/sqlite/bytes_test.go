package sqlite

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestBytesKeys(t *testing.T) {
	db, _ := prepared(t)
	enginetest.BytesKeys(t, enginetest.Bytes{
		DB:     db,
		Schema: Schema,
		Drop:   []string{"DROP TABLE IF EXISTS uuid_kids", "DROP TABLE IF EXISTS uuids"},
		Setup: []string{
			"CREATE TABLE uuids (id BLOB NOT NULL PRIMARY KEY, label TEXT NOT NULL, photo BLOB, big BLOB)",
			"CREATE TABLE uuid_kids (id INTEGER PRIMARY KEY, uuid_id BLOB NOT NULL REFERENCES uuids (id))",
			"INSERT INTO uuids (id, label) VALUES (randomblob(16), 'a'), (randomblob(16), 'b'), (randomblob(16), 'c')",
			"INSERT INTO uuid_kids SELECT 1, id FROM uuids WHERE label = 'c' UNION ALL SELECT 2, id FROM uuids WHERE label = 'c'",
		},
		Literal: func(hex string) string { return "x'" + hex + "'" },
	})
}

// A column has no type but its first row's, which may be NULL, text, or bytes beside the others: each is shown as what
// it is.
func TestBytesBesideText(t *testing.T) {
	db, _ := prepared(t)
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	rows := map[string]string{"NULL": "", "x'5c27'": `\x5c27`, "'a'": "a", "x'ff'": `\xff`, "1.0": "1.0"}
	for first := range rows {
		sql, want := "SELECT "+first, rows[first]
		for row, shown := range rows {
			if row != first {
				sql, want = sql+" UNION ALL SELECT "+row, want+";"+shown
			}
		}
		var got []string
		err = console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
			for _, r := range e.GetRows().GetRows() {
				got = append(got, r.GetCells()[0].GetText())
			}
			return nil
		})
		if err != nil || strings.Join(got, ";") != want {
			t.Errorf("%s: %q, %v, want %q", sql, got, err, want)
		}
		enginetest.ExecCommitted(t, db, "DROP TABLE IF EXISTS beside", "CREATE TABLE beside AS "+sql)
		page, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: Schema, Name: "beside", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		got = nil
		for _, r := range page.GetRows() {
			got = append(got, r.GetCells()[0].GetText())
		}
		if strings.Join(got, ";") != want {
			t.Errorf("browsed, %s: %q, want %q", sql, got, want)
		}
	}
}
