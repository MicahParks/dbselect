package odsfile

import (
	"archive/zip"
	"bytes"
	"errors"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

// FuzzRows holds that a sheet read in two parts is what it is read in one, wherever it is divided, and that a reader
// always moves on.
func FuzzRows(f *testing.F) {
	for _, rows := range []string{
		`<t:table-row><t:table-cell o:value-type="string"><p>a<x:s x:c="2"/>&lt;<x:span>b</x:span></p></t:table-cell><t:table-cell/></t:table-row> <!-- x --><t:table-row t:number-rows-repeated="2"/></t:table>`,
		`<t:table-row-group><t:table-row t:visibility="collapse"><t:table-cell o:value-type="float" o:value="1.5" t:number-columns-repeated="3"><x:p>1.50</x:p></t:table-cell></t:table-row></t:table-row-group><t:named-range/>`,
		`<t:table-row ><t:covered-table-cell o:value-type="date" o:date-value="2024-03-01T10:00"/><t:table-cell o:value-type='time' o:time-value="PT1H2M3.5S"/><t:table-cell t:formula="x"><o:annotation><x:p>n</x:p></o:annotation></t:table-cell><t:table-cell o:value-type="boolean" o:boolean-value="true"/><t:table-cell><x:p><![CDATA[<]]></x:p></t:table-cell></t:table-row></t:table>`,
		`<?>`,
	} {
		f.Add([]byte(rows), 20)
	}
	own := &opened{book: &bookfile.Book{}, prefixes: prefixesOf([]byte(`xmlns:o="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:t="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:x="urn:oasis:names:tc:opendocument:xmlns:text:1.0"`))}
	f.Fuzz(func(t *testing.T, raw []byte, split int) {
		if err := booktest.Divided(own.Reader, raw, split); err != nil {
			t.Fatalf("%q divided at %d: %v", raw, split, err)
		}
	})
}

// FuzzContent reads each sheet of a workbook by what its part says, and by what it says of its encryption.
func FuzzContent(f *testing.F) {
	most, copies := bookfile.Most, mostCopies
	bookfile.Most.Parts, mostCopies = 1<<20, 1<<20
	f.Cleanup(func() { bookfile.Most, mostCopies = most, copies })
	f.Add([]byte(one(`<r rows="3"><c t="float" v="1" columns="2"/></r><r rows="9"><c/></r><r><c table:number-rows-spanned="2" t="string"><p>a</p></c></r>`)), []byte(nil))
	f.Add([]byte(content("", `<table:table table:name="A"/><table:table><table:table-header-rows><table:table-row/></table:table-header-rows><table:shapes><table:table/></table:shapes></table:table>`)), []byte(nil))
	f.Add([]byte("sealed"), []byte(`<m:manifest xmlns:m="x"><m:file-entry m:full-path="content.xml" m:size="9"><m:encryption-data m:checksum-type="SHA1/1K" m:checksum="AAAA"><m:algorithm m:algorithm-name="Blowfish CFB" m:initialisation-vector="AAAAAAAAAAA="/><m:key-derivation m:key-derivation-name="PBKDF2" m:iteration-count="2" m:salt="AAAA"/></m:encryption-data></m:file-entry></m:manifest>`))
	f.Fuzz(func(t *testing.T, content, manifest []byte) {
		parts := []booktest.Part{{typePart, workbookType}, {contentPart, string(content)}}
		password := ""
		if len(manifest) > 0 {
			parts, password = append(parts, booktest.Part{manifestPart, string(manifest)}), "x"
		}
		file := booktest.Zip(zip.Store, parts...)
		b, err := opened1(file, password)
		if err != nil {
			return
		}
		defer b.Close()
		for i := range min(len(b.Sheets), 8) {
			if _, err := booktest.Rows(b, i, bytes.NewReader(file)); errors.Is(err, booktest.ErrDiffers) {
				t.Fatalf("%q: %v", content, err)
			}
		}
	})
}
