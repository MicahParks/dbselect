package parquetfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/encoding/thrift"
	"github.com/parquet-go/parquet-go/format"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// TestForeign reads files that other tools wrote.
func TestForeign(t *testing.T) {
	tests := map[string]struct {
		columns string
		rows    int
		first   []string
	}{
		"alltypes_plain.snappy.parquet": {
			"id INT32, bool_col BOOLEAN, tinyint_col INT32, smallint_col INT32, int_col INT32, bigint_col INT64, float_col FLOAT, double_col DOUBLE, date_string_col BINARY, string_col BINARY, timestamp_col INT96, no zone", 2,
			[]string{"6", "true", "0", "0", "0", "0", "0", "0", `\x30342f30312f3039`, `\x30`, "2009-04-01 00:00:00"},
		},
		"int96_from_spark.parquet":          {"a INT96, no zone", 6, []string{"2024-01-01 20:34:56.123456"}},
		"byte_array_decimal.parquet":        {"value DECIMAL(4,2)", 24, []string{"1.00"}},
		"fixed_length_decimal.parquet":      {"value DECIMAL(25,2)", 24, []string{"1.00"}},
		"float16_nonzeros_and_nans.parquet": {"x FLOAT16", 8, []string{null}},
		"datapage_v2.snappy.parquet":        {"a STRING, b INT32, c DOUBLE, d BOOLEAN, e LIST", 5, []string{"abc", "1", "2", "true", "[1,2,3]"}},
		"bson.parquet":                      {"bson_field BSON", 3, []string{`\x0c0000001061000100000000`}},
		"nested_maps.snappy.parquet":        {"a MAP, b INT32, c DOUBLE", 6, []string{`{"a":{"1":true,"2":false}}`, "1", "1"}},
		"old_list_structure.parquet":        {"a LIST", 1, []string{"[[1,2],[3,4]]"}},
		"map_no_value.parquet":              {"my_map MAP, my_map_no_v STRUCT, my_list LIST", 3, []string{`{"1":null,"2":null,"3":null}`, `{"key_value":[{"key":1},{"key":2},{"key":3}]}`, "[1,2,3]"}},
		"nullable.impala.parquet": {
			"id INT64, int_array LIST, int_array_Array LIST, int_map MAP, int_Map_Array LIST, nested_struct STRUCT", 7,
			[]string{"1", "[1,2,3]", "[[1,2],[3,4]]", `{"k1":1,"k2":100}`, `[{"k1":1}]`, `{"A":1,"b":[1],"C":{"d":[[{"E":10,"F":"aaa"},{"E":-10,"F":"bbb"}],[{"E":11,"F":"c"}]]},"g":{"foo":{"H":{"i":[1.1]}}}}`},
		},
		"duckdb-types.parquet": {
			"huge DOUBLE, id UUID, gap INTERVAL, t TIME, ns TIMESTAMP, no zone, e STRING, j JSON, nest LIST, bits STRING", 1,
			[]string{"1.7014118346046923e+38", "0b0a6c1e-8f5d-4f1c-9b60-0a3d3b1f2c4d", "P1M2DT3S", "10:20:30.5", "2026-01-31 10:20:30.123456789", "a", `{"a": 1}`, "[[1],[2,3]]", "10101"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f, rows := readPath(t, filepath.Join("testdata", name))
			var columns []string
			for _, c := range f.Columns {
				columns = append(columns, c.Name+" "+c.Type)
			}
			if got := strings.Join(columns, ", "); got != tt.columns {
				t.Errorf("columns are %s, want %s", got, tt.columns)
			}
			if len(rows) != tt.rows || !slices.Equal(rows[0], tt.first) {
				t.Errorf("%d rows, the first %q, want %d and %q", len(rows), rows[0], tt.rows, tt.first)
			}
		})
	}
	_, rows := readPath(t, "testdata/int96_from_spark.parquet")
	if got, want := rows[2][0], "9999-12-31 03:00:00"; got != want {
		t.Errorf("a far time reads %q, want %q", got, want)
	}
}

