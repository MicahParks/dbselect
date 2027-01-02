package sqlserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCopies(t *testing.T) {
	eachOwned(t, func(t *testing.T, version, url string) {
		db := openAs(t, url, "dbselect")
		enginetest.ExecCommitted(t, db, "DROP TYPE IF EXISTS dbo.copied_moment", "DROP TYPE IF EXISTS dbo.copied_bytes", "CREATE TYPE dbo.copied_moment FROM DATETIME", "CREATE TYPE dbo.copied_bytes FROM VARBINARY(4)")
		t.Cleanup(func() { enginetest.Try(t, db, "DROP TYPE dbo.copied_moment", "DROP TYPE dbo.copied_bytes") })
		sought := []enginetest.Sought{
			{Type: "dbo.copied_moment", Value: "'2024-03-04T10:30:00.123'"}, {Type: "dbo.copied_bytes", Value: "0x00FF"},
			{Type: "INT", Value: "-5"}, {Type: "BIGINT", Value: "9223372036854775807"}, {Type: "BIT", Value: "1"},
			{Type: "DECIMAL(38,10)", Value: "1234567890123456789012345678.0000000001"}, {Type: "MONEY", Value: "-922337203685477.5808"}, {Type: "SMALLMONEY", Value: "0.1"},
			{Type: "REAL", Value: "0.1"}, {Type: "REAL", Value: "1234567.9"}, {Type: "FLOAT", Value: "0.1"}, {Type: "FLOAT", Value: "1.7976931348623157e308"},
			{Type: "CHAR(5)", Value: "'ab'"}, {Type: "VARCHAR(40)", Value: `'C:\it''s'`}, {Type: "VARCHAR(10) COLLATE Cyrillic_General_CI_AS", Value: "N'Привет'"}, {Type: "NCHAR(5)", Value: "N'日'"},
			{Type: "VARCHAR(MAX)", Value: "REPLICATE(CONVERT(VARCHAR(MAX), 'it''s'), 1100)"}, {Type: "NVARCHAR(MAX)", Value: "N'a\n日'"},
			{Type: "TEXT", Value: "'a b'"}, {Type: "NTEXT", Value: "N'日本'"}, {Type: "XML", Value: "'<a> it''s<b/></a>'"},
			{Type: "BINARY(4)", Value: "0x00FF"}, {Type: "VARBINARY(4)", Value: "0x00FF"}, {Type: "VARBINARY(MAX)", Value: "CONVERT(VARBINARY(MAX), REPLICATE(CONVERT(VARCHAR(MAX), 'a'), 8100))"}, {Type: "IMAGE", Value: "0x00FF"},
			{Type: "DATE", Value: "'2024-01-15'"}, {Type: "DATETIME", Value: "'2024-01-15T10:30:00.123'"}, {Type: "DATETIME", Value: "'2024-01-15T00:00:00'"}, {Type: "SMALLDATETIME", Value: "'2024-01-15T10:30:00'"},
			{Type: "DATETIME2(7)", Value: "'2024-01-15 10:30:00.1234567'"}, {Type: "DATETIMEOFFSET(3)", Value: "'2024-01-15 10:30:00.123 +05:30'"}, {Type: "TIME(7)", Value: "'10:30:00.1234567'"},
			{Type: "UNIQUEIDENTIFIER", Value: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'"}, {Type: "HIERARCHYID", Value: "'/1.5/2/'"}, {Type: "SYSNAME", Value: "N'a'"},
			{Type: "GEOMETRY", Value: "geometry::STGeomFromText('POINT(1 2 3 4)', 4326)"}, {Type: "GEOGRAPHY", Value: "geography::STGeomFromText('POINT(1.1 2.2)', 4269)"},
			{Type: "SQL_VARIANT", Value: "5"}, {Type: "SQL_VARIANT", Value: "N'5'"}, {Type: "SQL_VARIANT", Value: "CONVERT(DECIMAL(38,2), 0.1)"}, {Type: "SQL_VARIANT", Value: "CONVERT(REAL, 0.1)"}, {Type: "SQL_VARIANT", Value: "0.1E0"}, {Type: "SQL_VARIANT", Value: "CONVERT(MONEY, 1.5)"}, {Type: "SQL_VARIANT", Value: "1E300"}, {Type: "SQL_VARIANT", Value: "CONVERT(REAL, 1E30)"}, {Type: "SQL_VARIANT", Value: "12345678901234567890123456789012345678"},
			{Type: "SQL_VARIANT", Value: "N'it''s'"}, {Type: "SQL_VARIANT", Value: "0x00FF"}, {Type: "SQL_VARIANT", Value: "CONVERT(DATE, '2024-01-15')"}, {Type: "SQL_VARIANT", Value: "CONVERT(DATETIME, '2024-01-15T10:30:00.123')"},
			{Type: "SQL_VARIANT", Value: "CONVERT(DATETIME2, '2024-01-15T10:30:00.1234567')"}, {Type: "SQL_VARIANT", Value: "CONVERT(DATETIMEOFFSET, '2024-01-15 10:30:00 +05:30')"}, {Type: "SQL_VARIANT", Value: "CONVERT(TIME, '10:30:00')"}, {Type: "SQL_VARIANT", Value: "CONVERT(UNIQUEIDENTIFIER, 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11')"},
			{Type: "FLOAT", Value: "4.9E-324"}, {Type: "FLOAT", Value: "-1E0 * 0E0"}, {Type: "REAL", Value: "CONVERT(REAL, -1E0 * 0E0)"}, {Type: "FLOAT", Value: "862310.84976030188E0"}, {Type: "FLOAT(24)", Value: "-1e-30"}, {Type: "NUMERIC(5,0)", Value: "12345"},
			{Type: "VARCHAR(20) COLLATE Latin1_General_100_CI_AS_SC_UTF8", Value: "N'é日😀'"}, {Type: "NVARCHAR(20)", Value: "N'a' + NCHAR(0) + NCHAR(13) + NCHAR(10) + N'GO' + NCHAR(10) + N'b '"}, {Type: "NVARCHAR(20)", Value: "N'5'"}, {Type: "NVARCHAR(MAX)", Value: `N'a\' + NCHAR(13) + NCHAR(10) + N'b\' + NCHAR(10) + N'c\' + NCHAR(13) + N'd'`},
			{Type: "XML", Value: "CONVERT(XML, N'<a>  <b> </b>\n</a>', 1)"}, {Type: "XML", Value: "N'text &amp; <x/>日'"}, {Type: "XML", Value: "N''"},
			{Type: "DATE", Value: "'0001-01-01'"}, {Type: "DATETIME", Value: "'1753-01-01T23:59:59.997'"}, {Type: "DATETIME2(0)", Value: "'9999-12-31T23:59:59'"}, {Type: "DATETIME2(3)", Value: "'0099-03-04T12:00:00.5'"}, {Type: "DATETIMEOFFSET(7)", Value: "'0099-03-04 12:00:00.1234567 -14:00'"}, {Type: "DATETIMEOFFSET(0)", Value: "'2024-03-04 12:00:00 +00:00'"}, {Type: "TIME(0)", Value: "'23:59:59'"},
			{Type: "SQL_VARIANT", Value: "CONVERT(VARCHAR(20), 'é') COLLATE Latin1_General_BIN"}, {Type: "SQL_VARIANT", Value: "CONVERT(BIT, 1)"},
			{Type: "GEOMETRY", Value: "geometry::STGeomFromText('CURVEPOLYGON(CIRCULARSTRING(0 0, 4 0, 4 4, 0 4, 0 0))', 0)"}, {Type: "HIERARCHYID", Value: "hierarchyid::GetRoot()"},
		}
		if strings.Contains(version, "2025") {
			sought = append(sought, enginetest.Sought{Type: "JSON", Value: `'{"a": "it''s"}'`}, enginetest.Sought{Type: "VECTOR(3)", Value: "'[1.5,-2,0.1]'"})
		}
		enginetest.Copies(t, enginetest.Copied{
			DB: db, Schema: "dbo", Sought: sought,
			// The value's own type is not shown.
			Untrue: []string{"SQL_VARIANT"},
			Stored: func(columnType string) string {
				switch columnType {
				case "TEXT", "NTEXT", "JSON", "VECTOR(3)":
					return "CONVERT(NVARCHAR(MAX), c)"
				case "SQL_VARIANT":
					return "CONCAT_WS('|', CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), c), 2), CONVERT(VARCHAR(50), SQL_VARIANT_PROPERTY(c, 'BaseType')), CONVERT(VARCHAR(50), SQL_VARIANT_PROPERTY(c, 'Precision')), CONVERT(VARCHAR(50), SQL_VARIANT_PROPERTY(c, 'Scale')), CONVERT(VARCHAR(50), SQL_VARIANT_PROPERTY(c, 'Collation')))"
				}
				return "CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), c), 2)"
			},
		})
	})
}

func TestCopiesFilled(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		enginetest.Fills(t, enginetest.Filled{
			DB: openAs(t, url, "dbselect"), Schema: "dbo", Given: "n", Values: "21", Left: []string{"id", "twice", "version", "began", "ended"},
			Varies: map[string]string{"version": `\x00000000000007d1`, "began": "2024-01-15 10:30:00.1234567"},
			Create: func(table string) string {
				return "CREATE TABLE " + table + " (id INT IDENTITY(5, 1), n INT, twice AS n * 2, version ROWVERSION, began DATETIME2 GENERATED ALWAYS AS ROW START, ended DATETIME2 GENERATED ALWAYS AS ROW END, PERIOD FOR SYSTEM_TIME (began, ended))"
			},
		})
	})
}
