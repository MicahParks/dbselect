package files

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

const (
	cellFormats = `<styleSheet xmlns="m"><numFmts count="3"><numFmt numFmtId="164" formatCode="00000"/><numFmt numFmtId="165" formatCode="yyyy\-mm\-dd\ hh:mm:ss"/><numFmt numFmtId="166" formatCode="&quot;day&quot;\ 0.00"/></numFmts>` +
		`<cellStyleXfs><xf numFmtId="14"/></cellStyleXfs><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="20"/><xf numFmtId="46"/><xf numFmtId="9"/><xf numFmtId="166"/></cellXfs></styleSheet>`
	aDate, zeros, aMoment, aTime, elapsed = 1, 2, 3, 4, 5
)

type aSheet struct{ name, state, rows, after string }

// bookOf is a workbook made by hand.
func bookOf(t testing.TB, view, defined string, texts []string, sheets ...aSheet) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	put := func(name, text string) {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + text))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	const kind = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	put("_rels/.rels", `<Relationships><Relationship Id="rId1" Type="`+kind+`officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	list, relations := "", ""
	for i, s := range sheets {
		list += fmt.Sprintf(`<sheet name="%s" sheetId="%d" state="%s" r:id="rId%d"/>`, s.name, i+1, s.state, i+1)
		relations += fmt.Sprintf(`<Relationship Id="rId%d" Type="%sworksheet" Target="worksheets/sheet%d.xml"/>`, i+1, kind, i+1)
		put(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), `<worksheet xmlns="m"><dimension ref="A1"/><cols><col min="1" max="1"/></cols><sheetData>`+s.rows+`</sheetData>`+s.after+`</worksheet>`)
	}
	put("xl/workbook.xml", `<workbook xmlns="m" xmlns:r="r"><workbookPr `+view+`/><bookViews><workbookView activeTab="0"/></bookViews><sheets>`+list+`</sheets><definedNames>`+defined+`</definedNames></workbook>`)
	put("xl/_rels/workbook.xml.rels", `<Relationships>`+relations+`<Relationship Id="rId90" Type="`+kind+`styles" Target="styles.xml"/><Relationship Id="rId91" Type="`+kind+`sharedStrings" Target="/xl/sharedStrings.xml"/></Relationships>`)
	put("xl/styles.xml", cellFormats)
	put("xl/sharedStrings.xml", "<sst>"+strings.Join(texts, "")+"</sst>")
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// cell is a cell's XML: a number, with a style above zero.
func cell(at string, style int, value string) string {
	return fmt.Sprintf(`<c r="%s" s="%d"><v>%s</v></c>`, at, style, value)
}

func textCell(at, text string) string {
	return fmt.Sprintf(`<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, at, text)
}

func row(n int, cells ...string) string {
	return fmt.Sprintf(`<row r="%d">%s</row>`, n, strings.Join(cells, ""))
}

func sheetAs(f *dbselectv1.DataFile, s dbselectv1.SheetLayout_builder) *dbselectv1.DataFile {
	f.SetWorkbook(dbselectv1.WorkbookLayout_builder{Sheets: []*dbselectv1.SheetLayout{s.Build()}}.Build())
	return f
}