// TestOtherTools reads the same rows as pyarrow and DuckDB write them: the first two hold values, the third only NULL.
func TestOtherTools(t *testing.T) {
	columns := [][4]string{
		{"i8", "INT8", "-128", "127"},
		{"u8", "UINT8", "0", "255"},
		{"i16", "INT16", "-32768", "32767"},
		{"u16", "UINT16", "0", "65535"},
		{"i32", "INT32", "-2147483648", "2147483647"},
		{"u32", "UINT32", "0", "4294967295"},
		{"i64", "INT64", "-9223372036854775808", "9223372036854775807"},
		{"u64", "UINT64", "0", "18446744073709551615"},
		{"f32", "FLOAT", "1.5", "Infinity"},
		{"f64", "DOUBLE", "0.1", "NaN"},
		{"flag", "BOOLEAN", "true", "false"},
		{"d9", "DECIMAL(9,2)", "1234567.89", "-0.01"},
		{"d18", "DECIMAL(18,4)", "12345678901234.5678", "-1.0000"},
		{"d38", "DECIMAL(38,10)", "1234567890123456789012345678.0123456789", "-0.0000000001"},
		{"text", "STRING", "a, \"b\"\n", "é😀"},
		{"empty", "STRING", "", " "},
		{"bin", "BINARY", `\x00ff`, `\x`},
		{"day", "DATE", "2026-01-31", "0001-01-01"},
		{"t_us", "TIME", "23:59:59.999999", "00:00:00"},
		{"ts_ms", "TIMESTAMP, no zone", "2026-01-31 10:20:30.123", "1969-12-31 23:59:59.999"},
		{"ts_us", "TIMESTAMP, no zone", "2026-01-31 10:20:30.123456", "0001-01-01 00:00:00"},
		{"tz_us", "TIMESTAMP, UTC", "2026-01-31 10:20:30.123456 +00:00", "1900-01-01 00:00:00 +00:00"},
		{"tz_berlin", "TIMESTAMP, UTC", "2026-10-25 00:30:00 +00:00", "2026-10-25 01:30:00 +00:00"},
		{"dict", "STRING", "x", "y"},
		{"list", "LIST", "[1,null,3]", "[]"},
		{"struct", "STRUCT", `{"a":1,"b":"x"}`, `{"a":null,"b":null}`},
		{"map", "MAP", `{"k":1,"l":null}`, "{}"},
		{"deep", "LIST", `[{"n":["p",null]},null]`, `[{"n":null}]`},
	}
	for _, name := range []string{"pyarrow", "duckdb"} {
		t.Run(name, func(t *testing.T) {
			f, rows := readPath(t, filepath.Join("testdata", name+".parquet"))
			if len(rows) != 3 {
				t.Fatalf("%d rows, want 3", len(rows))
			}
			for i, c := range f.Columns {
				at := slices.IndexFunc(columns, func(want [4]string) bool { return want[0] == c.Name })
				if at < 0 {
					t.Fatalf("a column %s", c.Name)
				}
				if got := [4]string{c.Name, c.Type, rows[0][i], rows[1][i]}; got != columns[at] || rows[2][i] != null {
					t.Errorf("reads %q and %q, want %q and NULL", got, rows[2][i], columns[at])
				}
			}
		})
	}
}

