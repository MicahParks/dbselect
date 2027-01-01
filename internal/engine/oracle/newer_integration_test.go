package oracle

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestNewerTypes: a vector's dimensions and format and a column's domain are part of the column, and a vector that an undo
// or a sync writes keeps every digit of its own format.
func TestNewerTypes(t *testing.T) { eachServer(t, testNewerTypes) }

func testNewerTypes(t *testing.T, s server) {
	db := open(t, s)
	if db.major < booleans {
		t.Skip("it has no vector and no domain")
	}
	drop := []string{"DROP TABLE newer_t PURGE", "DROP DOMAIN newer_d"}
	enginetest.Try(t, db, drop...)
	t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
	enginetest.ExecCommitted(t, db,
		"CREATE DOMAIN newer_d AS NUMBER(5) CONSTRAINT newer_dc CHECK (VALUE > 0)",
		`CREATE TABLE newer_t (id NUMBER(5) DOMAIN newer_d, wide VECTOR(3, FLOAT64), bits VECTOR(16, BINARY), few VECTOR(4, FLOAT64, SPARSE),
			small VECTOR(*, INT8), anyone VECTOR, r UROWID(100), whole UROWID)`,
		`INSERT INTO newer_t (id, wide, bits, few, small, anyone) VALUES (1, '[0.1,0.30000000000000004,1e-300]', '[1,255]', '[4,[1,3],[0.1,-2]]', '[1,-2]', '[0.5,2]')`,
	)
	r, err := db.Relation(t.Context(), schema, "NEWER_T")
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, c := range r.GetColumns() {
		types = append(types, c.GetDataType())
	}
	if want := []string{"NUMBER(5)", "VECTOR(3,FLOAT64)", "VECTOR(16,BINARY)", "VECTOR(4,FLOAT64,SPARSE)", "VECTOR(*,INT8)", "VECTOR", "UROWID(100)", "UROWID"}; !slices.Equal(types, want) {
		t.Errorf("the types are %q, want %q", types, want)
	}
	if got := r.GetColumns()[0].GetBeyond(); got != "DOMAIN "+schema+".NEWER_D" {
		t.Errorf("the column's domain is %q", got)
	}
	table, err := db.DataTable(t.Context(), schema, "NEWER_T")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range table.Columns[1:6] {
		text := read(t, db, "SELECT "+c.Read(`"`+c.Name+`"`)+" FROM newer_t WHERE id = 1")
		enginetest.ExecCommitted(t, db, "DELETE FROM newer_t WHERE id = 2", `INSERT INTO newer_t (id, "`+c.Name+`") VALUES (2, `+c.Write("'"+text+"'")+")")
		if again := read(t, db, "SELECT "+c.Read(`"`+c.Name+`"`)+" FROM newer_t WHERE id = 2"); again != text {
			t.Errorf("%s: %s is written as %s", c.Name, text, again)
		}
	}
}
