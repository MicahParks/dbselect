// Package xlsxfile reads Excel workbooks (.xlsx, .xlsm) of any size: their sheets' rows from any place in them, on every
// core, with each value as the file has it. It holds a workbook's shared texts in memory, up to a cap, and nothing else
// that grows with it. It writes nothing, takes no path out of a workbook, and expands no entity.
package xlsxfile

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	// listed is how many of a kind a part may list, and longestCode how long a number format's code is at most.
	listed      = 100_000
	longestCode = 1024
	// mostSheets is far more than Excel is usable with.
	mostSheets = 1000
	// MostColumns is a sheet's. MostRows is past any sheet's: LibreOffice writes more than Excel's 1,048,576.
	MostColumns = 16384
	MostRows    = 1<<31 - 1
)

// partsBytes is what the parts that say what a workbook is may unpack to, all together.
var partsBytes = int64(256 << 20)

var (
	errNotBook   = errors.New("it is a zip file, and no Excel workbook is in it")
	errBinary    = errors.New("it is .xlsb, a binary workbook. Save it as .xlsx in Excel, and open that")
	errOpenDoc   = errors.New("it is .ods, an OpenDocument sheet. Save it as .xlsx in LibreOffice, and open that")
	errEncrypted = errors.New("it is protected by a password. Save a copy without one, and open that")
	errBeta      = errors.New("it was written by a beta of Excel 2007, in a format of its own that is not read")
	errNoSheets  = errors.New("it holds no sheet of cells")
)

// Book is an open workbook.
type Book struct {
	Sheets []Sheet
	// Dates1904 says that its dates count from 1904, as old workbooks of a Mac do.
	Dates1904 bool
	// Macros says that it holds some.
	Macros bool
	// Others is how many of its sheets hold a chart or a macro, and no cells.
	Others int
	// Active is the place in Sheets of the one Excel showed last.
	Active int
	// App is the program that wrote it, by its own name, empty where it does not say.
	App string

	formats []Format
	texts   *texts

	// merging is held while a sheet's merged cells are read, and merged is how many the sheets have.
	merging sync.Mutex
	merged  int
}

// Sheet is a sheet of cells.
type Sheet struct {
	Name   string
	Hidden bool
	// Names are the ranges on it that have a name.
	Names []Named
	part  *zip.File
}

// Named is a range with a name.
type Named struct {
	Name  string
	Range Range
}

// parts are a workbook's by their names, which Excel takes in any case of their letters.
type parts struct {
	files map[string]*zip.File
	left  int64
}

func (p *parts) find(name string) *zip.File {
	return p.files[partName(name)]
}

// partName is a part's name as it is looked up. Some programs write \ between its folders.
func partName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/"))
}

// tokens hands fn each element's start and end of a part, with the text between them.
func (p *parts) tokens(f *zip.File, fn func(t xml.Token) error) error {
	if f == nil {
		return errNotBook
	}
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("its part %s can't be read: %w", f.Name, err)
	}
	defer func() { _ = r.Close() }()
	bounded := &io.LimitedReader{R: r, N: p.left}
	defer func() { p.left = bounded.N }()
	d := xml.NewDecoder(bounded)
	for {
		t, err := d.RawToken()
		if err != nil && bounded.N <= 0 {
			return fmt.Errorf("the parts that say what it holds unpack to more than %d MB", partsBytes>>20)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("its part %s can't be read: %w", f.Name, err)
		}
		if err := fn(t); err != nil {
			return err
		}
	}
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func isTrue(v string) bool { return v == "1" || v == "true" }

// relations are a part's, by their ID: the kind's last word and the part each leads to.
type relation struct{ kind, target string }

func (p *parts) relations(of string) (map[string]relation, error) {
	folder, name := path.Split(of)
	out := map[string]relation{}
	f := p.find(folder + "_rels/" + name + ".rels")
	if f == nil {
		return out, nil
	}
	return out, p.tokens(f, func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" || attr(e, "TargetMode") == "External" {
			return nil
		}
		target := attr(e, "Target")
		if !strings.HasPrefix(target, "/") {
			target = folder + target
		}
		if len(out) < listed {
			out[attr(e, "Id")] = relation{kind: path.Base(attr(e, "Type")), target: strings.TrimPrefix(path.Clean(target), "/")}
		}
		return nil
	})
}

