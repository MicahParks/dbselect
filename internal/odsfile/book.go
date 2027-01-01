// Package odsfile reads OpenDocument workbooks (.ods), which LibreOffice writes: ODF 1.3. All the sheets of one are in a
// single part of it, which is read through once as the workbook is opened, to find where its rows are. What is held in
// memory is that, and nothing else that grows with it. It expands no entity, and takes no path out of a workbook.
package odsfile

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

const (
	contentPart  = "content.xml"
	settingsPart = "settings.xml"
	typePart     = "mimetype"

	workbookType = "application/vnd.oasis.opendocument.spreadsheet"
	templateType = workbookType + "-template"

	// mostContent is how much the sheets of a workbook may unpack to.
	mostContent = 16 << 30
)

var errContent = fmt.Errorf("its sheets unpack to more than %d GB", mostContent>>30)

// Is says whether a zip file is a document of ODF's, be it one that Open refuses.
func Is(p *bookfile.Parts) bool {
	kind := typeOf(p)
	return strings.HasPrefix(kind, "application/vnd.oasis.opendocument.") || strings.HasPrefix(kind, "application/vnd.sun.xml.") || p.Find(contentPart) != nil
}

func typeOf(p *bookfile.Parts) string { return strings.TrimSpace(p.Perhaps(typePart)) }

// Open opens a workbook, which file holds for as long as the workbook is open.
func Open(file io.ReaderAt, p *bookfile.Parts, password string) (*bookfile.Book, error) {
	switch kind := typeOf(p); {
	case kind == "application/vnd.sun.xml.calc":
		return nil, errors.New("it is .sxc, a sheet of OpenOffice 1. Open it in LibreOffice, save it as .ods, and open that")
	case kind != "" && kind != workbookType && kind != templateType:
		return nil, errors.New("it is an OpenDocument file that is no workbook")
	}
	d := &document{file: file, parts: p}
	if err := d.unlock(password); err != nil {
		return nil, err
	}
	p = d.parts
	content, err := d.content(contentPart)
	if err != nil {
		return nil, err
	}
	b := &bookfile.Book{OpenDocument: true}
	rows := &reader{book: b}
	f := &finder{rows: rows, hidden: map[string]bool{}}
	if err := content.Prepare(context.Background(), f.seen); err != nil {
		return nil, fmt.Errorf("its part %s can't be read: %w", contentPart, err)
	}
	switch {
	case f.depth != 0 || f.documents == 0:
		return nil, fmt.Errorf("its part %s can't be read: %w", contentPart, bookfile.ErrCorrupt)
	case !f.done || len(f.sheets) == 0:
		return nil, bookfile.ErrNoSheets
	}
	b.Dates1904 = strings.HasPrefix(f.null, "1904-01-01")
	null, err := time.Parse(time.DateOnly, f.null[:min(len(f.null), len(time.DateOnly))])
	if err != nil {
		null = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	}
	for _, x := range f.sheets {
		b.Sheets = append(b.Sheets, bookfile.Sheet{Name: x.name, Hidden: x.hidden, Open: func(io.ReaderAt) (*bookfile.Rows, error) {
			own := &opened{sheet: x, src: content, book: b, prefixes: f.prefixes, null: null}
			return &bookfile.Rows{Bytes: own, Size: x.size, Source: own}, nil
		}})
	}
	var names []bookfile.ListedName
	for _, a := range f.areas {
		sheet, at, ok := addressOf(a.at)
		if sheet == "" {
			// Cells without a sheet are on that of the cell the name is relative to.
			sheet, _, _ = addressOf(a.base)
		}
		if ok {
			names = append(names, bookfile.ListedName{Sheet: sheet, Named: bookfile.Named{Name: a.name, Range: at}})
		}
	}
	b.Name(names)
	active := d.active()
	for i, s := range b.Sheets {
		if s.Name == active {
			b.Active = i
		}
	}
	for _, name := range append(p.Under("Basic/"), p.Under("Scripts/")...) {
		// Each library has a list of what is in it, be that nothing.
		b.Macros = b.Macros || !strings.HasSuffix(name, "/") && !strings.HasSuffix(name, "script-lb.xml") && !strings.HasSuffix(name, "script-lc.xml")
	}
	return b, nil
}

