package trino

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var conditioned = []enginetest.Sought{
	{Type: "boolean", Value: "true", Other: "false"}, {Type: "tinyint", Value: "TINYINT '-7'", Other: "TINYINT '7'"}, {Type: "integer", Value: "5", Other: "6"}, {Type: "bigint", Value: "BIGINT '-9223372036854775808'", Other: "BIGINT '1'"},
	{Type: "real", Value: "REAL '0.1'", Other: "REAL '0.2'"}, {Type: "real", Value: "REAL 'NaN'", Other: "REAL '0.2'"}, {Type: "double", Value: "1e10", Other: "1e11"}, {Type: "double", Value: "0.1e0", Other: "0.2e0"}, {Type: "double", Value: "nan()", Other: "0.2e0"}, {Type: "double", Value: "-infinity()", Other: "infinity()"},
	{Type: "decimal(5,3)", Value: "DECIMAL '-12.340'", Other: "DECIMAL '12.341'"}, {Type: "decimal(38,0)", Value: "DECIMAL '12345678901234567890123456789012345678'", Other: "DECIMAL '12345678901234567890123456789012345677'"},
	{Type: "varchar", Value: `'C:\temp\it''s'`, Other: "'C'"}, {Type: "varchar(9)", Value: "'x'", Other: "'y'"}, {Type: "char(4)", Value: "'ab'", Other: "'abc'"}, {Type: "varbinary", Value: "X'00ff'", Other: "X'00'"},
	{Type: "json", Value: `JSON '{"b": 1, "a": [true, null, "it''s \" "]}'`, Other: `JSON '{"b": 1}'`}, {Type: "json", Value: `JSON '"a"'`, Other: `JSON '1'`},
	{Type: "date", Value: "DATE '0099-01-02'", Other: "DATE '0099-01-03'"}, {Type: "time(1)", Value: "TIME '01:02:03.4'", Other: "TIME '01:02:03'"}, {Type: "time(2) with time zone", Value: "TIME '10:30:00.12 +05:30'", Other: "TIME '10:30:00.12 +05:00'"},
	{Type: "timestamp(0)", Value: "TIMESTAMP '2024-03-10 02:30:00'", Other: "TIMESTAMP '2024-03-10 02:30:01'"}, {Type: "timestamp(9)", Value: "TIMESTAMP '2024-01-15 10:30:00.123456789'", Other: "TIMESTAMP '2024-01-15 10:30:00.123456788'"},
	{Type: "timestamp(3) with time zone", Value: "TIMESTAMP '2024-01-15 10:30:00.123 America/New_York'", Other: "TIMESTAMP '2024-01-15 10:30:00.123 UTC'"}, {Type: "timestamp(0) with time zone", Value: "TIMESTAMP '2024-01-15 10:30:00 +05:30'", Other: "TIMESTAMP '2024-01-15 10:30:00 UTC'"},
	{Type: "interval year to month", Value: "INTERVAL '-3' MONTH", Other: "INTERVAL '3' MONTH"}, {Type: "interval day to second", Value: "INTERVAL '2 03:04:05.678' DAY TO SECOND", Other: "INTERVAL '2' DAY"},
	{Type: "uuid", Value: "UUID '12151fd2-7586-11e9-8f9e-2a86e4085a59'", Other: "UUID '12151fd2-7586-11e9-8f9e-2a86e4085a58'"}, {Type: "ipaddress", Value: "IPADDRESS '10.0.0.1'", Other: "IPADDRESS '::1'"},
	{Type: "array(integer)", Value: "ARRAY[1, NULL, 3]", Other: "ARRAY[1]"}, {Type: "array(timestamp(6))", Value: "ARRAY[TIMESTAMP '2024-01-15 10:30:00.123456']", Other: "ARRAY[]"}, {Type: "array(varbinary)", Value: "ARRAY[X'0a']", Other: "ARRAY[]", Unoffered: true},
	{Type: "array(double)", Value: "ARRAY[1.5e0, 1e10]", Other: "ARRAY[]"}, {Type: "array(decimal(5,3))", Value: "ARRAY[DECIMAL '12.340']", Other: "ARRAY[]"}, {Type: "array(time(1))", Value: "ARRAY[TIME '01:02:03.4']", Other: "ARRAY[]", Unoffered: true}, {Type: "array(uuid)", Value: "ARRAY[UUID '12151fd2-7586-11e9-8f9e-2a86e4085a59']", Other: "ARRAY[]", Unoffered: true},
	{Type: "map(varchar(1), double)", Value: "MAP(ARRAY['z', 'a'], ARRAY[1.5e0, 2e0])", Other: "MAP()"}, {Type: `row(id integer, "The Name" varchar)`, Value: "ROW(1, 'x')", Other: "ROW(1, 'y')"}, {Type: "row(integer, date)", Value: "ROW(1, DATE '2024-01-01')", Other: "ROW(1, DATE '2024-01-02')", Unoffered: true},
	{Type: "hyperloglog", Value: "CAST(X'020C03008003440000583D5B802008DE' AS hyperloglog)", Other: "NULL"}, {Type: "tdigest", Value: "CAST(X'00000000000000F03F00000000000008400000000000005940000000000000084003000000000000000000F03F00000000000000400000000000000840000000000000F03F000000000000F03F000000000000F03F' AS tdigest)", Other: "NULL"}, {Type: "qdigest(bigint)", Value: "CAST(X'007B14AE47E17A843F00000000000000000000000000000000010000000000000003000000000000000500000000000000000000F03F010000000000008000000000000000F03F020000000000008000000000000000F03F030000000000008003000000000000000002000000000000800700000000000000000100000000000080' AS qdigest(bigint))", Other: "NULL"},
}

func TestConditions(t *testing.T) {
	enginetest.Conditions(t, enginetest.Conditioned{
		DB: open(t), Schema: schema,
		Create: func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id integer, c " + columnType + ")"
		},
		Sought: conditioned,
	})
}
