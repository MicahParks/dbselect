package editbook

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// measured is how many of the first rows a column's width is taken from, and widest the most of it.
	measured = 500
	widest   = 50
	// version is of the hidden sheet: a later one is not read.
	version = 1
	// chunk is how much of the hidden sheet's head a cell holds.
	chunk = 30_000

	recordNote = "dbSelect keeps the rows here as they were exported, to tell what is edited. Leave this sheet as it is."
)

// The styles of a cell, by their places in cellXfs. A column of the key has its own, keyStyles later.
const (
	styleGeneral = iota
	styleHeader
	styleText
	styleDate
	styleMoment
	styleMomentFraction
	styleTime
	styleTimeFraction
	keyStyles
)

var formats = [keyStyles]string{styleText: "@", styleDate: "yyyy-mm-dd", styleMoment: "yyyy-mm-dd hh:mm:ss", styleMomentFraction: "yyyy-mm-dd hh:mm:ss.000", styleTime: "hh:mm:ss", styleTimeFraction: "hh:mm:ss.000"}

// styleOf is how a column's cells are shown before one is filled.
func styleOf(kind engine.DataKind) int {
	switch kind {
	case engine.KindNumber, engine.KindFloat, engine.KindBool:
		return styleGeneral
	case engine.KindDate:
		return styleDate
	case engine.KindTimestamp:
		return styleMoment
	case engine.KindTime:
		return styleTime
	}
	// Excel makes no number and no date of what is typed into a cell of text.
	return styleText
}

func (f form) style() int {
	switch f.kind {
	case bookfile.Date:
		return styleDate
	case bookfile.Moment:
		if f.fraction {
			return styleMomentFraction
		}
		return styleMoment
	case bookfile.Time:
		if f.fraction {
			return styleTimeFraction
		}
		return styleTime
	case bookfile.Text:
		return styleText
	}
	return styleGeneral
}

// Writer writes one table's rows as a workbook.
type Writer struct {
	of    Table
	zip   *zip.Writer
	sheet io.Writer
	// waiting are the first rows, until the columns' widths are known.
	waiting [][][]byte
	begun   bool
	rows    int
	buf     bytes.Buffer

	record packed
	sum    hash.Hash
	// bytes are the values', and kept what the hidden sheet has of them.
	bytes, kept int64
}

// packed is a part of the workbook that is written after the one whose rows come at once with its own.
type packed struct {
	out  bytes.Buffer
	to   *flate.Writer
	crc  hash.Hash32
	size uint64
	buf  bytes.Buffer
}

func (p *packed) flush() error {
	p.size += uint64(p.buf.Len())
	_, _ = p.crc.Write(p.buf.Bytes())
	_, err := p.to.Write(p.buf.Bytes())
	p.buf.Reset()
	return err
}

// NewWriter begins a workbook of a table's rows, each with a value for each of the table's columns.
func NewWriter(to io.Writer, of Table) (*Writer, error) {
	switch {
	case len(of.Columns) == 0:
		return nil, errors.New("the table has no column a sheet can hold")
	case len(of.Columns) >= bookfile.MostColumns:
		return nil, fmt.Errorf("an Excel sheet holds %d columns", bookfile.MostColumns)
	}
	w := &Writer{of: of, zip: zip.NewWriter(to), sum: sha256.New()}
	w.record.crc = crc32.NewIEEE()
	w.record.to, _ = flate.NewWriter(&w.record.out, flate.DefaultCompression)
	head, err := json.Marshal(of)
	if err != nil {
		return nil, err
	}
	w.sum.Write(head)
	b := &w.record.buf
	b.WriteString(declaration + `<worksheet xmlns="` + spreadsheet + `"><cols><col min="1" max="1" width="24" customWidth="1"/></cols><sheetData>`)
	b.WriteString(`<row r="1">`)
	textCell(b, "A1", 0, recordNote)
	b.WriteString(`</row><row r="2">`)
	numberCell(b, "A2", 0, version)
	for i := 0; len(head) > 0; i++ {
		n := min(chunk, len(head))
		for n < len(head) && !utf8.RuneStart(head[n]) {
			n--
		}
		textCell(b, bookfile.Letters(i+2)+"2", 0, string(head[:n]))
		head = head[n:]
	}
	b.WriteString(`</row>`)
	return w, w.record.flush()
}

