package resultfile

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// one is the INSERT of one value as the row of a column a.
func one(t *testing.T, engine dbselectv1.Engine, dataType string, category dbselectv1.TypeCategory, cell *dbselectv1.Cell, page bool) string {
	t.Helper()
	columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a"), DataType: proto.String(dataType), Category: category.Enum()}.Build()}
	rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell}}.Build()}
	return write(t, Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: engine, Table: "t", Page: page}, columns, rows, 1)
}

// TestOracleHeld is what a block holds of a value that is longer than any literal. frontend/app/lib/sql-literal.test.ts
// holds the page to the same.
func TestOracleHeld(t *testing.T) {
	const binary, text = dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	tests := map[string]struct {
		dataType       string
		category       dbselectv1.TypeCategory
		value          string
		declared, into string
	}{
		"a CLOB":                       {"CLOB", text, strings.Repeat("a", 4001), "text1 CLOB", "text1"},
		"an NCLOB":                     {"NCLOB", text, strings.Repeat("日", 1334), "text1 NCLOB", "text1"},
		"a LONG":                       {"LONG", text, strings.Repeat("a", 32767), "text1 VARCHAR2(32767)", "text1"},
		"a LONG past a variable":       {"LONG", text, strings.Repeat("a", 32768), "", "NULL /* Not exact: no statement holds a LONG of more than 32,767 bytes */"},
		"a VARCHAR2 of a longer limit": {"VARCHAR2", text, strings.Repeat("a", 4001), "text1 VARCHAR2(32767)", "text1"},
		"JSON":                         {"JSON", dbselectv1.TypeCategory_TYPE_CATEGORY_JSON, `"` + strings.Repeat("a", 4000) + `"`, "text1 CLOB", "JSON(text1 EXTENDED)"},
		"a VECTOR":                     {"VECTOR(*, FLOAT64)", text, "[" + strings.Repeat("1,", 2000) + "1]", "text1 CLOB", "text1"},
		"a LONG RAW":                   {"LONG RAW", binary, `\x` + strings.Repeat("ab", 2001), "bytes1 RAW(32767)", "bytes1"},
		"a LONG RAW past a variable":   {"LONG RAW", binary, `\x` + strings.Repeat("ab", 32768), "", "NULL /* Not exact: no statement holds a LONG RAW of more than 32,767 bytes */"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := one(t, dbselectv1.Engine_ENGINE_ORACLE, tt.dataType, tt.category, dbselectv1.Cell_builder{Text: proto.String(tt.value)}.Build(), false)
			if want := `INSERT INTO t ("a") VALUES (` + tt.into + ");\n"; !strings.Contains(got, want) {
				t.Errorf("no %s in the end of it: %s", want, got[max(len(got)-200, 0):])
			}
			if declared := strings.HasPrefix(got, "DECLARE\n  "+tt.declared+";\nBEGIN\n"); declared != (tt.declared != "") {
				t.Errorf("declares %.60q", got)
			}
			for line := range strings.Lines(got) {
				if len(line) > 2499 {
					t.Errorf("a line of %d bytes", len(line))
				}
			}
		})
	}
}

// TestInexact is an engine's own reason that a text stores another value. frontend/app/lib/sql-literal.test.ts holds the
// page to the same.
func TestInexact(t *testing.T) {
	const json, other = dbselectv1.TypeCategory_TYPE_CATEGORY_JSON, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
	const comment = "/* Not exact: the JSON's dates become text * / x */"
	cell := func(text string) *dbselectv1.Cell {
		return dbselectv1.Cell_builder{Text: proto.String(text), Inexact: proto.String("the JSON's dates become text */ x")}.Build()
	}
	for name, tt := range map[string]struct {
		engine   dbselectv1.Engine
		dataType string
		category dbselectv1.TypeCategory
		cell     *dbselectv1.Cell
		want     string
	}{
		"its comment":                    {dbselectv1.Engine_ENGINE_MYSQL, "json", json, cell("{}"), "INSERT INTO t (`a`) VALUES ('{}' " + comment + ");\n"},
		"after one of the type's own":    {dbselectv1.Engine_ENGINE_SQLSERVER, "sql_variant", other, cell("a"), "INSERT INTO t ([a]) VALUES (N'a' /* Not exact: the value's own type is not known, and the JSON's dates become text * / x */);\n"},
		"after that of a value too long": {dbselectv1.Engine_ENGINE_ORACLE, "LONG", other, cell(strings.Repeat("a", 32768)), " VALUES (NULL /* Not exact: no statement holds a LONG of more than 32,767 bytes, and the JSON's dates become text * / x */);\n"},
		"of a value longer than a line":  {dbselectv1.Engine_ENGINE_ORACLE, "CLOB", other, cell(strings.Repeat("a", 4001)), " VALUES (text1 " + comment + ");\nEND;\n/\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := one(t, tt.engine, tt.dataType, tt.category, tt.cell, true); !strings.HasSuffix(got, tt.want) {
				t.Errorf("got %s, want %s", got[max(len(got)-300, 0):], tt.want)
			}
		})
	}
}