func TestSheet(t *testing.T) {
	header := row(1, textCell("A1", "id"), textCell("B1", "when"))
	for name, c := range map[string]struct {
		view, defined string
		texts         []string
		rows, after   string
		as            *dbselectv1.SheetLayout_builder
		columns       []string
		want          []string
		issues        []string
		facts         string
		headerRow     uint32
	}{
		"every kind of value": {
			texts: []string{`<si><t>shared &amp; kept</t></si>`, `<si><r><t>rich </t></r><r><rPr><b/></rPr><t>text</t></r><rPh sb="0" eb="1"><t>no</t></rPh></si>`, `<si><t>a_x000D_b</t></si>`},
			rows: row(1, textCell("A1", "id"), textCell("B1", "what"), textCell("C1", "when")) +
				row(2, cell("A2", 0, "1"), `<c r="B2" t="s"><v>0</v></c>`, cell("C2", aDate, "45352")) +
				row(3, cell("A3", 0, "1234.5678"), `<c r="B3" t="s"><v>1</v></c>`, cell("C3", aMoment, "45352.604166666664")) +
				row(4, cell("A4", 6, "0.05"), `<c r="B4" t="s"><v>2</v></c>`, cell("C4", aDate, "61")) +
				row(5, cell("A5", 7, "0.10000000000000001"), `<c r="B5" t="b"><v>1</v></c>`, `<c r="C5" t="d"><v>2024-03-01T14:30:00</v></c>`) +
				row(6, `<c r="A6"><f>B14+30</f><v>45291</v></c>`, `<c r="B6" t="str"><f>"x"</f><v> x </v></c>`, `<c r="C6" s="1"/>`),
			columns: []string{"id real", "what text", "when timestamp"},
			want: []string{
				"2: '1' 'shared & kept' '2024-03-01'", "3: '1234.5678' 'rich text' '2024-03-01 14:30:00'", "4: '0.05' 'a\rb' '1900-03-01'",
				"5: '0.1' 'true' '2024-03-01 14:30:00'", "6: '45291' ' x ' NULL",
			},
			facts: "A1:C6", headerRow: 1,
		},
		"times and codes": {
			rows: row(1, cell("A1", zeros, "1234"), cell("B1", aTime, "0.60416666666666663"), cell("C1", elapsed, "1.5"), cell("D1", aMoment, "0.5")) +
				row(2, cell("A2", zeros, "98765"), cell("B2", aTime, "0"), cell("C2", elapsed, "0.99999999999"), cell("D2", aMoment, "45352")),
			columns: []string{"column_1 text", "column_2 text", "column_3 text", "column_4 text"},
			want:    []string{"1: '01234' '14:30:00' '36:00:00' '12:00:00'", "2: '98765' '00:00:00' '24:00:00' '2024-03-01 00:00:00'"},
			facts:   "A1:D2",
		},
		"dates from 1904": {
			view: `date1904="1"`, rows: header + row(2, cell("A2", 0, "1"), cell("B2", aDate, "0")) + row(3, cell("A3", 0, "2"), cell("B3", aDate, "43890")),
			columns: []string{"id integer", "when date"}, want: []string{"2: '1' '1904-01-01'", "3: '2' '2024-03-01'"}, facts: "A1:B3", headerRow: 1,
		},
		"the day that never was": {
			rows:    header + row(2, cell("A2", 0, "1"), cell("B2", aDate, "59")) + row(3, cell("A3", 0, "2"), cell("B3", aDate, "60")) + row(4, cell("A4", 0, "3"), cell("B4", aDate, "-1")),
			columns: []string{"id integer", "when text"}, want: []string{"2: '1' '1900-02-28'", "3: '2' '1900-02-29'", "4: '3' '-1'"}, issues: []string{"early 2: 2, 3"}, facts: "A1:B4", headerRow: 1,
		},
		"rows and cells left out, and no numbers on them": {
			rows:    `<row><c t="inlineStr"><is><t>a</t></is></c><c t="inlineStr"><is><t>b</t></is></c></row><row/><row><c><v>1</v></c><c><v>2</v></c></row><row><c/><c><v>3</v></c></row>`,
			columns: []string{"a integer", "b integer"}, want: []string{"3: '1' '2'", "4: NULL '3'"}, facts: "A1:B4", headerRow: 1,
		},
		"a title above, and gaps": {
			rows:    row(1, textCell("B1", "Sales")) + row(3, textCell("B3", "id"), textCell("D3", "at"), textCell("C3", "n")) + row(5, cell("B5", 0, "1"), cell("D5", 0, "2")) + `<row r="6"/>` + row(9, cell("C9", 0, "4"), cell("F9", 0, "5")),
			columns: []string{"id integer", "n integer", "at integer", "column_4 text", "column_5 integer"},
			want:    []string{"5: '1' NULL '2' NULL NULL", "9: NULL '4' NULL NULL '5'"}, facts: "B3:F9", headerRow: 3,
		},
		"a range, whatever is around it": {
			rows: row(1, cell("A1", 0, "9")) + row(3, textCell("B3", "id"), textCell("C3", "n"), cell("D3", 0, "7")) + row(4, cell("A4", 0, "8"), cell("B4", 0, "1")) + row(5, cell("B5", 0, "2")) + row(6, cell("B6", 0, "3")),
			as:   &dbselectv1.SheetLayout_builder{Range: new("b3:$C$5")}, columns: []string{"id integer", "n text"}, want: []string{"4: '1' NULL", "5: '2' NULL"}, facts: "B3:C5", headerRow: 3,
		},
		"a range by its name": {
			defined: `<definedName name="Sales">S!$A$2:$A$3</definedName><definedName name="_xlnm.Print_Area">S!$A$1</definedName><definedName name="Other">T!$A$1</definedName>`,
			rows:    row(1, cell("A1", 0, "9")) + row(2, cell("A2", 0, "1")) + row(3, cell("A3", 0, "2")),
			as:      &dbselectv1.SheetLayout_builder{Range: new("sales")}, columns: []string{"column_1 integer"}, want: []string{"2: '1'", "3: '2'"}, facts: "A2:A3",
		},
		"no header by choice": {
			rows: header + row(2, cell("A2", 0, "1"), cell("B2", 0, "2")), as: &dbselectv1.SheetLayout_builder{HeaderRow: proto.Uint32(0)},
			columns: []string{"column_1 text", "column_2 text"}, want: []string{"1: 'id' 'when'", "2: '1' '2'"}, facts: "A1:B2",
		},
		"two header rows, a merged one": {
			rows:  row(1, textCell("B1", "2024"), textCell("D1", "2025")) + row(2, textCell("A2", "who"), textCell("B2", "Q1"), textCell("C2", "Q2"), textCell("D2", "Q1")) + row(3, textCell("A3", "Ann"), cell("B3", 0, "1"), cell("C3", 0, "2"), cell("D3", 0, "3")),
			after: `<mergeCells count="1"><mergeCell ref="B1:C1"/></mergeCells>`, as: &dbselectv1.SheetLayout_builder{HeaderRow: proto.Uint32(1), HeaderRows: proto.Uint32(2)},
			columns: []string{"who text", "2024 Q1 integer", "2024 Q2 integer", "2025 Q1 integer"}, want: []string{"3: 'Ann' '1' '2' '3'"}, facts: "A1:D3", headerRow: 1,
		},
		"merged cells repeated": {
			rows:  header + row(2, textCell("A2", "x"), cell("B2", 0, "1")) + row(3, `<c r="A3"/>`, cell("B3", 0, "2")) + row(4, `<c r="A4"/>`),
			after: `<mergeCells count="1"><mergeCell ref="A2:A4"/></mergeCells>`, as: &dbselectv1.SheetLayout_builder{FillMerged: proto.Bool(true)},
			columns: []string{"id text", "when integer"}, want: []string{"2: 'x' '1'", "3: 'x' '2'", "4: 'x' NULL"}, facts: "A1:B4", headerRow: 1,
		},
		"what Excel changed": {
			rows:    header + row(2, cell("A2", 0, "1234567890123460"), textCell("B2", "007")) + row(3, `<c r="A3" t="e"><v>#N/A</v></c>`, cell("B3", 0, "8")) + row(4, `<c r="A4"><f>1+1</f></c>`, cell("B4", aDate, "45352")) + row(5, textCell("B5", "3/13/2024")),
			columns: []string{"id integer", "when text"},
			want:    []string{"2: '1234567890123460' '007'", "3: NULL '8' <#N/A>", "4: NULL '2024-03-01' <not calculated>", "5: NULL '3/13/2024'"},
			issues:  []string{"rounded 1: 2", "zeros when 1: ", "date-text 1: 5", "not-calculated 1: 4", "error 1: 3"}, facts: "A1:B5", headerRow: 1,
		},
		"a sheet with nothing in it": {},
		"as LibreOffice writes it": {
			view:  `backupFile="false" showObjects="all" date1904="false"`,
			texts: []string{`<si><t xml:space="preserve">Sales of the year</t></si>`, `<si><t xml:space="preserve">id</t></si>`, `<si><t xml:space="preserve">when</t></si>`, `<si><t xml:space="preserve">twice</t></si>`},
			rows: "\n" + `<row r="1" customFormat="false" ht="12.8" hidden="false" customHeight="false" outlineLevel="0" collapsed="false"><c r="A1" s="0" t="s"><v>0</v></c><c r="B1" s="0"/><c r="C1" s="0"/></row>` +
				`<row r="2" customFormat="false" ht="12.8" hidden="false" customHeight="false" outlineLevel="0" collapsed="false"><c r="A2" s="0" t="s"><v>1</v></c><c r="B2" s="0" t="s"><v>2</v></c><c r="C2" s="0" t="s"><v>3</v></c></row>` +
				`<row r="3" customFormat="false" ht="12.8" hidden="true" customHeight="false" outlineLevel="0" collapsed="false"><c r="A3" s="0" t="n"><v>1</v></c><c r="B3" s="1" t="n"><v>45352</v></c><c r="C3" s="0" t="n"><f aca="false">A3*2</f><v>2</v></c></row>` +
				`<row r="4" customFormat="false" ht="12.8" hidden="false" customHeight="false" outlineLevel="0" collapsed="false"><c r="A4" s="0" t="n"><v>2</v></c><c r="B4" s="1" t="n"><v>45353</v></c><c r="C4" s="0" t="e"><f aca="false">1/0</f><v>#DIV/0!</v></c></row>` +
				`<row r="1048576" customFormat="false" ht="12.8" hidden="false" customHeight="false" outlineLevel="0" collapsed="false"></row>`,
			after:   `<mergeCells count="1"><mergeCell ref="A1:C1"/></mergeCells><printOptions headings="false" gridLines="false"/>`,
			columns: []string{"id integer", "when date", "twice integer"}, want: []string{"3: '1' '2024-03-01' '2'", "4: '2' '2024-03-02' NULL <#DIV/0!>"},
			issues: []string{"error 1: 4"}, facts: "A2:C4", headerRow: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := file(t, t.TempDir(), "a.xlsx", string(bookOf(t, c.view, c.defined, c.texts, aSheet{name: "S", rows: c.rows, after: c.after})))
			if c.as != nil {
				c.as.Name = new("S")
				f = sheetAs(f, *c.as)
			}
			db := open(t, f)
			columns, rows, count := table(t, db, "a")
			equal(t, "the columns", columns, c.columns)
			equal(t, "the rows", rows, c.want)
			status, err := db.OpenFile("a")
			if err != nil || status.GetError() != "" || !count.GetExact() {
				t.Fatalf("%v, %q, %v", err, status.GetError(), count)
			}
			if status.GetUnreadableRows()+status.GetShortRows()+status.GetLongRows() != 0 || c.facts != "" && status.GetReadBytes() != status.GetSize() {
				t.Errorf("its counts are of CSV: %v", status)
			}
			if status.GetSheetFacts().GetRange() != c.facts && c.facts != "" || status.GetSheet().GetHeaderRow() != c.headerRow {
				t.Errorf("read %s with the header at %d, want %s, %d", status.GetSheetFacts().GetRange(), status.GetSheet().GetHeaderRow(), c.facts, c.headerRow)
			}
			problems, err := db.FileProblems(t.Context(), "a")
			if err != nil {
				t.Fatal(err)
			}
			var issues []string
			for _, i := range status.GetIssues() {
				var at []string
				for _, p := range problems {
					if p.GetIssue() == i.GetId() {
						at = append(at, fmt.Sprint(p.GetRow()))
					}
				}
				issues = append(issues, fmt.Sprintf("%s %d: %s", i.GetId(), i.GetCount(), strings.Join(at, ", ")))
			}
			equal(t, "the issues", issues, c.issues)
		})
	}
}