// recordHead is how many rows of the hidden sheet come before the exported ones.
const recordHead = 2

// Row adds a row, whose values it does not keep: a KindBytes' as \x and its hex.
func (w *Writer) Row(values [][]byte) error {
	if w.Rows() >= MostRows {
		return ErrRows
	}
	if (w.Rows()+1)*len(values) > mostCells {
		return ErrCells
	}
	for _, v := range values {
		w.bytes += int64(len(v))
	}
	if w.bytes > mostBytes {
		return ErrBytes
	}
	if !w.begun {
		own := make([][]byte, len(values))
		for i, v := range values {
			if v != nil {
				own[i] = append([]byte{}, v...)
			}
		}
		if w.waiting = append(w.waiting, own); len(w.waiting) < measured {
			return nil
		}
		return w.begin()
	}
	return w.write(values)
}

func (w *Writer) begin() error {
	w.begun = true
	var err error
	if w.sheet, err = w.zip.Create("xl/worksheets/sheet1.xml"); err != nil {
		return err
	}
	b := &w.buf
	b.WriteString(declaration + `<worksheet xmlns="` + spreadsheet + `"><sheetViews><sheetView tabSelected="1" workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>`)
	for i, c := range w.of.Columns {
		wide := len([]rune(c.Name)) + 4
		for _, row := range w.waiting {
			if row[i] != nil {
				wide = max(wide, shown(formOf(c.Kind, string(row[i]))))
			}
		}
		fmt.Fprintf(b, `<col min="%d" max="%d" width="%d" style="%d" customWidth="1"/>`, i+1, i+1, min(wide, widest)+2, styled(styleOf(c.Kind), c.Key))
	}
	n := len(w.of.Columns) + 1
	fmt.Fprintf(b, `<col min="%d" max="%d" width="12" hidden="1" customWidth="1"/></cols><sheetData><row r="1">`, n, n)
	for i, c := range w.of.Columns {
		textCell(b, bookfile.Letters(i+1)+"1", styled(styleHeader, c.Key), c.Name)
	}
	textCell(b, bookfile.Letters(n)+"1", styleHeader, MarkColumn)
	b.WriteString(`</row>`)
	for _, row := range w.waiting {
		if err := w.write(row); err != nil {
			return err
		}
	}
	w.waiting = nil
	return nil
}

func styled(style int, key bool) int {
	if key {
		return style + keyStyles
	}
	return style
}

// shown is how many characters a cell shows of its value: a time's its format's, a text's its longest line.
func shown(f form) int {
	switch f.kind {
	case bookfile.Number:
		return len(strconv.FormatFloat(f.number, 'g', bookfile.ExactDigits, 64))
	case bookfile.Text, bookfile.Bool:
		longest := 0
		for line := range strings.SplitSeq(f.text, "\n") {
			longest = max(longest, utf8.RuneCountInString(line))
		}
		return longest
	}
	return len(formats[f.style()])
}

func (w *Writer) write(values [][]byte) error {
	w.rows++
	b, r := &w.buf, &w.record.buf
	line, held := strconv.Itoa(w.rows+1), strconv.Itoa(w.rows+recordHead)
	b.WriteString(`<row r="` + line + `">`)
	r.WriteString(`<row r="` + held + `">`)
	numberCell(r, "A"+held, 0, float64(w.rows))
	for i, c := range w.of.Columns {
		v := values[i]
		kept := ""
		if v != nil {
			kept = encode(c.Kind, v)
			textCell(r, bookfile.Letters(i+2)+held, 0, kept)
			at, f := bookfile.Letters(i+1)+line, formOf(c.Kind, string(v))
			switch f.kind {
			case bookfile.Text:
				textCell(b, at, styled(styleText, c.Key), f.text)
			case bookfile.Bool:
				b.WriteString(`<c r="` + at + `" s="` + strconv.Itoa(styled(styleGeneral, c.Key)) + `" t="b"><v>` + map[string]string{"true": "1", "false": "0"}[f.text] + `</v></c>`)
			default:
				numberCell(b, at, styled(f.style(), c.Key), f.number)
			}
		}
		hashed(w.sum, kept)
		if kept != "" {
			w.kept += keptSize(kept)
		}
	}
	if w.kept > mostKept {
		return ErrBytes
	}
	numberCell(b, bookfile.Letters(len(w.of.Columns)+1)+line, 0, float64(w.rows))
	b.WriteString(`</row>`)
	r.WriteString(`</row>`)
	if r.Len() > 64<<10 {
		if err := w.record.flush(); err != nil {
			return err
		}
	}
	if b.Len() > 64<<10 {
		return w.flush()
	}
	return nil
}

