package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCopies(t *testing.T) { eachServer(t, testCopies) }

func testCopies(t *testing.T, s server) {
	db := open(t, s)
	const (
		typedDocument = `JSON('{"d":{"$oracleDate":"2026-01-02T00:00:00"},"f":{"$numberDouble":"0.1"}}' EXTENDED)`
		doubles       = "TO_VECTOR('[0.1,0.123456789012345]', *, FLOAT64)"
		notUTF8       = "UTL_RAW.CAST_TO_VARCHAR2(HEXTORAW('61FF62'))"
	)
	sought := []enginetest.Sought{
		{Type: "NUMBER", Value: "12345678901234567890123456789012345678"}, {Type: "NUMBER(10,2)", Value: "-12.5"},
		{Type: "NUMBER", Value: "1e-130"}, {Type: "FLOAT(10)", Value: "0.1"},
		{Type: "BINARY_FLOAT", Value: "0.1"}, {Type: "BINARY_FLOAT", Value: "BINARY_FLOAT_NAN"},
		{Type: "BINARY_DOUBLE", Value: "0.1"}, {Type: "BINARY_DOUBLE", Value: "1e300d"},
		{Type: "BINARY_DOUBLE", Value: "BINARY_DOUBLE_INFINITY"}, {Type: "BINARY_DOUBLE", Value: "BINARY_DOUBLE_NAN"},
		{Type: "CHAR(8)", Value: "'ab'"}, {Type: "NCHAR(8)", Value: "N'日'"},
		{Type: "VARCHAR2(40)", Value: "'it''s \\'"}, {Type: "NVARCHAR2(40)", Value: "N'日本'"},
		{Type: "VARCHAR2(4000)", Value: "RPAD('a', 4000, 'it''s')"}, {Type: "VARCHAR2(4000)", Value: "TO_CHAR(RPAD(N'é', 2000, N'é'))"},
		{Type: "NVARCHAR2(2000)", Value: "RPAD(N'é', 1900, N'日')"},
		{Type: "VARCHAR2(40)", Value: notUTF8}, {Type: "XMLTYPE", Value: "XMLTYPE('<a><b>&#32;</b><!--<b> </b>--></a>')"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2026-01-02 03:04:05.5 UTC'"},
		{Type: "RAW(20)", Value: "HEXTORAW('00FF')"}, {Type: "RAW(2000)", Value: "HEXTORAW(RPAD('00FF', 4000, '00FF'))"},
		{Type: "DATE", Value: "DATE '2024-01-15'"}, {Type: "DATE", Value: "TO_DATE('2024-01-15 10:30:01', 'YYYY-MM-DD HH24:MI:SS')"},
		{Type: "DATE", Value: "TO_DATE('-4712-01-01', 'SYYYY-MM-DD')"},
		{Type: "TIMESTAMP(6)", Value: "TIMESTAMP '2024-01-15 10:30:00.123456'"}, {Type: "TIMESTAMP(9)", Value: "TIMESTAMP '2024-01-15 10:30:00.123456789'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2024-01-15 10:30:00.5 +05:30'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2024-07-15 10:30:00.5 Europe/Berlin'"},
		{Type: "TIMESTAMP(3) WITH LOCAL TIME ZONE", Value: "TIMESTAMP '2024-01-15 10:30:00.5 +05:30'"},
		{Type: "INTERVAL YEAR(4) TO MONTH", Value: "INTERVAL '-3-2' YEAR TO MONTH"},
		{Type: "INTERVAL DAY(2) TO SECOND(3)", Value: "INTERVAL '4 05:06:07.89' DAY TO SECOND"},
		{Type: "ROWID", Value: "CHARTOROWID('AAAAB0AABAAAAOhAAA')"}, {Type: "UROWID", Value: "CHARTOROWID('AAAAB0AABAAAAOhAAA')"},
		{Type: "LONG", Value: "'a b'"}, {Type: "LONG RAW", Value: "HEXTORAW('00FF')"},
		{Type: "CLOB", Value: "'it''s a b'"}, {Type: "NCLOB", Value: "N'日本'"}, {Type: "BLOB", Value: "HEXTORAW('00FF')"},
		{Type: "CLOB", Value: "EMPTY_CLOB()"}, {Type: "NCLOB", Value: "EMPTY_CLOB()"}, {Type: "BLOB", Value: "EMPTY_BLOB()"},
		{Type: "CLOB", Value: "TO_CLOB(RPAD('it''s', 4000, 'é'' ')) || RPAD('b', 4000, 'bé')"}, {Type: "NCLOB", Value: "TO_NCLOB(RPAD(N'é', 2000, N'日')) || RPAD(N'b', 2000, N'b')"},
		{Type: "BLOB", Value: "TO_BLOB(HEXTORAW(RPAD('00FF', 4000, '00FF')))"},
		{Type: "XMLTYPE", Value: "XMLTYPE('<a> x<b/></a>')"}, {Type: "BFILE", Value: "BFILENAME('NOWHERE', 'a.txt')"},
		{Type: "NUMBER", Value: "1234567890123456789012345678901234567890"}, {Type: "NUMBER", Value: "0"}, {Type: "NUMBER", Value: "-9.99e125"}, {Type: "INTEGER", Value: "7"}, {Type: "NUMBER(5,-2)", Value: "12345"},
		{Type: "BINARY_FLOAT", Value: "1234567.9"}, {Type: "BINARY_FLOAT", Value: "-BINARY_FLOAT_INFINITY"}, {Type: "BINARY_DOUBLE", Value: "4.9406564584124654E-324d"}, {Type: "BINARY_DOUBLE", Value: "862310.84976030188d"},
		{Type: "VARCHAR2(40)", Value: "'a' || CHR(10) || 'b' || CHR(13) || 'c;' || CHR(10) || '/' || CHR(10) || 'd'"}, {Type: "VARCHAR2(40)", Value: "'a' || CHR(0) || '&b'"}, {Type: "VARCHAR2(40)", Value: "' '"},
		{Type: "DATE", Value: "TO_DATE('9999-12-31 23:59:59', 'YYYY-MM-DD HH24:MI:SS')"}, {Type: "TIMESTAMP(0)", Value: "TIMESTAMP '-0044-03-15 10:30:00'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2024-10-27 02:30:00.5 Europe/Berlin CET'"}, {Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2024-10-27 02:30:00.5 Europe/Berlin CEST'"},
		{Type: "INTERVAL DAY(9) TO SECOND(9)", Value: "INTERVAL '-123456789 05:06:07.123456789' DAY(9) TO SECOND(9)"}, {Type: "INTERVAL YEAR(9) TO MONTH", Value: "INTERVAL '123456789-11' YEAR(9) TO MONTH"},
		{Type: "LONG", Value: "RPAD('it''s', 4000, 'é '' ')"}, {Type: "LONG RAW", Value: "HEXTORAW(RPAD('00FF', 4000, '00FF'))"},
		{Type: "CLOB", Value: "'a' || CHR(10) || ';' || CHR(10) || '/' || CHR(10) || TO_CHAR(N'😀é') || RPAD('a', 2600, 'a')"}, {Type: "XMLTYPE", Value: "XMLTYPE(TO_CLOB('<a>') || RPAD('é''', 3000, 'é''') || RPAD('b', 3000, 'b') || '</a>')"},
	}
	if db.major >= jsons {
		sought = append(sought, enginetest.Sought{Type: "JSON", Value: `JSON('{"a":1.0,"b":[true,"it''s"]}')`}, enginetest.Sought{Type: "JSON", Value: `JSON('"a"' EXTENDED)`},
			enginetest.Sought{Type: "JSON", Value: typedDocument})
	}
	if db.major >= booleans {
		sought = append(sought, enginetest.Sought{Type: "BOOLEAN", Value: "TRUE"},
			enginetest.Sought{Type: "VECTOR(2, FLOAT64)", Value: "'[0.1,2]'"}, enginetest.Sought{Type: "VECTOR(16, BINARY)", Value: "'[1,255]'"},
			enginetest.Sought{Type: "VECTOR", Value: "'[0.1,2]'"}, enginetest.Sought{Type: "VECTOR", Value: doubles}, enginetest.Sought{Type: "VECTOR(*, *, SPARSE)", Value: "'[5,[2,4],[1.5,2]]'"},
			enginetest.Sought{Type: "VECTOR(*, FLOAT64)", Value: "TO_VECTOR(TO_CLOB('[') || RPAD('0.123,', 3996, '0.123,') || RPAD('0.123,', 3996, '0.123,') || '1]', *, FLOAT64)"})
	}
	enginetest.Copies(t, enginetest.Copied{
		DB: db, Schema: schema, Fold: strings.ToUpper, Sought: sought,
		// A query's result names a vector's type without its format.
		Untrue: []string{"JSON " + typedDocument, "VECTOR " + doubles, "VARCHAR2(40) " + notUTF8}, Rounded: []string{"VECTOR(2, FLOAT64)", "VECTOR(16, BINARY)", "VECTOR(*, FLOAT64)"},
		Create: func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id NUMBER(9) NOT NULL PRIMARY KEY, c " + columnType + ")"
		},
		Stored: func(columnType string) string {
			for _, prefix := range []string{"NUMBER", "INTEGER", "FLOAT", "BINARY", "CHAR", "NCHAR", "VARCHAR2", "NVARCHAR2", "RAW", "DATE", "TIMESTAMP", "INTERVAL", "ROWID", "UROWID"} {
				if strings.HasPrefix(columnType, prefix) {
					return "DUMP(c, 16, 1, 1000) || LENGTH(c)"
				}
			}
			switch {
			case strings.HasSuffix(columnType, "LOB"):
				return "DBMS_LOB.GETLENGTH(c) || '|' || NVL2(c, 'held', 'NULL')"
			case strings.HasPrefix(columnType, "VECTOR"):
				return "VECTOR_DIMENSION_FORMAT(c) || VECTOR_DIMENSION_COUNT(c)"
			}
			return ""
		},
	})
}

func TestCopiesFilled(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		for identity, made := range map[string]enginetest.Filled{
			"ALWAYS":     {Given: "n", Values: "21", Left: []string{"ID", "TWICE"}},
			"BY DEFAULT": {Given: "id, n", Values: "7, 21", Left: []string{"TWICE"}},
		} {
			t.Run(identity, func(t *testing.T) {
				enginetest.Fills(t, enginetest.Filled{
					DB: open(t, s), Schema: schema, Fold: strings.ToUpper, Given: made.Given, Values: made.Values, Left: made.Left,
					Create: func(table string) string {
						return "CREATE TABLE " + table + " (id NUMBER(9) GENERATED " + identity + " AS IDENTITY, n NUMBER(9), twice NUMBER(9) AS (n * 2))"
					},
				})
			})
		}
	})
}
