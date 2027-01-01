package xlsxfile

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

const officeKind = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"

type part = booktest.Part

func init() { bookfile.Block, booktest.Guessed = 64, true }

// bookParts are the parts of a workbook of one sheet.
func bookParts(sheet, texts string) []part {
	return []part{
		{"_rels/.rels", `<Relationships><Relationship Id="rId1" Type="` + officeKind + `officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook><sheets><sheet name="S" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Type="` + officeKind + `worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="` + officeKind + `sharedStrings" Target="sharedStrings.xml"/><Relationship Id="rId3" Type="` + officeKind + `styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", `<styleSheet><numFmts><numFmt numFmtId="164" formatCode="00000"/></numFmts><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/></cellXfs></styleSheet>`},
		{"xl/sharedStrings.xml", texts},
		{"xl/worksheets/sheet1.xml", sheet},
	}
}

func with(parts []part, name, text string) []part {
	out := make([]part, 0, len(parts)+1)
	for _, p := range parts {
		if p[0] != name {
			out = append(out, p)
		}
	}
	return append(out, part{name, text})
}

// backslashed names parts as some programs do.
func backslashed(parts []part) []part {
	out := slices.Clone(parts)
	for i := range out {
		out[i][0] = strings.ReplaceAll(out[i][0], "/", `\`)
	}
	return out
}

func opened(src *bytes.Reader) (*bookfile.Book, error) {
	p, err := bookfile.OpenParts(src, src.Size())
	if err != nil {
		return nil, err
	}
	main, err := p.Main()
	if err != nil {
		return nil, err
	}
	return Open(p, main)
}

// readAll is every row of a workbook's first sheet, as text.
func readAll(file []byte) ([]string, error) {
	src := bytes.NewReader(file)
	b, err := opened(src)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return booktest.Rows(b, 0, src)
}

func sheetXML(rows string) string {
	return `<?xml version="1.0"?><worksheet><sheetData>` + rows + `</sheetData></worksheet>`
}

func TestBook(t *testing.T) {
	const texts = `<sst><si><t>one</t></si><si><r><t>two </t></r><r><t xml:space="preserve">runs</t></r></si><si/></sst>`
	const row = `<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" s="2"><v>7</v></c></row>`
	for name, c := range map[string]struct {
		method uint16
		parts  []part
		want   []string
	}{
		"packed":      {zip.Deflate, bookParts(sheetXML(row), texts), []string{"1: At(one) Cp(00007)"}},
		"stored":      {zip.Store, bookParts(sheetXML(row), texts), []string{"1: At(one) Cp(00007)"}},
		"no numbers":  {zip.Deflate, bookParts(sheetXML("\n <row>\n<c t=\"s\"><v>1</v></c><c/><c><v>5</v></c></row>\n<row/>\n<row><c t=\"s\"><v>2</v></c></row>\n"), texts), []string{"1: At(two runs) Cn(5)", "2:", "3: At()"}},
		"a prefix":    {zip.Deflate, bookParts(`<x:worksheet xmlns:x="m"><x:sheetData><x:row r="2"><x:c r="B2" t="inlineStr"><x:is><x:t>in</x:t></x:is></x:c></x:row></x:sheetData></x:worksheet>`, texts), []string{"2: Bt(in)"}},
		"comments":    {zip.Deflate, bookParts(sheetXML(`<!-- <row r="9"/> --><row r="1"><c r="A1"><!-- x --><v>1<!-- y -->2</v></c></row>`), texts), []string{"1: An(12)"}},
		"CDATA":       {zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="str"><v><![CDATA[<row>&amp;]]></v></c></row>`), texts), []string{"1: At(<row>&amp;)"}},
		"empty":       {zip.Deflate, bookParts(`<worksheet><sheetData/></worksheet>`, texts), nil},
		"other case":  {zip.Deflate, with(with(bookParts(sheetXML(row), ""), "xl/sharedStrings.xml", ""), "XL/SharedStrings.XML", texts), nil},
		"backslashes": {zip.Deflate, backslashed(bookParts(sheetXML(row), texts)), []string{"1: At(one) Cp(00007)"}},
		"out of path": {zip.Deflate, append(bookParts(sheetXML(row), texts), part{"../../evil", "x"}), []string{"1: At(one) Cp(00007)"}},
		"no texts":    {zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="str"/><c r="B1"><v/></c><c r="C1" t="str"><v></v></c></row>`), texts), []string{"1: Ct()"}},
		"extensions":  {zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1"><v>1</v><extLst><ext><v>9</v></ext></extLst></c></row>`), texts), []string{"1: An(1)"}},
	} {
		t.Run(name, func(t *testing.T) {
			parts := c.parts
			if name == "other case" {
				parts, c.want = append(c.parts[:len(c.parts)-2:len(c.parts)-2], c.parts[len(c.parts)-1]), []string{"1: At(one) Cp(00007)"}
			}
			got, err := readAll(booktest.Zip(c.method, parts...))
			if err != nil || strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
}

// lying changes what a zip file's directory says a part unpacks to.
func lying(t testing.TB, file []byte, name string, size uint32) []byte {
	t.Helper()
	out := bytes.Clone(file)
	binary.LittleEndian.PutUint32(out[directory(t, file, name)+24:], size)
	return out
}

func TestHostile(t *testing.T) {
	was := bookfile.Most
	bookfile.Most.Texts, bookfile.Most.Parts = 4<<20, 8<<20
	defer func() { bookfile.Most = was }()
	const texts = `<sst><si><t>one</t></si></sst>`
	row := `<row r="1"><c r="A1" t="s"><v>0</v></c></row>`
	good := bookParts(sheetXML(row), texts)
	bomb := booktest.Zip(zip.Deflate, bookParts(sheetXML(row+strings.Repeat(" ", 64<<20)), texts)...)
	laughs := `<!DOCTYPE x [<!ENTITY a "ha"><!ENTITY b "&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;">]>`
	var many, merges strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&many, `<sheet name="S%d" r:id="rId1"/>`, i)
	}
	for range bookfile.MostMerges + 1 {
		merges.WriteString(`<mergeCell ref="A1"/>`)
	}
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"more than it says":                  {lying(t, bomb, "xl/worksheets/sheet1.xml", 1000), "it is damaged: what it holds does not unpack"},
		"less than it says":                  {lying(t, booktest.Zip(zip.Deflate, good...), "xl/worksheets/sheet1.xml", 4<<30-2), "it is damaged: what it holds does not unpack"},
		"a part too large":                   {booktest.Zip(zip.Deflate, with(good, "xl/styles.xml", "<styleSheet>"+strings.Repeat("<x/>", 4<<20))...), "the parts that say what it holds unpack to more than 8 MB"},
		"too many texts":                     {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row><c t="s"><v>99999999</v></c></row>`), "<sst>"+strings.Repeat("<si><t>0123456789</t></si>", 1<<20))...), "the texts its cells share take more than 4 MB of memory"},
		"an endless text":                    {booktest.Zip(zip.Deflate, bookParts(sheetXML(row), "<sst><si><t>"+strings.Repeat("x", 32<<20)+"</t></si></sst>")...), "a text in it is longer than 1 MB"},
		"an endless cell":                    {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="str"><v>`+strings.Repeat("x", 32<<20)+`</v></c></row>`), texts)...), "a text in it is longer than 1 MB"},
		"an endless comment":                 {booktest.Zip(zip.Deflate, bookParts(sheetXML(row), "<sst><!--"+strings.Repeat("x", 32<<20)+"--></sst>")...), "a text in it is longer than 1 MB"},
		"an entity in a cell":                {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="str"><v>&c;</v></c></row>`), texts)...), "XML syntax error on line 1: invalid character entity &c;"},
		"entities":                           {booktest.Zip(zip.Deflate, bookParts(sheetXML(row), laughs+`<sst><si><t>&c;</t></si></sst>`)...), "its texts can't be read: XML syntax error on line 1: invalid character entity &c;"},
		"entities in its parts":              {booktest.Zip(zip.Deflate, with(good, "xl/workbook.xml", laughs+`<workbook><sheets><sheet name="&c;" r:id="rId1"/></sheets></workbook>`)...), "its part xl/workbook.xml can't be read: XML syntax error on line 1: invalid character entity &c;"},
		"too many cells":                     {booktest.Zip(zip.Deflate, bookParts(sheetXML("<row>"+strings.Repeat("<c><v>1</v></c>", 20_000)+"</row>"), texts)...), "a row has more than 16384 cells"},
		"past the last column":               {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="XFE1"><v>1</v></c></row>`), texts)...), "a row has more than 16384 cells"},
		"no such column":                     {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="AAAAAAAAAAAAAA1"><v>1</v></c></row>`), texts)...), `a cell has the place "AAAAAAAAAAAAAA1"`},
		"no such row":                        {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="99999999999"/>`), texts)...), `a row has the number "99999999999"`},
		"below zero":                         {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="-1"/>`), texts)...), `a row has the number "-1"`},
		"thousands of sheets":                {booktest.Zip(zip.Deflate, with(good, "xl/workbook.xml", "<workbook><sheets>"+many.String()+"</sheets></workbook>")...), "it lists more than 1000 sheets"},
		"too many merges":                    {booktest.Zip(zip.Deflate, bookParts(`<worksheet><sheetData>`+row+`</sheetData><mergeCells>`+merges.String()+`</mergeCells></worksheet>`, texts)...), "it has more than a million merged cells"},
		"no such text":                       {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>5</v></c></row>`), texts)...), "a cell is the text number 5, which the workbook does not hold"},
		"a text below zero":                  {booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>-5</v></c></row>`), texts)...), `a cell is the text number "-5"`},
		"no texts at all":                    {booktest.Zip(zip.Deflate, append(good[:4:4], good[5])...), "a cell is the text number 0, which the workbook does not hold"},
		"cut inside a row":                   {booktest.Zip(zip.Deflate, bookParts(`<worksheet><sheetData><row r="1"><c r="A1"><v>1`, texts)...), "it ends inside a row"},
		"no rows":                            {booktest.Zip(zip.Deflate, bookParts(`<worksheet/>`, texts)...), "its sheet S holds no rows that can be read"},
		"a beta's":                           {booktest.Zip(zip.Deflate, with(good, "xl/workbook.xml", `<workbook xmlns="http://schemas.microsoft.com/office/excel/2006/2"><sheets><sheet name="S" r:id="rId1"/></sheets></workbook>`)...), "it was written by a beta of Excel 2007, in a format of its own that is not read"},
		"another root":                       {booktest.Zip(zip.Deflate, with(good, "xl/workbook.xml", "<html/>")...), "it is a zip file, and no workbook is in it"},
		"only a chart":                       {booktest.Zip(zip.Deflate, with(good, "xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Type="`+officeKind+`chartsheet" Target="worksheets/sheet1.xml"/></Relationships>`)...), "it holds no sheet of cells"},
		"packed otherwise":                   {otherwise(t, booktest.Zip(zip.Deflate, good...), "xl/worksheets/sheet1.xml"), "its sheet S is packed in a way that is not read"},
		"a part's password":                  {locked(booktest.Zip(zip.Deflate, good...)), "it is protected by a password. Save a copy without one, and open that"},
		"a wrong checksum":                   {changed(t, booktest.Zip(zip.Deflate, good...), "xl/worksheets/sheet1.xml"), "it is damaged: what it holds does not unpack"},
		"a wrong checksum of a stored sheet": {changed(t, booktest.Zip(zip.Store, good...), "xl/worksheets/sheet1.xml"), "it is damaged: what it holds does not unpack"},
	} {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			got, err := readAll(c.file)
			runtime.ReadMemStats(&after)
			if err == nil || err.Error() != c.want {
				t.Errorf("%.200q, %v, want %s", got, err, c.want)
			}
			if held := (after.TotalAlloc - before.TotalAlloc) >> 20; held > 700 {
				t.Errorf("it took %d MB", held)
			}
		})
	}
}