// Open opens a workbook. It reads what its sheets are, and begins on the texts they share: Close ends that.
func Open(file io.ReaderAt, size int64) (*Book, error) {
	z, err := zip.NewReader(file, size)
	if err != nil {
		return nil, fmt.Errorf("it is damaged: %w", err)
	}
	p := &parts{files: make(map[string]*zip.File, len(z.File)), left: partsBytes}
	for _, f := range z.File {
		if f.Flags&1 != 0 {
			return nil, errEncrypted
		}
		if name := partName(f.Name); p.files[name] == nil {
			p.files[name] = f
		}
	}
	roots, err := p.relations("")
	if err != nil {
		return nil, err
	}
	main := ""
	for _, r := range roots {
		if r.kind == "officeDocument" {
			main = r.target
		}
	}
	switch {
	case strings.HasSuffix(strings.ToLower(main), ".bin"):
		return nil, errBinary
	case main == "" && p.find("mimetype") != nil && p.find("content.xml") != nil:
		return nil, errOpenDoc
	case main == "" || p.find(main) == nil:
		if main = "xl/workbook.xml"; p.find(main) == nil {
			return nil, errNotBook
		}
	}
	b := &Book{}
	if err := b.workbook(p, main); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Book) workbook(p *parts, main string) error {
	relations, err := p.relations(main)
	if err != nil {
		return err
	}
	type sheet struct {
		name, id string
		hidden   bool
	}
	var sheets []sheet
	type defined struct{ name, text string }
	var names []defined
	var name *defined
	active, root := 0, ""
	err = p.tokens(p.find(main), func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			if root == "" {
				root = e.Name.Local
				if strings.HasPrefix(attr(e, "xmlns"), "http://schemas.microsoft.com/office/excel/2006/") {
					return errBeta
				}
			}
			switch e.Name.Local {
			case "fileVersion":
				b.App = attr(e, "appName")
			case "workbookPr":
				b.Dates1904 = isTrue(attr(e, "date1904"))
			case "workbookView":
				active, _ = strconv.Atoi(attr(e, "activeTab"))
			case "sheet":
				state := attr(e, "state")
				if sheets = append(sheets, sheet{name: attr(e, "name"), id: attr(e, "id"), hidden: state == "hidden" || state == "veryHidden"}); len(sheets) > mostSheets {
					return fmt.Errorf("it lists more than %d sheets", mostSheets)
				}
			case "definedName":
				name = nil
				if len(names) < listed && !isTrue(attr(e, "hidden")) && !strings.HasPrefix(attr(e, "name"), "_xlnm.") {
					names = append(names, defined{name: attr(e, "name")})
					name = &names[len(names)-1]
				}
			}
		case xml.CharData:
			if name != nil && len(name.text)+len(e) < longestCode {
				name.text += string(e)
			}
		case xml.EndElement:
			if e.Name.Local == "definedName" {
				name = nil
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if root != "workbook" {
		return errNotBook
	}
	named := map[string][]Named{}
	for _, n := range names {
		if of, cells, ok := cutSheet(n.text); ok {
			if at, err := ParseRange(cells); err == nil {
				named[strings.ToLower(of)] = append(named[strings.ToLower(of)], Named{Name: n.name, Range: at})
			}
		}
	}
	for _, r := range relations {
		b.Macros = b.Macros || r.kind == "vbaProject"
	}
	for i, s := range sheets {
		r, ok := relations[s.id]
		part := p.find(r.target)
		if !ok || r.kind != "worksheet" || part == nil {
			b.Others++
			continue
		}
		if i == active {
			b.Active = len(b.Sheets)
		}
		b.Sheets = append(b.Sheets, Sheet{Name: s.name, Hidden: s.hidden, Names: named[strings.ToLower(s.name)], part: part})
	}
	if len(b.Sheets) == 0 {
		return errNoSheets
	}
	for i := range b.Sheets {
		if err := b.tables(p, &b.Sheets[i]); err != nil {
			return err
		}
	}
	for _, r := range relations {
		switch r.kind {
		case "styles":
			if err := b.styles(p, r.target); err != nil {
				return err
			}
		case "sharedStrings":
			if f := p.find(r.target); f != nil {
				b.texts = newTexts(f)
			}
		}
	}
	return nil
}

// tables names a sheet's Excel tables among its ranges.
func (b *Book) tables(p *parts, s *Sheet) error {
	relations, err := p.relations(s.part.Name)
	if err != nil {
		return err
	}
	for _, r := range relations {
		if r.kind != "table" || p.find(r.target) == nil || len(s.Names) >= listed {
			continue
		}
		err := p.tokens(p.find(r.target), func(t xml.Token) error {
			if e, ok := t.(xml.StartElement); ok && e.Name.Local == "table" {
				if at, err := ParseRange(attr(e, "ref")); err == nil {
					s.Names = append(s.Names, Named{Name: attr(e, "displayName"), Range: at})
				}
				return io.EOF
			}
			return nil
		})
		if err != nil && err != io.EOF {
			return err
		}
	}
	slices.SortFunc(s.Names, func(a, b Named) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

func (b *Book) styles(p *parts, name string) error {
	codes, inCells := map[int]Format{}, false
	keep := func(id int, code string) {
		f := ParseFormat(code)
		if f.code = code; len(code) > longestCode || strings.EqualFold(code, "General") || code == "@" {
			f.code = ""
		}
		codes[id] = f
	}
	for id, code := range builtin {
		keep(id, code)
	}
	for id, code := range builtinNumbers {
		keep(id, code)
	}
	f := p.find(name)
	if f == nil {
		return nil
	}
	return p.tokens(f, func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "numFmt":
				id, err := strconv.Atoi(attr(e, "numFmtId"))
				if err == nil && len(codes) < listed {
					keep(id, attr(e, "formatCode"))
				}
			case "cellXfs":
				inCells = true
			case "xf":
				if inCells && len(b.formats) < listed {
					id, _ := strconv.Atoi(attr(e, "numFmtId"))
					b.formats = append(b.formats, codes[id])
				}
			}
		case xml.EndElement:
			if e.Name.Local == "cellXfs" {
				inCells = false
			}
		}
		return nil
	})
}

// Close lets go of what the workbook holds.
func (b *Book) Close() {
	if b.texts != nil {
		b.texts.close()
	}
}

// cutSheet divides 'Q1 sales'!$B$3:$H$40 at the sheet's name.
func cutSheet(text string) (sheet, cells string, ok bool) {
	if rest, quoted := strings.CutPrefix(text, "'"); quoted {
		i := 0
		var name strings.Builder
		for i < len(rest) {
			if rest[i] == '\'' {
				if i+1 < len(rest) && rest[i+1] == '\'' {
					i++
				} else {
					break
				}
			}
			name.WriteByte(rest[i])
			i++
		}
		if i+1 >= len(rest) || rest[i+1] != '!' {
			return "", "", false
		}
		return name.String(), rest[i+2:], true
	}
	return strings.Cut(text, "!")
}

// Range is a block of cells, its rows and columns from 1, both ends in it. One that names no row or no column ends at
// the sheet's last.
type Range struct{ Left, Top, Right, Bottom int }

// Whole is every cell of a sheet.
var Whole = Range{Left: 1, Top: 1, Right: MostColumns, Bottom: MostRows}

// ParseRange reads "B3:H1204", "B:H", "3:20", or "B3", with or without dollar signs.
func ParseRange(text string) (Range, error) {
	wrong := fmt.Errorf("%s is not a range", text)
	from, to, two := strings.Cut(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(text), "$", "")), ":")
	left, top, ok := parseCell(from)
	if !ok {
		return Range{}, wrong
	}
	right, bottom := left, top
	if two {
		if right, bottom, ok = parseCell(to); !ok {
			return Range{}, wrong
		}
	}
	if (left == 0) != (right == 0) || (top == 0) != (bottom == 0) || !two && (left == 0 || top == 0) {
		return Range{}, wrong
	}
	r := Range{Left: min(left, right), Top: min(top, bottom), Right: max(left, right), Bottom: max(top, bottom)}
	if r.Left == 0 {
		r.Left, r.Right = 1, MostColumns
	}
	if r.Top == 0 {
		r.Top, r.Bottom = 1, MostRows
	}
	if r.Right > MostColumns || r.Bottom > MostRows {
		return Range{}, wrong
	}
	return r, nil
}

