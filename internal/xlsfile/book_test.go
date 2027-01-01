package xlsfile

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
	"github.com/MicahParks/dbselect/internal/compoundfile"
)

func init() { bookfile.Block = 64 }

// rec is a record: its kind, its length, and its fields, where an int is two bytes.
func rec(kind int, fields ...any) string {
	var body []byte
	for _, v := range fields {
		switch v := v.(type) {
		case int:
			body = binary.LittleEndian.AppendUint16(body, uint16(v))
		case uint32:
			body = binary.LittleEndian.AppendUint32(body, v)
		case byte:
			body = append(body, v)
		case float64:
			body = binary.LittleEndian.AppendUint64(body, math.Float64bits(v))
		case string:
			body = append(body, v...)
		}
	}
	out := binary.LittleEndian.AppendUint16(nil, uint16(kind))
	return string(append(binary.LittleEndian.AppendUint16(out, uint16(len(body))), body...))
}

// wide is a text in UTF-16, without its flags.
func wide(text string) string {
	var out []byte
	for _, c := range utf16.Encode([]rune(text)) {
		out = binary.LittleEndian.AppendUint16(out, c)
	}
	return string(out)
}

func rk(v int) uint32 { return uint32(v<<2 | 2) }

const end = "\x0A\x00\x00\x00"

// bookOf is a workbook of these sheets, whose globals also have these records.
func bookOf(version int, more string, sheets ...string) string {
	begin := rec(beginning, version, globals, 0, 1997, uint32(0), uint32(0))
	list := func(at int) (out string) {
		for i, s := range sheets {
			flags := ""
			if version == version8 {
				flags = "\x00"
			}
			out += rec(listedSheet, uint32(at), byte(i%2), byte(0), byte(2), flags, "S"+string(rune('1'+i)))
			at += len(s)
		}
		return out
	}
	at := len(begin) + len(more) + len(list(0)) + len(end)
	return begin + more + list(at) + end + strings.Join(sheets, "")
}

func sheetOf(version int, records ...string) string {
	return rec(beginning, version, worksheet, 0, 1997, uint32(0), uint32(0)) + strings.Join(records, "") + end
}

func readAll(stream, password string) (*bookfile.Book, []string, error) {
	src := strings.NewReader(stream)
	b, err := Open(src, func(file io.ReaderAt) io.ReaderAt { return file }, src.Size(), password)
	if err != nil {
		return nil, nil, err
	}
	defer b.Close()
	out, err := booktest.Rows(b, 0, src)
	return b, out, err
}

// formats are styles of a day, of leading zeros, and of a length of time, after one of no format.
var formats = rec(numberFormat, 164, 5, "\x0000000") + rec(cellStyle, 0, 0) + rec(cellStyle, 0, 14) + rec(cellStyle, 0, 164) + rec(cellStyle, 0, 46)

