package xlsxfile

import (
	"archive/zip"
	"bytes"
	"math"
	"strings"
	"testing"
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
	book := &Book{formats: []Format{{}, {Date: true}, {Zeros: "00000"}}, texts: &texts{blocks: [][]byte{[]byte("shared")}, places: []textPlace{{to: 6}}}}
	book.texts.done.Store(true)
	f.Fuzz(func(t *testing.T, raw []byte, split int) {
		rows := &Rows{book: book, tag: []byte("<row")}
		read := func(r *Reader, raw []byte, at int, last bool) (out []string, next int, ended bool, err error) {
			var row Row
			for at < len(raw) {
				row.Buf = row.Buf[:0]
				next, ok, err := r.Read(raw, at, last, &row)
				if err != nil || !ok {
					if last && err == nil {
						t.Fatalf("%q at %d: neither read nor refused", raw, at)
					}
					return out, at, false, err
				}
				if next <= at {
					t.Fatalf("%q at %d: does not move on", raw, at)
				}
				if at = next; row.End {
					return out, at, true, nil
				}
				if !row.None {
					out = append(out, rowText(&row))
				}
			}
			return out, at, false, nil
		}
		whole, _, _, wrong := read(rows.Reader(), raw, 0, true)
		if split < 0 || split > len(raw) {
			return
		}
		first, at, ended, err := read(rows.Reader(), raw[:split:split], 0, false)
		if err == nil && !ended {
			var rest []string
			rest, _, _, err = read(rows.Reader(), bytes.Clone(raw[at:]), 0, true)
			first = append(first, rest...)
		}
		if (err == nil) != (wrong == nil) || strings.Join(first, "\n") != strings.Join(whole, "\n") {
			t.Fatalf("%q divided at %d: %q, %v, in one %q, %v", raw, split, first, err, whole, wrong)
		}
		if i := rows.Begin(raw, min(split, len(raw))); i >= 0 && i < split {
			t.Fatalf("%q from %d begins at %d", raw, split, i)
		}
	})
}

func FuzzFormat(f *testing.F) {
	for _, code := range []string{"yyyy-mm-dd hh:mm:ss.000", "[h]:mm", `"x"0\-0`, "h:mm AM/PM", "000-00-0000;;", "[$-409]d mmm"} {
		f.Add(code, 45352.5)
	}
	f.Fuzz(func(t *testing.T, code string, number float64) {
		format := ParseFormat(code)
		for _, mac := range []bool{false, true} {
			text, _, ok := format.Moment(number, mac)
			if ok != (text != "") || ok && (number < 0 || math.IsNaN(number)) {
				t.Fatalf("%q of %v is %q, %v", code, number, text, ok)
			}
		}
		if text, ok := format.Pad([]byte("1234567")); ok && strings.ReplaceAll(strings.ReplaceAll(strings.TrimLeft(text, "0- "), "-", ""), " ", "") != "1234567" {
			t.Fatalf("%q pads to %q", code, text)
		}
	})
}

func FuzzOpen(f *testing.F) {
	was, parts := textBytes, partsBytes
	textBytes, partsBytes = 1<<20, 1<<20
	f.Cleanup(func() { textBytes, partsBytes = was, parts })
	for _, method := range []uint16{zip.Store, zip.Deflate} {
		file := zipOf(f, method, bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" s="1"><v>45352</v></c></row>`), `<sst><si><t>one</t></si></sst>`)...)
		f.Add(file)
		f.Add(file[:len(file)/2])
	}
	f.Fuzz(func(t *testing.T, file []byte) {
		_, _ = readAll(file)
	})
}

// FuzzParts changes what the parts say, which the checksums of a whole file would hide.
func FuzzParts(f *testing.F) {
	was, bytes := textBytes, partsBytes
	textBytes, partsBytes = 1<<20, 1<<20
	f.Cleanup(func() { textBytes, partsBytes = was, bytes })
	good := bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`), `<sst><si><t>one</t></si></sst>`)
	f.Add(good[1].text, good[2].text, good[3].text, good[4].text, good[5].text)
	f.Add(`<workbook><workbookPr date1904="1"/><sheets><sheet name="'" r:id="rId1"/></sheets><definedNames><definedName name="N">''''!A1:B2</definedName></definedNames></workbook>`,
		good[2].text, "", `<sst><si><r><t>_x0041_</t></r></si></sst>`, `<x:worksheet><x:sheetData ><x:row/></x:sheetData ><mergeCells><mergeCell ref="A1:B2"/></mergeCells></x:worksheet>`)
	f.Fuzz(func(t *testing.T, book, relations, styles, texts, sheet string) {
		parts := []part{good[0], {good[1].name, book}, {good[2].name, relations}, {good[3].name, styles}, {good[4].name, texts}, {good[5].name, sheet}}
		_, _ = readAll(zipOf(t, zip.Store, parts...))
	})
}
