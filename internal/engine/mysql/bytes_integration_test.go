package mysql

import (
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestBytesKeys(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			enginetest.BytesKeys(t, enginetest.Bytes{
				DB:     open(t, server.env, false).wrap(),
				Schema: schema,
				Drop:   []string{"DROP TABLE IF EXISTS uuid_kids, uuids"},
				Setup: []string{
					"CREATE TABLE uuids (id BINARY(16) NOT NULL PRIMARY KEY, label VARCHAR(20) NOT NULL, photo VARBINARY(8), big BLOB)",
					"CREATE TABLE uuid_kids (id INT NOT NULL PRIMARY KEY, uuid_id BINARY(16) NOT NULL, FOREIGN KEY (uuid_id) REFERENCES uuids (id))",
					"INSERT INTO uuids (id, label) VALUES (UNHEX(REPLACE(UUID(), '-', '')), 'a'), (UNHEX(REPLACE(UUID(), '-', '')), 'b'), (UNHEX(REPLACE(UUID(), '-', '')), 'c')",
					"INSERT INTO uuid_kids SELECT 1, id FROM uuids WHERE label = 'c' UNION ALL SELECT 2, id FROM uuids WHERE label = 'c'",
				},
				Literal: func(hex string) string { return "x'" + hex + "'" },
			})
		})
	}
}

// A BIT is shown as its bytes and compared as a number.
func TestBitKeys(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t, server.env, false)
			ctx := t.Context()
			enginetest.Exec(t, db.wrap(), "DROP TABLE IF EXISTS bit_keys", "CREATE TABLE bit_keys (b BIT(10) NOT NULL PRIMARY KEY, label VARCHAR(20))", "INSERT INTO bit_keys VALUES (b'1000000001', 'a')")
			result, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "bit_keys", Limit: 1})
			if err != nil || result.GetRows()[0].GetCells()[0].GetText() != `\x0201` {
				t.Fatalf("%v, %v", result, err)
			}
			_, _, err = commit(ctx, db, schema, "bit_keys", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
				Key: key(`\x0201`), Changes: []*dbselectv1.CellChange{change("b", cell("0003")), change("label", cell("b"))},
			}.Build()}})
			if n, _ := db.Count(ctx, schema, "bit_keys", nil, "b = b'11' AND label = 'b'"); err != nil || n != 1 {
				t.Errorf("an edit by a BIT: %d, %v", n, err)
			}
			filter := dbselectv1.ColumnFilter_builder{Column: proto.String("b"), Contains: proto.String(`\x0003`)}.Build()
			if n, err := db.Count(ctx, schema, "bit_keys", []*dbselectv1.ColumnFilter{filter}, ""); err != nil || n != 1 {
				t.Errorf("a BIT contains its bytes' hex: %d, %v", n, err)
			}
		})
	}
}
