package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestBytesKeys(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		enginetest.BytesKeys(t, enginetest.Bytes{
			DB:     open(t, s),
			Schema: schema,
			Fold:   strings.ToUpper,
			Drop:   []string{"DROP TABLE uuid_kids PURGE", "DROP TABLE uuids PURGE"},
			Setup: []string{
				"CREATE TABLE uuids (id RAW(16) DEFAULT SYS_GUID() NOT NULL PRIMARY KEY, label VARCHAR2(20) NOT NULL, photo RAW(8), big BLOB)",
				"CREATE TABLE uuid_kids (id NUMBER(9) NOT NULL PRIMARY KEY, uuid_id RAW(16) NOT NULL REFERENCES uuids (id))",
				"INSERT INTO uuids (label) SELECT 'a' FROM dual UNION ALL SELECT 'b' FROM dual UNION ALL SELECT 'c' FROM dual",
				"INSERT INTO uuid_kids SELECT 1, id FROM uuids WHERE label = 'c' UNION ALL SELECT 2, id FROM uuids WHERE label = 'c'",
			},
			Literal: func(hex string) string { return "HEXTORAW('" + hex + "')" },
		})
	})
}
