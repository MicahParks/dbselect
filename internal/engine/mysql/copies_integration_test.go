package mysql

import (
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var copied = []enginetest.Sought{
	{Type: "BIGINT", Value: "-9223372036854775808"}, {Type: "DOUBLE", Value: "4.9406564584124654E-324"}, {Type: "DOUBLE", Value: "862310.84976030188"}, {Type: "DOUBLE", Value: "-1e-300"}, {Type: "FLOAT", Value: "3.4028234e38"}, {Type: "FLOAT", Value: "862310.85"}, {Type: "FLOAT", Value: "16777216"}, {Type: "FLOAT", Value: "0.3333333333"}, {Type: "FLOAT", Value: "2500001"}, {Type: "FLOAT", Value: "-1.000001"}, {Type: "FLOAT", Value: "0"},
	{Type: "VARCHAR(40)", Value: `'a\0b\r\nc\Z\t%\_'`}, {Type: "VARCHAR(40)", Value: "'ab  '"}, {Type: "CHAR(5) CHARACTER SET utf8mb4", Value: "'😀'"}, {Type: "VARCHAR(9) CHARACTER SET cp1251", Value: "_utf8mb4'Привет'"}, {Type: "VARCHAR(5) CHARACTER SET utf16", Value: "'é'"},
	{Type: "ENUM('a','')", Value: "''"}, {Type: "ENUM('a','1')", Value: "'1'"}, {Type: "ENUM('a')", Value: "'none'"}, {Type: "SET('a','b')", Value: "''"}, {Type: "BIT(64)", Value: "b'0'"}, {Type: "BLOB", Value: "''"}, {Type: "TINYINT UNSIGNED ZEROFILL", Value: "7"},
	{Type: "DATE", Value: "'2024-02-31'"}, {Type: "DATETIME", Value: "'0000-00-00 00:00:00'"}, {Type: "DATETIME(3)", Value: "'2024-02-31 10:30:00.5'"}, {Type: "DATE", Value: "'9999-12-31'"}, {Type: "TIME", Value: "'838:59:59'"}, {Type: "TIME(6)", Value: "'-00:00:00.000001'"},
	{Type: "JSON", Value: `'[1.0, 1e10, 18446744073709551615, null, "é\\u0000"]'`}, {Type: "JSON", Value: "'null'"},
	{Type: "GEOMETRYCOLLECTION", Value: "ST_GeomFromText('GEOMETRYCOLLECTION(POINT(1 2),LINESTRING(0 0,1 1))')"}, {Type: "POLYGON", Value: "ST_GeomFromText('POLYGON((0 0,1 0,1 1,0 0))')"},
}

// typed is a document of values that its text tells no type of.
const typed = "JSON_OBJECT('b', x'00ff', 'n', 1.50)"

// rounded are the FLOATs of which a query's result may show fewer digits than they have: all but zero.
var rounded = func() (out []string) {
	for _, k := range slices.Concat(conditioned, copied) {
		if k.Type == "FLOAT" && k.Value != "0" {
			out = append(out, k.Type+" "+k.Value)
		}
	}
	return out
}()

func TestCopies(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sought := slices.Concat(conditionedOn(name), copied)
			var asked []string
			if strings.HasPrefix(name, "MySQL") {
				sought = append(sought, enginetest.Sought{Type: "JSON", Value: typed})
				asked = []string{"JSON JSON_OBJECT('at', TIMESTAMP '2024-01-15 10:30:00')"}
			}
			enginetest.Copies(t, enginetest.Copied{
				DB: open(t, server.env, false).wrap(), Schema: schema, Session: []string{"SET SESSION sql_mode = 'ALLOW_INVALID_DATES'"}, Sought: sought,
				Untrue: []string{"JSON " + typed}, Rounded: slices.Concat(rounded, []string{"FLOAT(10,2) UNSIGNED"}), Asked: asked,
				Stored: func(columnType string) string {
					if strings.HasPrefix(columnType, "FLOAT") || strings.HasPrefix(columnType, "DOUBLE") {
						return "c + 0e0"
					}
					return "HEX(c)"
				},
			})
		})
	}
}

func TestCopiesFilled(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, id := range []string{"7", "0"} {
				t.Run(id, func(t *testing.T) {
					enginetest.Fills(t, enginetest.Filled{
						DB: open(t, server.env, false).wrap(), Schema: schema, Given: "id, n", Values: id + ", 21", Left: []string{"twice", "thrice"}, Session: []string{"SET SESSION sql_mode = 'NO_AUTO_VALUE_ON_ZERO'"},
						Create: func(table string) string {
							return "CREATE TABLE " + table + " (id INT AUTO_INCREMENT PRIMARY KEY, n INT, twice INT AS (n * 2) STORED, thrice INT AS (n * 3) VIRTUAL)"
						},
					})
				})
			}
		})
	}
}