func parseCell(text string) (column, row int, ok bool) {
	i := 0
	for i < len(text) && 'A' <= text[i] && text[i] <= 'Z' {
		if column = column*26 + int(text[i]-'A') + 1; i > 2 {
			return 0, 0, false
		}
		i++
	}
	if i == len(text) {
		return column, 0, i > 0
	}
	row, err := strconv.Atoi(text[i:])
	return column, row, err == nil && row > 0 && text[i] != '+'
}

// Letters is a column's name.
func Letters(column int) string {
	var out []byte
	for ; column > 0; column = (column - 1) / 26 {
		out = append(out, byte('A'+(column-1)%26))
	}
	slices.Reverse(out)
	return string(out)
}

func (r Range) String() string {
	return Letters(r.Left) + strconv.Itoa(r.Top) + ":" + Letters(r.Right) + strconv.Itoa(r.Bottom)
}

// Rows are a sheet's cells as they are unpacked.
type Rows struct {
	// Bytes is the sheet's part, whose rows begin at Start and end before Size.
	Bytes       io.ReaderAt
	Start, Size int64
	book        *Book
	packed      *inflated
	// length is the whole part's, and sum its checksum, zero where the file states none.
	length int64
	sum    uint32
	// tag is what a row begins with, "<row" or "<x:row".
	tag []byte
}