func TestWorkbook(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "orders.xlsx")
	book := bookOf(t, "", "", []string{"<si><t>id</t></si>"},
		aSheet{name: "Q1", rows: row(1, `<c r="A1" t="s"><v>0</v></c>`) + row(2, cell("A2", 0, "1"))},
		aSheet{name: "Q2 &amp; more", state: "hidden", rows: row(1, `<c r="A1" t="s"><v>0</v></c>`, textCell("B1", "n")) + row(2, cell("A2", 0, "1"), cell("B2", 0, "5"))})
	if err := os.WriteFile(path, book, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, dbselectv1.DataFile_builder{Path: &path}.Build(), file(t, folder, "people.csv", "id,name\n1,Ann\n"))
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range catalog[0].GetRelations() {
		names = append(names, r.GetName())
	}
	equal(t, "the tables", names, []string{"orders_Q1", "orders_Q2 & more", "people"})
	n, err := db.Count(t.Context(), "main", "people", nil, `id IN (SELECT id FROM orders_Q1) AND 5 = (SELECT n FROM "orders_Q2 & more")`)
	if err != nil || n != 1 {
		t.Errorf("a CSV file joined to two sheets has %d rows, %v", n, err)
	}
	status, err := db.OpenFile("orders_Q2 & more")
	if f := status.GetSheetFacts(); err != nil || !f.GetHidden() || f.GetPosition() != 2 || f.GetSheets() != 2 || f.GetWorkbook() != "orders.xlsx" {
		t.Errorf("the sheet is %v, %v", f, err)
	}
	bad := bookOf(t, "", "", nil, aSheet{name: "Good", rows: row(1, cell("A1", 0, "1"))}, aSheet{name: "Bad", rows: row(1, `<c r="ZZZZ1"/>`)})
	broken := open(t, file(t, folder, "broken.xlsx", string(bad)))
	if _, rows, _ := table(t, broken, "broken_Good"); len(rows) != 1 {
		t.Errorf("the sheet beside a broken one has the rows %q", rows)
	}
	if err := broken.current.source.Tables()[1].Ready(t.Context()); err == nil {
		t.Error("the broken sheet was read to its end")
	}
	if status, err := broken.OpenFile("broken_Bad"); err != nil || status.GetError() != `a cell has the place "ZZZZ1"` {
		t.Errorf("the broken sheet: %q, %v", status.GetError(), err)
	}
	preview, err := Driver{}.PreviewFile(t.Context(), sheetAs(dbselectv1.DataFile_builder{Path: &path}.Build(), dbselectv1.SheetLayout_builder{Name: new("Q1")}), 20)
	if err != nil || len(preview.GetResult().GetRows()) != 2 || preview.GetResult().GetColumns()[0].GetName() != "A" || preview.GetResult().GetRows()[1].GetNumber() != 2 {
		t.Errorf("the preview is %v, %v", preview, err)
	}
}

