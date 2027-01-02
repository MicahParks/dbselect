package firebird

import (
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const notUTF8 = "CAST(x'ff41' AS VARCHAR(10) CHARACTER SET NONE)"

var copied = []enginetest.Sought{
	{Type: "SMALLINT", Value: "-32768"}, {Type: "BIGINT", Value: "-9223372036854775808"}, {Type: "INT128", Value: "-5"}, {Type: "DECIMAL(18,4)", Value: "12345678901234.5678"}, {Type: "DOUBLE PRECISION", Value: "862310.84976030188"}, {Type: "FLOAT", Value: "-1e-30"}, {Type: "DECFLOAT(34)", Value: "1E-6000"}, {Type: "DECFLOAT(34)", Value: "1.50"},
	{Type: "VARCHAR(40)", Value: "'a' || ASCII_CHAR(0) || ASCII_CHAR(13) || ASCII_CHAR(10) || 'b;--  '"}, {Type: "VARCHAR(10) CHARACTER SET UTF8", Value: "'😀'"}, {Type: "VARCHAR(20) CHARACTER SET NONE", Value: "'5'"}, {Type: "VARCHAR(10) CHARACTER SET NONE", Value: notUTF8}, {Type: "VARCHAR(4) CHARACTER SET OCTETS", Value: "x''"},
	{Type: "BLOB SUB_TYPE TEXT", Value: "''"}, {Type: "BLOB SUB_TYPE BINARY", Value: "x''"}, {Type: "BLOB SUB_TYPE TEXT CHARACTER SET WIN1252", Value: "'é'"}, {Type: "BLOB SUB_TYPE TEXT CHARACTER SET NONE", Value: "x'ff41'"}, {Type: "BLOB SUB_TYPE TEXT CHARACTER SET UTF8", Value: "CAST(RPAD('😀''', 8000, '😀''') AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8) || RPAD('😀''', 8000, '😀''') || RPAD('a', 8000, 'a') || RPAD('b', 8000, 'b') || RPAD('c', 8000, 'c')"},
	{Type: "DATE", Value: "DATE '0001-01-01'"}, {Type: "TIMESTAMP", Value: "TIMESTAMP '9999-12-31 23:59:59.9999'"}, {Type: "TIMESTAMP WITH TIME ZONE", Value: "TIMESTAMP '2024-10-27 02:30:00 Europe/Berlin'"}, {Type: "TIME WITH TIME ZONE", Value: "TIME '10:30:00.5 Europe/Berlin'"},
}

func TestCopies(t *testing.T) {
	enginetest.Copies(t, enginetest.Copied{
		DB: open(t), Schema: publicSchema, Fold: strings.ToUpper, Sought: slices.Concat(conditioned, copied),
		Create: func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id INTEGER NOT NULL PRIMARY KEY, c " + columnType + ")"
		},
		Rounded: []string{"VARCHAR(10) CHARACTER SET NONE " + notUTF8, "BLOB SUB_TYPE TEXT CHARACTER SET NONE x'ff41'"},
		Stored: func(columnType string) string {
			if strings.Contains(columnType, "CHAR(10)") || strings.Contains(columnType, "CHAR(20)") || strings.Contains(columnType, "CHAR(40)") {
				return "HEX_ENCODE(CAST(c AS VARCHAR(160) CHARACTER SET OCTETS))"
			}
			return ""
		},
	})
}

func TestCopiesFilled(t *testing.T) {
	for identity, left := range map[string][]string{"ALWAYS": {"ID", "TWICE"}, "BY DEFAULT": {"TWICE"}} {
		t.Run(identity, func(t *testing.T) {
			enginetest.Fills(t, enginetest.Filled{
				DB: open(t), Schema: publicSchema, Fold: strings.ToUpper, Given: "n", Values: "21", Left: left,
				Create: func(table string) string {
					return "CREATE TABLE " + table + " (id INTEGER GENERATED " + identity + " AS IDENTITY, n INTEGER, twice COMPUTED BY (n * 2))"
				},
			})
		})
	}
}