// directory is a part's place in a zip file's directory.
func directory(t testing.TB, file []byte, name string) int {
	t.Helper()
	at := bytes.LastIndex(file, []byte("PK\x01\x02"))
	for at >= 0 && !bytes.HasPrefix(file[at+46:], []byte(name)) {
		at = bytes.LastIndex(file[:at], []byte("PK\x01\x02"))
	}
	if at < 0 {
		t.Fatal("no such part")
	}
	return at
}

func otherwise(t testing.TB, file []byte, name string) []byte {
	out := bytes.Clone(file)
	binary.LittleEndian.PutUint16(out[directory(t, file, name)+10:], 14)
	return out
}

func changed(t testing.TB, file []byte, name string) []byte {
	out := bytes.Clone(file)
	out[directory(t, file, name)+16] ^= 1
	return out
}

func locked(file []byte) []byte {
	out := bytes.Clone(file)
	out[bytes.Index(out, []byte("PK\x01\x02"))+8] |= 1
	return out
}

func TestRowsOutOfOrder(t *testing.T) {
	file := booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="5"><c><v>1</v></c></row><row r="2"><c><v>2</v></c></row><row r="2"><c><v>3</v></c></row><row><c><v>4</v></c></row>`), "<sst/>")...)
	got, err := readAll(file)
	if want := "5: An(1)|2: An(2)|2: An(3)|3: An(4)"; err != nil || strings.Join(got, "|") != want {
		t.Errorf("%q, %v, want %s", got, err, want)
	}
}

// TestOnePartManySheets holds what a workbook's sheets keep to one limit, where a small file has the same part as the
// rows of many of them.
func TestOnePartManySheets(t *testing.T) {
	const sheets, merges = 40, bookfile.MostMerges / 16
	var list, merged strings.Builder
	for i := range sheets {
		fmt.Fprintf(&list, `<sheet name="S%d" r:id="rId1"/>`, i)
	}
	for i := range merges {
		fmt.Fprintf(&merged, `<mergeCell ref="A%d:B%d"/>`, i+1, i+1)
	}
	sheet := `<worksheet><sheetData><row r="1"><c r="A1"><v>1</v></c></row>` + strings.Repeat(" ", 64<<20) + `</sheetData><mergeCells>` + merged.String() + `</mergeCells></worksheet>`
	file := booktest.Zip(zip.Deflate, with(bookParts(sheet, ""), "xl/workbook.xml", "<workbook><sheets>"+list.String()+"</sheets></workbook>")...)
	src := bytes.NewReader(file)
	book, err := opened(src)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	points, idle, refused := 0, 0, 0
	for i := range book.Sheets {
		rows, err := book.Rows(i, src)
		if err != nil {
			t.Fatal(err)
		}
		if err := rows.Prepare(t.Context(), func(int64) {}); err != nil {
			t.Fatal(err)
		}
		if _, err := rows.Merges(); errors.Is(err, bookfile.ErrMerges) {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
		p, r := rows.Bytes.(*bookfile.Content).Held()
		points, idle = points+p, idle+r
	}
	if points > 2048+sheets || idle > 48 || refused != sheets-16 {
		t.Errorf("%d points, %d readers, and %d sheets refused for their merged cells", points, idle, refused)
	}
}

func TestShortest(t *testing.T) {
	for stored, want := range map[string]string{
		"19.989999999999998": "19.99", "-19.989999999999998": "-19.99", "0.10000000000000001": "0.1", "0.30000000000000004": "0.30000000000000004",
		"1.50": "1.5", "5.0": "5", "0.0": "0", "-0.0": "-0.0", "1E-3": "0.001", "1.0000000000000001E-5": "0.00001", "9.9999999999999995E-8": "1E-07", "1.0000000000000001E-7": "1.0000000000000001E-07", "2.5e+3": "2500",
		"1.2345678901234567E+19": "1.2345678901234567E+19", "1.5E+20": "1.5E+20", "123456789012345.67": "123456789012345.67",
		"42": "42", "-7": "-7", "007": "007", "9007199254740993": "9007199254740993", "12345678901234567890": "12345678901234567890",
		"19.9899999999999984": "19.9899999999999984", "0.100000000000000000": "0.100000000000000000", "1.23456789012345678901E+5": "1.23456789012345678901E+5",
		"1E-400": "1E-400", "1E+400": "1E+400", "4.9406564584124654E-324": "5E-324", "1.7976931348623157E+308": "1.7976931348623157E+308",
	} {
		t.Run(stored, func(t *testing.T) {
			rows, err := readAll(booktest.Zip(zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1"><v>`+stored+`</v></c><c r="B1" t="str"><v>`+stored+`</v></c></row>`), "")...))
			if err != nil || len(rows) != 1 || rows[0] != "1: An("+want+") Bt("+stored+")" {
				t.Fatalf("%q, %v, want %s", rows, err, want)
			}
			a, _ := strconv.ParseFloat(stored, 64)
			if b, _ := strconv.ParseFloat(want, 64); math.Float64bits(a) != math.Float64bits(b) {
				t.Errorf("%s is %v, and %s is %v", stored, a, want, b)
			}
		})
	}
}
