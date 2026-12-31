package xlsxfile

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const officeKind = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"

type part struct{ name, text string }

func zipOf(t testing.TB, method uint16, parts ...part) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, p := range parts {
		w, err := z.CreateHeader(&zip.FileHeader{Name: p.name, Method: method})
		if err == nil {
			_, err = w.Write([]byte(p.text))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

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
		if p.name != name {
			out = append(out, p)
		}
	}
	return append(out, part{name, text})
}

// backslashed names parts as some programs do.
func backslashed(parts []part) []part {
	out := slices.Clone(parts)
	for i := range out {
		out[i].name = strings.ReplaceAll(out[i].name, "/", `\`)
	}
	return out
}

// readAll is every row of a workbook's first sheet, as text.
func readAll(file []byte) (out []string, err error) {
	b, err := Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return nil, err
	}
	defer b.Close()
	rows, err := b.Rows(0, bytes.NewReader(file))
	if err != nil {
		return nil, err
	}
	if err := rows.Prepare(context.Background(), func(int64) {}); err != nil {
		return nil, err
	}
	err = rows.Walk(context.Background(), func(row *Row) bool {
		out = append(out, rowText(row))
		return true
	})
	if err == nil {
		_, err = rows.Merges()
	}
	return out, err
}

var kindNames = map[Kind]string{Text: "t", Number: "n", Padded: "p", Bool: "b", Error: "e", Date: "d", Moment: "m", Time: "c", Uncalculated: "?"}

func rowText(row *Row) string {
	text := fmt.Sprintf("%d:", row.Number)
	for _, c := range row.Cells {
		text += fmt.Sprintf(" %s%s(%s)", Letters(c.Column), kindNames[c.Kind], c.Text)
	}
	return text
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
			got, err := readAll(zipOf(t, c.method, parts...))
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
	was, parts := textBytes, partsBytes
	textBytes, partsBytes = 4<<20, 8<<20
	defer func() { textBytes, partsBytes = was, parts }()
	const texts = `<sst><si><t>one</t></si></sst>`
	row := `<row r="1"><c r="A1" t="s"><v>0</v></c></row>`
	good := bookParts(sheetXML(row), texts)
	bomb := zipOf(t, zip.Deflate, bookParts(sheetXML(row+strings.Repeat(" ", 64<<20)), texts)...)
	laughs := `<!DOCTYPE x [<!ENTITY a "ha"><!ENTITY b "&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;">]>`
	var many, merges strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&many, `<sheet name="S%d" r:id="rId1"/>`, i)
	}
	for range mostMerges + 1 {
		merges.WriteString(`<mergeCell ref="A1"/>`)
	}
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"more than it says":                  {lying(t, bomb, "xl/worksheets/sheet1.xml", 1000), "it is damaged: what it holds does not unpack"},
		"less than it says":                  {lying(t, zipOf(t, zip.Deflate, good...), "xl/worksheets/sheet1.xml", 4<<30-2), "it is damaged: what it holds does not unpack"},
		"a part too large":                   {zipOf(t, zip.Deflate, with(good, "xl/styles.xml", "<styleSheet>"+strings.Repeat("<x/>", 4<<20))...), "the parts that say what it holds unpack to more than 8 MB"},
		"too many texts":                     {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row><c t="s"><v>99999999</v></c></row>`), "<sst>"+strings.Repeat("<si><t>0123456789</t></si>", 1<<20))...), "the texts its cells share take more than 4 MB of memory"},
		"an endless text":                    {zipOf(t, zip.Deflate, bookParts(sheetXML(row), "<sst><si><t>"+strings.Repeat("x", 32<<20)+"</t></si></sst>")...), "a text in it is longer than 1 MB"},
		"an endless cell":                    {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="str"><v>`+strings.Repeat("x", 32<<20)+`</v></c></row>`), texts)...), "a text in it is longer than 1 MB"},
		"an endless comment":                 {zipOf(t, zip.Deflate, bookParts(sheetXML(row), "<sst><!--"+strings.Repeat("x", 32<<20)+"--></sst>")...), "a text in it is longer than 1 MB"},
		"an entity in a cell":                {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="str"><v>&c;</v></c></row>`), texts)...), "XML syntax error on line 1: invalid character entity &c;"},
		"entities":                           {zipOf(t, zip.Deflate, bookParts(sheetXML(row), laughs+`<sst><si><t>&c;</t></si></sst>`)...), "its texts can't be read: XML syntax error on line 1: invalid character entity &c;"},
		"entities in its parts":              {zipOf(t, zip.Deflate, with(good, "xl/workbook.xml", laughs+`<workbook><sheets><sheet name="&c;" r:id="rId1"/></sheets></workbook>`)...), "its part xl/workbook.xml can't be read: XML syntax error on line 1: invalid character entity &c;"},
		"too many cells":                     {zipOf(t, zip.Deflate, bookParts(sheetXML("<row>"+strings.Repeat("<c><v>1</v></c>", 20_000)+"</row>"), texts)...), "a row has more than 16384 cells"},
		"past the last column":               {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="XFE1"><v>1</v></c></row>`), texts)...), "a row has more than 16384 cells"},
		"no such column":                     {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="AAAAAAAAAAAAAA1"><v>1</v></c></row>`), texts)...), `a cell has the place "AAAAAAAAAAAAAA1"`},
		"no such row":                        {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="99999999999"/>`), texts)...), `a row has the number "99999999999"`},
		"below zero":                         {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="-1"/>`), texts)...), `a row has the number "-1"`},
		"thousands of sheets":                {zipOf(t, zip.Deflate, with(good, "xl/workbook.xml", "<workbook><sheets>"+many.String()+"</sheets></workbook>")...), "it lists more than 1000 sheets"},
		"too many merges":                    {zipOf(t, zip.Deflate, bookParts(`<worksheet><sheetData>`+row+`</sheetData><mergeCells>`+merges.String()+`</mergeCells></worksheet>`, texts)...), "it has more than a million merged cells"},
		"no such text":                       {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>5</v></c></row>`), texts)...), "a cell is the text number 5, which the workbook does not hold"},
		"a text below zero":                  {zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1" t="s"><v>-5</v></c></row>`), texts)...), `a cell is the text number "-5"`},
		"no texts at all":                    {zipOf(t, zip.Deflate, append(good[:4:4], good[5])...), "a cell is the text number 0, which the workbook does not hold"},
		"cut inside a row":                   {zipOf(t, zip.Deflate, bookParts(`<worksheet><sheetData><row r="1"><c r="A1"><v>1`, texts)...), "it ends inside a row"},
		"no rows":                            {zipOf(t, zip.Deflate, bookParts(`<worksheet/>`, texts)...), "its sheet S holds no rows that can be read"},
		"a beta's":                           {zipOf(t, zip.Deflate, with(good, "xl/workbook.xml", `<workbook xmlns="http://schemas.microsoft.com/office/excel/2006/2"><sheets><sheet name="S" r:id="rId1"/></sheets></workbook>`)...), "it was written by a beta of Excel 2007, in a format of its own that is not read"},
		"another root":                       {zipOf(t, zip.Deflate, with(good, "xl/workbook.xml", "<html/>")...), "it is a zip file, and no Excel workbook is in it"},
		"only a chart":                       {zipOf(t, zip.Deflate, with(good, "xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Type="`+officeKind+`chartsheet" Target="worksheets/sheet1.xml"/></Relationships>`)...), "it holds no sheet of cells"},
		"packed otherwise":                   {otherwise(t, zipOf(t, zip.Deflate, good...), "xl/worksheets/sheet1.xml"), "its sheet S is packed in a way that is not read"},
		"a part's password":                  {locked(zipOf(t, zip.Deflate, good...)), "it is protected by a password. Save a copy without one, and open that"},
		"a wrong checksum":                   {changed(t, zipOf(t, zip.Deflate, good...), "xl/worksheets/sheet1.xml"), "it is damaged: what it holds does not unpack"},
		"a wrong checksum of a stored sheet": {changed(t, zipOf(t, zip.Store, good...), "xl/worksheets/sheet1.xml"), "it is damaged: what it holds does not unpack"},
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
	file := zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="5"><c><v>1</v></c></row><row r="2"><c><v>2</v></c></row><row r="2"><c><v>3</v></c></row><row><c><v>4</v></c></row>`), "<sst/>")...)
	got, err := readAll(file)
	if want := "5: An(1)|2: An(2)|2: An(3)|3: An(4)"; err != nil || strings.Join(got, "|") != want {
		t.Errorf("%q, %v, want %s", got, err, want)
	}
}

func TestParseRange(t *testing.T) {
	for text, want := range map[string]Range{
		"B3:H1204": {2, 3, 8, 1204}, "$B$3:$H$40": {2, 3, 8, 40}, "h40:b3": {2, 3, 8, 40}, "B3": {2, 3, 2, 3}, " A1 ": {1, 1, 1, 1},
		"B:H": {2, 1, 8, MostRows}, "3:20": {1, 3, MostColumns, 20}, "XFD1:XFD2": {MostColumns, 1, MostColumns, 2},
		"": {}, "B": {}, "3": {}, "B3:H": {}, "B3:H-1": {}, "B0:C2": {}, "XFE1": {}, "A1:B2:C3": {}, "A+1": {}, "A1:B99999999999999999999": {}, "Q1!A1": {}, "é1": {},
	} {
		got, err := ParseRange(text)
		if got != want || (err == nil) != (want != Range{}) {
			t.Errorf("%q is %v, %v, want %v", text, got, err, want)
		}
	}
	if got := (Range{Left: 27, Top: 1, Right: 703, Bottom: 9}).String(); got != "AA1:AAA9" {
		t.Error(got)
	}
}

func TestCutSheet(t *testing.T) {
	for text, want := range map[string][2]string{
		"Q1!$A$1:$B$2": {"Q1", "$A$1:$B$2"}, "'Q1 sales'!A1": {"Q1 sales", "A1"}, "'It''s'!B2": {"It's", "B2"},
		"'open": {}, "'a'": {}, "'": {}, "": {}, "A1": {}, "''!A1": {"", "A1"},
	} {
		sheet, cells, ok := cutSheet(text)
		if !ok {
			sheet, cells = "", ""
		}
		if ok != (want[1] != "") || sheet != want[0] || cells != want[1] {
			t.Errorf("%q is %q, %q, %v, want %q", text, sheet, cells, ok, want)
		}
	}
}

func TestParseFormat(t *testing.T) {
	date, clock, both, elapsed := Format{Date: true}, Format{Time: true}, Format{Date: true, Time: true}, Format{Time: true, Elapsed: true}
	for code, want := range map[string]Format{
		"General": {}, "": {}, "@": {}, "0.00": {}, "#,##0": {}, "0%": {}, "0": {}, "0.00E+00": {}, `"day" 0`: {}, `[Red]0.00;[Blue]-0.00`: {}, `0.0"m"`: {}, `0\m`: {}, `_-* #,##0.00_-`: {},
		"[$-409]#,##0": {}, `[>=100]0;0.0`: {}, "# ?/?": {},
		"m/d/yyyy": date, "yyyy-mm-dd": date, "mmm": date, "mmmm yy": date, "[$-409]d mmmm yyyy;@": date, `yyyy"年"m"月"d"日"`: date, `[Red]dd\.mm\.yy`: date, "MM/DD": date, "[Black]m": date,
		"h:mm": clock, "hh:mm:ss.000": clock, "mm:ss": clock, "h:mm AM/PM": clock, "s": clock, `h"h "mm`: clock, "hmm": clock,
		"m/d/yy h:mm": both, `yyyy\-mm\-dd\ hh:mm:ss`: both, `d.m.yyyy h:mm;@`: both, `yyyy-mm-dd"T"hh:mm`: both,
		"[h]:mm:ss": elapsed, "[mm]:ss": elapsed, "[ss]": elapsed,
		"00000": {Zeros: "00000"}, "000-00-0000": {Zeros: "000-00-0000"}, `00000\-0000`: {Zeros: "00000-0000"}, "00000;-00000": {Zeros: "00000"}, `"x"000`: {},
		`"open`: {}, "[open": {}, `\`: {}, strings.Repeat("0", 5000): {}, strings.Repeat("0", 100): {},
	} {
		if got := ParseFormat(code); got != want {
			t.Errorf("%.40q is %+v, want %+v", code, got, want)
		}
	}
}

func TestMoment(t *testing.T) {
	date, clock, both, elapsed := Format{Date: true}, Format{Time: true}, Format{Date: true, Time: true}, Format{Time: true, Elapsed: true}
	for name, c := range map[string]struct {
		format Format
		number float64
		mac    bool
		want   string
	}{
		"the first day":      {date, 1, false, "1900-01-01"},
		"28 February":        {date, 59, false, "1900-02-28"},
		"never was":          {date, 60, false, "1900-02-29"},
		"1 March":            {date, 61, false, "1900-03-01"},
		"the last day":       {date, 2958465, false, "9999-12-31"},
		"past it":            {date, 2958466, false, ""},
		"below zero":         {date, -1, false, ""},
		"no day":             {date, 0, false, ""},
		"no day of 1904":     {date, 0, true, "1904-01-01"},
		"1904":               {date, 1, true, "1904-01-02"},
		"a time":             {clock, 0.75, false, "18:00:00"},
		"a time of 1904":     {clock, 0.75, true, "18:00:00"},
		"milliseconds":       {clock, 0.5 + 0.007/86400, false, "12:00:00.007"},
		"rounded up":         {both, 45351.9999999999, false, "2024-03-01 00:00:00"},
		"a time in a date":   {date, 45352.5, false, "2024-03-01 12:00:00"},
		"more than a day":    {elapsed, 2.5, false, "60:00:00"},
		"a day by the clock": {clock, 45352.25, false, "2024-03-01 06:00:00"},
	} {
		if got, _, ok := c.format.Moment(c.number, c.mac); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestPad(t *testing.T) {
	for name, c := range map[string]struct{ zeros, number, want string }{
		"a code": {"00000", "501", "00501"}, "a long one": {"000", "12345", "12345"}, "with dashes": {"000-00-0000", "12345678", "012-34-5678"},
		"longer than its dashes": {"00-00", "1234567", "12345-67"}, "a fraction": {"00000", "1.5", ""}, "below zero": {"00000", "-5", ""}, "none": {"", "5", ""},
	} {
		if got, ok := (Format{Zeros: c.zeros}).Pad([]byte(c.number)); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// TestOnePartManySheets holds what a workbook's sheets keep to one limit, where a small file has the same part as the
// rows of many of them.
func TestOnePartManySheets(t *testing.T) {
	const sheets, merges = 40, mostMerges / 16
	var list, merged strings.Builder
	for i := range sheets {
		fmt.Fprintf(&list, `<sheet name="S%d" r:id="rId1"/>`, i)
	}
	for i := range merges {
		fmt.Fprintf(&merged, `<mergeCell ref="A%d:B%d"/>`, i+1, i+1)
	}
	sheet := `<worksheet><sheetData><row r="1"><c r="A1"><v>1</v></c></row>` + strings.Repeat(" ", 64<<20) + `</sheetData><mergeCells>` + merged.String() + `</mergeCells></worksheet>`
	file := zipOf(t, zip.Deflate, with(bookParts(sheet, ""), "xl/workbook.xml", "<workbook><sheets>"+list.String()+"</sheets></workbook>")...)
	src := bytes.NewReader(file)
	book, err := Open(src, src.Size())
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
		if _, err := rows.Merges(); err == errMerges {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
		points, idle = points+len(rows.packed.points), idle+len(rows.packed.idle)
	}
	if points > mostPoints+sheets || idle > max(idleReaders, sheets) || refused != sheets-16 {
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
			rows, err := readAll(zipOf(t, zip.Deflate, bookParts(sheetXML(`<row r="1"><c r="A1"><v>`+stored+`</v></c><c r="B1" t="str"><v>`+stored+`</v></c></row>`), "")...))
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