func TestBook(t *testing.T) {
	texts := rec(sharedTexts, uint32(4), uint32(4), 3, "\x00one",
		// Its letters are in three records, each of a width of its own, and its formatting goes on past the last.
		10, "\x09", 2, wide("東")) + rec(continued, "\x00abc") + rec(continued, "\x01", wide("京é"), wide("xyzw"), "\x01\x00\x01\x00") + rec(continued, "\x02\x00\x02\x00",
		// This one has its length cut from its letters.
		2, "\x04", uint32(6), "hi", "123") + rec(continued, "456", 0, "\x00")
	result := func(kind, value byte) string { return string([]byte{kind, 0, value, 0, 0, 0, 0xFF, 0xFF}) }
	for name, c := range map[string]struct {
		version       int
		more          string
		sheet         []string
		want          []string
		merged, names string
	}{
		"cells": {version8, formats + texts, []string{
			rec(rowFacts, 0, 0, 5, 300, 0, 0, 0x20, 0),
			rec(sharedCell, 0, 0, 0, uint32(0)), rec(sharedCell, 0, 1, 0, uint32(1)), rec(sharedCell, 0, 2, 0, uint32(2)), rec(sharedCell, 0, 3, 0, uint32(3)),
			rec(rkCell, 1, 0, 1, rk(45352)), rec(multipleRK, 1, 1, 2, rk(77), 0, rk(1999)|1, 3, rk(6)|1, 3), rec(numberCell, 1, 4, 0, 0.1), rec(voidCell, 1, 5, 0), rec(multipleVoid, 1, 6, 0, 0, 7),
			rec(boolCell, 3, 0, 0, byte(1), byte(0)), rec(boolCell, 3, 1, 0, byte(42), byte(1)), rec(textCell, 3, 2, 0, 2, "\x00in"),
			rec(mergedCells, 2, 0, 1, 2, 3, 65535, 65535, 0, 1),
		}, []string{"1: At(one) Bt(東abc京éxyzw) Ct(hi) Dt()", "2: Ad(2024-03-01) Bp(00077) Cn(19.99) Dc(1:26:24) En(0.1)", "4: Ab(true) Be(#N/A) Ct(in)"}, "[C1:D2 A65536:B65536]", ""},
		"formulas": {version8, "", []string{
			rec(formulaCell, 0, 0, 0, 1.5, 0, uint32(0), 0),
			rec(formulaCell, 0, 1, 0, result(0, 0), 0, uint32(0), 0), rec(sameFormula, 0, 0), rec(formulaText, 3, "\x00a") + rec(continued, "\x00bc"),
			rec(formulaCell, 0, 2, 0, result(1, 1), 0, uint32(0), 0), rec(formulaCell, 0, 3, 0, result(2, 7), 0, uint32(0), 0), rec(formulaCell, 0, 4, 0, result(3, 0), 0, uint32(0), 0),
			// Its program left the one it says is to be calculated, and not the next, whose result is zero.
			rec(formulaCell, 0, 5, 0, 0.0, 3, uint32(0), 0), rec(formulaCell, 0, 6, 0, 0.0, 2, uint32(0), 0), rec(formulaCell, 0, 7, 0, result(0, 0), 0, uint32(0), 0),
		}, []string{"1: An(1.5) Bt(abc) Cb(true) De(#DIV/0!) Et() F?() Gn(0) H?()"}, "[]", ""},
		"a chart inside": {version8, "", []string{rec(rkCell, 0, 0, 0, rk(1)), rec(beginning, version8, 0x20, 0, 0) + rec(numberCell, 0, 0, 0, 9.0) + end, rec(rkCell, 1, 0, 0, rk(2))}, []string{"1: An(1)", "2: An(2)"}, "[]", ""},
		"by column": {version8, "", []string{
			rec(rkCell, 0, 0, 0, rk(1)), rec(rkCell, 1, 0, 0, rk(2)), rec(rkCell, 9, 0, 0, rk(3)), rec(rkCell, 0, 1, 0, rk(4)), rec(textCell, 1, 1, 0, 3, "\x00a") + rec(continued, "\x00bc"), rec(rkCell, 9, 1, 0, rk(6)),
		}, []string{"1: An(1) Bn(4)", "2: An(2) Bt(abc)", "10: An(3) Bn(6)"}, "[]", ""},
		"1904":  {version8, formats + rec(dates1904, 1), []string{rec(rkCell, 0, 0, 1, rk(0))}, []string{"1: Ad(1904-01-01)"}, "[]", ""},
		"empty": {version8, "", nil, nil, "[]", ""},
		"Excel 95": {version5, rec(codePage, 1251) + rec(numberFormat, 164, byte(5), "00000") + rec(cellStyle, 0, 164) + rec(definedName, 0, byte(0), byte(1), 21, 0, 0, uint32(0), "N", "\x3B", 0xFFFF, uint32(0), uint32(0), 0, 0, 0x4001, 0xC004, byte(1), byte(2)), []string{
			rec(textCell, 0, 0, 0, 3, "\xC0\xC1") + rec(continued, "\xC2"), rec(richCell, 0, 1, 0, 1, "x", byte(0)), rec(rkCell, 0, 2, 0, rk(12)), rec(formulaCell4, 0, 3, 0, result(0, 0), 0) + rec(formulaText, 1, "y"),
		}, []string{"1: At(АБВ) Bt(x) Cp(00012) Dt(y)"}, "[]", "N B2:C5"},
		"a name": {version8, rec(outerBook, 1, 0x401) + rec(outerSheets, 1, 0, 0, 0) +
			rec(definedName, 0, byte(0), byte(4), 7, 0, 0, uint32(0), "\x00Cell", "\x3A", 0, 4, 0xC002) +
			rec(definedName, 0, byte(0), byte(3), 8, 0, 0, uint32(0), "\x00Sum", "\x3A", 0, 4, 0xC002, "\x03") +
			rec(definedName, 1, byte(0), byte(3), 7, 0, 0, uint32(0), "\x00Hid", "\x3A", 0, 4, 0xC002), nil, nil, "[]", "Cell C5:C5"},
	} {
		t.Run(name, func(t *testing.T) {
			stream := bookOf(c.version, c.more, sheetOf(c.version, c.sheet...), sheetOf(c.version))
			b, got, err := readAll(stream, "")
			if err != nil || !slices.Equal(got, c.want) {
				t.Fatalf("%q, %v, want %q", got, err, c.want)
			}
			if len(b.Sheets) != 2 || b.Sheets[0].Name != "S1" || b.Sheets[0].Hidden || !b.Sheets[1].Hidden {
				t.Errorf("the sheets are %+v", b.Sheets)
			}
			names := ""
			for _, n := range b.Sheets[0].Names {
				names += n.Name + " " + n.Range.String()
			}
			if names != c.names {
				t.Errorf("the names are %q, want %q", names, c.names)
			}
			rows, err := b.Rows(0, strings.NewReader(stream))
			if err != nil {
				t.Fatal(err)
			}
			merges, err := rows.Merges()
			text := "["
			for i, m := range merges {
				text += strings.Repeat(" ", min(i, 1)) + m.String()
			}
			if err != nil || text+"]" != c.merged {
				t.Errorf("merged %s], %v, want %s", text, err, c.merged)
			}
		})
	}
}

