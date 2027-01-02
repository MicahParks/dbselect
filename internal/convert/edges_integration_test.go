package convert_test

import (
	"fmt"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// edge is a type, and the values at the ends of what it holds.
type edge struct {
	declared string
	values   []string
}

// quoted are values as text literals.
func quoted(values ...string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = "'" + v + "'"
	}
	return out
}

func nines(n int) string { return strings.Repeat("9", n) }

// lengths are the longest texts of the types that text becomes, and one more, by a function of the engine's.
func lengths(repeat string, counts ...int) []string {
	out := make([]string, len(counts))
	for i, n := range counts {
		out[i] = fmt.Sprintf(repeat, n)
	}
	return out
}

var (
	days    = []string{"0001-01-01", "0999-12-31", "1000-01-01", "1582-10-04", "1582-10-10", "1752-12-31", "1753-01-01", "1899-12-31", "2079-06-07", "9999-12-31"}
	moments = []string{"0001-01-01 00:00:00", "1752-12-31 23:59:59", "1970-01-01 00:00:00", "1970-01-01 00:00:01", "2038-01-19 03:14:07", "2038-01-19 03:14:08", "2106-02-07 06:28:16", "9999-12-31 23:59:59"}
	singles = []string{"3.4028234663852886e38", "-3.4028234663852886e38", "1.17549435e-38", "0.1", "16777217"}
	doubles = []string{"1.7976931348623157e308", "-1.7976931348623157e308", "2.2250738585072014e-308", "3.4028235677973366e38", "1e126", "1e-129", "0.1"}
)

// nests are JSON as deep as each database takes it, and deeper.
var nests = []string{"'" + nest(31) + "'", "'" + nest(32) + "'", "'" + nest(100) + "'", "'" + nest(101) + "'", "'" + nest(128) + "'", "'" + nest(129) + "'", "'" + nest(1100) + "'"}

func nest(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }

func after(values []string, more ...string) []string {
	return append(values[:len(values):len(values)], more...)
}

func each(values []string, format string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = fmt.Sprintf(format, v)
	}
	return out
}