// hashed adds a cell of the hidden sheet to its digest.
func hashed(sum hash.Hash, kept string) {
	var n [8]byte
	binary.LittleEndian.PutUint64(n[:], uint64(len(kept)))
	sum.Write(n[:])
	_, _ = io.WriteString(sum, kept)
}

func (w *Writer) flush() error {
	_, err := w.sheet.Write(w.buf.Bytes())
	w.buf.Reset()
	return err
}

// Rows is how many are written.
func (w *Writer) Rows() int { return w.rows + len(w.waiting) }

// End writes what follows the last row.
func (w *Writer) End() error {
	if !w.begun {
		if err := w.begin(); err != nil {
			return err
		}
	}
	all := "A1:" + bookfile.Letters(len(w.of.Columns)+1) + strconv.Itoa(w.rows+1)
	w.buf.WriteString(`</sheetData><autoFilter ref="` + all + `"/><ignoredErrors><ignoredError sqref="` + all + `" numberStoredAsText="1"/></ignoredErrors></worksheet>`)
	if err := w.flush(); err != nil {
		return err
	}
	last := strconv.Itoa(w.rows + recordHead + 1)
	r := &w.record.buf
	r.WriteString(`<row r="` + last + `">`)
	textCell(r, "A"+last, 0, "end")
	numberCell(r, "B"+last, 0, float64(w.rows))
	textCell(r, "C"+last, 0, hex.EncodeToString(w.sum.Sum(nil)))
	r.WriteString(`</row></sheetData></worksheet>`)
	if err := w.record.flush(); err != nil {
		return err
	}
	if err := w.record.to.Close(); err != nil {
		return err
	}
	to, err := w.zip.CreateRaw(&zip.FileHeader{
		Name: "xl/worksheets/sheet2.xml", Method: zip.Deflate, CRC32: w.record.crc.Sum32(),
		CompressedSize64: uint64(w.record.out.Len()), UncompressedSize64: w.record.size,
	})
	if err != nil {
		return err
	}
	if _, err := to.Write(w.record.out.Bytes()); err != nil {
		return err
	}
	name := SheetName(w.of.Name)
	quoted := "'" + strings.ReplaceAll(name, "'", "''") + "'!$A$1:$" + bookfile.Letters(len(w.of.Columns)+1) + "$" + strconv.Itoa(w.rows+1)
	for _, part := range [][2]string{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rootRelations},
		{"xl/_rels/workbook.xml.rels", bookRelations},
		{"xl/styles.xml", styles()},
		{"xl/workbook.xml", declaration + `<workbook xmlns="` + spreadsheet + `" xmlns:r="` + relationship + `"><bookViews><workbookView activeTab="0"/></bookViews><sheets><sheet name="` + escaped(name) + `" sheetId="1" r:id="rId1"/><sheet name="` + RecordSheet + `" sheetId="2" state="veryHidden" r:id="rId2"/></sheets>` +
			`<definedNames><definedName name="_xlnm._FilterDatabase" localSheetId="0" hidden="1">` + escaped(quoted) + `</definedName></definedNames></workbook>`},
	} {
		to, err := w.zip.Create(part[0])
		if err != nil {
			return err
		}
		if _, err := io.WriteString(to, part[1]); err != nil {
			return err
		}
	}
	return w.zip.Close()
}

// SheetName is a name Excel takes for a sheet: none of \ / ? * [ ] :, no quote at either end, at most 31 characters, and
// not the hidden sheet's own.
func SheetName(name string) string {
	safe := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`\/?*[]:`, r) || r < ' ' {
			return '-'
		}
		return r
	}, name)
	for units(safe) > 31 {
		_, n := utf8.DecodeLastRuneInString(safe)
		safe = safe[:len(safe)-n]
	}
	safe = strings.Trim(safe, "'")
	if safe == "" || strings.EqualFold(safe, "history") || strings.EqualFold(safe, RecordSheet) {
		return "Sheet1"
	}
	return safe
}