func TestRefuses(t *testing.T) {
	good, _, err := Encode(dbselectv1.Engine_ENGINE_POSTGRESQL, []*dbselectv1.ResultColumn{resultColumn("id", "integer", catNumber), resultColumn("t", "text", catText)}, []*dbselectv1.Row{rowOf("1", "a"), rowOf("2", null)})
	if err != nil {
		t.Fatal(err)
	}
	file := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// remade is good with its footer changed.
	remade := func(change func(m *format.FileMetaData)) []byte {
		start := len(good) - 8 - int(binary.LittleEndian.Uint32(good[len(good)-8:]))
		m := &format.FileMetaData{}
		if err := thrift.Unmarshal(compactProtocol, good[start:len(good)-8], m); err != nil {
			t.Fatal(err)
		}
		change(m)
		footer, err := thrift.Marshal(compactProtocol, m)
		if err != nil {
			t.Fatal(err)
		}
		return withFooter(good[:start], footer)
	}
	group := func(children int32) format.SchemaElement {
		e := format.SchemaElement{Name: "g"}
		e.NumChildren.V, e.NumChildren.Valid = children, true
		return e
	}
	deep := func(times int, open string) []byte {
		return withFooter([]byte(magic), []byte(strings.Repeat(open, times)))
	}
	tests := map[string]struct {
		file []byte
		want error
	}{
		"nothing":                    {nil, ErrNotParquet},
		"a CSV file":                 {[]byte("id,name\r\n1,one\r\n2,two\r\n"), ErrNotParquet},
		"an encrypted footer":        {file("encrypt_columns_and_footer.parquet.encrypted"), ErrEncrypted},
		"encrypted columns":          {file("encrypt_columns_plaintext_footer.parquet.encrypted"), ErrEncrypted},
		"levels cut short":           {file("ARROW-RS-GH-6229-LEVELS.parquet"), &DamagedError{}},
		"a footer past the file":     {append(slices.Clone(good[:len(good)-8]), "\xff\xff\xff\x7fPAR1"...), &DamagedError{}},
		"a footer of nested structs": {deep(5<<20, "\x1c"), &DamagedError{}},
		"a footer of nested lists":   {deep(5<<20, "\x19\x19"), &DamagedError{}},
		"a list of a billion":        {deep(1, "\x29\xfc\x80\x94\xeb\xdc\x03"), &DamagedError{}},
		"a schema a mile deep": {remade(func(m *format.FileMetaData) {
			m.Schema = append(slices.Repeat([]format.SchemaElement{group(1)}, 15_000), m.Schema[1])
		}), &DamagedError{}},
		"a schema of a billion children": {remade(func(m *format.FileMetaData) { m.Schema[0].NumChildren.V = 1 << 30 }), &DamagedError{}},
		"more rows than values":          {remade(func(m *format.FileMetaData) { m.RowGroups[0].NumRows = 1 << 40 }), &DamagedError{}},
		"a negative number of rows":      {remade(func(m *format.FileMetaData) { m.RowGroups[0].NumRows = -1 }), &DamagedError{}},
		"a column past the file":         {remade(func(m *format.FileMetaData) { m.RowGroups[0].Columns[0].MetaData.TotalCompressedSize = 1 << 40 }), &DamagedError{}},
		"a column in another file":       {remade(func(m *format.FileMetaData) { m.RowGroups[0].Columns[0].FilePath = "/etc/hosts" }), &DamagedError{}},
		"a file of petabytes":            {remade(func(m *format.FileMetaData) { m.RowGroups[0].Columns[0].MetaData.TotalUncompressedSize = 1 << 50 }), &TooLargeError{}},
		"a decimal of a billion zeros": {remade(func(m *format.FileMetaData) {
			m.Schema[1].LogicalType = format.LogicalType{Value: &format.DecimalType{Scale: 1 << 30, Precision: 1 << 30}}
		}), &DamagedError{}},
		"a page that says it is gigabytes": {pages(func(h *format.PageHeader) { h.UncompressedPageSize = 1<<31 - 1 }), &TooLargeError{}},
		"a page of a billion values":       {pages(func(h *format.PageHeader) { h.DataPageHeader.V.NumValues = 1 << 30 }), &TooLargeError{}},
		"a page longer than its column":    {pages(func(h *format.PageHeader) { h.CompressedPageSize = 1 << 20 }), &DamagedError{}},
		"texts that share their start":     {shared(20_000, 100_000), &TooLargeError{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			took := allocated(func() { err = readAll(t, tt.file, 0) })
			var broken *DamagedError
			var large *TooLargeError
			switch tt.want.(type) {
			case *DamagedError:
				if !errors.As(err, &broken) {
					t.Errorf("gives %v, want a damaged file", err)
				}
			case *TooLargeError:
				if !errors.As(err, &large) {
					t.Errorf("gives %v, want a file too large", err)
				}
			default:
				if !errors.Is(err, tt.want) {
					t.Errorf("gives %v, want %v", err, tt.want)
				}
			}
			if took > 64<<20 {
				t.Errorf("took %d MB of memory", took>>20)
			}
		})
	}
}