var edges = map[dbselectv1.Engine][]edge{
	dbselectv1.Engine_ENGINE_POSTGRESQL: {
		{"real", quoted(after(singles, "1e-45", "NaN", "Infinity", "-Infinity")...)},
		{"double precision", quoted(after(doubles, "5e-324", "NaN", "Infinity", "-Infinity")...)},
		{"numeric", after([]string{nines(38), nines(39), nines(65), nines(66), "1e125", "1e130", "1e-38", "1e-130"}, quoted("NaN", "Infinity")...)},
		{"numeric(38,0)", []string{nines(38), "-" + nines(38)}},
		{"numeric(38,38)", []string{"0." + nines(38)}},
		{"numeric(100,50)", []string{nines(50) + "." + nines(50)}},
		{"smallint", []string{"-32768", "32767"}},
		{"integer", []string{"-2147483648", "2147483647"}},
		{"bigint", []string{"-9223372036854775808", "9223372036854775807"}},
		{"money", quoted("-92233720368547758.08", "92233720368547758.07")},
		{"oid", []string{"4294967295"}},
		{"date", quoted(after(days, "4713-01-01 BC", "5874897-12-31", "infinity", "-infinity")...)},
		{"timestamp", quoted(after(moments, "4713-11-24 00:00:00 BC", "294276-12-31 23:59:59.999999", "9999-12-31 23:59:59.999999", "infinity")...)},
		{"timestamptz", after(each(moments, "'%s+00'"), quoted("4713-11-24 00:00:00+00 BC", "294276-12-31 23:59:59.999999+00", "9999-12-31 23:59:59.999999+00", "-infinity")...)},
		{"time", quoted("00:00:00", "23:59:59.999999", "24:00:00")},
		{"timetz", quoted("00:00:00-15:59", "24:00:00+15:59")},
		{"interval", quoted("178000000 years", "-178000000 years", "1 mon -1 day", "2562047788:00:54.775807")},
		{"text", after(lengths("repeat('é', %d)", 2000, 4000, 4001, 8000, 8001, 16384, 32768, 65536), lengths("repeat('😀', %d)", 1000, 4000, 16384)...)},
		{"varchar(4000)", []string{"repeat('é', 4000)", "repeat('😀', 4000)"}},
		{"varchar(10485760)", []string{"repeat('x', 100000)"}},
		{"char(255)", []string{"repeat('😀', 255)"}},
		{"char(2001)", []string{"repeat('é', 2001)"}},
		{"bytea", after(lengths("decode(repeat('ff', %d), 'hex')", 0, 2000, 2001, 4001, 8001, 65536))},
		{"uuid", quoted("00000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff")},
		{"bit(64)", []string{"repeat('1', 64)::bit(64)"}},
		{"jsonb", after(nests, quoted(`{"n": 123456789012345678901234567890.5}`, `1e400`, `1e308`, `1e126`, `1e125`, `1e-131`, `"x"`, `null`, `[0.`+nines(50)+`]`)...)},
		{"json", after(nests, quoted(`{"a": 1, "a": 2}`, `"\ud800"`, `"\udc00"`, `"\u0000"`, `1e309`, `"\ud83d\ude00"`)...)},
	},
	dbselectv1.Engine_ENGINE_MYSQL: mysqlEdges,
	dbselectv1.Engine_ENGINE_MARIADB: append(mysqlEdges[:len(mysqlEdges):len(mysqlEdges)], edge{"uuid", quoted("ffffffff-ffff-1fff-bfff-ffffffffffff")},
		edge{"timestamp(6) NULL", quoted("2106-02-07 06:28:14.999999")}, edge{"json", quoted(`1e400`, `"\\u0000"`, `{"a": 1, "a": 2}`)}),
	dbselectv1.Engine_ENGINE_SQLITE: {
		{"REAL", after(doubles, "4.9e-324", "9e999", "-9e999", "3.5e38")},
		{"FLOAT", []string{"9e999", "1e300"}},
		{"DOUBLE", []string{"9e999", "1e300"}},
		{"INTEGER", []string{"-9223372036854775808", "9223372036854775807", "2147483648"}},
		{"DECIMAL(10,2)", []string{"1e20", "-99999999.99", "1e300"}},
		{"NUMERIC", []string{"1e20", "1.5", "9e999", "9223372036854775807"}},
		{"DATE", quoted(after(days, "0000-01-01")...)},
		{"DATETIME", quoted(after(moments, "9999-12-31 23:59:59.999", "0000-01-01 00:00:00")...)},
		{"TIME", quoted("00:00:00", "23:59:59.999", "24:00:00")},
		{"TEXT", after(lengths("printf('%%.%dc', 'x')", 4000, 4001, 32768, 65536), "'a' || char(0) || 'b'")},
		{"VARCHAR(20)", []string{"printf('%.300c', 'x')"}},
		{"BLOB", lengths("zeroblob(%d)", 0, 2001, 8001, 65536)},
		{"", []string{"1", "9e999", "'x'", "x'00ff'"}},
	},
	dbselectv1.Engine_ENGINE_SQLSERVER: {
		{"real", after(singles, "1e-45")},
		{"float", after(doubles, "5e-324")},
		{"decimal(38,0)", []string{nines(38), "-" + nines(38)}},
		{"decimal(38,38)", []string{"0." + nines(38)}},
		{"money", []string{"-922337203685477.5808", "922337203685477.5807"}},
		{"smallmoney", []string{"-214748.3648", "214748.3647"}},
		{"tinyint", []string{"0", "255"}},
		{"bigint", []string{"-9223372036854775808", "9223372036854775807"}},
		{"date", quoted(days...)},
		{"datetime", quoted("1753-01-01T00:00:00", "9999-12-31T23:59:59.997")},
		{"smalldatetime", quoted("1900-01-01T00:00:00", "2079-06-06T23:59:00")},
		{"datetime2(7)", quoted(after(moments, "9999-12-31 23:59:59.9999999", "2026-01-01 00:00:00.0000001")...)},
		{"datetimeoffset(7)", quoted("0001-01-01 00:00:00 +00:00", "0001-01-01 14:00:00 +14:00", "0001-01-01 00:00:00 -14:00", "9999-12-31 23:59:59.9999999 +00:00", "9999-12-31 23:59:59.9999999 +14:00", "9999-12-31 09:59:59.9999999 -14:00")},
		{"time(7)", quoted("00:00:00", "23:59:59.9999999")},
		{"varchar(8000)", lengths("REPLICATE(CAST('x' AS varchar(max)), %d)", 4001, 8000)},
		{"char(8000)", lengths("REPLICATE(CAST('x' AS varchar(max)), %d)", 8000)},
		{"nvarchar(4000)", []string{"REPLICATE(CAST(N'é' AS nvarchar(max)), 4000)", "REPLICATE(CAST(N'😀' AS nvarchar(max)), 2000)"}},
		{"nvarchar(max)", lengths("REPLICATE(CAST(N'é' AS nvarchar(max)), %d)", 4001, 32768, 65536)},
		{"varbinary(8000)", []string{"CAST(REPLICATE(CAST('x' AS varchar(max)), 8000) AS varbinary(8000))"}},
		{"binary(8000)", []string{"0x01"}},
		{"varbinary(max)", []string{"CAST(REPLICATE(CAST('x' AS varchar(max)), 70000) AS varbinary(max))", "0x"}},
		{"uniqueidentifier", quoted("ffffffff-ffff-ffff-ffff-ffffffffffff")},
	},
	dbselectv1.Engine_ENGINE_ORACLE: {
		{"NUMBER", []string{nines(38) + "0000", "1e125", "-1e125", "1e-130", "9.99e125", nines(38)}},
		{"NUMBER(38)", []string{nines(38), "-" + nines(38)}},
		{"NUMBER(38,-84)", []string{"1e121"}},
		{"NUMBER(38,127)", []string{"1e-127", "1e-90"}},
		{"FLOAT(126)", []string{"1e125", "0.1"}},
		{"BINARY_FLOAT", []string{"3.40282347E+38F", "-3.40282347E+38F", "1.4E-45F", "BINARY_FLOAT_NAN", "BINARY_FLOAT_INFINITY", "0.1F"}},
		{"BINARY_DOUBLE", []string{"1.7976931348623157E+308D", "-1.7976931348623157E+308D", "4.9E-324D", "BINARY_DOUBLE_NAN", "-BINARY_DOUBLE_INFINITY"}},
		{"DATE", after(each(moments, "TO_DATE('%s', 'YYYY-MM-DD HH24:MI:SS')"), "TO_DATE('-4712-01-01', 'SYYYY-MM-DD')")},
		{"TIMESTAMP(9)", after(each(moments, "TIMESTAMP '%s'"), "TIMESTAMP '9999-12-31 23:59:59.999999999'", "TIMESTAMP '-4712-01-01 00:00:00'")},
		{"TIMESTAMP(9) WITH TIME ZONE", []string{"TIMESTAMP '0001-01-01 00:00:00 +00:00'", "TIMESTAMP '9999-12-31 23:59:59.999999999 +00:00'", "TIMESTAMP '9999-12-31 23:59:59 +14:00'", "TIMESTAMP '0001-01-02 00:00:00 -12:00'"}},
		{"INTERVAL YEAR(9) TO MONTH", []string{"INTERVAL '999999999-11' YEAR(9) TO MONTH"}},
		{"INTERVAL DAY(9) TO SECOND(9)", []string{"INTERVAL '999999999 23:59:59.999999999' DAY(9) TO SECOND(9)", "INTERVAL '-35 00:00:00' DAY(9) TO SECOND(9)"}},
		{"VARCHAR2(4000)", []string{"RPAD('x', 4000, 'x')"}},
		{"VARCHAR2(4000 CHAR)", []string{"RPAD('é', 2000, 'é')"}},
		{"CHAR(2000)", quoted("x")},
		{"NVARCHAR2(2000)", []string{"RPAD(N'é', 2000, N'é')"}},
		{"CLOB", []string{"TO_CLOB(RPAD('x', 4000, 'x')) || 'x'", "TO_CLOB(RPAD('é', 2000, 'é')) || TO_CLOB(RPAD('é', 2000, 'é')) || TO_CLOB(RPAD('é', 2000, 'é'))"}},
		{"RAW(2000)", []string{"UTL_RAW.COPIES(HEXTORAW('ff'), 2000)"}},
		{"BLOB", []string{"TO_BLOB(HEXTORAW('ff'))"}},
	},
}