func TestWorkbookRefused(t *testing.T) {
	folder := t.TempDir()
	zipped := func(parts ...string) string {
		var out bytes.Buffer
		z := zip.NewWriter(&out)
		for i := 0; i < len(parts); i += 2 {
			w, _ := z.Create(parts[i])
			_, _ = w.Write([]byte(parts[i+1]))
		}
		_ = z.Close()
		return out.String()
	}
	whole := string(bookOf(t, "", "", nil, aSheet{name: "S", rows: row(1, cell("A1", 0, "1"))}))
	for name, c := range map[string]struct{ name, text, want string }{
		"an old workbook":  {"o.xls", "\x09\x04\x06\x00\x00\x00\x10\x00\x00\x00", "it was written by Excel 4 or older, in a format that is not read. Open it in Excel or LibreOffice, save it as .xlsx, and open that"},
		"another document": {"s.odt", zipped("mimetype", "application/vnd.oasis.opendocument.text", "content.xml", "x"), "it is an OpenDocument file that is no workbook"},
		"a zip file":       {"z.zip", zipped("a.txt", "x"), "it is a zip file, and no workbook is in it"},
		"a lock file":      {"~$orders.xlsx", "x", "it is Excel's lock file for orders.xlsx"},
		"cut short":        {"c.xlsx", whole[:len(whole)-100], "it is damaged: zip: not a valid zip file"},
		"not one":          {"n.xlsx", "\x00\x01\x02", "it is not a workbook: it does not begin as one"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{file(t, folder, c.name, c.text)}})
			if err == nil || !strings.HasSuffix(err.Error(), "was not opened: "+c.want) {
				t.Errorf("%v, want %s", err, c.want)
			}
		})
	}
	// A web page's export is text, or HTML, under Excel's name.
	db := open(t, file(t, folder, "web.xls", "a\tb\n1\t2\n"))
	if status, err := db.OpenFile("web"); err != nil || status.GetNamedOtherwise() != ".xls, holds text" {
		t.Errorf("%v, %v", status, err)
	}
}

