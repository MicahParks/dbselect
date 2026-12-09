package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestBytesKeys(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		enginetest.BytesKeys(t, enginetest.Bytes{
			DB:     openAs(t, url, "dbselect"),
			Schema: "dbo",
			Drop:   []string{"DROP TABLE IF EXISTS uuid_kids, uuids"},
			Setup: []string{
				"CREATE TABLE uuids (id BINARY(16) NOT NULL PRIMARY KEY, label NVARCHAR(20) NOT NULL, photo VARBINARY(8), big VARBINARY(MAX))",
				"CREATE TABLE uuid_kids (id INT NOT NULL PRIMARY KEY, uuid_id BINARY(16) NOT NULL REFERENCES uuids (id))",
				"INSERT INTO uuids (id, label) VALUES (CAST(NEWID() AS BINARY(16)), N'a'), (CAST(NEWID() AS BINARY(16)), N'b'), (CAST(NEWID() AS BINARY(16)), N'c')",
				"INSERT INTO uuid_kids SELECT 1, id FROM uuids WHERE label = N'c' UNION ALL SELECT 2, id FROM uuids WHERE label = N'c'",
			},
			Literal: func(hex string) string { return "0x" + hex },
		})
	})
}
