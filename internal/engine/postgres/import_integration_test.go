package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// A trigger that returns NULL skips its row without an error, so the rows sent are not the rows kept.
func TestImportSkipped(t *testing.T) { eachServer(t, testImportSkipped) }

func testImportSkipped(t *testing.T, url string) {
	db := testDB(t, url)
	for _, statement := range []string{
		"CREATE TABLE pgtest.skipping (id int PRIMARY KEY)",
		"CREATE FUNCTION pgtest.skip_even() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN IF NEW.id % 2 = 0 THEN RETURN NULL; END IF; RETURN NEW; END'",
		"CREATE TRIGGER skip_even BEFORE INSERT ON pgtest.skipping FOR EACH ROW EXECUTE PROCEDURE pgtest.skip_even()",
	} {
		if _, err := db.pool.Exec(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	imp, err := db.BeginImport(t.Context(), "pgtest", "skipping", []string{"id"})
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]*dbselectv1.Row, 3)
	for i, id := range []string{"1", "2", "4"} {
		rows[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(id)}}.Build()
	}
	if err := imp.Insert(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if err := imp.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n uint64
	if err := db.pool.QueryRow(t.Context(), "SELECT count(*) FROM pgtest.skipping").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if kept := imp.(engine.Keeper).Kept(); n != 1 || kept != n {
		t.Errorf("the import says %d rows, and the table has %d", kept, n)
	}
}
