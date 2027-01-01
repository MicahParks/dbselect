package xlsfile

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
	"github.com/MicahParks/dbselect/internal/codepage"
)

// FuzzRows holds that a sheet read in two parts is what it is read in one, wherever it is divided, and that a reader
// always moves on.
func FuzzRows(f *testing.F) {
	for _, rows := range []string{
		rec(rkCell, 0, 0, 1, rk(45352)) + rec(multipleRK, 0, 1, 2, rk(77), 0, rk(1999)|1, 2) + rec(sharedCell, 1, 0, 0, uint32(0)) + end,
		rec(formulaCell, 2, 1, 0, "\x00\x00\x00\x00\x00\x00\xFF\xFF", 0) + rec(formulaText, 3, "\x00a") + rec(continued, "\x01b\x00c\x00") + rec(boolCell, 3, 0, 0, byte(7), byte(1)),
		rec(textCell, 4, 0, 0, 5, "\x00abc") + rec(continued, "\x00de") + rec(voidCell, 4, 1, 0) + rec(numberCell, 5, 0, 3, 1.5) + end + "x",
	} {
		f.Add([]byte(rows), 20, false)
		f.Add([]byte(rows), 9, true)
	}
	own := &book{Book: &bookfile.Book{Texts: bookfile.ReadTexts(func(t *bookfile.Texts) error { return t.Add([]byte("shared")) })}}
	for id, code := range []string{"General", "yyyy-mm-dd", "00000", "[h]:mm"} {
		own.Styles.Code(id, code)
		own.Styles.Cell(id)
	}
	page, err := codepage.Encoding(1251)
	if err != nil {
		f.Fatal(err)
	}
	older := &book{Book: own.Book, old: &old{page}}
	f.Fuzz(func(t *testing.T, raw []byte, split int, version5 bool) {
		s := &sheet{book: own, joined: joined{index: &index{}}}
		if version5 {
			s.book = older
		}
		if err := booktest.Divided(s.Reader, raw, split); err != nil {
			t.Fatalf("%q divided at %d: %v", raw, split, err)
		}
	})
}

// FuzzOpen reads each sheet of a workbook that is a stream of no container.
func FuzzOpen(f *testing.F) {
	was := bookfile.Most
	bookfile.Most.Texts = 1 << 20
	f.Cleanup(func() { bookfile.Most = was })
	texts := rec(sharedTexts, uint32(2), uint32(2), 3, "\x00one", 5, "\x09", 1, wide("東")) + rec(continued, "\x00abcd\x01\x00\x01\x00")
	cells := rec(rowFacts, 0, 0, 5, 300, 0, 0, 0x20, 0) + rec(sharedCell, 0, 0, 0, uint32(1)) + rec(rkCell, 1, 1, 1, rk(45352)) + rec(mergedCells, 1, 0, 1, 2, 3)
	f.Add([]byte(bookOf(version8, formats+texts, sheetOf(version8, cells), sheetOf(version8, rec(rkCell, 1, 0, 0, rk(1)), rec(rkCell, 0, 0, 0, rk(1))))))
	f.Add([]byte(bookOf(version5, rec(codePage, 1251)+rec(cellStyle, 0, 14), sheetOf(version5, rec(textCell, 0, 0, 0, 2, "\xC0\xC1"), rec(numberCell, 1, 1, 0, 1.5)))))
	f.Add([]byte(bookOf(version8, rec(filePass, 1, 1, 1, string(make([]byte, 48))), sheetOf(version8, rec(numberCell, 1, 1, 0, 1.5)))))
	f.Add([]byte(bookOf(version8, rec(filePass, 0, 1, 1), sheetOf(version8, rec(numberCell, 1, 1, 0, 1.5)))))
	f.Fuzz(func(t *testing.T, stream []byte) {
		src := bytes.NewReader(stream)
		b, err := Open(src, func(file io.ReaderAt) io.ReaderAt { return file }, src.Size(), "")
		if err != nil {
			return
		}
		defer b.Close()
		for i := range min(len(b.Sheets), 8) {
			if _, err := booktest.Rows(b, i, src); errors.Is(err, booktest.ErrDiffers) {
				t.Fatalf("%q: %v", stream, err)
			}
		}
	})
}
