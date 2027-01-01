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
	"io"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// longestName is how much of what a name stands for is read.
const longestName = 1024

var errBeta = errors.New("it was written by a beta of Excel 2007, in a format of its own that is not read")

// Open opens a workbook by its main part. It reads what its sheets are, and begins on the texts they share: Close ends
// that.
func Open(p *bookfile.Parts, main string) (*bookfile.Book, error) {
	b := &bookfile.Book{}
	listing, err := list(b, p, p.Find(main))
	if err != nil {
		return nil, err
	}
	office, err := b.Office(p, main, listing)
	if err != nil {
		return nil, err
	}
	if err := b.Tables(p, office, func(f *zip.File) (bookfile.Named, error) { return table(p, f) }); err != nil {
		return nil, err
	}
	if office.Styles != nil {
		if err := styles(&b.Styles, p, office.Styles); err != nil {
			return nil, err
		}
	}
	office.Contents(b, func(c *bookfile.Content) (*bookfile.Rows, error) { return open(b, c) })
	if office.Texts != nil {
		b.Texts = bookfile.ReadTexts(func(t *bookfile.Texts) error { return load(t, office.Texts) })
	}
	return b, nil
}

func isTrue(v string) bool { return v == "1" || v == "true" }

func list(b *bookfile.Book, p *bookfile.Parts, main *zip.File) (out bookfile.Listing, err error) {
	type defined struct{ name, text string }
	var names []defined
	var name *defined
	root := ""
	err = p.Tokens(main, func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			if root == "" {
				root = e.Name.Local
				if strings.HasPrefix(bookfile.Attr(e, "xmlns"), "http://schemas.microsoft.com/office/excel/2006/") {
					return errBeta
				}
			}
			switch e.Name.Local {
			case "fileVersion":
				b.App = bookfile.Attr(e, "appName")
			case "workbookPr":
				b.Dates1904 = isTrue(bookfile.Attr(e, "date1904"))
			case "workbookView":
				out.Active, _ = strconv.Atoi(bookfile.Attr(e, "activeTab"))
			case "sheet":
				state := bookfile.Attr(e, "state")
				s := bookfile.ListedSheet{Name: bookfile.Attr(e, "name"), ID: bookfile.Attr(e, "id"), Hidden: state == "hidden" || state == "veryHidden"}
				if out.Sheets = append(out.Sheets, s); len(out.Sheets) > bookfile.MostSheets {
					return bookfile.ErrSheets
				}
			case "definedName":
				name = nil
				if len(names) < bookfile.Listed && !isTrue(bookfile.Attr(e, "hidden")) && !strings.HasPrefix(bookfile.Attr(e, "name"), "_xlnm.") {
					names = append(names, defined{name: bookfile.Attr(e, "name")})
					name = &names[len(names)-1]
				}
			}
		case xml.CharData:
			if name != nil && len(name.text)+len(e) < longestName {
				name.text += string(e)
			}
		case xml.EndElement:
			if e.Name.Local == "definedName" {
				name = nil
			}
		}
		return nil
	})
	if err == nil && root != "workbook" {
		err = bookfile.ErrNotBook
	}
	for _, n := range names {
		if sheet, cells, ok := bookfile.CutSheet(n.text); ok {
			if at, err := bookfile.ParseRange(cells); err == nil {
				out.Names = append(out.Names, bookfile.ListedName{Sheet: sheet, Named: bookfile.Named{Name: n.name, Range: at}})
			}
		}
	}
	return out, err
}

// table is an Excel table's name and range.
func table(p *bookfile.Parts, f *zip.File) (out bookfile.Named, err error) {
	err = p.Tokens(f, func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "table" {
			return nil
		}
		out.Name = bookfile.Attr(e, "displayName")
		if at, err := bookfile.ParseRange(bookfile.Attr(e, "ref")); err == nil {
			out.Range = at
		}
		return io.EOF
	})
	return out, err
}

func styles(out *bookfile.Styles, p *bookfile.Parts, f *zip.File) error {
	inCells := false
	return p.Tokens(f, func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "numFmt":
				if id, err := strconv.Atoi(bookfile.Attr(e, "numFmtId")); err == nil {
					out.Code(id, bookfile.Attr(e, "formatCode"))
				}
			case "cellXfs":
				inCells = true
			case "xf":
				if inCells {
					id, _ := strconv.Atoi(bookfile.Attr(e, "numFmtId"))
					out.Cell(id)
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

// sheet is a sheet's rows as they are unpacked.
type sheet struct {
	*bookfile.Content
	book  *bookfile.Book
	start int64
	// tag is what a row begins with, "<row" or "<x:row".
	tag []byte
}

// open finds where a sheet's rows begin.
func open(b *bookfile.Book, c *bookfile.Content) (*bookfile.Rows, error) {
	s := &sheet{Content: c, book: b}
	for length := int64(64 << 10); ; length *= 8 {
		head := make([]byte, min(length, c.Size, bookfile.Longest))
		if _, err := c.ReadAt(head, 0); err != nil && err != io.EOF {
			return nil, err
		}
		if i := bytes.Index(head, []byte("sheetData")); i > 0 {
			open := bytes.LastIndexByte(head[:i], '<')
			end := bytes.IndexByte(head[i:], '>')
			if open < 0 {
				return nil, bookfile.ErrCorrupt
			}
			if end >= 0 {
				s.tag = append([]byte("<"), head[open+1:i]...)
				s.tag = append(s.tag, "row"...)
				if s.start = int64(i + end + 1); head[i+end-1] == '/' {
					c.Size = s.start
				}
				return &bookfile.Rows{Bytes: c, Start: s.start, Size: c.Size, Source: s}, nil
			}
		}
		if length >= min(c.Size, bookfile.Longest) {
			return nil, bookfile.ErrNoRows
		}
	}
}

func (s *sheet) Prepare(ctx context.Context, ready func(n int64)) error {
	return s.Content.Prepare(ctx, bookfile.Progress(ready))
}

// Number finds none: a row without one has one more than the row before it.
func (s *sheet) Number(int64) (int64, bool) { return 0, false }

// Begin takes the white space ahead of a row for its beginning.
func (s *sheet) Begin(raw []byte, from int, _ int64) int {
	for at := from; ; at++ {
		i := bytes.Index(raw[at:], s.tag)
		if i < 0 {
			return -1
		}
		at += i
		if end := at + len(s.tag); end < len(raw) && (raw[end] == '>' || raw[end] == '/' || space(raw[end])) {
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

func (s *sheet) Merges() ([]bookfile.Range, error) {
	if s.start >= s.Size {
		return nil, nil
	}
	var tail []byte
	for length := int64(64 << 10); ; length *= 8 {
		length = min(length, s.Size-s.start, bookfile.Longest)
		tail = make([]byte, length)
		if _, err := s.ReadAt(tail, s.Size-length); err != nil && err != io.EOF {
			return nil, err
		}
		if i := bytes.LastIndex(tail, []byte("sheetData>")); i >= 0 {
			tail = tail[i+len("sheetData>"):]
			break
		}
		if length == s.Size-s.start || length == bookfile.Longest {
			return nil, bookfile.ErrCorrupt
		}
	}
	var out []bookfile.Range
	d := xml.NewDecoder(bytes.NewReader(tail))
	for {
		t, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "mergeCell" {
			if at, err := bookfile.ParseRange(bookfile.Attr(e, "ref")); err == nil {
				out = append(out, at)
			}
		}
	}
	return s.book.Merged(out)
}
