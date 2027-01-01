package editbook

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/openbook"
)

func number(v float64, text string) *bookfile.Cell {
	return &bookfile.Cell{Kind: bookfile.Number, Value: v, Text: []byte(text)}
}

func text(v string) *bookfile.Cell { return &bookfile.Cell{Kind: bookfile.Text, Text: []byte(v)} }

func dated(kind bookfile.Kind, v float64, text string) *bookfile.Cell {
	return &bookfile.Cell{Kind: kind, Value: v, Text: []byte(text)}
}

// TestJudge tells what Excel makes of a value by itself from an edit, and an edit from what cannot be told.
func TestJudge(t *testing.T) {
	value := func(v string) *Value { return &Value{Text: []byte(v)} }
	null := &Value{}
	long := strings.Repeat("x", 40_000)
	recorded := func(v string) *Value {
		t.Helper()
		out, err := decode([]byte(encode(engine.KindText, []byte(v))))
		if err != nil || out.Long == nil {
			t.Fatalf("%.20q is kept whole: %v", v, err)
		}
		return &out
	}
	kept, controlled := recorded(long), recorded("a\x01b"+long)
	// A cell has all of this one, and the record its digests alone.
	most := strings.Repeat("x", mostText-4)
	letters := strings.Repeat("é", 6000)
	hashed, broken := recorded("a\x01b\x1f"+most), recorded("a\x01\r\nb"+letters)
	for name, test := range map[string]struct {
		kind  engine.DataKind
		old   *Value
		cell  *bookfile.Cell
		zeros bool
		want  string
	}{
		"a number as it was":                  {kind: engine.KindNumber, old: value("12.50"), cell: number(12.5, "12.5"), want: "kept 12.50"},
		"a number shown as a date":            {kind: engine.KindNumber, old: value("46053"), cell: dated(bookfile.Date, 46053, "2026-01-31"), want: "kept 46053"},
		"a number edited":                     {kind: engine.KindNumber, old: value("12.50"), cell: number(12.75, "12.75"), want: "12.75"},
		"a long number cut":                   {kind: engine.KindNumber, old: value("12345678901234567890"), cell: number(12345678901234567000, "12345678901234567000"), want: "excel 12345678901234567890"},
		"a long number cut to 15 digits":      {kind: engine.KindNumber, old: value("9007199254740993"), cell: number(9007199254740990, "9007199254740990"), want: "excel 9007199254740993"},
		"a long number as text":               {kind: engine.KindNumber, old: value("9007199254740993"), cell: text("9007199254740993"), want: "kept 9007199254740993"},
		"another long number as text":         {kind: engine.KindNumber, old: value("9007199254740993"), cell: text("9007199254740994"), want: "9007199254740994"},
		"another long number as a number":     {kind: engine.KindNumber, old: value("9007199254740993"), cell: number(9107199254740990, "9107199254740990"), want: "why 15 digits"},
		"a long decimal cut":                  {kind: engine.KindNumber, old: value("0.12345678901234567890"), cell: number(0.123456789012345678, "0.123456789012346"), want: "excel 0.12345678901234567890"},
		"a float rounded by its decimals":     {kind: engine.KindFloat, old: value("518.8880615630965"), cell: number(518.888061563097, "518.888061563097"), want: "kept 518.8880615630965"},
		"one below zero":                      {kind: engine.KindFloat, old: value("-1.754470301404175e+144"), cell: number(-1.75447030140418e+144, "-1.75447030140418E+144"), want: "kept -1.754470301404175e+144"},
		"a float edited in its 15th digit":    {kind: engine.KindFloat, old: value("518.8880615630965"), cell: number(518.888061563098, "518.888061563098"), want: "518.888061563098"},
		"a long decimal rounded so":           {kind: engine.KindNumber, old: value("518.8880615630965"), cell: number(518.888061563097, "518.888061563097"), want: "excel 518.8880615630965"},
		"a date without an end":               {kind: engine.KindDate, old: value("9999-12-31"), cell: dated(bookfile.Date, 2958465, "9999-12-31"), want: "kept 9999-12-31"},
		"a date edited to one without an end": {kind: engine.KindDate, old: value("2500-01-01"), cell: dated(bookfile.Date, 2958465, "9999-12-31"), want: "9999-12-31"},
		"a control character gone":            {kind: engine.KindText, old: value("a\x01b\x1f"), cell: text("ab"), want: "excel a\x01b\x1f"},
		"a control character and an edit":     {kind: engine.KindText, old: value("a\x01b"), cell: text("abc"), want: "abc"},
		"a code that lost its zeros":          {kind: engine.KindText, old: value("00123"), cell: number(123, "123"), zeros: true, want: "excel 00123"},
		"a code entered as a number":          {kind: engine.KindText, old: value("00123"), cell: number(124, "124"), zeros: true, want: "why begin with 0"},
		"a number in a column of texts":       {kind: engine.KindText, old: value("abc"), cell: number(124, "124"), want: "124"},
		"a code read as scientific":           {kind: engine.KindText, old: value("1E5"), cell: number(100000, "100000"), want: "excel 1E5"},
		"a text read as a date":               {kind: engine.KindText, old: value("1-2"), cell: dated(bookfile.Date, 46024, "2026-01-02"), want: "why as a date"},
		"a date as text":                      {kind: engine.KindText, old: value("2026-01-02"), cell: dated(bookfile.Date, 46024, "2026-01-02"), want: "excel 2026-01-02"},
		"a text read as a boolean":            {kind: engine.KindText, old: value("true"), cell: &bookfile.Cell{Kind: bookfile.Bool, Text: []byte("TRUE")}, want: "excel true"},
		"a boolean":                           {kind: engine.KindBool, old: value("t"), cell: &bookfile.Cell{Kind: bookfile.Bool, Text: []byte("true")}, want: "kept t"},
		"a boolean edited":                    {kind: engine.KindBool, old: value("t"), cell: &bookfile.Cell{Kind: bookfile.Bool, Text: []byte("false")}, want: "false"},
		"a date":                              {kind: engine.KindDate, old: value("2026-01-31"), cell: dated(bookfile.Date, 46053, "2026-01-31"), want: "kept 2026-01-31"},
		"a date shown as its number":          {kind: engine.KindDate, old: value("2026-01-31"), cell: number(46053, "46053"), want: "kept 2026-01-31"},
		"a time to the microsecond":           {kind: engine.KindTimestamp, old: value("2026-01-31 10:00:00.123456"), cell: text("2026-01-31 10:00:00.123456"), want: "kept 2026-01-31 10:00:00.123456"},
		"a time to the microsecond as a date": {kind: engine.KindTimestamp, old: value("2026-01-31 10:00:00.123456"), cell: dated(bookfile.Moment, 46053+36000.123/86400, "2026-01-31 10:00:00.123"), want: "kept 2026-01-31 10:00:00.123456"},
		"a moment without its zone":           {kind: engine.KindInstant, old: value("2026-01-31 10:00:00+00:00"), cell: dated(bookfile.Moment, 46054.5, "2026-02-01 12:00:00"), want: "why time zone"},
		"a moment with its zone":              {kind: engine.KindInstant, old: value("2026-01-31 10:00:00+00:00"), cell: text("2026-02-01 12:00:00+02:00"), want: "2026-02-01 12:00:00+02:00"},
		"NULL":                                {kind: engine.KindText, old: null, want: "kept NULL"},
		"NULL as empty text":                  {kind: engine.KindText, old: null, cell: text(""), want: "kept NULL"},
		"NULL given a value":                  {kind: engine.KindText, old: null, cell: text("a"), want: "a"},
		"empty text":                          {kind: engine.KindText, old: value(""), want: "kept "},
		"a value emptied":                     {kind: engine.KindText, old: value("a"), want: "NULL"},
		"a space":                             {kind: engine.KindText, old: value("a"), cell: text("a "), want: "a "},
		"line breaks":                         {kind: engine.KindText, old: value("a\r\nb"), cell: text("a\nb"), want: "kept a\r\nb"},
		"line breaks of an edit":              {kind: engine.KindText, old: value("a\r\nb"), cell: text("a\nb\nc"), want: "a\r\nb\r\nc"},
		"an error":                            {kind: engine.KindText, old: value("a"), cell: &bookfile.Cell{Kind: bookfile.Error, Text: []byte("#N/A")}, want: "why #N/A"},
		"a formula without a result":          {kind: engine.KindNumber, old: value("1"), cell: &bookfile.Cell{Kind: bookfile.Uncalculated, Formula: true}, want: "why no stored result"},
		"a long text as it was":               {kind: engine.KindText, old: hashed, cell: text("a\x01b\x1f" + most), want: "kept NULL"},
		"its control characters gone":         {kind: engine.KindText, old: hashed, cell: text("ab" + most), want: "kept NULL"},
		"they gone, and a line's break":       {kind: engine.KindText, old: broken, cell: text("a\nb" + letters), want: "kept NULL"},
		"they gone, and an edit":              {kind: engine.KindText, old: hashed, cell: text("ab" + most[1:]), want: "ab" + most[1:]},
		"a key without its control character": {kind: engine.KindText, old: value("7\x01"), cell: text("7"), want: "excel 7\x01"},
		"a beginning without them":            {kind: engine.KindText, old: controlled, cell: text(strings.ReplaceAll(controlled.Long.stands, "\x01", "")), want: "kept NULL"},
		"a value too long as it was":          {kind: engine.KindText, old: kept, cell: text(kept.Long.stands), want: "kept NULL"},
		"a value too long, edited":            {kind: engine.KindText, old: kept, cell: text("short"), want: "why too long"},
		"a value too long, emptied":           {kind: engine.KindText, old: kept, want: "why too long"},
		"a new code entered as a number":      {kind: engine.KindText, cell: number(12, "12"), zeros: true, want: "why begin with 0"},
		"a new long number":                   {kind: engine.KindNumber, cell: number(1234567890123450, "1234567890123450"), want: "why 15 digits"},
	} {
		t.Run(name, func(t *testing.T) {
			j := Judge(&bookfile.Book{}, Holds{Kind: test.kind, Zeros: test.zeros}, test.old, test.cell)
			if j.Kept && Loose(test.kind, test.old) != LooseCell(test.kind, test.cell) {
				t.Errorf("a cell that is kept is not found by its key: %.40q, %.40q", Loose(test.kind, test.old), LooseCell(test.kind, test.cell))
			}
			got := "NULL"
			if j.Text != nil {
				got = string(j.Text)
			}
			switch {
			case j.ByExcel:
				got = "excel " + got
			case j.Kept:
				got = "kept " + got
			case j.Why != "":
				got = "why " + j.Why
			}
			if why, ok := strings.CutPrefix(test.want, "why "); ok && !strings.Contains(got, why) || !ok && got != test.want || ok && !strings.HasPrefix(got, "why ") {
				t.Errorf("got %.80q, want %.80q", got, test.want)
			}
		})
	}
}

