package trino

import (
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var copied = []enginetest.Sought{
	{Type: "smallint", Value: "SMALLINT '-32768'"}, {Type: "double", Value: "5e-324"}, {Type: "double", Value: "862310.84976030188e0"}, {Type: "real", Value: "REAL '1234567.9'"}, {Type: "real", Value: "CAST(-infinity() AS real)"}, {Type: "decimal(20,0)", Value: "DECIMAL '5'"},
	{Type: "varchar", Value: `U&'a\000ab\0000c\+01F600'`}, {Type: "varchar", Value: "''"}, {Type: "varchar(20)", Value: "'a;--'"}, {Type: "json", Value: `JSON '{"n": 12345678901234567890.123456789}'`}, {Type: "char(3)", Value: "'   '"}, {Type: "varbinary", Value: "X''"},
	{Type: "date", Value: "DATE '-0044-03-15'"}, {Type: "timestamp(6) with time zone", Value: "TIMESTAMP '2024-11-03 01:30:00.123456 America/New_York'"}, {Type: "interval day to second", Value: "INTERVAL '-0 00:00:00.001' DAY TO SECOND"}, {Type: "interval year to month", Value: "INTERVAL '2-3' YEAR TO MONTH"},
	{Type: "array(varchar)", Value: `ARRAY['it''s', NULL, '"\', '']`}, {Type: "array(array(bigint))", Value: "ARRAY[ARRAY[1], ARRAY[], NULL]"}, {Type: "array(timestamp(3) with time zone)", Value: "ARRAY[TIMESTAMP '2024-01-15 10:30:00.123 +05:30']"}, {Type: "array(interval day to second)", Value: "ARRAY[INTERVAL '2' DAY]"}, {Type: "array(double)", Value: "ARRAY[nan(), -infinity(), 0.1e0]"}, {Type: "array(json)", Value: `ARRAY[JSON '{"a": [1, "x"]}', JSON 'null', JSON '"s"', NULL]`}, {Type: "array(char(3))", Value: "ARRAY['a']"}, {Type: "array(decimal(38,2))", Value: "ARRAY[DECIMAL '123456789012345678901234567890123456.78']"}, {Type: "array(real)", Value: "ARRAY[REAL '0.1']"}, {Type: "array(boolean)", Value: "ARRAY[true, NULL]"}, {Type: "array(ipaddress)", Value: "ARRAY[IPADDRESS '10.0.0.1']"},
	{Type: "map(integer, varchar)", Value: "MAP(ARRAY[2, 1], ARRAY['b', NULL])"}, {Type: "map(date, array(integer))", Value: "MAP(ARRAY[DATE '2024-01-15'], ARRAY[ARRAY[1, 2]])"}, {Type: "map(double, varbinary)", Value: "MAP(ARRAY[1.5e0], ARRAY[X'00ff'])"}, {Type: "map(varchar, row(a integer, b varchar))", Value: "MAP(ARRAY['it''s'], ARRAY[ROW(1, 'x')])"}, {Type: "map(row(integer, varchar), integer)", Value: "MAP(ARRAY[ROW(1, 'a')], ARRAY[2])"},
	{Type: `row(a row(integer, varchar), "b ""c""" array(date), c timestamp(3))`, Value: "ROW(ROW(1, NULL), ARRAY[DATE '2024-01-15'], TIMESTAMP '2024-01-15 10:30:00.123')"}, {Type: "row(a integer, a integer)", Value: "ROW(1, 2)"}, {Type: "array(row(x integer))", Value: "ARRAY[ROW(1), NULL]"}, {Type: "row(a integer, varchar)", Value: "ROW(1, 'b')"},
}

// A result holds a time's fraction to nine digits, and does not say what a qdigest is of.
var rounded = []enginetest.Sought{
	{Type: "timestamp(12)", Value: "TIMESTAMP '2024-01-15 10:30:00.123456789012'"}, {Type: "time(12)", Value: "TIME '23:59:59.999999999999'"}, {Type: "timestamp(12) with time zone", Value: "TIMESTAMP '2024-01-15 10:30:00.123456789012 UTC'"},
}

func TestCopies(t *testing.T) {
	create := func(table, columnType string) string {
		return "CREATE TABLE " + table + " (id integer, c " + columnType + ")"
	}
	t.Run("page", func(t *testing.T) {
		enginetest.Copies(t, enginetest.Copied{DB: open(t), Schema: schema, Create: create, Sought: rounded, PageOnly: func(string) bool { return true }})
	})
	enginetest.Copies(t, enginetest.Copied{
		DB: open(t), Schema: schema, Sought: slices.Concat(conditioned, copied),
		Untrue:   []string{"array(json)", "map(row(integer, varchar), integer)"},
		PageOnly: func(columnType string) bool { return strings.HasPrefix(columnType, "qdigest") },
		Create:   create,
	})
}
