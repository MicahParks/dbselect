package clickhouse

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestInexact holds the rare values whose text stores another to what a copied row says of them, and the common ones
// beside them to nothing.
func TestInexact(t *testing.T) {
	const (
		floats = "the JSON's floats without a fraction become whole numbers, or text past 64 bits"
		time   = "its time comes twice as the clocks go back, and the first is stored"
	)
	rare := func(columnType, value, want string) enginetest.Rare {
		return enginetest.Rare{Type: columnType, Value: value, Page: want, Query: want}
	}
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			enginetest.Inexact(t, enginetest.Inexactness{
				DB: open(t, protocol), Schema: "dbselect", InsertOnly: true,
				Create: func(table, columnType string) string {
					return "CREATE TABLE " + table + " (id UInt8, c " + columnType + ") ENGINE = MergeTree ORDER BY id"
				},
				Stored: func(columnType string) string {
					if strings.HasPrefix(columnType, "JSON") {
						return "toString(JSONAllPathsWithTypes(c)) || toString(arrayMap(x -> JSONAllPathsWithTypes(x), c.l[]))"
					}
					if strings.HasPrefix(columnType, "Array") {
						return "toString(arrayMap(x -> toTimeZone(x, 'UTC'), c))"
					}
					if strings.Contains(columnType, "DateTime") {
						return "toString(toTimeZone(c, 'UTC'))"
					}
					return "toString(c)"
				},
				Values: []enginetest.Rare{
					rare("JSON", `'{"a": 1.0}'`, floats), rare("JSON", `'{"b": {"a": [1.0, null, 2.0]}}'`, floats), rare("JSON", `'{"a": 1e20}'`, floats), rare("JSON", `'{"l": [{"x": 2.0}]}'`, floats),
					rare("JSON", `'{"a": 1, "b": 1.5, "c": [1.0, 1.5], "d": "1.0", "e": 1e300, "f": [1, 2], "g": true, "l": [{"x": 2}]}'`, ""), rare("JSON(a Float64)", `'{"a": 1.0}'`, ""),
					rare("DateTime('America/New_York')", "1730615400", time), rare("DateTime64(3, 'Europe/Berlin')", "fromUnixTimestamp64Milli(1729992600500)", time), rare("Array(DateTime('America/New_York'))", "[toDateTime(1730615400)]", time), rare("Nullable(DateTime('Australia/Lord_Howe'))", "1775314800", time),
					rare("DateTime('America/New_York')", "1730611800", ""), rare("DateTime('America/New_York')", "1730619000", ""), rare("DateTime('America/New_York')", "1710055800", ""), rare("Date", "'2024-11-03'", ""), rare("DateTime('UTC')", "1730615400", ""),
				},
			})
		})
	}
}
