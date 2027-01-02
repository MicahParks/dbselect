package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) { eachServer(t, testConditions) }

func testConditions(t *testing.T, s server) {
	db := open(t, s)
	sought := []enginetest.Sought{
		{Type: "NUMBER", Value: "12345678901234567890123456789012345678", Other: "1"}, {Type: "NUMBER(10,2)", Value: "-12.5", Other: "12.5"},
		{Type: "NUMBER", Value: "1e-130", Other: "1e-129"}, {Type: "FLOAT(10)", Value: "0.1", Other: "0.2"},
		{Type: "BINARY_FLOAT", Value: "0.1", Other: "0.2"}, {Type: "BINARY_FLOAT", Value: "BINARY_FLOAT_NAN", Other: "1"},
		{Type: "BINARY_DOUBLE", Value: "0.1", Other: "0.2"}, {Type: "BINARY_DOUBLE", Value: "1e300d", Other: "1e301d"},
		{Type: "BINARY_DOUBLE", Value: "BINARY_DOUBLE_INFINITY", Other: "-BINARY_DOUBLE_INFINITY"}, {Type: "BINARY_DOUBLE", Value: "BINARY_DOUBLE_NAN", Other: "1"},
		{Type: "CHAR(8)", Value: "'ab'", Other: "'abc'"}, {Type: "NCHAR(8)", Value: "N'日'", Other: "N'日本'"},
		{Type: "VARCHAR2(40)", Value: "'it''s \\'", Other: "'its'"}, {Type: "NVARCHAR2(40)", Value: "N'日本'", Other: "N'日'"},
		{Type: "VARCHAR2(4000)", Value: "RPAD('a', 4000, 'it''s')", Other: "'a'"}, {Type: "VARCHAR2(4000)", Value: "TO_CHAR(RPAD(N'é', 2000, N'é'))", Other: "'a'"},
		{Type: "NVARCHAR2(2000)", Value: "RPAD(N'é', 1900, N'日')", Other: "N'é'"},
		{Type: "RAW(20)", Value: "HEXTORAW('00FF')", Other: "HEXTORAW('00')"}, {Type: "RAW(2000)", Value: "HEXTORAW(RPAD('00FF', 4000, '00FF'))", Other: "HEXTORAW('00')"},
		{Type: "DATE", Value: "DATE '2024-01-15'", Other: "DATE '2024-01-16'"}, {Type: "DATE", Value: "TO_DATE('2024-01-15 10:30:01', 'YYYY-MM-DD HH24:MI:SS')", Other: "DATE '2024-01-15'"},
		{Type: "DATE", Value: "TO_DATE('-4712-01-01', 'SYYYY-MM-DD')", Other: "DATE '2024-01-15'"},
		{Type: "TIMESTAMP(6)", Value: "TIMESTAMP '2024-01-15 10:30:00.123456'", Other: "TIMESTAMP '2024-01-15 10:30:00.123457'"}, {Type: "TIMESTAMP(9)", Value: "TIMESTAMP '2024-01-15 10:30:00.123456789'", Other: "TIMESTAMP '2024-01-15 10:30:00'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2024-01-15 10:30:00.5 +05:30'", Other: "TIMESTAMP '2024-01-15 10:30:00.5 +05:00'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2024-07-15 10:30:00.5 Europe/Berlin'", Other: "TIMESTAMP '2024-01-15 10:30:00.5 +05:00'"},
		{Type: "TIMESTAMP(3) WITH LOCAL TIME ZONE", Value: "TIMESTAMP '2024-01-15 10:30:00.5 +05:30'", Other: "TIMESTAMP '2024-01-15 10:30:00.5 +05:00'"},
		{Type: "INTERVAL YEAR(4) TO MONTH", Value: "INTERVAL '-3-2' YEAR TO MONTH", Other: "INTERVAL '3-2' YEAR TO MONTH"},
		{Type: "INTERVAL DAY(2) TO SECOND(3)", Value: "INTERVAL '4 05:06:07.89' DAY TO SECOND", Other: "INTERVAL '4 05:06:07' DAY TO SECOND"},
		{Type: "ROWID", Value: "CHARTOROWID('AAAAB0AABAAAAOhAAA')", Other: "CHARTOROWID('AAAAB0AABAAAAOhAAB')"}, {Type: "UROWID", Value: "CHARTOROWID('AAAAB0AABAAAAOhAAA')", Other: "CHARTOROWID('AAAAB0AABAAAAOhAAB')"},
		{Type: "LONG", Value: "'a b'", Other: "'a'", Unoffered: true}, {Type: "LONG RAW", Value: "HEXTORAW('00FF')", Other: "HEXTORAW('00')", Unoffered: true},
		{Type: "CLOB", Value: "'it''s a b'", Other: "'it''s A b'"}, {Type: "NCLOB", Value: "N'日本'", Other: "N'日'"}, {Type: "BLOB", Value: "HEXTORAW('00FF')", Other: "HEXTORAW('00')"},
		{Type: "CLOB", Value: "TO_CLOB(RPAD('it''s', 4000, 'é'' ')) || RPAD('b', 4000, 'bé')", Other: "RPAD('a', 4000, 'a')"}, {Type: "NCLOB", Value: "TO_NCLOB(RPAD(N'é', 2000, N'日')) || RPAD(N'b', 2000, N'b')", Other: "'a'"},
		{Type: "BLOB", Value: "TO_BLOB(HEXTORAW(RPAD('00FF', 4000, '00FF')))", Other: "HEXTORAW('00')"},
		{Type: "XMLTYPE", Value: "XMLTYPE('<a> x<b/></a>')", Other: "XMLTYPE('<a/>')"}, {Type: "BFILE", Value: "BFILENAME('NOWHERE', 'a.txt')", Other: "BFILENAME('NOWHERE', 'b.txt')", Unoffered: true},
	}
	if db.major >= jsons {
		sought = append(sought, enginetest.Sought{Type: "JSON", Value: `JSON('{"a":1.0,"b":[true,"it''s"]}')`, Other: `JSON('{"a":1}')`}, enginetest.Sought{Type: "JSON", Value: `JSON('"a"' EXTENDED)`, Other: `JSON('1' EXTENDED)`})
	}
	if db.major >= booleans {
		sought = append(sought, enginetest.Sought{Type: "BOOLEAN", Value: "TRUE", Other: "FALSE"},
			enginetest.Sought{Type: "VECTOR(2, FLOAT64)", Value: "'[0.1,2]'", Other: "'[0.2,2]'"}, enginetest.Sought{Type: "VECTOR(16, BINARY)", Value: "'[1,255]'", Other: "'[1,2]'"},
			enginetest.Sought{Type: "VECTOR", Value: "'[0.1,2]'", Other: "'[1,2,3]'"}, enginetest.Sought{Type: "VECTOR(*, *, SPARSE)", Value: "'[5,[2,4],[1.5,2]]'", Other: "'[5,[2],[1.5]]'"})
	}
	enginetest.Conditions(t, enginetest.Conditioned{
		DB: db, Schema: schema, Fold: strings.ToUpper, Sought: sought,
		Create: func(table, columnType string) string {
			return "CREATE TABLE " + table + " (id NUMBER(9) NOT NULL PRIMARY KEY, c " + columnType + ")"
		},
	})
}
