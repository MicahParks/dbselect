package xlsxfile

import (
	"archive/zip"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

// FuzzRows holds that a sheet read in two parts is what it is read in one, wherever it is divided, and that a reader
// always moves on.
func FuzzRows(f *testing.F) {
	for _, rows := range []string{
		`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`,
		"<row><c><v>1</v></c></row>\n <row/>\n<!-- <row> --><row r=\"9\" ><c t=\"inlineStr\"><is><r><t>a</t></r><rPh><t>b</t></rPh></is></c></row></sheetData>",
		`<row r="2"><c r="C2" s="1"><f>A1</f><v>45352.5</v></c><c t="b"><v>1</v></c><c t="e"><v>#N/A</v></c><c t="d"><v>2024-01-02T03:04:05Z</v></c><c s="2"><v>12</v></c></row><row>`,
		`<row><c t="str"><v>a_x000D_b</v></c></row></row><c/>`,
	} {
		f.Add([]byte(rows), 20)
	}
	book := &bookfile.Book{Texts: bookfile.ReadTexts(func(t *bookfile.Texts) error { return t.Add([]byte("shared")) })}
	for id, code := range []string{"General", "yyyy-mm-dd", "00000"} {
		book.Styles.Code(id, code)
		book.Styles.Cell(id)
	}
	f.Fuzz(func(t *testing.T, raw []byte, split int) {
		rows := &sheet{book: book, tag: []byte("<row")}
		if err := booktest.Divided(rows.Reader, raw, split); err != nil {
			t.Fatalf("%q divided at %d: %v", raw, split, err)
		}
		if split < 0 || split > len(raw) {
			return
		}
		if i := rows.Begin(raw, min(split, len(raw)), 0); i >= 0 && i < split {
			t.Fatalf("%q from %d begins at %d", raw, split, i)
		}
	})
}

func FuzzOpen(f *testing.F) {
	was := bookfile.Most
	bookfile.Most.Texts, bookfile.Most.Parts = 1<<20, 1<<20
	f.Cleanup(func() { bookfile.Most = was })
	for _, method := range []uint16{zip.Store, zip.Deflate} {
		file := booktest.Zip(method, bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" s="1"><v>45352</v></c></row>`), `<sst><si><t>one</t></si></sst>`)...)
		f.Add(file)
		f.Add(file[:len(file)/2])
	}
	f.Fuzz(func(t *testing.T, file []byte) {
		_, _ = readAll(file)
	})
}

// FuzzParts changes what the parts say, which the checksums of a whole file would hide.
func FuzzParts(f *testing.F) {
	was := bookfile.Most
	bookfile.Most.Texts, bookfile.Most.Parts = 1<<20, 1<<20
	f.Cleanup(func() { bookfile.Most = was })
	good := bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`), `<sst><si><t>one</t></si></sst>`)
	f.Add(good[1][1], good[2][1], good[3][1], good[4][1], good[5][1])
	f.Add(`<workbook><workbookPr date1904="1"/><sheets><sheet name="'" r:id="rId1"/></sheets><definedNames><definedName name="N">''''!A1:B2</definedName></definedNames></workbook>`,
		good[2][1], "", `<sst><si><r><t>_x0041_</t></r></si></sst>`, `<x:worksheet><x:sheetData ><x:row/></x:sheetData ><mergeCells><mergeCell ref="A1:B2"/></mergeCells></x:worksheet>`)
	f.Fuzz(func(t *testing.T, book, relations, styles, texts, sheet string) {
		parts := []part{good[0], {good[1][0], book}, {good[2][0], relations}, {good[3][0], styles}, {good[4][0], texts}, {good[5][0], sheet}}
		_, _ = readAll(booktest.Zip(zip.Store, parts...))
	})
}
