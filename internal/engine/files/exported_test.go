package files

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// exportedStyles are the ones the app's own .xlsx export writes, but for its fonts.
const exportedStyles = `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts count="5"><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/><numFmt numFmtId="165" formatCode="yyyy-mm-dd hh:mm:ss"/><numFmt numFmtId="166" formatCode="yyyy-mm-dd hh:mm:ss.000"/><numFmt numFmtId="167" formatCode="hh:mm:ss"/><numFmt numFmtId="168" formatCode="hh:mm:ss.000"/></numFmts>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="7"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/><xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="165" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="166" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="167" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="168" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs></styleSheet>`

// TestExported reads what the app's own exports write: every value comes back as it was, a fraction of a second with
// the zeros of its format.
func TestExported(t *testing.T) {
	text := func(at, value string) string {
		return fmt.Sprintf(`<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, at, value)
	}
	number := func(at, style, value string) string {
		if style != "" {
			style = ` s="` + style + `"`
		}
		return fmt.Sprintf(`<c r="%s"%s><v>%s</v></c>`, at, style, value)
	}
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	header := ""
	for i, name := range []string{"number", "text &lt;&amp;&gt;", "id", "date", "timestamp", "timestamptz", "time", "escape"} {
		header += strings.Replace(text(string(rune('A'+i))+"1", name), " t=", ` s="1" t=`, 1)
	}
	sheet := head + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols><col min="1" max="1" width="8" customWidth="1"/></cols><sheetData>` +
		`<row r="1">` + header + `</row>` +
		`<row r="2">` + number("A2", "", "42") + text("B2", "plain") + text("C2", "9007199254740993") + number("D2", "2", "46352") + number("E2", "3", "36526.5") + text("F2", "2000-01-01 12:00:00+00") + number("G2", "5", "0.75") + text("H2", "_x005F_x0041_") + `</row>` +
		`<row r="3">` + number("A3", "", "-0.5") + text("B3", "tab\tand\nnewline") + number("C3", "", "123456789012345") + number("D3", "2", "36525") + number("E3", "3", "36526.25") + number("G3", "6", "0.000005787037037037037") + text("H3", "a_x0001_b") + `</row>` +
		`<row r="4"></row><row r="5">` + number("A5", "", "1500") + text("B5", "") + number("E5", "4", "36525.999994212965") + number("G5", "5", "0.999988425925926") + text("H5", "_x005F_x005F_") + `</row></sheetData></worksheet>`
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	const kind = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	for _, p := range [][2]string{
		{"[Content_Types].xml", head + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`},
		{"_rels/.rels", head + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + kind + `officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", head + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><fileVersion appName="dbSelect"/><sheets><sheet name="shop.orders" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", head + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + kind + `worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="` + kind + `styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", head + exportedStyles},
		{"xl/worksheets/sheet1.xml", sheet},
	} {
		w, err := z.Create(p[0])
		if err == nil {
			_, err = w.Write([]byte(p[1]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		file, text string
		columns    []string
		rows       []string
	}{
		"a workbook": {
			file: "a.xlsx", text: out.String(),
			columns: []string{"number real", "text <&> text", "id text", "date date", "timestamp timestamp", "timestamptz timestamp", "time text", "escape text"},
			rows: []string{
				"2: '42' 'plain' '9007199254740993' '2026-11-26' '2000-01-01 12:00:00' '2000-01-01 12:00:00+00' '18:00:00' '_x0041_'",
				"3: '-0.5' 'tab\tand\nnewline' '123456789012345' '1999-12-31' '2000-01-01 06:00:00' NULL '00:00:00.500' 'a\x01b'",
				"4: NULL NULL NULL NULL NULL NULL NULL NULL",
				"5: '1500' '' NULL NULL '1999-12-31 23:59:59.500' NULL '23:59:59' '_x005F_'",
			},
		},
		"JSON": {
			file: "a.json", text: "[\n  {\n    \"id\": \"9007199254740993\",\n    \"name\": \"a\\\"b\\n\u00e9\",\n    \"price\": \"1.50\"\n  },\n  {\n    \"id\": \"2\",\n    \"name\": null,\n    \"price\": \"\"\n  }\n]",
			columns: []string{"id text", "name text", "price text"},
			rows:    []string{"1: '9007199254740993' 'a\"b\n\u00e9' '1.50'", "2: '2' NULL ''"},
		},
		"documents": {
			file: "b.json", text: "[\n  {\"_id\": {\"$oid\": \"65a1\"}, \"n\": 1.50, \"tags\": [\"a\",\"b\"], \"at\": {\"$date\": \"2024-01-02T03:04:05Z\"}},\n  {\"_id\": {\"$oid\": \"65a2\"}, \"n\": 9007199254740993}\n]\n",
			columns: []string{"_id json", "n real", "tags json", "at json"},
			rows: []string{
				`1: '{"$oid":"65a1"}' '1.50' '["a","b"]' '{"$date":"2024-01-02T03:04:05Z"}'`,
				`2: '{"$oid":"65a2"}' '9007199254740993' none none`,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := open(t, file(t, t.TempDir(), c.file, c.text))
			columns, rows, _ := table(t, db, strings.TrimSuffix(strings.TrimSuffix(c.file, ".xlsx"), ".json"))
			equal(t, "the columns", columns, c.columns)
			equal(t, "the rows", rows, c.rows)
		})
	}
}
