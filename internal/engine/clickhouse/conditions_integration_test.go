package clickhouse

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var conditioned = []enginetest.Sought{
	{Type: "Int32", Value: "-5", Other: "5"}, {Type: "UInt64", Value: "18446744073709551615", Other: "18446744073709551614"}, {Type: "Int256", Value: "toInt256('-57896044618658097711785492504343953926634992332820282019728792003956564819968')", Other: "1"}, {Type: "Nullable(Int8)", Value: "5", Other: "6"},
	{Type: "Float32", Value: "0.1", Other: "0.2"}, {Type: "Float64", Value: "0.1", Other: "0.2"}, {Type: "Float64", Value: "1e300", Other: "1e301"}, {Type: "Nullable(Float64)", Value: "nan", Other: "inf"}, {Type: "Float32", Value: "-inf", Other: "inf"}, {Type: "BFloat16", Value: "0.1", Other: "0.2"},
	{Type: "Decimal(10, 2)", Value: "1.5", Other: "1.51"}, {Type: "Decimal(40, 5)", Value: "'12345678901234567890123.00001'", Other: "'12345678901234567890123.00002'"}, {Type: "Bool", Value: "true", Other: "false"},
	{Type: "String", Value: `'C:\\temp\\it''s'`, Other: "'C'"}, {Type: "String", Value: "'a\tb\nc'", Other: "'a'"}, {Type: "String", Value: "unhex('00ff')", Other: "unhex('00')"}, {Type: "FixedString(4)", Value: "'ab'", Other: "'abc'"}, {Type: "FixedString(4)", Value: "unhex('00ff')", Other: "'ab'"}, {Type: "LowCardinality(Nullable(String))", Value: "'lc'", Other: "'lo'"},
	{Type: "UUID", Value: "'61f0c404-5cb3-11e7-907b-a6006ad3dba0'", Other: "'61f0c404-5cb3-11e7-907b-a6006ad3dba1'"}, {Type: "Enum8('a' = 1, 'it\\'s' = 2)", Value: "'it\\'s'", Other: "'a'"}, {Type: "IPv4", Value: "'1.2.3.4'", Other: "'1.2.3.5'"}, {Type: "IPv6", Value: "'2001:db8::1'", Other: "'::1'"},
	{Type: "Date", Value: "'2024-01-15'", Other: "'2024-01-16'"}, {Type: "Date32", Value: "'1901-01-15'", Other: "'1901-01-16'"}, {Type: "DateTime", Value: "'2024-01-15 10:30:00'", Other: "'2024-01-15 10:30:01'"}, {Type: "DateTime('Asia/Tokyo')", Value: "'2024-01-15 10:30:00'", Other: "'2024-01-15 10:30:01'"},
	{Type: "DateTime64(3)", Value: "'2024-01-15 10:30:00.123'", Other: "'2024-01-15 10:30:00'"}, {Type: "DateTime64(9, 'UTC')", Value: "'2024-01-15 10:30:00.123456789'", Other: "'2024-01-15 10:30:00.123456788'"}, {Type: "Time", Value: "'-01:00:00'", Other: "'01:00:00'"}, {Type: "Time64(3)", Value: "'12:34:56.789'", Other: "'12:34:56'"},
	{Type: "Array(UInt8)", Value: "[1, 2]", Other: "[2, 1]"}, {Type: "Array(Nullable(String))", Value: `['a', NULL, 'it\'s', 'c\\d']`, Other: "['a']"}, {Type: "Array(DateTime64(3, 'UTC'))", Value: "['2024-01-15 10:30:00.1']", Other: "[]"}, {Type: "Array(Float64)", Value: "[nan]", Other: "[1]"},
	{Type: "Tuple(UInt8, String)", Value: "(1, 'x')", Other: "(1, 'y')"}, {Type: "Tuple(a UInt8, b Array(String))", Value: "(1, ['x'])", Other: "(1, [])"}, {Type: "Map(String, UInt8)", Value: "map('a', 1, 'k', 2)", Other: "map('a', 1)"},
	{Type: "JSON", Value: `'{"a": 1, "b": [1, 2], "c": {"d": "x/y it\'s", "e": true}}'`, Other: `'{"a": 2}'`}, {Type: "Variant(Int32, String)", Value: "'x'", Other: "1"}, {Type: "Dynamic", Value: "[1, 2]", Other: "1"}, {Type: "IntervalDay", Value: "toIntervalDay(3)", Other: "toIntervalDay(4)"},
	{Type: "Point", Value: "(1.5, 2)", Other: "(2, 1)"}, {Type: "Polygon", Value: "[[(0, 0), (1, 0), (1, 1)]]", Other: "[]"}, {Type: "SimpleAggregateFunction(sum, UInt64)", Value: "5", Other: "6"},
	{Type: "AggregateFunction(sum, UInt64)", Value: "initializeAggregation('sumState', toUInt64(300))", Other: "initializeAggregation('sumState', toUInt64(1))"}, {Type: "AggregateFunction(min, String)", Value: "initializeAggregation('minState', 'b')", Other: "initializeAggregation('minState', 'a')"},
}

func TestConditions(t *testing.T) {
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			enginetest.Conditions(t, enginetest.Conditioned{
				DB: open(t, protocol), Schema: "dbselect", Sought: conditioned,
				Create: func(table, columnType string) string {
					return "CREATE TABLE " + table + " (id UInt8, c " + columnType + ") ENGINE = MergeTree ORDER BY id"
				},
			})
		})
	}
}
