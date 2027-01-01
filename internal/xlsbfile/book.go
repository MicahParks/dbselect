// Package xlsbfile reads Excel's binary workbooks (.xlsb) of any size: [MS-XLSB]. It is laid out as an .xlsx is, in a zip
// file, and its parts hold records in place of XML.
package xlsbfile

import (
	"archive/zip"
	"errors"
	"io"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// Open opens a workbook by its main part. It reads what its sheets are, and begins on the texts they share: Close ends
// that.
func Open(p *bookfile.Parts, main string) (*bookfile.Book, error) {
	b := &bookfile.Book{}
	listing, err := list(b, p, main)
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

func records(p *bookfile.Parts, f *zip.File, fn func(number int, f *fields) error) error {
	return p.Read(f, func(r io.Reader) error { return each(r, fn) })
}

// place is where a name's range is: between two sheets by their places, in one of the books it may mean.
type place struct{ book, first, last uint32 }

func list(b *bookfile.Book, p *bookfile.Parts, main string) (out bookfile.Listing, err error) {
	type defined struct {
		name  string
		sheet int
		at    bookfile.Range
	}
	var names []defined
	var places []place
	own := map[uint32]bool{}
	books := uint32(0)
	err = records(p, p.Find(main), func(number int, f *fields) error {
		switch number {
		case fileVersion:
			f.take(16)
			b.App = f.string()
		case bookFacts:
			b.Dates1904 = f.u32()&1 != 0
		case bookView:
			f.take(24)
			out.Active = int(f.u32())
		case listedSheet:
			s := bookfile.ListedSheet{Hidden: f.u32() != 0}
			f.take(4)
			s.ID, s.Name = f.string(), f.string()
			if f.short {
				return bookfile.ErrCorrupt
			}
			if out.Sheets = append(out.Sheets, s); len(out.Sheets) > bookfile.MostSheets {
				return bookfile.ErrSheets
			}
		case outerBook, thisSheet, addIns:
			books++
		case thisBook:
			own[books] = true
			books++
		case outerSheets:
			for range min(f.u32(), bookfile.Listed) {
				places = append(places, place{f.u32(), f.u32(), f.u32()})
				if f.short {
					break
				}
			}
		case definedName:
			const hidden, builtin = 1 << 0, 1 << 5
			flags := f.u32()
			f.take(5)
			n := defined{name: f.string()}
			formula := fields{b: f.take(int(min(f.u32(), 1<<20)))}
			if f.short || flags&(hidden|builtin) != 0 || len(names) >= bookfile.Listed {
				return nil
			}
			var ok bool
			if n.sheet, n.at, ok = area(&formula); ok {
				names = append(names, n)
			}
		}
		return nil
	})
	for _, n := range names {
		if n.sheet >= len(places) {
			continue
		}
		if at := places[n.sheet]; own[at.book] && at.first == at.last && int64(at.first) < int64(len(out.Sheets)) {
			out.Names = append(out.Names, bookfile.ListedName{Sheet: out.Sheets[at.first].Name, Named: bookfile.Named{Name: n.name, Range: n.at}})
		}
	}
	return out, err
}

// area is the block of cells that a formula is, and no more, with the place of its sheet in the list of them.
func area(f *fields) (sheet int, at bookfile.Range, ok bool) {
	const reference, block, column = 0x3A, 0x3B, 0x3FFF
	switch kind := f.u8() & 0x3F; kind | 0x20 {
	case reference:
		sheet = f.u16()
		row, left := f.u32(), f.u16()&column
		at = bookfile.Range{Left: left + 1, Top: int(row) + 1, Right: left + 1, Bottom: int(row) + 1}
	case block:
		sheet = f.u16()
		top, bottom, left, right := f.u32(), f.u32(), f.u16()&column, f.u16()&column
		at = bookfile.Range{Left: left + 1, Top: int(top) + 1, Right: right + 1, Bottom: int(bottom) + 1}
	default:
		return 0, at, false
	}
	return sheet, at, !f.short && len(f.b) == 0 && whole(at)
}

func whole(at bookfile.Range) bool {
	return at.Left <= at.Right && at.Top <= at.Bottom && at.Right <= bookfile.MostColumns && at.Bottom <= bookfile.MostRows
}

// block reads a block of cells as a record has it.
func (f *fields) block() bookfile.Range {
	top, bottom, left, right := f.u32(), f.u32(), f.u32(), f.u32()
	return bookfile.Range{Left: int(left) + 1, Top: int(top) + 1, Right: int(right) + 1, Bottom: int(bottom) + 1}
}

// table is an Excel table's name and range.
func table(p *bookfile.Parts, f *zip.File) (out bookfile.Named, err error) {
	err = records(p, f, func(number int, f *fields) error {
		if number != tableBegin {
			return nil
		}
		at := f.block()
		f.take(48)
		name, shown := f.string(), f.string()
		if shown != "" {
			name = shown
		}
		if !f.short && whole(at) {
			out = bookfile.Named{Name: name, Range: at}
		}
		return io.EOF
	})
	return out, err
}

func styles(out *bookfile.Styles, p *bookfile.Parts, f *zip.File) error {
	inCells := false
	return records(p, f, func(number int, f *fields) error {
		switch number {
		case numberFormat:
			if id, code := f.u16(), f.string(); !f.short {
				out.Code(id, code)
			}
		case stylesBegin:
			inCells = true
		case stylesEnd:
			inCells = false
		case cellStyle:
			if inCells {
				f.take(2)
				out.Cell(f.u16())
			}
		}
		return nil
	})
}

// load reads the texts a workbook's cells share.
func load(t *bookfile.Texts, f *zip.File) error {
	r, err := f.Open()
	if err != nil {
		return wrongTexts(err)
	}
	defer func() { _ = r.Close() }()
	var buf []byte
	var own error
	err = each(r, func(number int, f *fields) error {
		if own = t.Stopped(); own != nil || number != sharedText {
			return own
		}
		f.take(1)
		if buf = f.text(buf[:0]); f.short {
			return bookfile.ErrCorrupt
		}
		own = t.Add(buf)
		return own
	})
	if err != nil && own == nil {
		return wrongTexts(err)
	}
	return err
}

func wrongTexts(err error) error { return errors.New("its texts can't be read: " + err.Error()) }
