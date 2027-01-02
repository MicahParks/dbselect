package mysql

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var conditioned = []enginetest.Sought{
	{Type: "INT", Value: "-5", Other: "5"}, {Type: "BIGINT UNSIGNED", Value: "18446744073709551615", Other: "18446744073709551614"}, {Type: "TINYINT(1)", Value: "1", Other: "0"},
	{Type: "DECIMAL(10,2)", Value: "1.5", Other: "1.51"}, {Type: "DECIMAL(40,5)", Value: "12345678901234567890123.00001", Other: "12345678901234567890123.00002"},
	{Type: "FLOAT", Value: "0.1", Other: "0.2"}, {Type: "FLOAT", Value: "1234567.9", Other: "1234567.5"}, {Type: "FLOAT", Value: "-1e-30", Other: "1e-30"}, {Type: "FLOAT", Value: "2.5", Other: "2"}, {Type: "FLOAT(10,2) UNSIGNED", Value: "0.1", Other: "0.2"},
	{Type: "DOUBLE", Value: "0.1", Other: "0.2"}, {Type: "DOUBLE", Value: "1.7976931348623157e308", Other: "1"}, {Type: "DOUBLE(10,3)", Value: "0.1", Other: "0.2"},
	{Type: "VARCHAR(40)", Value: `'C:\\temp\\it''s'`, Other: "'C'"}, {Type: "CHAR(5)", Value: "'ab'", Other: "'abc'"}, {Type: "VARCHAR(5) CHARACTER SET latin1", Value: "'é'", Other: "'ab'"}, {Type: "TEXT", Value: "'a\nb'", Other: "'a b'"}, {Type: "LONGTEXT", Value: "REPEAT('it''s', 50)", Other: "''"},
	{Type: "ENUM('so so','glad')", Value: "'so so'", Other: "'glad'"}, {Type: "SET('a','b','c')", Value: "'c,a'", Other: "'a'"},
	{Type: "BINARY(4)", Value: "x'00ff'", Other: "x'00'"}, {Type: "VARBINARY(4)", Value: "x'00ff'", Other: "x'00'"}, {Type: "BLOB", Value: "x'00ff'", Other: "x'00'"}, {Type: "BIT(10)", Value: "b'1000000001'", Other: "b'1'"}, {Type: "BIT(1)", Value: "b'1'", Other: "b'0'"},
	{Type: "DATE", Value: "'2024-01-15'", Other: "'2024-01-16'"}, {Type: "DATE", Value: "'2024-00-00'", Other: "'2024-01-00'"}, {Type: "DATE", Value: "'0000-00-00'", Other: "'2024-00-00'"},
	{Type: "DATETIME(6)", Value: "'2024-01-15 10:30:00.123456'", Other: "'2024-01-15 10:30:00.123457'"}, {Type: "DATETIME", Value: "'2024-00-15 10:30:00'", Other: "'2024-01-00 10:30:00'"}, {Type: "TIMESTAMP(3)", Value: "'2024-01-15 10:30:00.123'", Other: "'2024-01-15 10:30:00'"}, {Type: "TIMESTAMP", Value: "'0000-00-00 00:00:00'", Other: "'2024-01-15 10:30:00'"},
	{Type: "TIME(2)", Value: "'-838:59:58.5'", Other: "'10:30'"}, {Type: "YEAR", Value: "'2024'", Other: "'1999'"}, {Type: "YEAR", Value: "'0000'", Other: "'2000'"},
	{Type: "JSON", Value: `'{"a": 1.0,  "b": [true, "it''s \\" x"]}'`, Other: `'{"a": 1.0, "b": [true, "IT''S \\" x"]}'`}, {Type: "JSON", Value: `'"a"'`, Other: "'1'"}, {Type: "JSON", Value: "JSON_OBJECT('at', TIMESTAMP '2024-01-15 10:30:00')", Other: "'{}'"},
	{Type: "GEOMETRY", Value: "ST_GeomFromText('POINT(1 2)', 4326)", Other: "ST_GeomFromText('POINT(1 2)')"}, {Type: "POINT", Value: "ST_GeomFromText('POINT(1 2)')", Other: "ST_GeomFromText('POINT(2 1)')"},
}

// conditionedOn are the values of the types that a server has.
func conditionedOn(server string) []enginetest.Sought {
	if server != "MariaDB" {
		return conditioned
	}
	return append(slices.Clone(conditioned), enginetest.Sought{Type: "VECTOR(2)", Value: "x'0000803f00000040'", Other: "x'0000803f0000803f'"}, enginetest.Sought{Type: "UUID", Value: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'", Other: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a12'"}, enginetest.Sought{Type: "INET6", Value: "'::ffff:10.0.0.1'", Other: "'::1'"})
}

func TestConditions(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			enginetest.Conditions(t, enginetest.Conditioned{DB: open(t, server.env, false).wrap(), Schema: schema, Session: []string{"SET SESSION sql_mode = ''"}, Sought: conditionedOn(name)})
		})
	}
}
