package parquetfile

import (
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/outfile"
)

const null = "\x00null"

func resultColumn(name, dataType string, category dbselectv1.TypeCategory, digits ...uint32) *dbselectv1.ResultColumn {
	c := dbselectv1.ResultColumn_builder{Name: &name, DataType: &dataType, Category: category.Enum()}.Build()
	if len(digits) == 2 {
		c.SetPrecision(digits[0])
		c.SetScale(digits[1])
	}
	return c
}

func rowOf(texts ...string) *dbselectv1.Row {
	cells := make([]*dbselectv1.Cell, len(texts))
	for i, text := range texts {
		if text == null {
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		} else {
			cells[i] = dbselectv1.Cell_builder{Text: &text}.Build()
		}
	}
	return dbselectv1.Row_builder{Cells: cells}.Build()
}

// readBack opens a file's bytes and reads it whole.
func readBack(t *testing.T, file []byte) (*File, [][]string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.parquet")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	return readPath(t, path)
}

func readPath(t *testing.T, path string) (*File, [][]string) {
	t.Helper()
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f, readRows(t, f, 0)
}

func readRows(t *testing.T, f *File, skip uint64) [][]string {
	t.Helper()
	all := make([]int, len(f.Columns))
	fit := make([]func(string) string, len(all))
	for i := range all {
		all[i], fit[i] = i, Fit(f.Columns[i], nil, 0)
	}
	var out [][]string
	if err := f.Read(t.Context(), all, skip, fit, func(rows []*dbselectv1.Row) error {
		for _, row := range rows {
			texts := make([]string, len(row.GetCells()))
			for i, c := range row.GetCells() {
				if texts[i] = c.GetText(); c.GetIsNull() {
					texts[i] = null
				}
			}
			out = append(out, texts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	catText   = dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	catNumber = dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
	catBool   = dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
	catTime   = dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	catJSON   = dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
	catBinary = dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	catArray  = dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY
	catUUID   = dbselectv1.TypeCategory_TYPE_CATEGORY_UUID
	catEnum   = dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM
	catOther  = dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
)

func TestRoundTrip(t *testing.T) {
	const (
		postgres   = dbselectv1.Engine_ENGINE_POSTGRESQL
		mysql      = dbselectv1.Engine_ENGINE_MYSQL
		sqlite     = dbselectv1.Engine_ENGINE_SQLITE
		sqlserver  = dbselectv1.Engine_ENGINE_SQLSERVER
		oracle     = dbselectv1.Engine_ENGINE_ORACLE
		mongodb    = dbselectv1.Engine_ENGINE_MONGODB
		clickhouse = dbselectv1.Engine_ENGINE_CLICKHOUSE
	)
	nines := strings.Repeat("9", 38)
	tests := map[string]struct {
		engine   dbselectv1.Engine
		column   *dbselectv1.ResultColumn
		values   []string
		wantType string
		// want is what is read back, values where nil.
		want           []string
		asText, nested bool
	}{
		"smallint":                    {postgres, resultColumn("c", "smallint", catNumber), []string{"-32768", "0", "32767", null}, "INT32", nil, false, false},
		"integer":                     {postgres, resultColumn("c", "integer", catNumber), []string{"-2147483648", "2147483647", null}, "INT32", nil, false, false},
		"bigint":                      {postgres, resultColumn("c", "bigint", catNumber), []string{"-9223372036854775808", "9223372036854775807", null}, "INT64", nil, false, false},
		"unsigned int":                {mysql, resultColumn("c", "unsigned int", catNumber), []string{"0", "4294967295", null}, "UINT32", nil, false, false},
		"unsigned bigint":             {mysql, resultColumn("c", "unsigned bigint", catNumber), []string{"0", "18446744073709551615", null}, "UINT64", nil, false, false},
		"UInt64":                      {clickhouse, resultColumn("c", "Nullable(UInt64)", catNumber), []string{"18446744073709551615", null}, "UINT64", nil, false, false},
		"zerofill keeps its number":   {mysql, resultColumn("c", "int", catNumber), []string{"00042"}, "INT32", []string{"42"}, false, false},
		"decimal of 9 digits":         {postgres, resultColumn("c", "numeric", catNumber, 9, 2), []string{"-9999999.99", "0.00", "0.01", "-0.01", null}, "DECIMAL(9,2)", nil, false, false},
		"decimal of 18 digits":        {mysql, resultColumn("c", "decimal", catNumber, 18, 0), []string{"-999999999999999999", "1", null}, "DECIMAL(18,0)", nil, false, false},
		"decimal of 38 digits":        {postgres, resultColumn("c", "numeric", catNumber, 38, 38), []string{"-0." + nines, "0." + nines, null}, "DECIMAL(38,38)", nil, false, false},
		"decimal in its name":         {clickhouse, resultColumn("c", "Decimal(20, 3)", catNumber), []string{"-99999999999999999.999", "0.001"}, "DECIMAL(20,3)", nil, false, false},
		"decimal of 65 digits":        {mysql, resultColumn("c", "decimal", catNumber, 65, 2), []string{strings.Repeat("9", 63) + ".99"}, "STRING", nil, true, false},
		"decimal without its digits":  {postgres, resultColumn("c", "numeric", catNumber), []string{"1", "2.5", "-3.125", null}, "DECIMAL(38,3)", []string{"1.000", "2.500", "-3.125", null}, false, false},
		"NaN in a decimal":            {postgres, resultColumn("c", "numeric", catNumber, 10, 2), []string{"1.50", "NaN"}, "STRING", nil, true, false},
		"NUMBER of whole digits":      {oracle, resultColumn("c", "number", catNumber, 10, 0), []string{"-9999999999"}, "INT64", nil, false, false},
		"NUMBER":                      {oracle, resultColumn("c", "number", catNumber), []string{"1", ".5"}, "DECIMAL(38,1)", []string{"1.0", "0.5"}, false, false},
		"money":                       {sqlserver, resultColumn("c", "money", catNumber), []string{"-922337203685477.5808"}, "DECIMAL(19,4)", nil, false, false},
		"PostgreSQL's money":          {postgres, resultColumn("c", "money", catNumber), []string{"$1,000.00"}, "STRING", nil, true, false},
		"real":                        {postgres, resultColumn("c", "real", catNumber), []string{"0.1", "3.4028235e+38", "NaN", "Infinity", "-Infinity", null}, "FLOAT", nil, false, false},
		"double":                      {postgres, resultColumn("c", "double precision", catNumber), []string{"0.1", "1.7976931348623157e+308", "5e-324", "-0", "NaN", null}, "DOUBLE", nil, false, false},
		"boolean":                     {postgres, resultColumn("c", "boolean", catBool), []string{"t", "f", null}, "BOOLEAN", []string{"true", "false", null}, false, false},
		"bit":                         {sqlserver, resultColumn("c", "bit", catNumber), []string{"1", "0"}, "BOOLEAN", []string{"true", "false"}, false, false},
		"date":                        {postgres, resultColumn("c", "date", catTime), []string{"0001-01-01", "1969-12-31", "1970-01-01", "9999-12-31", "0044-03-15 BC", null}, "DATE", nil, false, false},
		"a date that never ends":      {postgres, resultColumn("c", "date", catTime), []string{"2026-01-31", "infinity"}, "STRING", nil, true, false},
		"a date of zeros":             {mysql, resultColumn("c", "date", catTime), []string{"2026-01-31", "0000-00-00"}, "STRING", nil, true, false},
		"time":                        {postgres, resultColumn("c", "time without time zone", catTime), []string{"00:00:00", "23:59:59.999999", null}, "TIME", nil, false, false},
		"time of seven digits":        {sqlserver, resultColumn("c", "time", catTime), []string{"10:00:00.0000000", "23:59:59.9999999"}, "TIME", []string{"10:00:00", "23:59:59.9999999"}, false, false},
		"a time that is a duration":   {mysql, resultColumn("c", "time", catTime), []string{"10:00:00", "-838:59:59"}, "STRING", nil, true, false},
		"timestamp":                   {postgres, resultColumn("c", "timestamp without time zone", catTime), []string{"0001-01-01 00:00:00", "1969-12-31 23:59:59.999999", "9999-12-31 23:59:59.999999", null}, "TIMESTAMP, no zone", nil, false, false},
		"timestamp of nine digits":    {oracle, resultColumn("c", "timestamp", catTime), []string{"2026-01-31 10:00:00.123456789", "1970-01-01 00:00:00"}, "TIMESTAMP, no zone", nil, false, false},
		"nine digits and a far year":  {sqlserver, resultColumn("c", "datetime2", catTime), []string{"2026-01-31 10:00:00.1234567", "9999-12-31 00:00:00"}, "STRING", nil, true, false},
		"a far year alone":            {sqlserver, resultColumn("c", "datetime2", catTime), []string{"2026-01-31 10:00:00.1234560", "9999-12-31 00:00:00.0000000"}, "TIMESTAMP, no zone", []string{"2026-01-31 10:00:00.123456", "9999-12-31 00:00:00"}, false, false},
		"Oracle's DATE":               {oracle, resultColumn("c", "date", catTime), []string{"2026-01-31 10:00:00"}, "TIMESTAMP, no zone", nil, false, false},
		"timestamptz":                 {postgres, resultColumn("c", "timestamp with time zone", catTime), []string{"2026-01-31 10:00:00.5+00", "2026-01-31 10:00:00+05:30", "2026-01-31 23:00:00-07", null}, "TIMESTAMP, UTC", []string{"2026-01-31 10:00:00.5 +00:00", "2026-01-31 04:30:00 +00:00", "2026-02-01 06:00:00 +00:00", null}, false, false},
		"ClickHouse's UTC":            {clickhouse, resultColumn("c", "Nullable(DateTime64(3, 'UTC'))", catTime), []string{"2026-01-31 10:00:00.500", null}, "TIMESTAMP, UTC", []string{"2026-01-31 10:00:00.5 +00:00", null}, false, false},
		"ClickHouse's own zone":       {clickhouse, resultColumn("c", "DateTime('Europe/Berlin')", catTime), []string{"2026-01-31 10:00:00"}, "TIMESTAMP, no zone", nil, false, false},
		"a local time zone":           {oracle, resultColumn("c", "timestamp with local time zone", catTime), []string{"2026-01-31 10:00:00.5 +00:00", null}, "TIMESTAMP, UTC", nil, false, false},
		"a zone's name":               {oracle, resultColumn("c", "timestamp with time zone", catTime), []string{"2026-01-31 10:00:00 Europe/Paris"}, "STRING", nil, true, false},
		"MongoDB's date":              {mongodb, resultColumn("c", "date", catTime), []string{"2026-01-31T10:00:00.123Z"}, "TIMESTAMP, UTC", []string{"2026-01-31 10:00:00.123 +00:00"}, false, false},
		"uuid":                        {postgres, resultColumn("c", "uuid", catUUID), []string{"00000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff", null}, "UUID", nil, false, false},
		"json":                        {postgres, resultColumn("c", "jsonb", catJSON), []string{`{"a": [1, null, "é<&>"]}`, "null", null}, "JSON", nil, false, false},
		"bytea":                       {postgres, resultColumn("c", "bytea", catBinary), []string{`\x`, `\x00ff`, null}, "BINARY", nil, false, false},
		"text":                        {postgres, resultColumn("c", "text", catText), []string{"", "é\n\x01\u2028😀", null}, "STRING", nil, false, false},
		"enum":                        {postgres, resultColumn("c", "mood", catEnum), []string{"happy", null}, "STRING", nil, false, false},
		"array":                       {postgres, resultColumn("c", "integer[]", catArray), []string{"{1,2,NULL}"}, "STRING", nil, true, false},
		"interval":                    {postgres, resultColumn("c", "interval", catTime), []string{"1 day 02:03:04"}, "STRING", nil, true, false},
		"nothing but NULL":            {postgres, resultColumn("c", "integer", catNumber), []string{null, null}, "INT32", nil, false, false},
		"SQLite's column of integers": {sqlite, resultColumn("c", "integer", catNumber), []string{"1", "9223372036854775807"}, "INT64", nil, false, false},
		"SQLite's column of anything": {sqlite, resultColumn("c", "integer", catNumber), []string{"1", "one"}, "STRING", nil, true, false},
		"SQLite's date as written":    {sqlite, resultColumn("c", "datetime", catTime), []string{"2026-01-31 10:00:00.000"}, "STRING", nil, true, false},
		"SQLite's text in a REAL":     {sqlite, resultColumn("c", "real", catNumber), []string{"1.5", "inf"}, "STRING", nil, true, false},
		"SQLite's expression":         {sqlite, resultColumn("c", "", 0), []string{"02139"}, "STRING", nil, true, false},
		"MongoDB's mixed field":       {mongodb, resultColumn("c", "int | string", catNumber), []string{"1", "one"}, "STRING", nil, true, false},
		"MongoDB's object":            {mongodb, resultColumn("c", "object", catJSON), []string{`{"a": 1}`}, "JSON", nil, false, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rows := make([]*dbselectv1.Row, len(tt.values))
			for i, v := range tt.values {
				rows[i] = rowOf(v)
			}
			file, losses, err := Encode(tt.engine, []*dbselectv1.ResultColumn{tt.column}, rows)
			if err != nil {
				t.Fatal(err)
			}
			f, got := readBack(t, file)
			if f.Columns[0].Type != tt.wantType {
				t.Errorf("written as %s, want %s", f.Columns[0].Type, tt.wantType)
			}
			want := tt.want
			if want == nil {
				want = tt.values
			}
			for i := range want {
				if got[i][0] != want[i] {
					t.Errorf("row %d reads %q, want %q", i+1, got[i][0], want[i])
				}
			}
			if (len(losses.GetAsText()) > 0) != tt.asText || (len(losses.GetNested()) > 0) != tt.nested {
				t.Errorf("losses are %v, want as text %v and nested %v", losses, tt.asText, tt.nested)
			}
		})
	}
}

// TestGivesWay writes to a file on disk values that make a column's type give way after rows are written.
func TestGivesWay(t *testing.T) {
	const (
		rows     = 30_000
		postgres = dbselectv1.Engine_ENGINE_POSTGRESQL
	)
	late := func(at int, usual, other string) func(i int) string {
		return func(i int) string {
			if i == at {
				return other
			}
			return usual
		}
	}
	tests := map[string]struct {
		engine   dbselectv1.Engine
		column   *dbselectv1.ResultColumn
		value    func(i int) string
		wantType string
		want     func(i int) string
	}{
		"nine digits of a second in ClickHouse's UTC": {
			dbselectv1.Engine_ENGINE_CLICKHOUSE,
			resultColumn("c", "DateTime64(9, 'UTC')", catTime), late(5000, "2026-01-31 10:00:00.5", "2026-01-31 10:00:00.123456789"),
			"TIMESTAMP, UTC", late(5000, "2026-01-31 10:00:00.5 +00:00", "2026-01-31 10:00:00.123456789 +00:00"),
		},
		"a longer fraction": {
			postgres,
			resultColumn("c", "numeric", catNumber), late(20_000, "1.5", "1.125"),
			"DECIMAL(38,3)", late(20_000, "1.500", "1.125"),
		},
		"a decimal that is not one": {
			postgres,
			resultColumn("c", "numeric", catNumber, 10, 2), late(rows-1, "1.50", "NaN"),
			"STRING", late(rows-1, "1.50", "NaN"),
		},
		"a time that never ends": {
			postgres,
			resultColumn("c", "timestamp with time zone", catTime), late(5000, "2026-01-31 10:00:00+00", "infinity"),
			"STRING", func(i int) string {
				// What is written before the first that is no time is read back from one.
				if i < 5000 {
					return "2026-01-31 10:00:00 +00:00"
				}
				return late(5000, "2026-01-31 10:00:00+00", "infinity")(i)
			},
		},
		"a boolean of SQLite's, written as numbers": {
			dbselectv1.Engine_ENGINE_SQLITE,
			resultColumn("c", "BOOLEAN", dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL), late(5000, "1", "2"), "STRING", nil,
		},
		"a boolean of SQLite's, written two ways": {
			dbselectv1.Engine_ENGINE_SQLITE,
			resultColumn("c", "BOOLEAN", dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL), late(5000, "0", "false"), "STRING", nil,
		},
		"more digits of a second, then a far year": {
			postgres,
			resultColumn("c", "timestamp without time zone", catTime),
			func(i int) string {
				switch i {
				case 5000:
					return "2026-01-31 10:00:00.1234567"
				case 25_000:
					return "9999-12-31 00:00:00"
				}
				return "2026-01-31 10:00:00"
			}, "STRING", nil,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "out.parquet")
			file, finish, err := outfile.Create(path, path+".part", false)
			if err != nil {
				t.Fatal(err)
			}
			w := NewWriter(tt.engine, file)
			if err := w.Columns([]*dbselectv1.ResultColumn{resultColumn("id", "integer", catNumber), tt.column}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < rows; i += 256 {
				var batch []*dbselectv1.Row
				for j := i; j < min(i+256, rows); j++ {
					batch = append(batch, rowOf(fmt.Sprint(j), tt.value(j)))
				}
				if err := w.Rows(batch); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.End(); err != nil {
				t.Fatal(err)
			}
			if err := finish(true); err != nil {
				t.Fatal(err)
			}
			if left, _ := os.ReadDir(dir); len(left) != 1 {
				t.Errorf("%d files are left, want 1", len(left))
			}
			f, got := readPath(t, path)
			if len(got) != rows || w.Count() != rows {
				t.Fatalf("%d rows read of %d written, counted %d", len(got), rows, w.Count())
			}
			if f.Columns[1].Type != tt.wantType {
				t.Errorf("written as %s, want %s", f.Columns[1].Type, tt.wantType)
			}
			want := tt.want
			if want == nil {
				want = tt.value
			}
			for i, row := range got {
				if row[0] != fmt.Sprint(i) || row[1] != want(i) {
					t.Fatalf("row %d reads %q, want %q", i, row, want(i))
				}
			}
			if rest := readRows(t, f, 29_990); len(rest) != 10 || rest[0][0] != "29990" {
				t.Errorf("past 29,990 rows, %d are read: %v", len(rest), rest)
			}
		})
	}
}

func TestNames(t *testing.T) {
	columns := []*dbselectv1.ResultColumn{
		resultColumn("z", "text", catText), resultColumn("a", "text", catText), resultColumn("a", "text", catText),
		resultColumn("a_2", "text", catText), resultColumn("", "text", catText), resultColumn("a.b c", "text", catText),
	}
	file, _, err := Encode(dbselectv1.Engine_ENGINE_POSTGRESQL, columns, []*dbselectv1.Row{rowOf("1", "2", "3", "4", "5", "6")})
	if err != nil {
		t.Fatal(err)
	}
	f, got := readBack(t, file)
	want := []string{"z", "a", "a_3", "a_2", "column_5", "a.b c"}
	for i, c := range f.Columns {
		if c.Name != want[i] || got[0][i] != fmt.Sprint(i+1) {
			t.Errorf("column %d is %q holding %q, want %q holding %d", i+1, c.Name, got[0][i], want[i], i+1)
		}
	}
	if _, _, err := Encode(0, nil, nil); err == nil {
		t.Error("a result without columns is written")
	}
}

var update = flag.Bool("update", false, "write testdata/kinds.parquet again")

// TestKinds reads a file kept from before with a column of every kind, which the browser's tests import too.
func TestKinds(t *testing.T) {
	const kept = "testdata/kinds.parquet"
	columns := []struct {
		column *dbselectv1.ResultColumn
		value  string
		want   string
	}{
		{resultColumn("code", "text", catText), "02134", "STRING"},
		{resultColumn("small", "integer", catNumber), "-2147483648", "INT32"},
		{resultColumn("big", "bigint", catNumber), "9223372036854775807", "INT64"},
		{resultColumn("wide", "uint64", catNumber), "18446744073709551615", "UINT64"},
		{resultColumn("price", "numeric", catNumber, 18, 4), "12345678901234.5678", "DECIMAL(18,4)"},
		{resultColumn("long_price", "numeric", catNumber, 38, 10), "1234567890123456789012345678.0123456789", "DECIMAL(38,10)"},
		{resultColumn("ratio", "double precision", catNumber), "1.5e-05", "DOUBLE"},
		{resultColumn("endless", "double precision", catNumber), "Infinity", "DOUBLE"},
		{resultColumn("flag", "boolean", catBool), "true", "BOOLEAN"},
		{resultColumn("day", "date", catTime), "2026-01-31", "DATE"},
		{resultColumn("clock", "time without time zone", catTime), "23:59:59.123456", "TIME"},
		{resultColumn("plain_at", "timestamp without time zone", catTime), "2026-01-31 10:20:30.123456", "TIMESTAMP, no zone"},
		{resultColumn("exact_at", "timestamp without time zone", catTime), "2026-01-31 10:20:30.123456789", "TIMESTAMP, no zone"},
		{resultColumn("moment", "timestamp with time zone", catTime), "2026-01-31 10:20:30.5 +00:00", "TIMESTAMP, UTC"},
		{resultColumn("uid", "uuid", catUUID), "0b0a6c1e-8f5d-4f1c-9b60-0a3d3b1f2c4d", "UUID"},
		{resultColumn("doc", "jsonb", catJSON), `{"by": "ada"}`, "JSON"},
		{resultColumn("bin", "bytea", catBinary), `\x00ff10`, "BINARY"},
		{resultColumn("note", "text", catText), strings.Repeat("long ", 1200), "STRING"},
	}
	names, first, second := make([]*dbselectv1.ResultColumn, len(columns)), make([]string, len(columns)), make([]string, len(columns))
	for i, c := range columns {
		names[i], first[i], second[i] = c.column, c.value, null
	}
	second[0] = "00501"
	if *update {
		file, _, err := Encode(dbselectv1.Engine_ENGINE_POSTGRESQL, names, []*dbselectv1.Row{rowOf(first...), rowOf(second...)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kept, file, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, rows := readPath(t, kept)
	for i, c := range columns {
		if f.Columns[i].Type != c.want || rows[0][i] != c.value || rows[1][i] != second[i] {
			t.Errorf("%s is %s holding %q and %q, want %s holding %q and %q", f.Columns[i].Name, f.Columns[i].Type, rows[0][i], rows[1][i], c.want, c.value, second[i])
		}
	}
}

func TestMeasures(t *testing.T) {
	tests := map[string]struct {
		kind   dbselectv1.ParquetKind
		values []string
		want   *dbselectv1.ParquetMeasures
	}{
		"text, in UTF-16": {kindText, []string{"a", "é😀"}, dbselectv1.ParquetMeasures_builder{Filled: proto.Uint64(2), Length: proto.Uint64(3)}.Build()},
		"an integer that fits": {kindInteger, []string{"-9223372036854775808", "7"}, dbselectv1.ParquetMeasures_builder{
			Filled: proto.Uint64(2), Length: proto.Uint64(20), Whole: proto.Uint32(19),
		}.Build()},
		"an integer past 64 bits": {kindInteger, []string{"9223372036854775808"}, dbselectv1.ParquetMeasures_builder{
			Filled: proto.Uint64(1), Length: proto.Uint64(19), Whole: proto.Uint32(19), Wide: proto.Bool(true),
		}.Build()},
		"a double that never ends": {kindDouble, []string{"1.5", "-Infinity"}, dbselectv1.ParquetMeasures_builder{
			Filled: proto.Uint64(2), Length: proto.Uint64(9), NotFinite: proto.Bool(true),
		}.Build()},
		"dates": {kindDate, []string{"2026-01-31", "0044-03-15 BC"}, dbselectv1.ParquetMeasures_builder{
			Filled: proto.Uint64(2), Length: proto.Uint64(13), Fraction: proto.Uint32(0), FirstYear: proto.Int32(-43), LastYear: proto.Int32(2026),
		}.Build()},
		"times of nine digits": {kindInstant, []string{"2026-01-31 10:20:30.123456789", "2027-01-31 10:20:30"}, dbselectv1.ParquetMeasures_builder{
			Filled: proto.Uint64(2), Length: proto.Uint64(29), Fraction: proto.Uint32(9), FirstYear: proto.Int32(2026), LastYear: proto.Int32(2027),
		}.Build()},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := NewMeasures(Column{Kind: tt.kind})
			for _, v := range tt.values {
				m.Add(v)
			}
			if !proto.Equal(m.Proto(), tt.want) {
				t.Errorf("measures are %v, want %v", m.Proto(), tt.want)
			}
		})
	}
}

func TestFit(t *testing.T) {
	const (
		postgres = dbselectv1.Engine_ENGINE_POSTGRESQL
		mysql    = dbselectv1.Engine_ENGINE_MYSQL
		oracle   = dbselectv1.Engine_ENGINE_ORACLE
		click    = dbselectv1.Engine_ENGINE_CLICKHOUSE
	)
	at := "2026-01-31 10:20:30"
	tests := map[string]struct {
		kind       dbselectv1.ParquetKind
		engine     dbselectv1.Engine
		to         string
		category   dbselectv1.TypeCategory
		text, want string
	}{
		"an instant into a zone":              {kindInstant, postgres, "timestamp with time zone", catTime, at, at + " +00:00"},
		"an instant into a column without":    {kindInstant, postgres, "timestamp without time zone", catTime, at, at},
		"an instant into text":                {kindInstant, postgres, "text", catText, at, at + " +00:00"},
		"an instant into MySQL's timestamp":   {kindInstant, mysql, "timestamp(6)", catTime, at, at + "+00:00"},
		"an instant into MySQL's datetime":    {kindInstant, mysql, "datetime(6)", catTime, at, at},
		"an instant into ClickHouse's Berlin": {kindInstant, click, "Nullable(DateTime64(3, 'Europe/Berlin'))", catTime, at + ".25", at + ".25 +00:00"},
		"an instant into ClickHouse's UTC":    {kindInstant, click, "DateTime64(3, 'UTC')", catTime, at, at + " +00:00"},
		"a time without a zone into one with": {kindTimestamp, postgres, "timestamp with time zone", catTime, at, at},
		"a boolean into a number":             {kindBoolean, mysql, "tinyint(1)", catNumber, "true", "1"},
		"a boolean into MySQL's bit":          {kindBoolean, mysql, "bit(1)", catBinary, "false", `\x00`},
		"a boolean into a boolean":            {kindBoolean, postgres, "boolean", catBool, "true", "true"},
		"an infinity into Oracle":             {kindDouble, oracle, "BINARY_DOUBLE", catNumber, "-Infinity", "-Inf"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			fit := Fit(Column{Kind: tt.kind}, dbselectv1.ColumnDetails_builder{DataType: &tt.to, Category: &tt.category}.Build(), tt.engine)
			got := tt.text
			if fit != nil {
				got = fit(got)
			}
			if got != tt.want {
				t.Errorf("fits as %q, want %q", got, tt.want)
			}
		})
	}
}

// TestLongValues holds a file to its values: their statistics held one as long as this many times over.
func TestLongValues(t *testing.T) {
	random := make([]byte, 1<<19)
	_, _ = rand.NewChaCha8([32]byte{}).Read(random)
	long := hex.EncodeToString(random)
	file, _, err := Encode(dbselectv1.Engine_ENGINE_POSTGRESQL, []*dbselectv1.ResultColumn{resultColumn("doc", "text", catText)}, []*dbselectv1.Row{rowOf(long)})
	if err != nil {
		t.Fatal(err)
	}
	if footer := binary.LittleEndian.Uint32(file[len(file)-8:]); footer > 1<<10 {
		t.Errorf("the footer is %d bytes", footer)
	}
	if len(file) > len(long)+1<<10 {
		t.Errorf("a value of %d bytes makes a file of %d", len(long), len(file))
	}
}
