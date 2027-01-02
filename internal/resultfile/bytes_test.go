package resultfile

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestBytes(t *testing.T) {
	const bytes, text, other = dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
	piece, line := strings.Repeat("ab", firebirdBytes), strings.Repeat("ab", oracleLine)
	tests := map[string]struct {
		engine   dbselectv1.Engine
		dataType string
		category dbselectv1.TypeCategory
		shown    string
		want     string
	}{
		"PostgreSQL's own text, whatever it makes of a backslash": {dbselectv1.Engine_ENGINE_POSTGRESQL, "bytea", bytes, `\x00ff`, `E'\\x00ff'`},
		"CockroachDB's":                          {dbselectv1.Engine_ENGINE_COCKROACHDB, "bytea", bytes, `\x00ff`, `E'\\x00ff'`},
		"MySQL's":                                {dbselectv1.Engine_ENGINE_MYSQL, "binary(2)", bytes, `\x0201`, `x'0201'`},
		"MariaDB's BIT":                          {dbselectv1.Engine_ENGINE_MARIADB, "bit", bytes, `\x0201`, `0x0201`},
		"MariaDB's, empty":                       {dbselectv1.Engine_ENGINE_MARIADB, "blob", bytes, `\x`, `x''`},
		"MySQL's text that looks like bytes":     {dbselectv1.Engine_ENGINE_MYSQL, "text", text, `\x00ff`, `'\\x00ff'`},
		"SQL Server's":                           {dbselectv1.Engine_ENGINE_SQLSERVER, "timestamp", bytes, `\x00ff`, `0x00ff`},
		"SQL Server's, empty":                    {dbselectv1.Engine_ENGINE_SQLSERVER, "varbinary", bytes, `\x`, `0x`},
		"SQL Server's of a type of no such name": {dbselectv1.Engine_ENGINE_SQLSERVER, "hierarchyid", other, `\x58`, `0x58`},
		"SQL Server's text":                      {dbselectv1.Engine_ENGINE_SQLSERVER, "nvarchar", text, `\x00ff`, `N'\x00ff'`},
		"Oracle's":                               {dbselectv1.Engine_ENGINE_ORACLE, "raw", bytes, `\x00ff`, `HEXTORAW('00ff')`},
		"Oracle's, empty":                        {dbselectv1.Engine_ENGINE_ORACLE, "blob", bytes, `\x`, `EMPTY_BLOB()`},
		"Oracle's empty text":                    {dbselectv1.Engine_ENGINE_ORACLE, "clob", text, "", `EMPTY_CLOB()`},
		"Oracle's empty national text":           {dbselectv1.Engine_ENGINE_ORACLE, "nclob", text, "", `EMPTY_CLOB()`},
		"Oracle's, of two lines":                 {dbselectv1.Engine_ENGINE_ORACLE, "raw", bytes, `\x` + line + "cd", "HEXTORAW('" + line + "' ||\n    'cd')"},
		"Trino's":                                {dbselectv1.Engine_ENGINE_TRINO, "varbinary", bytes, `\x00ff`, `X'00ff'`},
		"Trino's sketch":                         {dbselectv1.Engine_ENGINE_TRINO, "HyperLogLog", bytes, `\x00ff`, `CAST(X'00ff' AS hyperloglog)`},
		"Firebird's":                             {dbselectv1.Engine_ENGINE_FIREBIRD, "char(4) character set octets", bytes, `\x00ff`, `x'00ff'`},
		"Firebird's BLOB of its owner's type":    {dbselectv1.Engine_ENGINE_FIREBIRD, "blob sub_type -5", other, `\x00ff`, `x'00ff'`},
		"Firebird's, longer than a literal":      {dbselectv1.Engine_ENGINE_FIREBIRD, "blob sub_type binary", bytes, `\x` + piece + "cd", "CAST(x'" + piece + "' AS BLOB SUB_TYPE BINARY) || x'cd'"},
		"ClickHouse's":                           {dbselectv1.Engine_ENGINE_CLICKHOUSE, "AggregateFunction(sum, UInt64)", bytes, `\x4142`, `unhex('4142')`},
		"ClickHouse's String that is no UTF-8":   {dbselectv1.Engine_ENGINE_CLICKHOUSE, "LowCardinality(Nullable(String))", text, `\x00ff`, `unhex('00ff')`},
		"ClickHouse's text of valid UTF-8's hex": {dbselectv1.Engine_ENGINE_CLICKHOUSE, "String", text, `\x4142`, `'\\x4142'`},
		"SQLite's by the value":                  {dbselectv1.Engine_ENGINE_SQLITE, "text", text, `\x00ff`, `x'00ff'`},
		"a file's column without a type":         {dbselectv1.Engine_ENGINE_FILES, "", 0, `\x00ff`, `x'00ff'`},
		"a file's text":                          {dbselectv1.Engine_ENGINE_FILES, "text", text, `\x00ff`, `'\x00ff'`},
		"what is no hex in a column of bytes":    {dbselectv1.Engine_ENGINE_MYSQL, "blob", bytes, `\x00fg`, `'\\x00fg'`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a"), DataType: proto.String(tt.dataType), Category: tt.category.Enum()}.Build()}
			rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(tt.shown)}.Build()}}.Build()}
			got := write(t, Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: tt.engine, Table: "t"}, columns, rows, 1)
			if want := "INSERT INTO t (" + quoteIdent(tt.engine, "a") + ") VALUES (" + tt.want + ");\n"; got != want {
				t.Errorf("got %.300s, want %.300s", got, want)
			}
		})
	}
}
