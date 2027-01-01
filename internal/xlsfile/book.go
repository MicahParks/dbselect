// Package xlsfile reads the workbooks of Excel 97 to 2003 (.xls), and of Excel 5 and 95: [MS-XLS]. A workbook is one
// stream of records, in which a sheet's cells lie in any order. What is held in memory of one is its shared texts, up to
// a cap, and where its rows are.
package xlsfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/codepage"
)

// Streams are the names of the one that is a workbook, in a container of Microsoft's. One that has both was saved for
// Excel 97 and for 95, and the first has all of it.
var Streams = []string{"Workbook", "Book"}

var errOlder = errors.New("it was written by Excel 4 or older, in a format that is not read. Open it in Excel or LibreOffice, save it as .xlsx, and open that")

// Is says whether a file that no container is around begins as a workbook, as some programs write one. It may be one
// that Open refuses.
func Is(head []byte) bool {
	_, _, ok := begins(head)
	return ok
}

// begins reads the first record of a workbook, whose version is zero where that is older than Excel 5.
func begins(b []byte) (version, kind int, ok bool) {
	const oldest, older3, older4 = 0x09, 0x209, 0x409
	if len(b) < 8 {
		return 0, 0, false
	}
	u16 := func(at int) int { return int(binary.LittleEndian.Uint16(b[at:])) }
	version, kind = u16(4), u16(6)
	if version == 0 && kind == worksheet<<8 {
		kind = worksheet
	}
	known := kind == globals || kind == worksheet || kind == 0x20 || kind == 0x40 || kind == 0x100
	switch size := u16(2); u16(0) {
	case beginning:
		// As LibreOffice takes them: many scripts write a version of zero for Excel 5's.
		switch known = known && size >= 8 && size <= 16; version >> 8 {
		case 0, version5 >> 8:
			version = version5
		case 2, 3, 4:
			version = 0
		case version8 >> 8:
			version = version8
		}
		return version, kind, known
	case oldest, older3, older4:
		return 0, kind, (size == 4 || size == 6) && known
	}
	return 0, 0, false
}

// book is an open workbook.
type book struct {
	*bookfile.Book
	// size is the stream's.
	size int64
	old  *old
	key  key
	// indexed is how much of the stream has been read to find rows, and places how many it took.
	indexing room
}

// opened is the workbook's key for one more reader, nil where it has none.
func (b *book) opened() key {
	if b.key == nil {
		return nil
	}
	return b.key.fresh()
}

// area is a range that a name has, on a sheet by its place.
type area struct {
	name  string
	sheet int
	// outer is the place in the list of outer sheets, of a workbook that has one.
	outer int
	at    bookfile.Range
}

// Open opens a workbook that is a stream of a file, which over gives by a handle on that. It reads what its sheets are,
// and begins on the texts they share: Close ends that.
func Open(file io.ReaderAt, over func(file io.ReaderAt) io.ReaderAt, size int64, password string) (*bookfile.Book, error) {
	b := &book{Book: &bookfile.Book{Over: over}, size: size}
	b.indexing.left = 8*size + 1<<20
	stream := over(file)
	s := &scan{src: stream, size: size}
	head := make([]byte, 8)
	if _, err := stream.ReadAt(head, 0); err != nil && err != io.EOF {
		return nil, err
	}
	version, kind, ok := begins(head)
	switch {
	case !ok:
		return nil, bookfile.ErrCorrupt
	case version == 0:
		return nil, errOlder
	case version != version5 && version != version8:
		return nil, fmt.Errorf("it is in a version of Excel's format that is not read (%#x)", version)
	}
	if version == version5 {
		page, err := codepage.Encoding(0)
		if err != nil {
			return nil, err
		}
		b.old = &old{page}
	}
	if kind == worksheet {
		// Excel 5 and others save a sheet alone so, which has what a workbook's first part has ahead of its cells.
		b.Sheets = []bookfile.Sheet{{Name: "Sheet1", Open: b.opens("Sheet1", 0)}}
	}
	if err := b.globals(s, password); err != nil {
		return nil, err
	}
	return b.Book, nil
}