// TestAlone reads a sheet that no workbook is around, as scripts write one.
func TestAlone(t *testing.T) {
	word := rec(textCell, 0, 0, 0, 4, "\xC4\xE0\xF2\xE0")
	for name, c := range map[string]struct {
		stream string
		want   []string
	}{
		"its own facts": {
			rec(beginning, version5, worksheet, 0, 0) + rec(codePage, 1251) + rec(dates1904, 1) + rec(numberFormat, 164, byte(10), "yyyy-mm-dd") + rec(cellStyle, 0, 0) + rec(cellStyle, 0, 164) + word + rec(rkCell, 1, 0, 1, rk(1)) + end,
			[]string{"1: At(Дата)", "2: Ad(1904-01-02)"},
		},
		"no code page":               {rec(beginning, version5, worksheet, 0, 0) + word + end, []string{"1: At(Äàòà)"}},
		"a version of zero":          {rec(beginning, 0, worksheet, 0, 0) + rec(numberCell, 0, 0, 0, 1.5) + end, []string{"1: An(1.5)"}},
		"its kind's bytes turned":    {rec(beginning, 0, worksheet<<8, 0, 0) + rec(numberCell, 0, 0, 0, 1.5) + end, []string{"1: An(1.5)"}},
		"a later version of Excel 5": {rec(beginning, 0x580, worksheet, 0, 0) + rec(numberCell, 0, 0, 0, 1.5) + end, []string{"1: An(1.5)"}},
	} {
		if _, got, err := readAll(c.stream, ""); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v, want %q", name, got, err, c.want)
		}
	}
	for name, c := range map[string]struct{ stream, want string }{
		"locked":      {rec(beginning, version5, worksheet, 0, 0) + rec(filePass, 0x1234, 0x5678) + word + end, bookfile.ErrLocked.Error()},
		"a later one": {rec(beginning, 0x400, worksheet, 0, 0) + word + end, "Excel 4 or older"},
		"no end":      {rec(beginning, version5, worksheet, 0, 0), "the end of its rows is missing"},
	} {
		if _, got, err := readAll(c.stream, ""); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %q, %v, want %q", name, got, err, c.want)
		}
	}
}

