package xlsbfile

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

func init() { bookfile.Block = 64 }

const officeKind = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"

type part = booktest.Part

// rec is a record: its number, its length, and its fields, where an int is four bytes.
func rec(number int, fields ...any) string {
	var body []byte
	for _, v := range fields {
		switch v := v.(type) {
		case int:
			body = binary.LittleEndian.AppendUint32(body, uint32(v))
		case uint16:
			body = binary.LittleEndian.AppendUint16(body, v)
		case byte:
			body = append(body, v)
		case float64:
			body = binary.LittleEndian.AppendUint64(body, math.Float64bits(v))
		case []byte:
			body = append(body, v...)
		case string:
			wide := utf16.Encode([]rune(v))
			body = binary.LittleEndian.AppendUint32(body, uint32(len(wide)))
			for _, c := range wide {
				body = binary.LittleEndian.AppendUint16(body, c)
			}
		}
	}
	var out []byte
	if number < 0x80 {
		out = append(out, byte(number))
	} else {
		out = append(out, byte(number)|0x80, byte(number>>7))
	}
	size := len(body)
	for ; size >= 0x80; size >>= 7 {
		out = append(out, byte(size)|0x80)
	}
	return string(append(append(out, byte(size)), body...))
}

func row(number int, cells ...string) string {
	return rec(rowHeader, number-1, 0, uint16(300), byte(0), byte(0), byte(0), 0) + strings.Join(cells, "")
}

func sheetOf(rows ...string) string {
	return rec(129) + rec(rowsBegin) + strings.Join(rows, "") + rec(rowsEnd)
}

// relations are a part's, each a kind and a target.
func relations(of ...string) string {
	out := "<Relationships>"
	for i := 0; i < len(of); i += 2 {
		out += `<Relationship Id="rId` + string(rune('1'+i/2)) + `" Type="` + officeKind + of[i] + `" Target="` + of[i+1] + `"/>`
	}
	return out + "</Relationships>"
}

func bookParts(sheet string) []part {
	const cells, block = 0x3A, 0x3B
	name := func(flags int, name string, formula ...any) string {
		body := rec(1, formula...)[2:]
		return rec(definedName, flags, byte(0), -1, name, len(body), []byte(body), 0)
	}
	return []part{
		{"_rels/.rels", relations("officeDocument", "xl/workbook.bin")},
		{"xl/workbook.bin", rec(131) + rec(fileVersion, make([]byte, 16), "xl", "7", "7", "1") + rec(bookFacts, 0, 0, "") +
			rec(bookView, 0, 0, 0, 0, 600, 0, 1, byte(0)) +
			rec(listedSheet, 1, 1, "rId1", "Hid & den") + rec(listedSheet, 0, 2, "rId2", "S") +
			rec(353) + rec(thisBook) + rec(outerSheets, 2, 0, 1, 1, 0, 0, 1) + rec(354) +
			name(0, "Cell", byte(cells), uint16(0), 4, uint16(2)) + name(0, "Block", byte(block), uint16(0), 0, 9, uint16(0), uint16(1)) +
			name(0, "Both sheets", byte(cells), uint16(1), 4, uint16(2)) + name(1, "Hidden", byte(cells), uint16(0), 4, uint16(2)) +
			name(0, "Sum", byte(cells), uint16(0), 4, uint16(2), byte(3)) + rec(132)},
		{"xl/_rels/workbook.bin.rels", relations("worksheet", "worksheets/sheet1.bin", "worksheet", "worksheets/sheet2.bin", "sharedStrings", "sharedStrings.bin", "styles", "styles.bin")},
		{"xl/styles.bin", rec(278) + rec(numberFormat, uint16(164), "00000") + rec(626) + rec(cellStyle, uint16(0xFFFF), uint16(14)) + rec(627) +
			rec(stylesBegin) + rec(cellStyle, uint16(0), uint16(0)) + rec(cellStyle, uint16(0), uint16(14)) + rec(cellStyle, uint16(0), uint16(164)) + rec(cellStyle, uint16(0), uint16(46)) + rec(stylesEnd) + rec(279)},
		{"xl/sharedStrings.bin", rec(159, 2, 2) + rec(sharedText, byte(0), "one") + rec(sharedText, byte(1), "rich 東京 😀", 1, uint16(0), uint16(1)) + rec(160)},
		{"xl/worksheets/sheet1.bin", sheetOf()},
		{"xl/worksheets/sheet2.bin", sheet},
		{"xl/worksheets/_rels/sheet2.bin.rels", relations("table", "../tables/table1.bin")},
		{"xl/tables/table1.bin", rec(tableBegin, 1, 3, 0, 2, 0, 1, 1, 0, 0, -1, -1, -1, -1, -1, -1, -1, "Inner", "Shown", "")},
	}
}