func (b *book) globals(s *scan, password string) error {
	alone := len(b.Sheets) > 0
	var areas []area
	var own []int
	var places [][3]int
	active, books, listed := 0, 0, 0
	texts := int64(-1)
	where := map[int]int{}
	var names []string
loop:
	for {
		err := s.next()
		if alone && (err == io.EOF || err == nil && isCell(s.kind)) {
			break
		}
		if err == io.EOF {
			err = bookfile.ErrCut
		}
		if err != nil {
			return err
		}
		switch s.kind {
		case endOf:
			break loop
		case sharedTexts:
			if texts < 0 {
				texts = s.off - headSize
			}
			continue
		case listedSheet:
			if alone {
				continue
			}
		case filePass, codePage, dates1904, bookView, numberFormat, cellStyle, definedName, outerSheets, outerBook, macros:
		default:
			continue
		}
		body, err := s.body(whole)
		if err != nil {
			return err
		}
		f := &fields{b: body}
		switch s.kind {
		case filePass:
			if s.key, err = unlock(f.b, b.old, password); err != nil {
				return err
			}
			b.key = s.key.fresh()
		case codePage:
			if b.old != nil {
				if b.old.Encoding, err = codepage.Encoding(pageOf(f.u16())); err != nil {
					return err
				}
			}
		case dates1904:
			b.Dates1904 = f.u16() == 1
		case macros:
			b.Macros = true
		case bookView:
			f.skip(10)
			active = f.u16()
		case listedSheet:
			at, state, kind := int64(f.u32()), f.u8(), f.u8()
			name := f.name(b.old)
			if f.short {
				return bookfile.ErrCorrupt
			}
			names = append(names, name)
			if listed++; listed > bookfile.MostSheets {
				return bookfile.ErrSheets
			}
			if kind != 0 {
				if kind != 6 {
					b.Others++
				}
				continue
			}
			where[listed-1] = len(b.Sheets)
			b.Sheets = append(b.Sheets, bookfile.Sheet{Name: name, Hidden: state&3 != 0, Open: b.opens(name, at)})
		case numberFormat:
			id := f.u16()
			code := ""
			if b.old != nil {
				code = f.name(b.old)
			} else {
				code = string(f.text(nil, nil))
			}
			if !f.short {
				b.Styles.Code(id, code)
			}
		case cellStyle:
			f.skip(2)
			b.Styles.Cell(f.u16())
		case outerBook:
			const same = 0x401
			if f.skip(2); f.u16() == same {
				own = append(own, books)
			}
			books++
		case outerSheets:
			if b.old != nil {
				continue
			}
			for range f.u16() {
				if at := [3]int{f.u16(), f.u16(), f.u16()}; !f.short {
					places = append(places, at)
				}
			}
		case definedName:
			if a, ok := b.area(f); ok && len(areas) < bookfile.Listed {
				areas = append(areas, a)
			}
		}
	}
	if len(b.Sheets) == 0 {
		return bookfile.ErrNoSheets
	}
	if at, ok := where[active]; ok {
		b.Active = at
	}
	var of []bookfile.ListedName
	for _, a := range areas {
		if b.old == nil {
			if a.outer >= len(places) {
				continue
			}
			p := places[a.outer]
			mine := false
			for _, n := range own {
				mine = mine || n == p[0]
			}
			if a.sheet = p[1]; !mine || p[1] != p[2] {
				continue
			}
		}
		if a.sheet < len(names) {
			of = append(of, bookfile.ListedName{Sheet: names[a.sheet], Named: bookfile.Named{Name: a.name, Range: a.at}})
		}
	}
	b.Name(of)
	if texts >= 0 {
		b.Texts = bookfile.ReadTexts(func(t *bookfile.Texts) error { return b.load(t, s.src, texts) })
	}
	return nil
}

// pageOf is a code page by the number old workbooks give it.
func pageOf(page int) int {
	switch page {
	case 0x8000:
		return 10000
	case 0x8001, 1200, 367:
		return 1252
	}
	return page
}

// area reads a name that is one block of cells, and no more.
func (b *book) area(f *fields) (out area, ok bool) {
	const hidden, builtin = 1, 0x20
	flags := f.u16()
	f.skip(1)
	count, size := f.u8(), f.u16()
	f.skip(8)
	out.name = f.named(count, b.old)
	if f.short || size > len(f.b) || flags&(hidden|builtin) != 0 {
		return out, false
	}
	g := &fields{b: f.b[:size]}
	const cell, block = 0x3A, 0x3B
	kind := g.u8()&0x1F | 0x20
	if kind != cell && kind != block {
		return out, false
	}
	// A row keeps flags above its bits in an older workbook, and a column in a newer one.
	row, column := 0xFFFF, func() int { return g.u16() & 0xFF }
	if out.outer = g.u16(); b.old != nil {
		mine := out.outer&0x8000 != 0
		g.skip(8)
		first, last := g.u16(), g.u16()
		if out.sheet = first; !mine || first != last {
			return out, false
		}
		row, column = 0x3FFF, g.u8
	}
	out.at.Top = g.u16()&row + 1
	out.at.Bottom = out.at.Top
	if kind == block {
		out.at.Bottom = g.u16()&row + 1
	}
	out.at.Left = column() + 1
	out.at.Right = out.at.Left
	if kind == block {
		out.at.Right = column() + 1
	}
	return out, !g.short && len(g.b) == 0 && out.at.Left <= out.at.Right && out.at.Top <= out.at.Bottom
}

// load reads the texts that the workbook's cells share, from their first record on.
func (b *book) load(t *bookfile.Texts, src io.ReaderAt, at int64) error {
	s := &scan{src: src, size: b.size, at: at, key: b.opened()}
	var failed error
	f := &fields{more: func() ([]byte, bool) {
		if failed = s.next(); failed != nil || s.kind != continued {
			return nil, false
		}
		var body []byte
		body, failed = s.body(whole)
		return body, failed == nil
	}}
	if failed = s.next(); failed == nil {
		f.b, failed = s.body(whole)
	}
	if failed != nil {
		return wrongTexts(failed)
	}
	f.skip(4)
	var buf []byte
	for range f.u32() {
		if err := t.Stopped(); err != nil {
			return err
		}
		const extended, rich = 4, 8
		count, flags := f.u16(), f.u8()
		left := int64(0)
		if flags&rich != 0 {
			left = 4 * int64(f.u16())
		}
		if flags&extended != 0 {
			left += int64(f.u32())
		}
		buf = f.flagged(buf[:0], count, flags)
		f.skip(left)
		if f.short {
			if failed == nil {
				failed = bookfile.ErrCorrupt
			}
			return wrongTexts(failed)
		}
		if err := t.Add(buf); err != nil {
			return err
		}
	}
	return nil
}

func wrongTexts(err error) error { return fmt.Errorf("its texts can't be read: %w", err) }
