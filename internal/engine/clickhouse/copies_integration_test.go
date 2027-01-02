package clickhouse

import (
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	wholeFloat = `'{"a": 1.0, "b": 1.5}'`
	secondTime = "1730615400"
)

var copied = []enginetest.Sought{
	{Type: "Int128", Value: "-5"}, {Type: "UInt256", Value: "toUInt256('115792089237316195423570985008687907853269984665640564039457584007913129639935')"}, {Type: "Float64", Value: "862310.84976030188"}, {Type: "Float64", Value: "5e-324"}, {Type: "Float32", Value: "1234567.9"}, {Type: "Nullable(Float32)", Value: "nan"}, {Type: "Decimal(76, 20)", Value: "'-12345678901234567890123.00001'"},
	{Type: "String", Value: `'a\0b\r\n;--/*'`}, {Type: "String", Value: `'\\xff41'`}, {Type: "LowCardinality(Nullable(String))", Value: `'\\xff41'`}, {Type: "Enum16('a' = -1000, '' = 2)", Value: "''"}, {Type: "Nullable(Enum8('a' = 1))", Value: "'a'"}, {Type: "LowCardinality(String)", Value: "''"}, {Type: "Nullable(UUID)", Value: "'61f0c404-5cb3-11e7-907b-a6006ad3dba0'"},
	{Type: "DateTime64(6, 'America/New_York')", Value: "'2024-07-15 10:30:00.000001'"}, {Type: "DateTime64(3)", Value: "'1900-01-01 00:00:00.5'"}, {Type: "Nullable(DateTime)", Value: "'1970-01-01 00:00:00'"}, {Type: "Date32", Value: "'2299-12-31'"},
	{Type: "Array(Array(String))", Value: `[['it\'s "x"', '\\'], []]`}, {Type: "Array(Nullable(Int8))", Value: "[NULL, -1]"}, {Type: "Array(UUID)", Value: "['61f0c404-5cb3-11e7-907b-a6006ad3dba0']"}, {Type: "Array(Date)", Value: "['2024-01-15']"}, {Type: "Array(Decimal(10, 3))", Value: "[1.5]"}, {Type: "Array(IPv4)", Value: "['1.2.3.4']"}, {Type: "Array(Bool)", Value: "[true]"}, {Type: `Array(Enum8('it\'s' = 1))`, Value: `['it\'s']`}, {Type: "Array(String)", Value: "[unhex('00ff')]"},
	{Type: "Tuple(DateTime64(3, 'UTC'), Nullable(String), Map(String, Array(UInt8)))", Value: "('2024-01-15 10:30:00.1', NULL, map('a', [1, 2]))"}, {Type: "Map(Date, Tuple(a String, b Float64))", Value: "map('2024-01-15', ('x', 1.5))"}, {Type: "Map(LowCardinality(String), String)", Value: `map('it\'s', '\\\\')`},
	{Type: "Ring", Value: "[(0, 0), (1, 0), (1, 1)]"}, {Type: "IntervalMonth", Value: "toIntervalMonth(-3)"}, {Type: "Variant(Int32, String)", Value: "toInt32(5)"}, {Type: "Dynamic", Value: "5"}, {Type: "Dynamic", Value: "'5'"}, {Type: "Dynamic", Value: "toDate('2024-01-15')"}, {Type: "JSON", Value: `'{"a": "5", "d": "2024-01-15", "n": 1.5, "l": [{"x": 1}]}'`}, {Type: "JSON(a UInt8)", Value: `'{"a": 5}'`},
	{Type: "SimpleAggregateFunction(groupArrayArray, Array(String))", Value: "['a']"}, {Type: "JSON", Value: wholeFloat}, {Type: "DateTime('America/New_York')", Value: secondTime},
}

func TestCopies(t *testing.T) {
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			enginetest.Copies(t, enginetest.Copied{
				DB: open(t, protocol), Schema: "dbselect", Sought: slices.Concat(conditioned, copied),
				Untrue:   []string{"Variant(Int32, String)", "Dynamic", "JSON " + wholeFloat, "DateTime('America/New_York') " + secondTime},
				PageOnly: func(columnType string) bool { return strings.HasPrefix(columnType, "Aggregate") },
				Create: func(table, columnType string) string {
					return "CREATE TABLE " + table + " (id UInt8, c " + columnType + ") ENGINE = MergeTree ORDER BY id"
				},
				Stored: func(columnType string) string {
					switch {
					case strings.HasPrefix(columnType, "Variant"):
						return "toString(variantType(c))"
					case columnType == "Dynamic":
						return "toString(dynamicType(c))"
					case strings.HasPrefix(columnType, "JSON"):
						return "toString(JSONAllPathsWithTypes(c))"
					case strings.HasPrefix(columnType, "Aggregate"):
						return "hex(c)"
					}
					if strings.HasPrefix(columnType, "DateTime(") {
						return "toString(toTimeZone(c, 'UTC'))"
					}
					return "hex(toString(c))"
				},
			})
		})
	}
}

func TestCopiesFilled(t *testing.T) {
	enginetest.Fills(t, enginetest.Filled{
		DB: open(t, "native"), Schema: "dbselect", Given: "id, n, own", Values: "1, 21, 5", Left: []string{"twice", "thrice"},
		Create: func(table string) string {
			return "CREATE TABLE " + table + " (id UInt8, n UInt8, twice UInt16 MATERIALIZED n * 2, thrice UInt16 ALIAS n * 3, own UInt8 DEFAULT 7) ENGINE = MergeTree ORDER BY id"
		},
	})
}