func readAll(file []byte) (*bookfile.Book, []string, error) {
	src := bytes.NewReader(file)
	p, err := bookfile.OpenParts(src, src.Size())
	if err != nil {
		return nil, nil, err
	}
	main, err := p.Main()
	if err != nil {
		return nil, nil, err
	}
	b, err := Open(p, main)
	if err != nil {
		return nil, nil, err
	}
	defer b.Close()
	out, err := booktest.Rows(b, len(b.Sheets)-1, src)
	return b, out, err
}

func rk(v int) int { return v<<2 | 2 }

func TestBook(t *testing.T) {
	merges := rec(177, 1) + rec(mergedCells, 0, 1, 2, 3) + rec(mergesEnd)
	file := booktest.Zip(zip.Deflate, bookParts(sheetOf(
		row(1, rec(cellShared, 0, 0, 0), rec(cellShared, 1, 0, 1), rec(cellText, 3, 0, "in place"), rec(cellRich, 4, 0, byte(1), "rich", 1, uint16(0), uint16(1))),
		row(2, rec(cellRK, 0, 1, rk(45352)), rec(cellRK, 1, 2, rk(77)), rec(cellRK, 2, 0, rk(1999)|1), rec(cellReal, 3, 0, 0.1), rec(cellReal, 4, 3, 1.5), rec(1, 5, 0)),
		// The short ones leave out their column, which is the one after the last.
		row(3, rec(shortRK, 1, rk(45352)), rec(shortBlank, 0), rec(shortText, 0, "c"), rec(shortShared, 0, 0), rec(shortReal, 0, 2.5), rec(shortBool, 0, byte(1)), rec(shortError, 0, byte(7))),
		row(7, rec(formulaText, 0, 0, "x", uint16(0), 0, 0), rec(formulaNumber, 1, 0, 0.5, uint16(0), 0, 0), rec(formulaBool, 2, 0, byte(0), uint16(0), 0, 0), rec(formulaError, 3, 0, byte(42), uint16(0), 0, 0), rec(cellBool, 4, 0, byte(1)), rec(cellError, 5, 0, byte(36))),
		row(8), rec(900, make([]byte, 300)), row(1048576, rec(cellText, 16383, 0, "")),
	)+merges+rec(sheetEnd))...)
	b, got, err := readAll(file)
	want := []string{
		"1: At(one) Bt(rich 東京 😀) Dt(in place) Et(rich)",
		"2: Ad(2024-03-01) Bp(00077) Cn(19.99) Dn(0.1) Ec(36:00:00)",
		"3: Ad(2024-03-01) Ct(c) Dt(one) En(2.5) Fb(true) Ge(#DIV/0!)",
		"7: At(x) Bn(0.5) Cb(false) De(#N/A) Eb(true) Fe(#NUM!)",
		"8:", "1048576: XFDt()",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q, %v, want %q", got, err, want)
	}
	if len(b.Sheets) != 2 || !b.Sheets[0].Hidden || b.Sheets[0].Name != "Hid & den" || b.Sheets[1].Hidden || b.Active != 1 {
		t.Errorf("the sheets are %+v, and %d is shown", b.Sheets, b.Active)
	}
	names := []bookfile.Named{{Name: "Block", Range: bookfile.Range{Left: 1, Top: 1, Right: 2, Bottom: 10}}, {Name: "Cell", Range: bookfile.Range{Left: 3, Top: 5, Right: 3, Bottom: 5}}, {Name: "Shown", Range: bookfile.Range{Left: 1, Top: 2, Right: 3, Bottom: 4}}}
	if !slices.Equal(b.Sheets[1].Names, names) {
		t.Errorf("the names are %+v", b.Sheets[1].Names)
	}
	rows, err := b.Rows(1, bytes.NewReader(file))
	if err == nil {
		err = rows.Prepare(t.Context(), func(int64) {})
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := rows.Merges(); err != nil || !slices.Equal(got, []bookfile.Range{{Left: 3, Top: 1, Right: 4, Bottom: 2}}) {
		t.Errorf("merged: %v, %v", got, err)
	}
}

// TestAhead has records that are not known ahead of the first row, which is in a later block than they are.
func TestAhead(t *testing.T) {
	_, got, err := readAll(booktest.Zip(zip.Deflate, bookParts(sheetOf(rec(900, make([]byte, 200)), row(1, rec(cellRK, 0, 0, rk(1))), row(2, rec(cellRK, 0, 0, rk(2)))))...))
	if want := []string{"1: An(1)", "2: An(2)"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

func TestHostile(t *testing.T) {
	good := row(1, rec(cellRK, 0, 0, rk(1)))
	for name, c := range map[string]struct{ sheet, want string }{
		"no rows":                    {rec(129) + rec(sheetEnd), "no rows"},
		"a length past the end":      {rec(rowsBegin) + good + "\x02\xFF\xFF\xFF\x7F", "inside a row"},
		"cut in a header":            {rec(rowsBegin) + good + "\x91", "inside a row"},
		"rows that begin past it":    {rec(129) + "\x91\x01\x7F", "inside a row"},
		"no row and no end":          {rec(rowsBegin), "inside a row"},
		"no end":                     {rec(rowsBegin) + good, "inside a row"},
		"a row past the last":        {sheetOf(row(bookfile.MostRows + 1)), "a row has the number"},
		"a cell past the last":       {sheetOf(row(1, rec(cellRK, 16384, 0, 0))), "more than 16384 cells"},
		"short cells past the last":  {sheetOf(row(1, rec(cellRK, 16383, 0, 0), rec(shortRK, 0, 0))), "more than 16384 cells"},
		"a cell ahead of the rows":   {sheetOf(rec(cellRK, 0, 0, 0), good), "damaged"},
		"a cell cut short":           {sheetOf(row(1, rec(cellReal, 0, 0, 7))), "the cell A1 is cut short"},
		"a text longer than it is":   {sheetOf(row(1, rec(cellText, 0, 0, 1<<30))), "the cell A1 is cut short"},
		"a text that is not there":   {sheetOf(row(1, rec(cellShared, 0, 0, 2))), "text"},
		"a text of a negative place": {sheetOf(row(1, rec(cellShared, 0, 0, -1))), "text"},
	} {
		t.Run(name, func(t *testing.T) {
			_, got, err := readAll(booktest.Zip(zip.Deflate, bookParts(c.sheet)...))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
	for name, c := range map[string]struct {
		part       int
		text, want string
	}{
		"texts that stop":      {4, rec(159, 2, 2) + rec(sharedText, byte(0), 1<<30), "its texts can't be read"},
		"a sheet without name": {1, rec(listedSheet, 0, 1, "rId1"), "damaged"},
		"no sheets":            {1, rec(131), "no sheet of cells"},
		"too many sheets":      {1, strings.Repeat(rec(listedSheet, 0, 1, "rId2", "S"), bookfile.MostSheets+1), "sheets"},
	} {
		t.Run(name, func(t *testing.T) {
			parts := bookParts(sheetOf(row(1, rec(cellShared, 0, 0, 0))))
			parts[c.part][1] = c.text
			_, got, err := readAll(booktest.Zip(zip.Deflate, parts...))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
}