// TestInexactOf has the engine's reason after a dump's, and after a text that is written as its bytes.
func TestInexactOf(t *testing.T) {
	columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a"), DataType: proto.String("timestamp"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME.Enum()}.Build()}
	const time = "2024-03-04 05:06:07"
	rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(time), Inexact: proto.String("it is another")}.Build()}}.Build()}
	got := write(t, Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: dbselectv1.Engine_ENGINE_MYSQL, Table: "t", Page: true, Dumped: true}, columns, rows, 1)
	if want := "('" + time + "' /* Not exact: a TIMESTAMP is in the dump's time zone, mostly UTC, and it is another */);\n"; !strings.HasSuffix(got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
	verbatim := dbselectv1.Cell_builder{Text: proto.String(`\`), Class: dbselectv1.CellClass_CELL_CLASS_VERBATIM.Enum(), Inexact: proto.String("it is another")}.Build()
	got = one(t, dbselectv1.Engine_ENGINE_MYSQL, "json", dbselectv1.TypeCategory_TYPE_CATEGORY_JSON, verbatim, true)
	if want := "(_utf8mb4 x'5c' /* Not exact: it is another */);\n"; !strings.HasSuffix(got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestLeftOut(t *testing.T) {
	if got, want := leftOut([]string{"[id]", "[a\r\nDROP TABLE t]"}), "-- Left out, since the server fills it: [id], [a DROP TABLE t]\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("v"), DataType: proto.String("timestamp"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY.Enum()}.Build()}
	rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(`\x01`)}.Build()}}.Build()}
	if got, want := write(t, Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: dbselectv1.Engine_ENGINE_SQLSERVER, Table: "t"}, columns, rows, 1), "INSERT INTO t ([v]) VALUES (0x01);\n"; got != want {
		t.Errorf("a result of a rowversion alone is %q, want %q", got, want)
	}
}

// TestDumped writes a time of a dump's and of a backup's, which the server that it came from may read as another.
func TestDumped(t *testing.T) {
	const zone, language = " /* Not exact: a TIMESTAMP is in the dump's time zone, mostly UTC */", " /* Not exact: the type is not known, and a datetime is read in the login's language */"
	for name, test := range map[string]struct {
		engine   dbselectv1.Engine
		dataType string
		category dbselectv1.TypeCategory
		page     bool
		want     string
	}{
		"MySQL's TIMESTAMP":         {dbselectv1.Engine_ENGINE_MYSQL, "timestamp(3)", dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, true, "'2024-03-04 05:06:07'" + zone},
		"MySQL's DATETIME":          {dbselectv1.Engine_ENGINE_MYSQL, "datetime", dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, true, "'2024-03-04 05:06:07'"},
		"a query's of MariaDB's":    {dbselectv1.Engine_ENGINE_MARIADB, "text", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, false, "'2024-03-04 05:06:07'" + zone},
		"SQL Server's datetime":     {dbselectv1.Engine_ENGINE_SQLSERVER, "datetime", dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, true, "N'2024-03-04T05:06:07'"},
		"a query's of SQL Server's": {dbselectv1.Engine_ENGINE_SQLSERVER, "text", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, false, "N'2024-03-04 05:06:07'" + language},
		"PostgreSQL's":              {dbselectv1.Engine_ENGINE_POSTGRESQL, "text", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, false, "'2024-03-04 05:06:07'"},
	} {
		t.Run(name, func(t *testing.T) {
			columns := []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a"), DataType: proto.String(test.dataType), Category: test.category.Enum()}.Build()}
			rows := []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String("2024-03-04 05:06:07")}.Build()}}.Build()}
			got := write(t, Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, Engine: test.engine, Table: "t", Page: test.page, Dumped: true}, columns, rows, 1)
			if !strings.Contains(got, "VALUES ("+test.want+");") {
				t.Errorf("got %s, want %s", got, test.want)
			}
		})
	}
}