// addressOf reads a range as a workbook writes one, "$'A sheet'.$A$1:.$B$2", of one sheet.
func addressOf(text string) (sheet string, at bookfile.Range, ok bool) {
	sheet, cells, ok := cutSheet(text)
	if !ok {
		return "", at, false
	}
	first, second, two := strings.Cut(cells, ":")
	if two {
		other, cell, ok := cutSheet(second)
		if !ok || other != "" && other != sheet {
			return "", at, false
		}
		first += ":" + cell
	}
	at, err := bookfile.ParseRange(first)
	return sheet, at, err == nil
}

func cutSheet(text string) (sheet, rest string, ok bool) {
	text = strings.TrimPrefix(text, "$")
	if !strings.HasPrefix(text, "'") {
		return strings.Cut(text, ".")
	}
	var name strings.Builder
	for text = text[1:]; ; {
		part, after, ok := strings.Cut(text, "'")
		if !ok {
			return "", "", false
		}
		name.WriteString(part)
		if !strings.HasPrefix(after, "'") {
			rest, ok = strings.CutPrefix(after, ".")
			return name.String(), rest, ok
		}
		name.WriteByte('\'')
		text = after[1:]
	}
}

// active is the name of the sheet that was shown last, empty where the workbook does not say.
func (d *document) active() (name string) {
	settings, err := d.content(settingsPart)
	if err != nil || settings.Size > bookfile.Longest {
		return ""
	}
	var text bytes.Buffer
	if err := settings.Prepare(context.Background(), func(_ int64, p []byte) error { _, err := text.Write(p); return err }); err != nil {
		return ""
	}
	x, is := xml.NewDecoder(&text), false
	for {
		t, err := x.RawToken()
		if err != nil {
			return name
		}
		switch e := t.(type) {
		case xml.StartElement:
			is = e.Name.Local == "config-item" && bookfile.Attr(e, "name") == "ActiveTable"
		case xml.CharData:
			if is {
				name += string(e)
			}
		case xml.EndElement:
			if is {
				return name
			}
		}
	}
}

// opened reads a sheet's rows one after another, each as often as it repeats.
type opened struct {
	*sheet
	src      io.ReaderAt
	book     *bookfile.Book
	prefixes prefixes
	null     time.Time
}

// Prepare has nothing to ready: the rows were found as the workbook was opened.
func (o *opened) Prepare(ctx context.Context, ready func(n int64)) error {
	ready(o.size)
	if o.err != nil {
		return o.err
	}
	return ctx.Err()
}

func (o *opened) Merges() ([]bookfile.Range, error) { return o.book.Merged(slices.Clone(o.merges)) }

func (o *opened) Reader() bookfile.Reader {
	return &reader{prefixes: o.prefixes, book: o.book, null: o.null}
}

// shortRun is how long a row that repeats may be to be held as it is copied.
const shortRun = 256 << 10

func (o *opened) ReadAt(p []byte, off int64) (n int, err error) {
	if off < 0 {
		return 0, errors.New("a place below zero")
	}
	i := sort.Search(len(o.runs), func(i int) bool { return o.runs[i].at+o.runs[i].length*o.runs[i].copies > off })
	for ; n < len(p) && i < len(o.runs); i++ {
		r := &o.runs[i]
		in := off + int64(n) - r.at
		to := min(int64(len(p)), int64(n)+r.length*r.copies-in)
		if r.copies > 1 && r.length <= shortRun && to-int64(n) > r.length {
			one := make([]byte, r.length)
			if err := o.full(one, r.raw); err != nil {
				return n, err
			}
			for at := in % r.length; int64(n) < to; at = 0 {
				n += copy(p[n:to], one[at:])
			}
			continue
		}
		for int64(n) < to {
			at := in % r.length
			part := p[n:min(to, int64(n)+r.length-at)]
			if err := o.full(part, r.raw+at); err != nil {
				return n, err
			}
			n, in = n+len(part), in+int64(len(part))
		}
	}
	if n < len(p) {
		err = io.EOF
	}
	return n, err
}

func (o *opened) full(p []byte, at int64) error {
	if n, err := o.src.ReadAt(p, at); n < len(p) {
		if err == nil || err == io.EOF {
			err = bookfile.ErrCorrupt
		}
		return err
	}
	return nil
}
