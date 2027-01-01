package sqlite

import (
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

// A column has no type but its first row's, which may be NULL or text beside bytes.
func TestBytesAfterNull(t *testing.T) {
	db, _ := prepared(t)
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	got := ""
	err = console.Execute(t.Context(), engine.ExecParams{SQL: "SELECT NULL UNION ALL SELECT x'5c27' UNION ALL SELECT 'a' UNION ALL SELECT x'ff'", MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
		for _, r := range e.GetRows().GetRows() {
			got += r.GetCells()[0].GetText() + ";"
		}
		return nil
	})
	if want := `;\x5c27;a;\xff;`; err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}