var mysqlEdges = []edge{
	{"float", after(singles, "1.4e-45")},
	{"double", after(doubles, "4.9406564584124654e-324")},
	{"decimal(65,0)", []string{nines(65), "-" + nines(65)}},
	{"decimal(65,30)", []string{nines(35) + "." + nines(30)}},
	{"decimal(30,30)", []string{"0." + nines(30)}},
	{"tinyint", []string{"-128", "127"}},
	{"tinyint unsigned", []string{"255"}},
	{"smallint unsigned", []string{"65535"}},
	{"mediumint unsigned", []string{"16777215"}},
	{"int unsigned", []string{"4294967295"}},
	{"bigint unsigned", []string{"18446744073709551615"}},
	{"bit(64)", []string{"18446744073709551615"}},
	{"bit(1)", []string{"0", "1"}},
	{"date", quoted(after(days, "0000-00-00", "2026-00-00", "0000-01-01")...)},
	{"datetime(6)", quoted(after(moments, "9999-12-31 23:59:59.999999", "0000-00-00 00:00:00", "0000-01-01 00:00:00")...)},
	{"timestamp(6) NULL", quoted("1970-01-01 00:00:01", "2038-01-19 03:14:07.999999", "0000-00-00 00:00:00")},
	{"time(6)", quoted("838:59:59", "-838:59:59", "24:00:00", "00:00:00", "23:59:59.999999")},
	{"year", []string{"1901", "2155", "0"}},
	{"char(255)", []string{"repeat('😀', 255)"}},
	{"varchar(16000)", lengths("repeat('é', %d)", 4001, 8001, 16000)},
	{"text", lengths("repeat('x', %d)", 4001, 65535)},
	{"text CHARACTER SET latin1", []string{"repeat(_latin1 x'e9', 65535)"}},
	{"longtext", lengths("repeat('é', %d)", 2001, 32768, 65536)},
	{"binary(255)", []string{"repeat('x', 255)", "''"}},
	{"varbinary(65000)", []string{"repeat('x', 65000)"}},
	{"longblob", []string{"repeat('x', 70000)", "''"}},
	{"enum('a', '')", quoted("a", "")},
	{"json", quoted(`{"n": 1.5}`, `"x"`, `1e308`, nest(31))},
}

