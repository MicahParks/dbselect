package mysql

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestInsertsBytes(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			vector, vectorHex, one := "", "", ""
			if name == "MariaDB" {
				vector, vectorHex = ", v VECTOR(2)", ", COALESCE(HEX(v), 'NULL')"
				one = ", x'0000803f00000040'"
			}
			null := ""
			if vector != "" {
				null = ", NULL"
			}
			enginetest.InsertsBytes(t, enginetest.Inserted{
				DB:     open(t, server.env, false).wrap(),
				Schema: schema,
				Create: func(table string) string {
					return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, fixed BINARY(4), photo VARBINARY(20), tiny TINYBLOB, big LONGBLOB, flags BIT(10), one BIT(1), place GEOMETRY, label VARCHAR(20) CHARACTER SET utf8mb4, note TEXT" + vector + ")"
				},
				Fill: []string{
					`INSERT INTO inserted_from VALUES (1, x'00ff', x'00ff275c10', x'5c7830306666', REPEAT(x'00ff275c', 50000), b'1000000001', b'1', ST_GeomFromText('POINT(1 2)', 4326), '\\x00ff', '\\x'` + one + `)`,
					"INSERT INTO inserted_from VALUES (2, x'61626364', '', '', '', 0, 0, NULL, '', 'C:\\\\it''s'" + null + ")",
					"INSERT INTO inserted_from (id) VALUES (3)",
				},
				Stored: "CONCAT_WS('|', id, COALESCE(HEX(fixed), 'NULL'), COALESCE(HEX(photo), 'NULL'), COALESCE(HEX(tiny), 'NULL'), COALESCE(SHA2(big, 256), 'NULL'), COALESCE(HEX(flags), 'NULL'), COALESCE(HEX(one), 'NULL'), COALESCE(HEX(place), 'NULL'), COALESCE(HEX(label), 'NULL'), COALESCE(HEX(note), 'NULL')" + vectorHex + ")",
				Found:  []string{"fixed", "photo", "tiny", "big", "flags", "one", "label"},
			})
		})
	}
}
