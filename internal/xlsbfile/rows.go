package xlsbfile

import (
	"bufio"
	"context"
	"fmt"
	"io"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// sheet is a sheet's rows as they are unpacked.
type sheet struct {
	*bookfile.Content
	bookfile.Starts
	book *bookfile.Book
	// begin is where the rows do, and ended where what follows them does, once the sheet has been prepared.
	begin, ended int64
}

// open finds where a sheet's rows begin.
func open(b *bookfile.Book, c *bookfile.Content) (*bookfile.Rows, error) {
	for length := int64(64 << 10); ; length *= 8 {
		head := make([]byte, min(length, c.Size, bookfile.Longest))
		if _, err := c.ReadAt(head, 0); err != nil && err != io.EOF {
			return nil, err
		}
		for at := 0; ; {
			number, size, n, ok := header(head[at:])
			if !ok {
				break
			}
			if number == rowsBegin {
				s := &sheet{Content: c, book: b, begin: int64(at + n + size)}
				if s.begin > c.Size {
					return nil, bookfile.ErrCut
				}
				return &bookfile.Rows{Bytes: c, Start: s.begin, Size: c.Size, Source: s}, nil
			}
			if at += n + size; at >= len(head) {
				break
			}
		}
		if length >= min(c.Size, bookfile.Longest) {
			return nil, bookfile.ErrNoRows
		}
	}
}

// Prepare notes where the rows begin, which their bytes alone do not tell.
func (s *sheet) Prepare(ctx context.Context, ready func(n int64)) error {
	told := bookfile.Progress(ready)
	at, held := s.begin, make([]byte, 0, 2*longestHeader)
	s.Starts = bookfile.Starts{}
	first := true
	err := s.Content.Prepare(ctx, func(off int64, p []byte) error {
		for s.ended == 0 && at < off+int64(len(p)) {
			b := p[max(at-off, 0):]
			if len(held) > 0 {
				b = append(held, b[:min(len(b), longestHeader)]...)
			}
			number, size, n, ok := header(b)
			if !ok {
				// It goes on in what is unpacked next.
				held = append(held[:0], b...)
				break
			}
			held = held[:0]
			if number == rowHeader || number == rowsEnd {
				begins := at
				if first {
					// What is ahead of the first row is read with it.
					begins, first = s.begin, false
				}
				s.Add(begins, 0)
			}
			if at += int64(n + size); number == rowsEnd {
				s.ended = at
			}
		}
		return told(off, p)
	})
	if err == nil && s.ended == 0 {
		err = bookfile.ErrCut
	}
	return err
}

// Number finds none: each row has its own.
func (s *sheet) Number(int64) (int64, bool) { return 0, false }

func (s *sheet) Merges() ([]bookfile.Range, error) {
	if s.ended == 0 {
		return nil, nil
	}
	var out []bookfile.Range
	rest := io.NewSectionReader(s, s.ended, min(s.Size-s.ended, 4*bookfile.Longest))
	err := each(bufio.NewReaderSize(rest, 64<<10), func(number int, f *fields) error {
		switch number {
		case mergedCells:
			if at := f.block(); !f.short && whole(at) {
				out = append(out, at)
			}
			if len(out) > bookfile.MostMerges {
				return bookfile.ErrMerges
			}
		case mergesEnd, sheetEnd:
			return io.EOF
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.book.Merged(out)
}

// reader reads rows, for one goroutine.
type reader struct{ book *bookfile.Book }

func (s *sheet) Reader() bookfile.Reader { return &reader{book: s.book} }

// Read takes a row to be its header and all that follows it, up to the next one's.
func (r *reader) Read(raw []byte, at int, last bool, row *bookfile.Row) (next int, ok bool, err error) {
	row.Reset()
	begun := false
	column := 0
	for p := at; ; {
		number, size, n, ok := header(raw[p:])
		if !ok || size > len(raw)-p-n {
			switch {
			case !last:
				return at, false, nil
			case p < len(raw):
				return at, false, bookfile.ErrCut
			}
			// What ends here is a part of the sheet, whose own end Prepare has found.
			row.None = !begun
			row.Done()
			return p, true, nil
		}
		switch {
		case number == rowsEnd && !begun:
			row.End = true
			return p + n + size, true, nil
		case begun && (number == rowsEnd || number == rowHeader):
			row.Done()
			return p, true, nil
		}
		f := fields{b: raw[p+n : p+n+size]}
		p += n + size
		switch {
		case number == rowHeader:
			begun = true
			const hidden = 0x10
			row.Number = int64(f.u32()) + 1
			f.take(7)
			if row.Hidden = f.u8()&hidden != 0; f.short || row.Number > bookfile.MostRows {
				return at, false, fmt.Errorf("a row has the number %d", row.Number)
			}
		case number >= 1 && number <= shortShared || number == cellRich:
			if !begun {
				return at, false, bookfile.ErrCorrupt
			}
			if column, err = r.cell(number, &f, column, row); err != nil {
				return at, false, err
			}
		}
	}
}

// cell adds a cell to the row where it holds something, and is its column, which a short one leaves out.
func (r *reader) cell(number int, f *fields, column int, row *bookfile.Row) (int, error) {
	if number >= shortBlank && number <= shortShared {
		column++
		if number == shortBlank {
			return column, nil
		}
		number += cellRK - shortRK
	} else {
		column = int(min(f.u32(), bookfile.MostColumns)) + 1
	}
	c := bookfile.Cell{Column: column, Style: int(f.u32() & 0xFFFFFF)}
	if column > bookfile.MostColumns {
		return column, fmt.Errorf("a row has more than %d cells", bookfile.MostColumns)
	}
	c.Formula = number >= formulaText && number <= formulaError
	from := len(row.Buf)
	switch number {
	case cellRK:
		r.book.AddNumber(row, c, bookfile.RK(f.u32()), nil)
	case cellReal, formulaNumber:
		r.book.AddNumber(row, c, bookfile.Double(f.take(8)), nil)
	case cellError, formulaError:
		row.AddError(c, f.u8())
	case cellBool, formulaBool:
		row.AddBool(c, f.u8() != 0)
	case cellShared:
		c.Style = -1
		var err error
		if c.Text, err = r.book.Texts.At(int(f.u32())); err != nil {
			return column, err
		}
		row.AddHeld(c)
	case cellText, formulaText, cellRich:
		if c.Style = -1; number == cellRich {
			f.take(1)
		}
		if row.Buf = f.text(row.Buf); len(row.Buf)-from > bookfile.LongestText {
			return column, bookfile.ErrLongText
		}
		row.Add(c, from)
	}
	if f.short {
		return column, fmt.Errorf("the cell %s%d is cut short", bookfile.Letters(column), row.Number)
	}
	return column, nil
}
