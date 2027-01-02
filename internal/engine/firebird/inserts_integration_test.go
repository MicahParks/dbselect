package firebird

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestInsertsBytes(t *testing.T) {
	big := "CAST('' AS BLOB SUB_TYPE BINARY)" + strings.Repeat(" || LPAD(CAST('' AS VARCHAR(30000) CHARACTER SET OCTETS), 30000, x'00ff275c41')", 4)
	enginetest.InsertsBytes(t, enginetest.Inserted{
		DB:     open(t),
		Schema: publicSchema,
		Fold:   strings.ToUpper,
		Create: func(table string) string {
			return "CREATE TABLE " + table + " (id INTEGER NOT NULL PRIMARY KEY, fixed CHAR(4) CHARACTER SET OCTETS, photo VARCHAR(20) CHARACTER SET OCTETS, big BLOB SUB_TYPE BINARY, own BLOB SUB_TYPE -5, note BLOB SUB_TYPE TEXT, plain BLOB SUB_TYPE TEXT CHARACTER SET NONE, label VARCHAR(20), code CHAR(8))"
		},
		Fill: []string{
			`INSERT INTO inserted_from VALUES (1, x'00ff275c', x'00ff275c10', ` + big + `, x'00ff', '\x00ff', '\x00ff', '\x00ff', '\x00ff')`,
			"INSERT INTO inserted_from VALUES (2, x'61626364', x'', x'', x'', '', '', '', '')",
			"INSERT INTO inserted_from (id) VALUES (3)",
		},
		Stored: "id || '|' || COALESCE(HEX_ENCODE(fixed), 'NULL') || '|' || COALESCE(HEX_ENCODE(photo), 'NULL') || '|' || COALESCE(OCTET_LENGTH(big) || HEX_ENCODE(CRYPT_HASH(big USING SHA256)), 'NULL') || '|' || COALESCE(OCTET_LENGTH(own) || HEX_ENCODE(CRYPT_HASH(own USING SHA256)), 'NULL') || '|' || COALESCE(CAST(note AS VARCHAR(20)), 'NULL') || '|' || COALESCE(CAST(plain AS VARCHAR(20)), 'NULL') || '|' || COALESCE(label, 'NULL') || '|' || COALESCE(code, 'NULL')",
		Found:  []string{"fixed", "photo", "big", "label", "code"},
	})
}