// startBytes is how far into a sheet's part its rows begin at most.
const startBytes = 64 << 20

// unpacked is what the sheets say they unpack to, all together. One part may be the rows of several.
func (b *Book) unpacked() int64 {
	total := int64(0)
	for _, s := range b.Sheets {
		total += int64(min(s.part.UncompressedSize64, math.MaxInt64/mostSheets))
	}
	return total
}

// Rows opens a sheet's rows, by a handle of its own on the workbook's file.
func (b *Book) Rows(sheet int, file io.ReaderAt) (*Rows, error) {
	f := b.Sheets[sheet].part
	at, err := f.DataOffset()
	if err != nil {
		return nil, fmt.Errorf("its sheet %s can't be read: %w", b.Sheets[sheet].Name, err)
	}
	src := io.NewSectionReader(file, at, int64(f.CompressedSize64))
	r := &Rows{book: b, Size: int64(f.UncompressedSize64), sum: f.CRC32}
	switch f.Method {
	case zip.Store:
		r.Bytes, r.Size, r.length = src, src.Size(), src.Size()
	case zip.Deflate:
		r.packed = newInflated(src, src.Size(), r.Size, b.unpacked(), len(b.Sheets))
		r.Bytes = r.packed
	default:
		return nil, fmt.Errorf("its sheet %s is packed in a way that is not read", b.Sheets[sheet].Name)
	}
	if r.Size < 0 {
		return nil, errCorrupt
	}
	for length := int64(64 << 10); ; length *= 8 {
		head := make([]byte, min(length, r.Size, startBytes))
		if _, err := r.Bytes.ReadAt(head, 0); err != nil && err != io.EOF {
			return nil, err
		}
		if i := bytes.Index(head, []byte("sheetData")); i > 0 {
			open := bytes.LastIndexByte(head[:i], '<')
			end := bytes.IndexByte(head[i:], '>')
			if open < 0 {
				return nil, errCorrupt
			}
			if end >= 0 {
				r.tag = append([]byte("<"), head[open+1:i]...)
				r.tag = append(r.tag, "row"...)
				if r.Start = int64(i + end + 1); head[i+end-1] == '/' {
					r.Size = r.Start
				}
				return r, nil
			}
		}
		if length >= min(r.Size, startBytes) {
			return nil, fmt.Errorf("its sheet %s holds no rows that can be read", b.Sheets[sheet].Name)
		}
	}
}

// Empty is a sheet without a row.
func (r *Rows) Empty() bool { return r.Start >= r.Size }

// Prepare unpacks the sheet once, so that it is read from any place after. A damaged one is an error.
func (r *Rows) Prepare(ctx context.Context, ready func(n int64)) error {
	if r.packed == nil {
		return r.check(ctx, ready)
	}
	return r.packed.prepare(ctx, r.sum, func(off int64, p []byte) {
		if off>>22 != (off+int64(len(p)))>>22 {
			ready(off)
		}
	})
}

// check holds a sheet that is not packed to its checksum.
func (r *Rows) check(ctx context.Context, ready func(n int64)) error {
	sum, b := crc32.NewIEEE(), make([]byte, 4<<20)
	for off := int64(0); off < r.length; off += int64(len(b)) {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		n := min(int64(len(b)), r.length-off)
		if _, err := r.Bytes.ReadAt(b[:n], off); err != nil && err != io.EOF {
			return err
		}
		_, _ = sum.Write(b[:n])
		ready(off)
	}
	if r.sum != 0 && sum.Sum32() != r.sum {
		return errCorrupt
	}
	return nil
}

// Begin is where the first row at or after a place in raw is, with the white space ahead of it, below zero where none
// is. raw holds a byte ahead of the place.
func (r *Rows) Begin(raw []byte, from int) int {
	for at := from; ; at++ {
		i := bytes.Index(raw[at:], r.tag)
		if i < 0 {
			return -1
		}
		at += i
		if end := at + len(r.tag); end < len(raw) && (raw[end] == '>' || raw[end] == '/' || space(raw[end])) {
			begins := at
			for begins > 0 && space(raw[begins-1]) {
				begins--
			}
			if begins >= from {
				return begins
			}
		}
	}
}

func space(c byte) bool { return c == ' ' || c == '\n' || c == '\r' || c == '\t' }
