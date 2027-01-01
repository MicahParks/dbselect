package oracle

import (
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

// TestUndoTypedJSON: a date, a float, and bytes inside a JSON value are still those once a change of the value is undone,
// and a document that spells one out as MongoDB does is still that document.
func TestUndoTypedJSON(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		if db.major < jsons {
			t.Skip("it has no JSON type")
		}
		t.Cleanup(func() { enginetest.Try(t, db, "DROP TABLE typed_json PURGE") })
		enginetest.Exec(t, db, "CREATE TABLE typed_json (id NUMBER(9) PRIMARY KEY, c JSON)",
			`INSERT INTO typed_json VALUES (1, JSON_OBJECT('d' VALUE DATE '2026-03-04', 't' VALUE TIMESTAMP '2026-03-04 05:06:07.123', 'f' VALUE 0.1F, 'r' VALUE HEXTORAW('00FF') RETURNING JSON))`,
			`INSERT INTO typed_json VALUES (2, JSON('{"_id":{"$oid":"5f9d88b2c8d1e4a3b2c1d0e9"},"at":{"$oracleDate":"2026-03-04T00:00:00"}}'))`,
			`INSERT INTO typed_json VALUES (3, JSON('{"price":"$5","b":1,"a":1.50}'))`,
			"INSERT INTO typed_json VALUES (4, JSON('null'))",
			// Longer than a function takes as text.
			"INSERT INTO typed_json SELECT 5, JSON_ARRAYAGG(JSON_OBJECT('d' VALUE DATE '2026-03-04' + LEVEL RETURNING JSON) RETURNING JSON) FROM dual CONNECT BY LEVEL <= 2000", "COMMIT")
		held := func() string {
			t.Helper()
			var out string
			if err := db.db.QueryRowContext(t.Context(), "SELECT LISTAGG(id || ' ' || LENGTH(v) || ' ' || SUBSTR(v, 1, 300), CHR(10)) WITHIN GROUP (ORDER BY id) FROM (SELECT id, TO_CLOB(JSON_SERIALIZE(c RETURNING CLOB EXTENDED)) AS v FROM typed_json)").Scan(&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		was := held()
		text := func(s string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(s)}.Build() }
		for id, want := range map[string]string{"1": "a date, a float, and bytes", "2": "a document of MongoDB's", "3": "a plain document", "4": "JSON's null", "5": "a long document"} {
			key := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{text(id)}}.Build()
			for how, change := range map[string]engine.Changes{
				"edited": {Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key, Changes: []*dbselectv1.CellChange{
					dbselectv1.CellChange_builder{Column: proto.String("C"), Value: text(`{"edited":true}`)}.Build()}}.Build()}},
				"deleted": {Deletes: []*dbselectv1.RowKey{key}},
			} {
				t.Run(want+" "+how, func(t *testing.T) {
					apply := func(c engine.Changes, backs ...undo.Back) *undo.Commit {
						t.Helper()
						stmts, err := db.Plan(t.Context(), schema, "TYPED_JSON", c)
						if err != nil {
							t.Fatal(err)
						}
						done, err := undo.Apply(t.Context(), db, schema, "TYPED_JSON", c, stmts, backs)
						if err != nil {
							t.Fatal(err)
						}
						return done
					}
					done := apply(change)
					staged, left, err := undo.Stage(t.Context(), db, done)
					if err != nil || len(left) > 0 || len(staged) != 1 {
						t.Fatalf("staged %d rows, left %v: %v", len(staged), left, err)
					}
					apply(engine.Changes{}, undo.Back{Commit: done, Row: staged[0].Row})
					if got := held(); got != was {
						t.Errorf("the table holds\n%s\nwant\n%s", got, was)
					}
				})
			}
		}
	})
}