// TestUnpacks reads a small file whose one long text is every row's.
func TestUnpacks(t *testing.T) {
	const rows = 5000
	text := strings.Repeat("0123456789", 10_000)
	file, _, err := Encode(dbselectv1.Engine_ENGINE_POSTGRESQL, []*dbselectv1.ResultColumn{resultColumn("t", "text", catText)}, slices.Repeat([]*dbselectv1.Row{rowOf(text)}, rows))
	if err != nil {
		t.Fatal(err)
	}
	if len(file) > 8<<20 {
		t.Fatalf("the file is %d bytes, and is meant to be a small one", len(file))
	}
	err = readAll(t, file, 20<<20)
	var large *TooLargeError
	if !errors.As(err, &large) || large.Rows < 150 || large.Rows > 250 {
		t.Errorf("gives %v, want a file too large after some 200 rows", err)
	}
}

// TestDamaged cuts files short and changes them a byte at a time: each reads or is refused, and none ends the process.
func TestDamaged(t *testing.T) {
	names, _ := filepath.Glob("testdata/*.parquet")
	for _, name := range names {
		t.Run(filepath.Base(name), func(t *testing.T) {
			whole, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for n := range len(whole) {
				if err := readAll(t, whole[:n], 0); err == nil {
					t.Fatalf("its first %d bytes read as a whole file", n)
				}
			}
			for n := range len(whole) {
				for _, flip := range []byte{0xff, 0x01} {
					changed := slices.Clone(whole)
					changed[n] ^= flip
					if took := allocated(func() { _ = readAll(t, changed, 0) }); took > 512<<20 {
						t.Errorf("byte %d changed by %x takes %d MB", n, flip, took>>20)
					}
				}
			}
		})
	}
}

func FuzzRead(f *testing.F) {
	names, _ := filepath.Glob("testdata/*.parquet")
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) { _ = readAll(t, b, 100<<20) })
}

// readAll reads a file to its end, every column of it, unpacking to limit at most where it is not 0.
func readAll(t *testing.T, file []byte, limit int64) error {
	t.Helper()
	f, err := read(bytes.NewReader(file), int64(len(file)), false)
	if err != nil {
		return err
	}
	if limit > 0 {
		f.limit = limit
	}
	all := make([]int, len(f.Columns))
	for i := range all {
		all[i] = i
	}
	return f.Read(t.Context(), all, 0, nil, func([]*dbselectv1.Row) error { return nil })
}

func allocated(fn func()) uint64 {
	sample := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(sample)
	before := sample[0].Value.Uint64()
	fn()
	metrics.Read(sample)
	return sample[0].Value.Uint64() - before
}

func withFooter(body, footer []byte) []byte {
	out := slices.Concat(body, footer)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(footer)))
	return append(out, magic...)
}

// pages is a file of one column and one page, whose header is changed.
func pages(change func(h *format.PageHeader)) []byte {
	h := &format.PageHeader{Type: format.DataPage, UncompressedPageSize: 8, CompressedPageSize: 8}
	h.DataPageHeader.Valid = true
	h.DataPageHeader.V = format.DataPageHeader{NumValues: 2, Encoding: format.Plain, DefinitionLevelEncoding: format.RLE, RepetitionLevelEncoding: format.RLE}
	change(h)
	return onePage(h, []byte{1, 0, 0, 0, 2, 0, 0, 0}, format.Int32, 2)
}

func onePage(h *format.PageHeader, page []byte, typ format.Type, rows int64) []byte {
	header, err := thrift.Marshal(compactProtocol, h)
	if err != nil {
		panic(err)
	}
	body := slices.Concat([]byte(magic), header, page)
	m := &format.FileMetaData{Version: 1, NumRows: rows, Schema: make([]format.SchemaElement, 2)}
	m.Schema[0].Name = "schema"
	m.Schema[0].NumChildren.V, m.Schema[0].NumChildren.Valid = 1, true
	m.Schema[1].Name = "v"
	m.Schema[1].Type.V, m.Schema[1].Type.Valid = typ, true
	m.Schema[1].RepetitionType.V, m.Schema[1].RepetitionType.Valid = format.Required, true
	size := int64(len(body) - len(magic))
	m.RowGroups = []format.RowGroup{{NumRows: rows, TotalByteSize: size, Columns: []format.ColumnChunk{{MetaData: format.ColumnMetaData{
		Type: typ, Encoding: []format.Encoding{h.DataPageHeader.V.Encoding}, PathInSchema: []string{"v"}, Codec: format.Uncompressed,
		NumValues: rows, TotalUncompressedSize: size, TotalCompressedSize: size, DataPageOffset: int64(len(magic)),
	}}}}}
	footer, err := thrift.Marshal(compactProtocol, m)
	if err != nil {
		panic(err)
	}
	return withFooter(body, footer)
}