// TestSheetParallel reads sheets of many pieces: the rows are those of one read from the start, however they are parted.
func TestSheetParallel(t *testing.T) {
	const count = 60_000
	for name, c := range map[string]struct {
		between  string
		numbered bool
		every    int
	}{
		"as Excel writes it": {"", true, 1}, "on lines": {"\n  ", true, 1}, "without numbers": {"", false, 1}, "with gaps": {"", true, 7},
	} {
		t.Run(name, func(t *testing.T) {
			var rows strings.Builder
			rows.WriteString(row(1, textCell("A1", "id"), textCell("B1", "what"), textCell("C1", "n")))
			var want []string
			for i := range count {
				n := 2 + i*c.every
				at, tag := strconv.Itoa(n), fmt.Sprintf(`<row r="%d" spans="1:3">`, n)
				if !c.numbered {
					at, tag = "", "<row>"
				}
				ref := func(column string) string {
					if at == "" {
						return ""
					}
					return ` r="` + column + at + `"`
				}
				fmt.Fprintf(&rows, `%s%s<c%s><v>%d</v></c><c%s t="inlineStr"><is><t>&lt;row&gt; %d</t></is></c><c%s><v>%d.5</v></c></row>`, c.between, tag, ref("A"), i, ref("B"), i*31, ref("C"), i%13)
				want = append(want, fmt.Sprintf("%d: '%d' '<row> %d' '%d.5'", n, i, i*31, i%13))
			}
			db := open(t, file(t, t.TempDir(), "a.xlsx", string(bookOf(t, "", "", nil, aSheet{name: "S", rows: rows.String()}))))
			ctx := t.Context()
			h, release := db.hold()
			defer release()
			f, err := h.file("a")
			if err == nil {
				err = f.Ready(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			at := 0
			err = db.ExportRows(ctx, "", engine.RowsParams{Schema: "main", Name: "a"}, func(_ []*dbselectv1.ResultColumn, some []*dbselectv1.Row) error {
				for _, r := range some {
					if got := fmt.Sprintf("%d: %s", r.GetNumber(), shown(r)); got != want[at] {
						return fmt.Errorf("row %d is %s, want %s", at, got, want[at])
					}
					at++
				}
				return nil
			})
			if err != nil || at != count {
				t.Fatalf("%d rows, %v", at, err)
			}
			for _, place := range []int{0, 1, 999, 30_000, count - 1} {
				result, _, err := db.Rows(ctx, engine.RowsParams{Schema: "main", Name: "a", Offset: uint64(place), Limit: 1})
				if err != nil || len(result.GetRows()) != 1 {
					t.Fatalf("row %d: %v", place, err)
				}
				number := result.GetRows()[0].GetNumber()
				if got := fmt.Sprintf("%d: %s", number, shown(result.GetRows()[0])); got != want[place] {
					t.Errorf("row %d is %s, want %s", place, got, want[place])
				}
				if found, ok, err := db.FindRow(ctx, "a", number); err != nil || !ok || found != uint64(place) {
					t.Errorf("row %d is found at %d, %v, %v", number, found, ok, err)
				}
			}
			n, err := db.Count(ctx, "main", "a", nil, "n > 11 AND id < 26")
			if err != nil || n != 4 {
				t.Errorf("SQL counts %d, %v", n, err)
			}
		})
	}
}

func TestSheetHostile(t *testing.T) {
	header := row(1, textCell("A1", "id"), textCell("B1", "n"))
	var over, tall strings.Builder
	for range 40_000 {
		over.WriteString(`<mergeCell ref="A2:B1000000"/>`)
	}
	tall.WriteString(`<mergeCell ref="A2:A60001"/>`)
	var filled, wide strings.Builder
	filled.WriteString(header + row(2, textCell("A2", "all"), cell("B2", 0, "0")))
	for i := 3; i <= 60_001; i++ {
		filled.WriteString(row(i, cell("B"+strconv.Itoa(i), 0, strconv.Itoa(i))))
		if i%2 == 1 {
			fmt.Fprintf(&tall, `<mergeCell ref="B%d:C%d"/>`, i, i)
		}
	}
	for i := range 2001 {
		wide.WriteString(cell(bookfile.Letters(i+1)+"1", 0, "1"))
	}
	long := strings.Repeat("x", 1<<20)
	var shared strings.Builder
	for i := 1; i <= 400; i++ {
		shared.WriteString(row(i, `<c r="A`+strconv.Itoa(i)+`" t="s"><v>0</v></c>`))
	}
	fill := &dbselectv1.SheetLayout_builder{FillMerged: proto.Bool(true)}
	for name, c := range map[string]struct {
		rows, after string
		texts       []string
		as          *dbselectv1.SheetLayout_builder
		opening     string
		reading     string
		count       uint64
	}{
		"merges over one another": {rows: header + row(2, cell("A2", 0, "1")), after: over.String(), as: fill, opening: "its merged cells lie over one another"},
		"a tall merge and many":   {rows: filled.String(), after: tall.String(), as: fill, count: 60_000},
		"too many columns":        {rows: row(1, wide.String()), reading: "it has more than the 2000 columns a table is read with: choose a range of it. It has 2001"},
		"a wide row past the first": {
			rows:  filled.String() + row(70_000, wide.String()),
			count: 60_001,
		},
		"one text in many cells": {rows: shared.String(), texts: []string{"<si><t>" + long + "</t></si>"}, count: 399, reading: "these rows hold more than 256 MB: read fewer at a time"},
		"one text all over a row": {
			rows:    header + row(2, strings.Repeat(`<c t="s"><v>0</v></c>`, 100)),
			texts:   []string{"<si><t>" + long + "</t></si>"},
			reading: "The sheet can't be read past its first row: a row holds more than 64 MB.",
		},
		"a range past the header": {rows: header, as: &dbselectv1.SheetLayout_builder{Range: new("A2:B3"), HeaderRow: proto.Uint32(1)}, opening: "the header row 1 is not in the range A2:B3"},
		"no range":                {rows: header, as: &dbselectv1.SheetLayout_builder{Range: new("B3:H")}, opening: "B3:H is not a range"},
	} {
		t.Run(name, func(t *testing.T) {
			f := file(t, t.TempDir(), "a.xlsx", string(bookOf(t, "", "", c.texts, aSheet{name: "S", rows: c.rows, after: "<mergeCells>" + c.after + "</mergeCells>"})))
			if c.as != nil {
				as := *c.as
				as.Name = new("S")
				f = sheetAs(f, as)
			}
			if c.opening != "" {
				_, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{f}})
				if err == nil || !strings.HasSuffix(err.Error(), "was not opened: "+c.opening) {
					t.Errorf("%v, want %s", err, c.opening)
				}
				return
			}
			db := open(t, f)
			h, release := db.hold()
			defer release()
			table, err := h.file("a")
			if err != nil {
				t.Fatal(err)
			}
			_ = table.Ready(t.Context())
			result, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "a", Limit: 1000})
			status, _ := db.OpenFile("a")
			switch {
			case status.GetError() != "" && status.GetError() != c.reading, c.reading == "" && err != nil, c.reading != "" && status.GetError() == "" && (err == nil || !strings.Contains(err.Error(), c.reading)):
				t.Fatalf("%v, %q, want %q", err, status.GetError(), c.reading)
			case c.count > 0 && status.GetRows() != c.count:
				t.Errorf("%d rows, want %d", status.GetRows(), c.count)
			case c.as != nil && shown(result.GetRows()[999]) != "'all' '1001'" && shown(result.GetRows()[999]) != "'all' '1001' '1001'":
				t.Errorf("a merged cell's row is %s", shown(result.GetRows()[999]))
			}
		})
	}
}

