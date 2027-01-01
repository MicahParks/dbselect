package odsfile

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

func init() { bookfile.Block = 64 }

// content is a workbook's part of these tables, and of what is ahead of them and after.
func content(ahead, tables string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:calcext="urn:org:documentfoundation:names:experimental:calc:xmlns:calcext:1.0">` +
		ahead + `<office:body><office:spreadsheet>` + tables + `</office:spreadsheet></office:body></office:document-content>`
}

// one is a workbook of one sheet of these rows, whose elements are written by their last names: r, c, and p.
func one(rows string) string {
	for short, long := range map[string]string{"r": "table:table-row", "c": "table:table-cell", "p": "text:p"} {
		for _, end := range []string{" ", ">", "/>"} {
			rows = strings.ReplaceAll(rows, "<"+short+end, "<"+long+end)
		}
		rows = strings.ReplaceAll(rows, "</"+short+">", "</"+long+">")
	}
	for short, long := range map[string]string{" t=": " office:value-type=", " v=": " office:value=", " rows=": " table:number-rows-repeated=", " columns=": " table:number-columns-repeated=", " f=": " table:formula="} {
		rows = strings.ReplaceAll(rows, short, long)
	}
	return content("", `<table:table table:name="S">`+rows+`</table:table>`)
}

func zipped(content string) []byte {
	return booktest.Zip(zip.Deflate, booktest.Part{typePart, workbookType}, booktest.Part{contentPart, content})
}

func opened1(file []byte, password string) (*bookfile.Book, error) {
	src := bytes.NewReader(file)
	p, err := bookfile.OpenParts(src, src.Size())
	if err != nil {
		return nil, err
	}
	if !Is(p) {
		return nil, errors.New("it is no workbook")
	}
	return Open(src, p, password)
}

func readAll(file []byte, password string) ([]string, error) {
	b, err := opened1(file, password)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return booktest.Rows(b, 0, bytes.NewReader(file))
}

func TestRows(t *testing.T) {
	for name, c := range map[string]struct {
		rows string
		want []string
	}{
		"types": {`<r><c t="string"><p>a</p></c><c t="float" v="1.50"><p>2</p></c><c t="percentage" v="0.05"><p>5%</p></c><c t="currency" office:currency="USD" v="-3"><p>-$3.00</p></c></r>` +
			`<r><c t="date" office:date-value="2024-03-01"><p>1 March</p></c><c t="date" office:date-value="2024-03-01T14:30:00.25"/><c t="time" office:time-value="PT36H05M07.50S"/><c t="time" office:time-value="-P1DT1S"/><c t="boolean" office:boolean-value="true"><p>TRUE</p></c></r>`,
			[]string{"1: At(a) Bn(1.5) Cn(0.05) Dn(-3)", "2: Ad(2024-03-01) Bm(2024-03-01 14:30:00.25) Cc(36:05:07.5) Dc(-24:00:01) Eb(true)"}},
		"texts": {`<r><c t="string"><p>a<text:s text:c="3"/>b<text:tab/>c<text:line-break/>d</p><p/><p>&lt;<text:span>x<text:a>y</text:a></text:span>&#x6771;<![CDATA[<&amp;>]]></p></c>` +
			`<c t="string" office:string-value="stated"><p>shown</p></c><c t="string"><office:annotation><p>a comment</p></office:annotation><p>own</p></c><c t="string"><p>x<text:note><p>note</p></text:note></p></c><c t="string"/></r>`,
			[]string{"1: At(a   b\tc\nd\n\n<xy東<&amp;>) Bt(stated) Ct(own) Dt(x)"}},
		"formulas": {`<r><c f="of:=1" t="float" v="1"/><c f="of:=x"/><c f="of:=y"><p/></c><c f="of:=1/0" t="string" office:string-value=""><p>#DIV/0!</p></c><c f="of:=z" t="string" office:string-value="" calcext:value-type="error"><p>Err:502</p></c><c t="string"><p>#N/A</p></c></r>`,
			[]string{"1: An(1) B?() Ct() De(#DIV/0!) Ee(Err:502) Ft(#N/A)"}},
		"an empty value beside a text": {`<r><c t="string" office:string-value=""><p>shown</p></c><c f="of:=x" t="string" office:string-value=""><p> </p></c></r>`, []string{"1: At(shown) Bt()"}},
		"zeros":                        {`<r><c t="float" v="7"><p>00007</p></c><c t="float" v="1234567"><p>0123-4567</p></c><c t="float" v="7"><p>7.00</p></c></r>`, []string{"1: Ap(00007) Bp(0123-4567) Cn(7)"}},
		"repeated cells":               {`<r><c columns="2"/><c t="float" v="1" columns="3"/><table:covered-table-cell t="float" v="2"/><c columns="16000"/></r>`, []string{"1: Cn(1) Dn(1) En(1) Fn(2)"}},
		"repeated rows":                {`<r rows="3"><c t="float" v="1"/></r><r rows="1000"><c columns="16384"/></r><r><c/></r><r rows="2"><c t="string"><p>` + strings.Repeat("x", 99) + `</p></c></r>`, []string{"1: An(1)", "2: An(1)", "3: An(1)", "1003:", "1004:", "1005: At(" + strings.Repeat("x", 99) + ")", "1006: At(" + strings.Repeat("x", 99) + ")"}},
		"groups of rows":               {"<table:table-columns><table:table-column/></table:table-columns>\n<table:table-header-rows>\n<r><c t=\"float\" v=\"1\"/></r>\n</table:table-header-rows><table:table-row-group><!-- <r> --><r><c t=\"float\" v=\"2\"/></r></table:table-row-group>", []string{"1: An(1)", "2: An(2)"}},
		"an empty sheet":               {`<r rows="1048576"><c columns="16384"/></r>`, []string{"1048576:"}},
		"no rows":                      {``, nil},
		"a sheet inside":               {`<r><c t="string"><p>a</p><draw:frame><table:table><r><c t="float" v="9"/></r></table:table></draw:frame></c></r>`, []string{"1: At(a)"}},
		"a wrong number":               {`<r><c t="float" v="0x10"><p>16</p></c><c t="date" office:date-value="soon"><p>soon</p></c><c t="other"><p>z</p></c></r>`, []string{"1: At(16) Bt(soon) Ct(z)"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readAll(zipped(one(c.rows)), "")
			if err != nil || !slices.Equal(got, c.want) {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
}

func TestBook(t *testing.T) {
	file := zipped(content(`<office:automatic-styles><style:style style:name="h"><style:table-properties table:display="false"/></style:style></office:automatic-styles>`,
		`<table:calculation-settings><table:null-date table:date-value="1904-01-01"/></table:calculation-settings>`+
			`<table:table table:name="A &amp; 'b'" table:style-name="h"><table:table-row table:visibility="collapse"><table:table-cell table:number-columns-spanned="2" table:number-rows-spanned="3" office:value-type="float" office:value="1"/><table:covered-table-cell/></table:table-row></table:table>`+
			`<table:table table:name="'file:///x.ods'#T" table:style-name="ta_extref"><table:table-row/></table:table>`+
			`<table:table table:name="B"><table:named-expressions><table:named-range table:name="Own" table:base-cell-address="$B.$A$1" table:cell-range-address=".$C$2"/></table:named-expressions></table:table>`+
			`<table:named-expressions><table:named-range table:name="N" table:cell-range-address="$'A &amp; ''b'''.$A$1:.$B$2"/></table:named-expressions>`+
			`<table:database-ranges><table:database-range table:name="D" table:target-range-address="B.A1:B.B9"/><table:database-range table:name="__Anonymous_Sheet_DB__0" table:target-range-address="B.A1:B.B9"/></table:database-ranges>`))
	b, err := opened1(file, "")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	text := ""
	for _, s := range b.Sheets {
		text += fmt.Sprintf("%s %t", s.Name, s.Hidden)
		for _, n := range s.Names {
			text += " " + n.Name + " " + n.Range.String()
		}
		text += "; "
	}
	if want := "A & 'b' true N A1:B2; B false D A1:B9 Own C2:C2; "; text != want || !b.Dates1904 {
		t.Errorf("the sheets are %q, %t, want %q", text, b.Dates1904, want)
	}
	rows, err := b.Rows(0, bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if merges, err := rows.Merges(); err != nil || !slices.Equal(merges, []bookfile.Range{{Left: 1, Top: 1, Right: 2, Bottom: 3}}) {
		t.Errorf("merged: %v, %v", merges, err)
	}
	if err := rows.Walk(t.Context(), func(row *bookfile.Row) bool { return row.Hidden }); err != nil {
		t.Error(err)
	}
}

// TestDates holds a date to the number Excel has for it, by which an edited value is told from one left as it was.
func TestDates(t *testing.T) {
	for null, want := range map[string]float64{"1899-12-30": 45352.5, "1904-01-01": 43890.5} {
		// LibreOffice writes a moment that only its hours are shown of as the time since its first day.
		row := fmt.Sprintf(`<r><c t="date" office:date-value="2024-03-01T12:00:00"/><c t="time" office:time-value="PT36H"/><c t="time" office:time-value="PT%.0fH00M00.250000123S"><p>12:00</p></c><c t="time" office:time-value="PT32766H59M59S"/><c t="time" office:time-value="PT40000H"><p>40000:00</p></c></r>`, want*24)
		file := zipped(strings.Replace(one(row), "<table:table ", `<table:calculation-settings><table:null-date table:date-value="`+null+`"/></table:calculation-settings><table:table `, 1))
		b, err := opened1(file, "")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := b.Rows(0, bytes.NewReader(file))
		if err != nil {
			t.Fatal(err)
		}
		err = rows.Walk(t.Context(), func(row *bookfile.Row) bool {
			if row.Cells[0].Value != want || row.Cells[1].Value != 1.5 {
				t.Errorf("from %s they are %v and %v, want %v and 1.5", null, row.Cells[0].Value, row.Cells[1].Value, want)
			}
			if c := row.Cells[2]; c.Kind != bookfile.Moment || string(c.Text) != "2024-03-01 12:00:00.25" || math.Abs(c.Value-want) > 1e-5 {
				t.Errorf("from %s the clock of a moment is %q, %v", null, c.Text, c.Value)
			}
			for i, want := range []string{"32766:59:59", "40000:00:00"} {
				if c := row.Cells[3+i]; c.Kind != bookfile.Time || string(c.Text) != want {
					t.Errorf("a length of time is %q, want %s", c.Text, want)
				}
			}
			return true
		})
		if err != nil {
			t.Error(err)
		}
		b.Close()
	}
}

func TestHostile(t *testing.T) {
	table := func(s string) string { return content("", s) }
	for name, c := range map[string]struct{ content, want string }{
		"an entity of its own":    {`<!DOCTYPE x [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]>` + one(""), "declares entities"},
		"an unknown entity":       {one(`<r><c t="string"><p>&a;</p></c></r>`), "has an entity"},
		"repeated past the last":  {one(`<r><c t="float" v="1" columns="16000000"/></r>`), "more than 16384 cells"},
		"rows past the last":      {one(`<r rows="999999999999"><c t="float" v="1"/></r>`), "more than 16777216 rows"},
		"copies without end":      {one(`<r rows="16000000"><c t="string"><p>` + strings.Repeat("x", 30_000) + `</p></c></r>`), "repeated rows come to"},
		"another encoding":        {`<?xml version="1.0" encoding="windows-1252"?>` + one("<r><c t=\"string\"><p>caf\xe9</p></c></r>"), "is in windows-1252"},
		"no end":                  {strings.TrimSuffix(one(`<r/>`), "</office:document-content>"), "damaged"},
		"ends that do not match":  {"</a>" + one(""), "damaged"},
		"two documents":           {one("") + one(""), "damaged"},
		"no sheets":               {table(""), "no sheet of cells"},
		"another kind of content": {"<html/>", "no sheet of cells"},
		"too many sheets":         {table(strings.Repeat(`<table:table/>`, bookfile.MostSheets+1)), "sheets"},
		"a text too long":         {one(`<r><c t="string"><p><text:s text:c="999999999"/></p></c></r>`), bookfile.ErrLongText.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readAll(zipped(c.content), "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%.200q, %v, want %q", got, err, c.want)
			}
		})
	}
	// An element in an element, without end: it is held to no stack.
	deep := one(`<r><c t="string"><p>` + strings.Repeat("<text:span>", 2_000_000) + "x" + strings.Repeat("</text:span>", 2_000_000) + `</p></c></r>`)
	if got, err := readAll(zipped(deep), ""); err != nil || !slices.Equal(got, []string{"1: At(x)"}) {
		t.Errorf("deep: %.100q, %v", got, err)
	}
}

// TestRepeatedMemory reads 16 million rows that a workbook of a few hundred bytes says it has.
func TestRepeatedMemory(t *testing.T) {
	defer func(was int64) { bookfile.Block = was }(bookfile.Block)
	bookfile.Block = 1 << 20
	b, err := opened1(zipped(one(`<r rows="16000000"><c t="float" v="1" columns="2"/></r>`)), "")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	rows, err := b.Rows(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	count := int64(0)
	err = rows.Walk(t.Context(), func(row *bookfile.Row) bool { count = row.Number; return count < 200_000 })
	runtime.GC()
	runtime.ReadMemStats(&after)
	if held := int64(after.HeapAlloc) - int64(before.HeapAlloc); err != nil || count != 200_000 || held > 8<<20 {
		t.Errorf("%d rows, %v, with %d bytes held", count, err, held)
	}
}

// The files of testdata are one workbook that LibreOffice wrote: plain, locked as ODF 1.2 has it, each part by AES and
// PBKDF2, and locked whole by AES-GCM and Argon2.
func TestUnlock(t *testing.T) {
	read := func(name, password string) ([]string, error) {
		file, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return readAll(file, password)
	}
	want, err := read("sample.ods", "")
	if err != nil || !strings.Contains(strings.Join(want, "|"), "2: An(1) Bt(Zoë & Ann 東京\nsecond line) Cd(2024-03-01) Dn(1234.5) Ep(01234) Fc(36:05:07) Gm(2024-03-01 14:30:00) Hn(0.5) Ib(true)|3: An(7) Bn(7) Dn(0.05)|") {
		t.Fatalf("%q, %v", want, err)
	}
	for _, name := range []string{"locked.ods", "locked-whole.ods"} {
		t.Run(name, func(t *testing.T) {
			if got, err := read(name, "sekret"); err != nil || !slices.Equal(got, want) {
				t.Errorf("%q, %v, want %q", got, err, want)
			}
			if _, err := read(name, ""); !errors.Is(err, bookfile.ErrLocked) {
				t.Errorf("without a password: %v", err)
			}
			if _, err := read(name, "secret"); !errors.Is(err, bookfile.ErrPassword) {
				t.Errorf("with another password: %v", err)
			}
		})
	}
}