// shared is a page of texts alike, each but the first written as sharing all of the one before it.
func shared(count, length int) []byte {
	page := append(deltaLengths(count, length), bytes.Repeat([]byte("x"), length)...)
	h := &format.PageHeader{Type: format.DataPage, UncompressedPageSize: int32(len(page)), CompressedPageSize: int32(len(page))}
	h.DataPageHeader.Valid = true
	h.DataPageHeader.V = format.DataPageHeader{NumValues: int32(count), Encoding: format.DeltaByteArray, DefinitionLevelEncoding: format.RLE, RepetitionLevelEncoding: format.RLE}
	return onePage(h, page, format.ByteArray, int64(count))
}

func deltaLengths(count, length int) []byte {
	prefix, suffix := make([]int32, count), make([]int32, count)
	for i := range prefix {
		prefix[i] = int32(length)
	}
	prefix[0], suffix[0] = 0, int32(length)
	out, err := parquet.DeltaBinaryPacked.EncodeInt32(nil, prefix)
	if err != nil {
		panic(err)
	}
	more, err := parquet.DeltaBinaryPacked.EncodeInt32(nil, suffix)
	if err != nil {
		panic(err)
	}
	return append(out, more...)
}

// A list's last row goes on until the next page begins another, so the page after the last that holds a value would be
// read to see whether it does, and no check has seen it.
func TestPageAfterTheLast(t *testing.T) {
	const count, length = 20_000, 100_000
	levels := func(n int, level byte) []byte {
		run := append(binary.AppendUvarint(nil, uint64(n)<<1), level)
		return append(binary.LittleEndian.AppendUint32(nil, uint32(len(run))), run...)
	}
	page := func(n int, encoding format.Encoding, values []byte) []byte {
		body := slices.Concat(levels(n, 0), levels(n, 1), values)
		h := &format.PageHeader{Type: format.DataPage, UncompressedPageSize: int32(len(body)), CompressedPageSize: int32(len(body))}
		h.DataPageHeader.Valid = true
		h.DataPageHeader.V = format.DataPageHeader{NumValues: int32(n), Encoding: encoding, DefinitionLevelEncoding: format.RLE, RepetitionLevelEncoding: format.RLE}
		header, err := thrift.Marshal(compactProtocol, h)
		if err != nil {
			t.Fatal(err)
		}
		return append(header, body...)
	}
	first := page(1, format.Plain, []byte{1, 0, 0, 0, 'a'})
	second := page(count, format.DeltaByteArray, append(deltaLengths(count, length), bytes.Repeat([]byte("x"), length)...))
	body := slices.Concat([]byte(magic), first, second)
	m := &format.FileMetaData{Version: 1, NumRows: 1, Schema: make([]format.SchemaElement, 2)}
	m.Schema[0].Name = "schema"
	m.Schema[0].NumChildren.V, m.Schema[0].NumChildren.Valid = 1, true
	m.Schema[1].Name = "v"
	m.Schema[1].Type.V, m.Schema[1].Type.Valid = format.ByteArray, true
	m.Schema[1].RepetitionType.V, m.Schema[1].RepetitionType.Valid = format.Repeated, true
	size := int64(len(body) - len(magic))
	m.RowGroups = []format.RowGroup{{NumRows: 1, TotalByteSize: size, Columns: []format.ColumnChunk{{MetaData: format.ColumnMetaData{
		Type: format.ByteArray, Encoding: []format.Encoding{format.Plain, format.DeltaByteArray}, PathInSchema: []string{"v"}, Codec: format.Uncompressed,
		NumValues: 1, TotalUncompressedSize: size, TotalCompressedSize: size, DataPageOffset: int64(len(magic)),
	}}}}}
	footer, err := thrift.Marshal(compactProtocol, m)
	if err != nil {
		t.Fatal(err)
	}
	file := withFooter(body, footer)
	took := allocated(func() { err = readAll(t, file, 0) })
	if err != nil || took > 64<<20 {
		t.Errorf("a file of %d KB took %d MB of memory: %v", len(file)>>10, took>>20, err)
	}
}
