package sqlserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) {
	eachOwned(t, func(t *testing.T, version, url string) {
		variant := func(value, other string) enginetest.Sought {
			return enginetest.Sought{Type: "SQL_VARIANT", Value: value, Other: other}
		}
		sought := []enginetest.Sought{
			{Type: "INT", Value: "-5", Other: "5"}, {Type: "BIGINT", Value: "9223372036854775807", Other: "9223372036854775806"}, {Type: "BIT", Value: "1", Other: "0"},
			{Type: "DECIMAL(38,10)", Value: "1234567890123456789012345678.0000000001", Other: "1234567890123456789012345678.0000000002"}, {Type: "MONEY", Value: "-922337203685477.5808", Other: "1"}, {Type: "SMALLMONEY", Value: "0.1", Other: "0.2"},
			{Type: "REAL", Value: "0.1", Other: "0.2"}, {Type: "REAL", Value: "1234567.9", Other: "1234567.5"}, {Type: "FLOAT", Value: "0.1", Other: "0.2"}, {Type: "FLOAT", Value: "1.7976931348623157e308", Other: "1"},
			{Type: "CHAR(5)", Value: "'ab'", Other: "'abc'"}, {Type: "VARCHAR(40)", Value: `'C:\it''s'`, Other: "'C'"}, {Type: "VARCHAR(10) COLLATE Cyrillic_General_CI_AS", Value: "N'Привет'", Other: "N'Пока'"}, {Type: "NCHAR(5)", Value: "N'日'", Other: "N'日本'"},
			{Type: "VARCHAR(MAX)", Value: "REPLICATE(CONVERT(VARCHAR(MAX), 'it''s'), 1100)", Other: "''"}, {Type: "NVARCHAR(MAX)", Value: "N'a\n日'", Other: "N'a 日'"},
			{Type: "TEXT", Value: "'a b'", Other: "'ab'"}, {Type: "NTEXT", Value: "N'日本'", Other: "N'日'"}, {Type: "XML", Value: "'<a> it''s<b/></a>'", Other: "'<a/>'"},
			{Type: "BINARY(4)", Value: "0x00FF", Other: "0x00"}, {Type: "VARBINARY(4)", Value: "0x00FF", Other: "0x01"}, {Type: "VARBINARY(MAX)", Value: "CONVERT(VARBINARY(MAX), REPLICATE(CONVERT(VARCHAR(MAX), 'a'), 8100))", Other: "0x01"}, {Type: "IMAGE", Value: "0x00FF", Other: "0x"},
			{Type: "DATE", Value: "'2024-01-15'", Other: "'2024-01-16'"}, {Type: "DATETIME", Value: "'2024-01-15T10:30:00.123'", Other: "'2024-01-15T10:30:00.127'"}, {Type: "DATETIME", Value: "'2024-01-15T00:00:00'", Other: "'2024-01-15T10:30:00'"}, {Type: "SMALLDATETIME", Value: "'2024-01-15T10:30:00'", Other: "'2024-01-15T10:31:00'"},
			{Type: "DATETIME2(7)", Value: "'2024-01-15 10:30:00.1234567'", Other: "'2024-01-15 10:30:00.1234568'"}, {Type: "DATETIMEOFFSET(3)", Value: "'2024-01-15 10:30:00.123 +05:30'", Other: "'2024-01-15 10:30:00.123'"}, {Type: "TIME(7)", Value: "'10:30:00.1234567'", Other: "'10:30'"},
			{Type: "UNIQUEIDENTIFIER", Value: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'", Other: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a12'"}, {Type: "HIERARCHYID", Value: "'/1.5/2/'", Other: "'/'"}, {Type: "SYSNAME", Value: "N'a'", Other: "N'b'"},
			{Type: "GEOMETRY", Value: "geometry::STGeomFromText('POINT(1 2 3 4)', 4326)", Other: "geometry::STGeomFromText('POINT(1 2 3 4)', 0)"}, {Type: "GEOGRAPHY", Value: "geography::STGeomFromText('POINT(1.1 2.2)', 4269)", Other: "geography::STGeomFromText('POINT(1.1 2.3)', 4269)"},
			variant("5", "6"), variant("N'5'", "N'6'"), variant("CONVERT(DECIMAL(38,2), 0.1)", "0.2"), variant("CONVERT(REAL, 0.1)", "0.2"), variant("0.1E0", "0.2"), variant("CONVERT(MONEY, 1.5)", "2"), variant("1E300", "1E301"), variant("CONVERT(REAL, 1E30)", "1E31"), variant("12345678901234567890123456789012345678", "1"),
			variant("N'it''s'", "N'its'"), variant("0x00FF", "0x00"), variant("CONVERT(DATE, '2024-01-15')", "CONVERT(DATE, '2024-01-16')"), variant("CONVERT(DATETIME, '2024-01-15T10:30:00.123')", "CONVERT(DATETIME, '2024-01-15T10:30:00.127')"),
			variant("CONVERT(DATETIME2, '2024-01-15T10:30:00.1234567')", "CONVERT(DATETIME, '2024-01-15T10:30:00.127')"), variant("CONVERT(DATETIMEOFFSET, '2024-01-15 10:30:00 +05:30')", "1"), variant("CONVERT(TIME, '10:30:00')", "1"), variant("CONVERT(UNIQUEIDENTIFIER, 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11')", "1"),
		}
		if strings.Contains(version, "2025") {
			sought = append(sought, enginetest.Sought{Type: "JSON", Value: `'{"a": "it''s"}'`, Other: "'[1,2]'"}, enginetest.Sought{Type: "VECTOR(3)", Value: "'[1.5,-2,0.1]'", Other: "'[1,2,3]'"})
		}
		enginetest.Conditions(t, enginetest.Conditioned{DB: openAs(t, url, "dbselect"), Schema: "dbo", Sought: sought})
	})
}