func numberCell(b *bytes.Buffer, at string, style int, n float64) {
	b.WriteString(`<c r="` + at + `"`)
	if style != 0 {
		b.WriteString(` s="` + strconv.Itoa(style) + `"`)
	}
	b.WriteString(`><v>`)
	b.Write(strconv.AppendFloat(b.AvailableBuffer(), n, 'g', -1, 64))
	b.WriteString(`</v></c>`)
}

func textCell(b *bytes.Buffer, at string, style int, text string) {
	b.WriteString(`<c r="` + at + `"`)
	if style != 0 {
		b.WriteString(` s="` + strconv.Itoa(style) + `"`)
	}
	b.WriteString(` t="inlineStr"><is><t xml:space="preserve">`)
	b.WriteString(escaped(text))
	b.WriteString(`</t></is></c>`)
}

// escaped is a text as a workbook's XML has it: a character XML forbids is _xHHHH_, and a text that reads as one is
// escaped itself.
func escaped(text string) string {
	if strings.IndexFunc(text, func(r rune) bool {
		return r < ' ' && r != '\n' && r != '\t' || strings.ContainsRune(`<>&"_`, r) || r == '\uFFFE' || r == '\uFFFF'
	}) < 0 {
		return text
	}
	var b strings.Builder
	for i, r := range text {
		switch {
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '&':
			b.WriteString("&amp;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '_' && codeAt(text[i:]):
			b.WriteString("_x005F_")
		case r < ' ' && r != '\n' && r != '\t', r == '\uFFFE', r == '\uFFFF':
			fmt.Fprintf(&b, "_x%04X_", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// codeAt reports a text that begins as _xHHHH_ does.
func codeAt(v string) bool {
	return len(v) > 6 && v[1] == 'x' && v[6] == '_' && strings.Trim(v[2:6], "0123456789abcdefABCDEF") == ""
}

const (
	declaration  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	spreadsheet  = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	relationship = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	packaged     = "http://schemas.openxmlformats.org/package/2006/relationships"
	kinds        = "application/vnd.openxmlformats-officedocument.spreadsheetml."

	contentTypes = declaration + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="` + kinds + `sheet.main+xml"/>` +
		`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="` + kinds + `worksheet+xml"/>` +
		`<Override PartName="/xl/worksheets/sheet2.xml" ContentType="` + kinds + `worksheet+xml"/>` +
		`<Override PartName="/xl/styles.xml" ContentType="` + kinds + `styles+xml"/></Types>`
	rootRelations = declaration + `<Relationships xmlns="` + packaged + `"><Relationship Id="rId1" Type="` + relationship + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`
	bookRelations = declaration + `<Relationships xmlns="` + packaged + `"><Relationship Id="rId1" Type="` + relationship + `/worksheet" Target="worksheets/sheet1.xml"/>` +
		`<Relationship Id="rId2" Type="` + relationship + `/worksheet" Target="worksheets/sheet2.xml"/><Relationship Id="rId3" Type="` + relationship + `/styles" Target="styles.xml"/></Relationships>`
)

func styles() string {
	var b strings.Builder
	b.WriteString(declaration + `<styleSheet xmlns="` + spreadsheet + `">`)
	custom, xfs := "", ""
	for _, fill := range []int{0, 2} {
		for style, code := range formats {
			id, font := 0, 0
			switch {
			case style == styleHeader:
				font = 1
			case code == "@":
				id = 49
			case code != "":
				if id = 164 + style; fill == 0 {
					custom += fmt.Sprintf(`<numFmt numFmtId="%d" formatCode="%s"/>`, id, code)
				}
			}
			xfs += fmt.Sprintf(`<xf numFmtId="%d" fontId="%d" fillId="%d" borderId="0" xfId="0" applyNumberFormat="1" applyFont="1" applyFill="1"/>`, id, font, fill)
		}
	}
	fmt.Fprintf(&b, `<numFmts count="%d">%s</numFmts>`, strings.Count(custom, "<numFmt "), custom)
	b.WriteString(`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>`)
	b.WriteString(`<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FFEDEDED"/><bgColor indexed="64"/></patternFill></fill></fills>`)
	b.WriteString(`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>`)
	fmt.Fprintf(&b, `<cellXfs count="%d">%s</cellXfs>`, 2*keyStyles, xfs)
	b.WriteString(`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`)
	return b.String()
}
