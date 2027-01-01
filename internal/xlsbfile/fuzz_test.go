package xlsbfile

import (
	"archive/zip"
	"errors"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

// FuzzRows holds that a sheet read in two parts is what it is read in one, wherever it is divided, and that a reader
// always moves on.
func FuzzRows(f *testing.F) {
	for _, rows := range []string{
		row(1, rec(cellShared, 0, 0, 0), rec(cellText, 1, 0, "in place"), rec(cellRich, 2, 0, byte(1), "r", 1)) + rec(rowsEnd),
		row(2, rec(cellRK, 0, 1, rk(45352)), rec(shortRK, 2, rk(77)), rec(cellReal, 4, 3, 1.5)) + rec(900, 1, 2) + row(3) + rec(rowsEnd) + "x",
		row(7, rec(formulaText, 0, 0, "x", uint16(0)), rec(formulaNumber, 1, 0, 0.5), rec(formulaBool, 2, 0, byte(0)), rec(formulaError, 3, 0, byte(42))),
	} {
		f.Add([]byte(rows), 20)
	}
	book := &bookfile.Book{Texts: bookfile.ReadTexts(func(t *bookfile.Texts) error { return t.Add([]byte("shared")) })}
	for id, code := range []string{"General", "yyyy-mm-dd", "00000", "[h]:mm"} {
		book.Styles.Code(id, code)
		book.Styles.Cell(id)
	}
	f.Fuzz(func(t *testing.T, raw []byte, split int) {
		if err := booktest.Divided((&sheet{book: book}).Reader, raw, split); err != nil {
			t.Fatalf("%q divided at %d: %v", raw, split, err)
		}
	})
}

// FuzzParts changes what the parts say, which the checksums of a whole file would hide.
func FuzzParts(f *testing.F) {
	was := bookfile.Most
	bookfile.Most.Texts, bookfile.Most.Parts = 1<<20, 1<<20
	f.Cleanup(func() { bookfile.Most = was })
	good := bookParts(sheetOf(row(1, rec(cellShared, 0, 0, 1)), row(2, rec(cellRK, 0, 3, rk(3)))) + rec(mergedCells, 0, 1, 0, 1) + rec(mergesEnd))
	f.Add([]byte(good[1][1]), []byte(good[3][1]), []byte(good[4][1]), []byte(good[6][1]), []byte(good[8][1]))
	f.Fuzz(func(t *testing.T, book, styles, texts, sheet, table []byte) {
		parts := bookParts(string(sheet))
		for i, text := range map[int][]byte{1: book, 3: styles, 4: texts, 8: table} {
			parts[i][1] = string(text)
		}
		if _, _, err := readAll(booktest.Zip(zip.Store, parts...)); errors.Is(err, booktest.ErrDiffers) {
			t.Fatalf("%q: %v", sheet, err)
		}
	})
}