// exportOf writes rows of text as a workbook, a NULL as nil.
func exportOf(t *testing.T, rows ...[]string) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := NewWriter(&out, Table{Engine: "x", Name: "t", At: time.Unix(0, 0).UTC(), Columns: []Column{{Name: "id", Kind: engine.KindText, Key: true}, {Name: `a<&"_x0041_`, Kind: engine.KindText}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		values := make([][]byte, len(row))
		for i, v := range row {
			if v != "NULL" {
				values[i] = []byte(v)
			}
		}
		if err := w.Row(values); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.End(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// altered rewrites one part of a workbook.
func altered(t *testing.T, file []byte, part string, change func(string) string) []byte {
	t.Helper()
	from, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	to := zip.NewWriter(&out)
	for _, f := range from.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == part {
			was := string(text)
			if text = []byte(change(was)); string(text) == was {
				t.Fatalf("nothing in %s was changed", part)
			}
		}
		w, err := to.Create(f.Name)
		if err == nil {
			_, err = w.Write(text)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func loaded(t *testing.T, file []byte) (*Record, *Rows, error) {
	t.Helper()
	at := bytes.NewReader(file)
	book, err := openbook.Open(at, at.Size(), "")
	if err != nil {
		t.Fatal(err)
	}
	_, record, err := Find(book, at)
	if err != nil {
		return nil, nil, err
	}
	rows, err := record.Load(t.Context(), at)
	return record, rows, err
}

// TestRecord reads back the values a workbook was exported with, whatever they hold, and none from a record that was
// changed since.
func TestRecord(t *testing.T) {
	odd := []string{"NULL", "", " a ", "a\r\nb\tc", "\x00\x1f\uFFFE", "_x0041_", `<&">`, "\xff\xfe", "t", "日本😀", strings.Repeat("é", 32_766), strings.Repeat("é", 32_767), strings.Repeat("a", 32_768)}
	var rows [][]string
	for i, v := range odd {
		rows = append(rows, []string{string(rune('a' + i)), v})
	}
	file := exportOf(t, rows...)
	record, read, err := loaded(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if record.Columns[1].Name != `a<&"_x0041_` || record.Name != "t" || read.Len() != len(rows) {
		t.Fatalf("read %+v, %d rows", record.Table, read.Len())
	}
	for i, want := range odd {
		got := read.Row(i + 1)[1]
		switch {
		case want == "NULL":
			if !got.null() {
				t.Errorf("%q is not NULL", got.Text)
			}
		case got.Long != nil:
			if !bytes.Equal(got.Long.Sum, SumOf([]byte(want))) {
				t.Errorf("the digest of %.20q is of another value", want)
			}
		case string(got.Text) != want || got.Text == nil:
			t.Errorf("%.40q was read as %.40q", want, got.Text)
		}
	}

	const sheet = "xl/worksheets/sheet2.xml"
	short := exportOf(t, []string{"1", "one"}, []string{"2", "two"})
	for name, change := range map[string]func(string) string{
		"a value":   func(s string) string { return strings.Replace(s, "tone", "tten", 1) },
		"a row":     func(s string) string { return s[:strings.Index(s, `<row r="4"`)] + s[strings.Index(s, `<row r="5"`):] },
		"the end":   func(s string) string { return s[:strings.Index(s, `<row r="5"`)] + "</sheetData></worksheet>" },
		"the head":  func(s string) string { return strings.Replace(s, "kind", "kin", 1) },
		"the table": func(s string) string { return strings.Replace(s, "&quot;t&quot;", "&quot;u&quot;", 1) },
	} {
		if _, _, err := loaded(t, altered(t, short, sheet, change)); !errors.Is(err, errRecord) {
			t.Errorf("%s changed: %v", name, err)
		}
	}
	later := altered(t, short, sheet, func(s string) string { return strings.Replace(s, `<c r="A2"><v>1<`, `<c r="A2"><v>2<`, 1) })
	if _, _, err := loaded(t, later); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("a later record: %v", err)
	}
}

func TestSheetName(t *testing.T) {
	for name, want := range map[string]string{
		"orders": "orders", "a/b:c": "a-b-c", "": "Sheet1", "History": "Sheet1", RecordSheet: "Sheet1", "'quoted'": "quoted",
		strings.Repeat("é", 40): strings.Repeat("é", 31),
	} {
		if got := SheetName(name); got != want {
			t.Errorf("%q is named %q, want %q", name, got, want)
		}
	}
}

// A value with a carriage return is kept with each letter past ASCII written out, so the record may outgrow the values,
// and what is written has to be read again.
func TestRecordTooLong(t *testing.T) {
	w, err := NewWriter(io.Discard, Table{Columns: []Column{{Name: "id", Kind: engine.KindNumber, Key: true}}})
	if err != nil {
		t.Fatal(err)
	}
	w.kept = mostKept - 2*keptSize("t1")
	for range 3 {
		if err := w.Row([][]byte{[]byte("1")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.End(); !errors.Is(err, ErrBytes) {
		t.Errorf("written: %v", err)
	}
}
