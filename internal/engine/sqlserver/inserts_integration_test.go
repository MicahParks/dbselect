package sqlserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestInsertsBytes(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		enginetest.InsertsBytes(t, enginetest.Inserted{
			DB:     openAs(t, url, "dbselect"),
			Schema: "dbo",
			// SQL Server gives a rowversion itself: what one was goes to a column of bytes.
			Create: func(table string) string {
				stamp := "ROWVERSION"
				if strings.HasSuffix(table, "_to") {
					stamp = "BINARY(8)"
				}
				return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, fixed BINARY(4), photo VARBINARY(20), big VARBINARY(MAX), old IMAGE, stamp " + stamp + ", node HIERARCHYID, place GEOGRAPHY, drawn GEOMETRY, label NVARCHAR(20))"
			},
			Fill: []string{
				`INSERT INTO inserted_from (id, fixed, photo, big, old, node, place, drawn, label) VALUES (1, 0x00FF, 0x00FF275C10, CAST(REPLICATE(CAST(0x00FF275C AS VARBINARY(MAX)), 50000) AS VARBINARY(MAX)), 0x5C7830306666, '/1/2/', geography::Point(1, 2, 4326), geometry::Point(1, 2, 0), N'\x00ff')`,
				"INSERT INTO inserted_from (id, fixed, photo, big, old, label) VALUES (2, 0x61626364, 0x, 0x, 0x, N'')",
				"INSERT INTO inserted_from (id) VALUES (3)",
			},
			Stored: `CONCAT(id, '|', COALESCE(CONVERT(VARCHAR(MAX), fixed, 2), 'NULL'), '|', COALESCE(CONVERT(VARCHAR(MAX), photo, 2), 'NULL'), '|', COALESCE(CONVERT(VARCHAR(MAX), DATALENGTH(big)) + CONVERT(VARCHAR(MAX), HASHBYTES('SHA2_256', big), 2), 'NULL'), '|',
				COALESCE(CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), old), 2), 'NULL'), '|', CONVERT(VARCHAR(MAX), CONVERT(BINARY(8), stamp), 2), '|', COALESCE(node.ToString(), 'NULL'), '|', COALESCE(place.ToString(), 'NULL'), '|', COALESCE(drawn.ToString(), 'NULL'), '|', COALESCE(CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(40), label), 2), 'NULL'))`,
			Found: []string{"fixed", "photo", "big", "stamp", "node", "label"},
		})
	})
}

// A sql_variant keeps the type of each value, and its column says none.
func TestInsertsVariant(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		enginetest.InsertsBytes(t, enginetest.Inserted{
			DB:     openAs(t, url, "dbselect"),
			Schema: "dbo",
			Create: func(table string) string {
				return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, any_value SQL_VARIANT)"
			},
			Fill:   []string{"INSERT INTO inserted_from VALUES (1, 0x00FF10), (2, N'it''s'), (3, 0x), (4, NULL)"},
			Stored: "CONCAT(id, '|', CONVERT(VARCHAR(20), SQL_VARIANT_PROPERTY(any_value, 'BaseType')), '|', CONVERT(VARCHAR(100), CONVERT(VARBINARY(40), any_value), 2))",
			Found:  []string{"any_value"},
		})
	})
}
