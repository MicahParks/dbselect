package xlsfile

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// sheet is a sheet's rows.
type sheet struct {
	joined
	book *book
}

// Prepare has nothing to ready: the rows were found as the sheet was opened.
func (s *sheet) Prepare(ctx context.Context, ready func(n int64)) error {
	ready(s.size)
	if s.err != nil {
		return s.err
	}
	return ctx.Err()
}

// Number finds none: each cell has its row's.
func (s *sheet) Number(int64) (int64, bool) { return 0, false }

func (s *sheet) Merges() ([]bookfile.Range, error) { return s.book.Merged(slices.Clone(s.merges)) }

func (s *sheet) Reader() bookfile.Reader { return &reader{sheet: s} }

// reader reads rows, for one goroutine.
type reader struct {
	*sheet
	wide []byte
}

// record is where the record at a place in raw ends, and its kind. It is not ok where raw ends first.
func record(raw []byte, at int) (kind, end int, ok bool) {
	if at+headSize > len(raw) {
		return 0, 0, false
	}
	end = at + headSize + int(binary.LittleEndian.Uint16(raw[at+2:]))
	return int(binary.LittleEndian.Uint16(raw[at:])), end, end <= len(raw)
}

// fields are what the record at a place holds, and those that continue it.
func (r *reader) fields(raw []byte, at int) *fields {
	_, end, _ := record(raw, at)
	return &fields{b: raw[at+headSize : end], wide: r.wide[:0], more: func() ([]byte, bool) {
		kind, after, ok := record(raw, end)
		if !ok || kind != continued {
			return nil, false
		}
		b := raw[end+headSize : after]
		end = after
		return b, true
	}}
}

// Read takes a row to be all the cells of its number that are together.
func (r *reader) Read(raw []byte, at int, last bool, row *bookfile.Row) (next int, ok bool, err error) {
	row.Reset()
	cut := func() (int, bool, error) {
		if last {
			return at, false, bookfile.ErrCut
		}
		return at, false, nil
	}
	for p := at; ; {
		kind, end, ok := record(raw, p)
		switch {
		case !ok && last && p == len(raw):
			// The sheet has no end: whoever readied it was told.
			row.None = row.Number == 0
			row.Done()
			return p, true, nil
		case !ok:
			return cut()
		case kind == endOf && row.Number == 0:
			row.End = true
			return end, true, nil
		case kind == endOf:
			row.Done()
			return p, true, nil
		case !isCell(kind) || end-p < headSize+4:
			return at, false, bookfile.ErrCorrupt
		}
		number := int64(binary.LittleEndian.Uint16(raw[p+headSize:])) + 1
		if row.Number != 0 && number != row.Number {
			row.Done()
			return p, true, nil
		}
		row.Number = number
		row.Hidden = r.hidden[(number-1)/64]&(1<<((number-1)%64)) != 0
		// result is the text of a formula, in a record after it.
		cell, result := p, -1
		for p = end; ; {
			kind, after, ok := record(raw, p)
			if !ok && (!last || p < len(raw)) {
				return cut()
			}
			if !ok || !follows(kind) {
				break
			}
			if kind == formulaText && result < 0 {
				result = p
			}
			p = after
		}
		f := r.fields(raw, cell)
		f.skip(2)
		var text *fields
		if result >= 0 {
			text = r.fields(raw, result)
		}
		if err := r.cell(kind, row, f, text); err != nil {
			return at, false, err
		}
	}
}

// cell adds what a record holds to the row.
func (r *reader) cell(kind int, row *bookfile.Row, f, result *fields) error {
	c := bookfile.Cell{Column: f.u16() + 1}
	style := f.u16()
	c.Style = style
	switch kind {
	case voidCell, multipleVoid:
		return nil
	case numberCell:
		r.book.AddNumber(row, c, math.Float64frombits(f.uint(8)), nil)
	case rkCell:
		r.book.AddNumber(row, c, bookfile.RK(f.u32()), nil)
	case multipleRK:
		r.book.AddNumber(row, c, bookfile.RK(f.u32()), nil)
		for len(f.b) >= 2+4+2 {
			c.Column++
			c.Style = f.u16()
			r.book.AddNumber(row, c, bookfile.RK(f.u32()), nil)
		}
	case sharedCell:
		var err error
		c.Style = -1
		if c.Text, err = r.book.Texts.At(int(f.u32())); err != nil {
			return err
		}
		row.AddHeld(c)
	case textCell, richCell:
		r.text(row, c, f)
	case boolCell:
		value, wrong := byte(f.u8()), f.u8()
		if wrong != 0 {
			row.AddError(c, value)
		} else {
			row.AddBool(c, value != 0)
		}
	case formulaCell, formulaCell3, formulaCell4:
		c.Formula = true
		value, flags := f.uint(8), f.u16()
		r.formula(row, c, value, flags, result)
	}
	if c.Column > bookfile.MostColumns {
		return fmt.Errorf("a row has more than %d cells", bookfile.MostColumns)
	}
	if f.short || result != nil && result.short {
		return fmt.Errorf("the cell %s%d is cut short", bookfile.Letters(c.Column), row.Number)
	}
	return nil
}

func (r *reader) text(row *bookfile.Row, c bookfile.Cell, f *fields) {
	from := len(row.Buf)
	row.Buf = f.text(row.Buf, r.book.old)
	r.wide = f.wide
	c.Style = -1
	row.Add(c, from)
}

// formula adds a formula's result, which the workbook keeps as it was last calculated.
func (r *reader) formula(row *bookfile.Row, c bookfile.Cell, value uint64, flags int, result *fields) {
	const (
		// left is a formula that its program did not calculate, as it says by both flags: always calculate it, and do so
		// once the file is open. One alone is on formulas that have their result.
		left = 3

		isText, isBool, isError, isEmpty = 0, 1, 2, 3
	)
	kind, other := value&0xFF, value>>48 == 0xFFFF
	switch {
	case !other && (value != 0 || flags&left != left):
		r.book.AddNumber(row, c, math.Float64frombits(value), nil)
	case other && kind == isText && result != nil:
		r.text(row, c, result)
	case other && kind == isEmpty && flags&left != left:
		c.Style = -1
		row.Add(c, len(row.Buf))
	case other && kind == isBool:
		row.AddBool(c, value>>16&0xFF != 0)
	case other && kind == isError:
		row.AddError(c, byte(value>>16))
	default:
		c.Kind, c.Style = bookfile.Uncalculated, -1
		row.AddHeld(c)
	}
}
