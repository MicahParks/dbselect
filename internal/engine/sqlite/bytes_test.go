package sqlite

import (
	"testing"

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