// TestSheetSparse reads a long sheet of one filled column, and of one row as wide as a table may be.
func TestSheetSparse(t *testing.T) {
	const count = 20_000
	var rows, wide strings.Builder
	for i := range csvfile.MaxColumns {
		wide.WriteString(cell(bookfile.Letters(i+1)+"1", 0, "1"))
	}
	rows.WriteString(row(1, wide.String()))
	for i := 2; i <= count; i++ {
		rows.WriteString(row(i, cell("A"+strconv.Itoa(i), 0, strconv.Itoa(i))))
	}
	db := open(t, file(t, t.TempDir(), "a.xlsx", string(bookOf(t, "", "", nil, aSheet{name: "S", rows: rows.String()}))))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	n, err := db.Count(t.Context(), "main", "a", nil, "column_1 > 0 AND column_2000 IS NULL")
	runtime.ReadMemStats(&after)
	if took := (after.TotalAlloc - before.TotalAlloc) >> 20; err != nil || n != count-1 || took > 256 {
		t.Errorf("counted %d, %v, by %d MB", n, err, took)
	}
}

// FuzzSheet holds that no sheet and no way to read one breaks the table made of it.
func FuzzSheet(f *testing.F) {
	header := row(1, textCell("A1", "id"), textCell("B1", "n"))
	f.Add(header+row(2, cell("B2", 0, "1"), cell("A2", aDate, "45352")), `<mergeCells><mergeCell ref="A2:A4"/></mergeCells>`, "", uint32(1), uint32(2), true)
	f.Add(`<row/><row><c/><c t="e"><v>#N/A</v></c></row>`, "", "B2:C9", uint32(0), uint32(1), false)
	f.Add(header+row(9, cell("XFD9", zeros, "1")), "", "A:B", uint32(3), uint32(1), true)
	f.Fuzz(func(t *testing.T, rows, after, cells string, header, headers uint32, fill bool) {
		path := filepath.Join(t.TempDir(), "a.xlsx")
		if err := os.WriteFile(path, bookOf(t, "", "", []string{"<si><t>x</t></si>"}, aSheet{name: "S", rows: rows, after: after}), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, layout := range []*dbselectv1.WorkbookLayout{nil, dbselectv1.WorkbookLayout_builder{Sheets: []*dbselectv1.SheetLayout{
			dbselectv1.SheetLayout_builder{Name: new("S"), Range: &cells, HeaderRow: &header, HeaderRows: &headers, FillMerged: &fill}.Build(),
		}}.Build()} {
			_, _ = previewSheet(t.Context(), path, "", layout)
			w, err := openWorkbook(dbselectv1.DataFile_builder{Path: &path, Workbook: layout}.Build(), "", "a", func(name string) string { return name })
			if err != nil {
				continue
			}
			sheet := w.tables()[0].(*csvTable)
			_ = sheet.Ready(t.Context())
			status := sheet.status()
			total := int64(0)
			err = sheet.Each(t.Context(), filedb.Query{}, func(rows []*dbselectv1.Row) error {
				total += int64(len(rows))
				return nil
			})
			if (err == nil) != (status.Error == nil) || err == nil && total != sheet.Count() {
				t.Errorf("%d rows of %d, %v, %v", total, sheet.Count(), err, status.Error)
			}
			_, _ = sheet.issues(t.Context())
			w.close()
		}
	})
}

// TestSheetNumbers holds a number that Excel stores a hair away to the same value wherever it is read.
func TestSheetNumbers(t *testing.T) {
	db := open(t, file(t, t.TempDir(), "a.xlsx", string(bookOf(t, "", "", nil, aSheet{name: "S", rows: row(1, textCell("A1", "price")) +
		row(2, cell("A2", 0, "20.5")) + row(3, cell("A3", 0, "19.989999999999998")) + row(4, cell("A4", 0, "1E-3"))}))))
	columns, rows, _ := table(t, db, "a")
	equal(t, "the columns", columns, []string{"price real"})
	equal(t, "the rows", rows, []string{"2: '20.5'", "3: '19.99'", "4: '0.001'"})
	for name, where := range map[string]string{
		"a filter": `price = 19.99`, "as text": `CAST(price AS TEXT) = '19.99'`, "between": `price > 19.98 AND price < 20`, "a small one": `price = 0.001`,
	} {
		t.Run(name, func(t *testing.T) {
			if n, err := db.Count(t.Context(), "main", "a", nil, where); err != nil || n != 1 {
				t.Errorf("%s keeps %d rows, %v", where, n, err)
			}
		})
	}
}

// TestFormats opens workbooks that are not .xlsx, which LibreOffice saved of one sheet.
func TestFormats(t *testing.T) {
	for name, password := range map[string]string{
		"../../xlsfile/testdata/sample.xls": "", "../../xlsfile/testdata/locked.xls": "sekret", "../../odsfile/testdata/sample.ods": "", "../../odsfile/testdata/locked.ods": "sekret", "../../odsfile/testdata/locked-whole.ods": "sekret",
	} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			path, err := filepath.Abs(name)
			if err != nil {
				t.Fatal(err)
			}
			files := []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}
			if password != "" {
				if _, err := (Driver{}).Open(t.Context(), engine.Params{Files: files}); err == nil || !strings.HasSuffix(err.Error(), "it is protected by a password") {
					t.Errorf("without a password: %v", err)
				}
			}
			opened, err := Driver{}.Open(t.Context(), engine.Params{Files: files, FilePasswords: map[string]string{path: password}})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			db := opened.(*DB)
			base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
			if _, rows, _ := table(t, db, base+"_Orders"); len(rows) != 6 {
				t.Errorf("the rows are %q", rows)
			}
			n, err := db.Count(t.Context(), "main", base+"_Orders", nil, `price > 1000 AND day = '2024-03-01' AND at > '2024-03-01 14:00:00' AND zip = '01234'`)
			if err != nil || n != 1 {
				t.Errorf("%d rows, %v", n, err)
			}
		})
	}
}