func TestRefused(t *testing.T) {
	one := rec(rkCell, 0, 0, 0, rk(1))
	book := func(more string, records ...string) string {
		return bookOf(version8, more, sheetOf(version8, records...))
	}
	whole := book("", one)
	at := func(stream string, old, new string) string {
		if strings.Count(stream, old) != 1 {
			t.Fatalf("%d of %q", strings.Count(stream, old), old)
		}
		return strings.Replace(stream, old, new, 1)
	}
	for name, c := range map[string]struct{ stream, want string }{
		"Excel 4":                  {rec(0x409, 0, worksheet, 0) + one + end, "Excel 4 or older"},
		"Excel 2":                  {rec(0x09, 2, worksheet) + one + end, "Excel 4 or older"},
		"nothing":                  {"", "damaged"},
		"another version":          {at(whole, "\x09\x08\x10\x00\x00\x06\x05\x00", "\x09\x08\x10\x00\x00\x07\x05\x00"), "version of Excel's format that is not read"},
		"no end of the globals":    {whole[:40], "inside a row"},
		"no sheets":                {rec(beginning, version8, globals, 0, 0) + end, "no sheet of cells"},
		"a sheet past the end":     {at(whole, rec(listedSheet, uint32(0x26), byte(0), byte(0), byte(2), "\x00S1"), rec(listedSheet, uint32(1<<31), byte(0), byte(0), byte(2), "\x00S1")), "damaged"},
		"a sheet that is no sheet": {at(whole, rec(listedSheet, uint32(0x26), byte(0), byte(0), byte(2), "\x00S1"), rec(listedSheet, uint32(4), byte(0), byte(0), byte(2), "\x00S1")), "damaged"},
		"a length past the end":    {whole[:len(whole)-4] + "\x7E\x02\xFF\xFF", "inside a row"},
		"no end of the sheet":      {whole[:len(whole)-4], "the end of its rows is missing"},
		"a cell cut short":         {book("", rec(numberCell, 0, 0, 0, 7)), "the cell A1 is cut short"},
		"a cell of three bytes":    {book("", rec(numberCell, 0, byte(1))), "damaged"},
		"a text that is not there": {book(rec(sharedTexts, uint32(1), uint32(1), 1, "\x00x"), rec(sharedCell, 0, 0, 0, uint32(1))), "text"},
		"texts that stop":          {book(rec(sharedTexts, uint32(9), uint32(1<<31), 1, "\x00x"), rec(sharedCell, 0, 0, 0, uint32(0))), "its texts can't be read"},
		"a text longer than all":   {book("", rec(textCell, 0, 0, 0, 0x7FFF, "\x00x")), "the cell A1 is cut short"},
		"an unknown lock":          {book(rec(filePass, 1, 9, 9), one), "encrypted in a way that is not read"},
		"a lock cut short":         {book(rec(filePass, 1, 1, 1, "abc"), one), "damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			_, got, err := readAll(c.stream, "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
}

// TestSheetsOverOneAnother has many sheets of one place, each of which would be read through.
func TestSheetsOverOneAnother(t *testing.T) {
	cells := strings.Repeat(rec(rkCell, 0, 0, 0, rk(1)), 300_000)
	begin, sheet := rec(beginning, version8, globals, 0, 0), sheetOf(version8, cells)
	one := len(rec(listedSheet, uint32(0), byte(0), byte(0), byte(1), "\x00S"))
	stream := begin + strings.Repeat(rec(listedSheet, uint32(len(begin)+64*one+len(end)), byte(0), byte(0), byte(1), "\x00S"), 64) + end + sheet
	src := strings.NewReader(stream)
	b, err := Open(src, func(file io.ReaderAt) io.ReaderAt { return file }, src.Size(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	refused := 0
	for i := range b.Sheets {
		rows, err := b.Rows(i, src)
		if err == nil {
			err = rows.Prepare(t.Context(), func(int64) {})
		}
		if errors.Is(err, errTwice) {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if refused < 50 {
		t.Errorf("%d of 64 sheets over one another were refused", refused)
	}
}

// The files of testdata are one workbook that LibreOffice wrote, and it locked by RC4.
func TestUnlock(t *testing.T) {
	read := func(name, password string) ([]string, error) {
		raw, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		file := bytes.NewReader(raw)
		box, err := compoundfile.Open(file, file.Size())
		if err != nil {
			t.Fatal(err)
		}
		stream, err := box.Stream(Streams[0])
		if err != nil {
			t.Fatal(err)
		}
		b, err := Open(file, stream.Over, stream.Size, password)
		if err != nil {
			return nil, err
		}
		defer b.Close()
		return booktest.Rows(b, 0, file)
	}
	want, err := read("sample.xls", "")
	if err != nil || len(want) != 7 || !strings.Contains(want[1], "Bt(Zoë & Ann 東京\nsecond line) Cd(2024-03-01) Dn(1234.5) Ep(01234) Fc(36:05:07) Gm(2024-03-01 14:30:00) Hn(0.5)") {
		t.Fatalf("%q, %v", want, err)
	}
	if got, err := read("locked.xls", "sekret"); err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
	if _, err := read("locked.xls", ""); !errors.Is(err, bookfile.ErrLocked) {
		t.Errorf("without a password: %v", err)
	}
	if _, err := read("locked.xls", "secret"); !errors.Is(err, bookfile.ErrPassword) {
		t.Errorf("with another password: %v", err)
	}
}

// TestKeys opens a word of two workbooks that Excel locked in the ways that no free program does.
func TestKeys(t *testing.T) {
	for name, c := range map[string]struct {
		stated, password, sealed string
		at                       int64
	}{
		"CryptoAPI": {
			"0100040002000c0000007e0000000c000000000000000168000004800000800000000100000000000000000000004d006900630072006f00" +
				"73006f0066007400200045006e00680061006e006300650064002000430072007900700074006f0067007200610070006800690063002000500072006f0076006900640065007200" +
				"2000760031002e003000000010000000e2f5f90214a23a31c490916e2015da52937516471a45b2b72ce1fb1bef45637614000000327032ffb14de9065a7332aff746fef30dd59543",
			"freedom", "d94d", 360,
		},
		"XOR": {"00004a511acc", "abc", "ccd7", 34},
	} {
		t.Run(name, func(t *testing.T) {
			stated, err := hex.DecodeString(c.stated)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := unlock(stated, nil, "another"); !errors.Is(err, bookfile.ErrPassword) {
				t.Errorf("another password: %v", err)
			}
			if _, err := unlock(stated, nil, ""); !errors.Is(err, bookfile.ErrLocked) {
				t.Errorf("no password: %v", err)
			}
			k, err := unlock(stated, nil, c.password)
			if err != nil {
				t.Fatal(err)
			}
			// It is the record of the code page, which is always UTF-16's.
			b, _ := hex.DecodeString(c.sealed)
			if k.fresh().over(b, c.at, c.at, len(b)); string(b) != "\xB0\x04" {
				t.Errorf("it is %x", b)
			}
		})
	}
}
