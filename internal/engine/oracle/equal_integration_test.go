package oracle

import (
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestShownIsFound: what the grid shows of a value that Oracle has no equality for finds the value.
func TestShownIsFound(t *testing.T) { eachServer(t, testShownIsFound) }

func testShownIsFound(t *testing.T, s server) {
	db := open(t, s)
	drop := "DROP TABLE shown_t PURGE"
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	types := map[string][2]string{
		"CLOB": {"'a b'", "'A b'"}, "NCLOB": {"N'日本'", "N'日'"}, "BLOB": {"HEXTORAW('00FF')", "HEXTORAW('00')"},
		"XMLTYPE": {"XMLTYPE('<a> x<b/></a>')", "XMLTYPE('<a/>')"}, "INTERVAL DAY TO SECOND": {"INTERVAL '1' DAY", "INTERVAL '2' DAY"},
	}
	if db.major >= jsons {
		types["JSON"] = [2]string{`JSON('{"a":1.0,"b":[true]}')`, `JSON('{"a":1}')`}
		types["JSON NULL"] = [2]string{`JSON('"a"' EXTENDED)`, `JSON('"b"' EXTENDED)`}
	}
	if db.major >= booleans {
		types["VECTOR(2, FLOAT64)"] = [2]string{"'[0.1,2]'", "'[0.2,2]'"}
		types["VECTOR(16, BINARY)"] = [2]string{"'[1,255]'", "'[1,2]'"}
		types["VECTOR"] = [2]string{"'[0.1,2]'", "'[1,2,3]'"}
	}
	for typ, values := range types {
		enginetest.Try(t, db, drop)
		enginetest.ExecCommitted(t, db, "CREATE TABLE shown_t (id NUMBER(5) PRIMARY KEY, c "+typ+")", "INSERT INTO shown_t VALUES (1, "+values[0]+")", "INSERT INTO shown_t VALUES (2, "+values[1]+")", "INSERT INTO shown_t VALUES (3, NULL)")
		rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "SHOWN_T", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		shown := rows.GetRows()[0].GetCells()[1].GetText()
		for name, filter := range map[string]*dbselectv1.ColumnFilter{
			"equals": dbselectv1.ColumnFilter_builder{Column: proto.String("C"), Equals: proto.String(shown)}.Build(),
			"in":     dbselectv1.ColumnFilter_builder{Column: proto.String("C"), In: dbselectv1.ValueSet_builder{Values: []string{shown, shown}}.Build()}.Build(),
		} {
			found, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: "SHOWN_T", Limit: 10, Filters: []*dbselectv1.ColumnFilter{filter}})
			if err != nil || len(found.GetRows()) != 1 || found.GetRows()[0].GetCells()[0].GetText() != "1" {
				t.Errorf("%s: %s %q finds %v, %v", typ, name, shown, found.GetRows(), err)
			}
		}
	}
}
