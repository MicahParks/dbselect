package oracle

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMoment reads tables made just before and just after the moment a reader opened at.
func TestMoment(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db, other := open(t, s), open(t, s)
		tables := []string{"MOMENT_A", "MOMENT_B", "MOMENT_C"}
		drop := func() {
			for _, name := range tables {
				enginetest.Try(t, other, "DROP TABLE "+name+" PURGE")
			}
		}
		drop()
		t.Cleanup(drop)
		read := func(r engine.DataReader, name string) (int, error) {
			rows := 0
			column := dataColumn("NUMBER")
			column.Name = "ID"
			err := r.ReadData(t.Context(), engine.DataStatement{SQL: "SELECT id FROM " + quote(schema, name)}, []engine.DataColumn{column}, func([][]byte) error {
				rows++
				return nil
			})
			return rows, err
		}
		for _, name := range tables[:2] {
			enginetest.ExecCommitted(t, other, "CREATE TABLE "+name+" (id NUMBER)", "INSERT INTO "+name+" VALUES (1)")
			if _, err := db.DataTable(t.Context(), schema, name); err != nil {
				t.Fatal(err)
			}
		}
		first, err := db.DataReader(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer first.Close()
		for _, name := range tables[:2] {
			if rows, err := read(first, name); rows != 1 || err != nil {
				t.Errorf("%s, made just before: %d rows, %v", name, rows, err)
			}
		}
		second, err := db.DataReader(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer second.Close()
		enginetest.ExecCommitted(t, other, "CREATE TABLE moment_c (id NUMBER)", "INSERT INTO moment_c VALUES (1)")
		if rows, err := read(second, "MOMENT_C"); rows != 1 || err != nil {
			t.Errorf("made just after: %d rows, %v", rows, err)
		}
		// What was read holds the reader to its moment.
		if _, err := read(first, "MOMENT_C"); !refusedWith(err, tableChanged) || db.Describe(err).GetHint() == "" {
			t.Errorf("made after the first read: %v", err)
		}
	})
}
