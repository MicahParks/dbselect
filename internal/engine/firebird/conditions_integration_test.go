package firebird

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var conditioned = []enginetest.Sought{
	{Type: "INTEGER", Value: "-5", Other: "5"}, {Type: "BIGINT", Value: "9223372036854775807", Other: "9223372036854775806"}, {Type: "INT128", Value: "170141183460469231731687303715884105727", Other: "170141183460469231731687303715884105726"},
	{Type: "NUMERIC(10,2)", Value: "-1.5", Other: "1.5"}, {Type: "NUMERIC(38,5)", Value: "123456789012345678901234.00001", Other: "123456789012345678901234.00002"},
	{Type: "FLOAT", Value: "0.1", Other: "0.2"}, {Type: "FLOAT", Value: "1234567.9", Other: "1234567.5"}, {Type: "DOUBLE PRECISION", Value: "0.1", Other: "0.2"}, {Type: "DOUBLE PRECISION", Value: "1e300", Other: "1e299"},
	{Type: "DECFLOAT(16)", Value: "1.5E+300", Other: "1"}, {Type: "DECFLOAT(34)", Value: "1234567890123456789012345678901234", Other: "1234567890123456789012345678901235"}, {Type: "DECFLOAT(34)", Value: "CAST('NaN' AS DECFLOAT(34))", Other: "1"}, {Type: "DECFLOAT(34)", Value: "CAST('-Infinity' AS DECFLOAT(34))", Other: "1"},
	{Type: "BOOLEAN", Value: "TRUE", Other: "FALSE"}, {Type: "VARCHAR(40)", Value: `'C:\temp\it''s'`, Other: "'C'"}, {Type: "CHAR(5)", Value: "'ab'", Other: "'abc'"}, {Type: "VARCHAR(8191) CHARACTER SET UTF8", Value: "RPAD('é', 8191, 'é')", Other: "'é'"}, {Type: "VARCHAR(10) CHARACTER SET WIN1252", Value: "'é'", Other: "'è'"},
	{Type: "VARCHAR(4) CHARACTER SET OCTETS", Value: "x'00ff'", Other: "x'00'"}, {Type: "CHAR(4) CHARACTER SET OCTETS", Value: "x'00ff'", Other: "x'01'"}, {Type: "BLOB SUB_TYPE BINARY", Value: "x'00ff'", Other: "x'00'"}, {Type: "BLOB SUB_TYPE -5", Value: "x'00ff'", Other: "x'00'"},
	{Type: "BLOB SUB_TYPE TEXT", Value: "'it''s\nb'", Other: "'a'"}, {Type: "BLOB SUB_TYPE TEXT CHARACTER SET UTF8", Value: "CAST(RPAD('é', 8000, 'é') AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8) || RPAD('é', 8000, 'é') || RPAD('é', 8000, 'é')", Other: "'é'"},
	{Type: "DATE", Value: "DATE '2024-01-15'", Other: "DATE '2024-01-16'"}, {Type: "TIME", Value: "TIME '10:30:00.1234'", Other: "TIME '10:30:00'"}, {Type: "TIMESTAMP", Value: "TIMESTAMP '2024-01-15 10:30:00.1230'", Other: "TIMESTAMP '2024-01-15 10:30:00'"},
	{Type: "TIMESTAMP WITH TIME ZONE", Value: "TIMESTAMP '2024-07-15 10:30:00 Europe/Berlin'", Other: "TIMESTAMP '2024-07-15 10:30:00 UTC'"}, {Type: "TIMESTAMP WITH TIME ZONE", Value: "TIMESTAMP '2024-07-15 10:30:00 -05:00'", Other: "TIMESTAMP '2024-07-15 10:30:00 UTC'"}, {Type: "TIME WITH TIME ZONE", Value: "TIME '10:30:00 -05:00'", Other: "TIME '10:30:00 UTC'"},
}

func TestConditions(t *testing.T) {
	enginetest.Conditions(t, enginetest.Conditioned{
		DB: open(t), Schema: publicSchema, Fold: strings.ToUpper,
		Create: func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id INTEGER NOT NULL PRIMARY KEY, c " + columnType + ")"
		},
		Sought: conditioned,
	})
}