// edged makes a table for each type, a row for each of its edges. MySQL takes its zero dates as its old servers did.
func (p place) edged(t *testing.T) {
	t.Helper()
	for i, e := range edges[p.engine] {
		name := fmt.Sprintf("{s}.edge_%02d", i)
		p.run(t, "CREATE TABLE "+name+" (id integer PRIMARY KEY, v "+e.declared+")")
		var statements []string
		if p.engine == dbselectv1.Engine_ENGINE_MYSQL || p.engine == dbselectv1.Engine_ENGINE_MARIADB {
			statements = []string{"SET SESSION sql_mode = 'ALLOW_INVALID_DATES'", "SET time_zone = '+00:00'"}
		}
		for n, v := range e.values {
			statements = append(statements, fmt.Sprintf("INSERT INTO %s (id, v) VALUES (%d, %s)", name, n, v))
		}
		p.run(t, statements...)
	}
}

// TestEdges converts the values at the ends of every type to every engine: each is copied as it is, or the check said
// what becomes of it, and none is refused once the copy has begun.
func TestEdges(t *testing.T) {
	t.Parallel()
	for _, from := range servers {
		if !from.set() || from.older {
			continue
		}
		t.Run(from.name, func(t *testing.T) {
			t.Parallel()
			for _, to := range servers {
				if !to.set() || to.older {
					continue
				}
				t.Run(to.name, func(t *testing.T) {
					t.Parallel()
					turn(t, from, to)
					source, target := from.place(t, "edge_"+from.name+"_"+to.name+"_s"), to.place(t, "edge_"+from.name+"_"+to.name+"_t")
					source.edged(t)
					converted(t, source, target)
				})
			}
		})
	}
}
