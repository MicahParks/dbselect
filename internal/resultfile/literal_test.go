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
