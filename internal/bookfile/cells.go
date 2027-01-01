package bookfile

import (
	"bytes"
	"math"
	"strconv"
)

// Kind is what a cell holds.
type Kind uint8

const (
	Text Kind = iota
	// Number is one as the file writes it, and Padded one with the zeros of its format.
	Number
	Padded
	Bool
	// Error is one of Excel's, "#N/A".
	Error
	// Date is 2024-03-01, Moment that and a time, and Time a time alone.
	Date
	Moment
	Time
	// Uncalculated is a formula without a result, which holds nothing.
	Uncalculated

	// early marks a date on or before the 29 February 1900 that never was.
	early Kind = 1 << 7
)

// Cell is a cell that holds something.
type Cell struct {
	// Column is from 1.
	Column int
	Kind   Kind
	Text   []byte
	// Early is a date that Excel counts by a day that never was.
	Early bool
	// Formula is a cell that computes its value.
	Formula bool
	// Style and Value are a number's as the file has them, a date's among them: Book.Shown is that as Excel shows it.
	// Style is below zero where the cell is no number.
	Style int
	Value float64
	// Shown is a value as its program showed it, of a file that keeps that, empty where it is the Text.
	Shown []byte
}

// Row is a row of a sheet, whose cells hold until the next is read.
type Row struct {
	// Number is the row's in the sheet, zero where the file leaves it out: one more than the row before it.
	Number int64
	Cells  []Cell
	// After is how many empty rows, past one, the file leaves out by this empty one.
	After int64
	// End is what ends the rows, and None white space.
	End, None bool
	// Hidden is a row the sheet does not show, by a filter or by hand.
	Hidden bool
	// Buf holds the cells' text. A reader appends to it.
	Buf []byte

	// spans are where the cells' texts are in Buf, which may move as it grows, until Done.
	spans []span
}

// span is from where to where a cell's Text and its Shown are, from below zero where they are not in Buf.
type span struct{ from, to, shown, end int }

// Reset makes the row an empty one, and keeps what Buf holds.
func (r *Row) Reset() {
	*r = Row{Cells: r.Cells[:0], Buf: r.Buf, spans: r.spans[:0]}
}

// Add adds a cell whose text is what Buf holds from a place on.
func (r *Row) Add(c Cell, from int) {
	r.Cells = append(r.Cells, c)
	r.spans = append(r.spans, span{from: from, to: len(r.Buf), shown: -1})
}

// AddHeld adds a cell whose text, if any, holds by itself.
func (r *Row) AddHeld(c Cell) {
	r.Cells = append(r.Cells, c)
	r.spans = append(r.spans, span{from: -1, shown: -1})
}

// Show has the cell last added show what Buf holds from a place on.
func (r *Row) Show(from int) {
	last := &r.spans[len(r.spans)-1]
	last.shown, last.end = from, len(r.Buf)
}

// Repeat adds the cell last added once more, in the next column.
func (r *Row) Repeat() {
	c := r.Cells[len(r.Cells)-1]
	c.Column++
	r.Cells = append(r.Cells, c)
	r.spans = append(r.spans, r.spans[len(r.spans)-1])
}

// Done finds the cells' texts in Buf, which grows no more.
func (r *Row) Done() {
	for i, s := range r.spans {
		if s.from >= 0 {
			r.Cells[i].Text = r.Buf[s.from:s.to:s.to]
		}
		if s.shown >= 0 {
			r.Cells[i].Shown = r.Buf[s.shown:s.end:s.end]
		}
	}
}

// AddNumber adds a number as its style has it: a date, a time, a padded text, or else itself. stored is its text in the
// file, nil where the file has only its 64 bits.
func (b *Book) AddNumber(row *Row, c Cell, n float64, stored []byte) {
	from := len(row.Buf)
	c.Kind, c.Value = Number, n
	if math.IsNaN(n) || stored == nil && math.IsInf(n, 0) {
		row.Buf = append(row.Buf, "#NUM!"...)
		c.Kind, c.Style, c.Value = Error, -1, 0
		row.Add(c, from)
		return
	}
	var plain [32]byte
	if stored == nil {
		stored = appendDouble(plain[:0], n)
	}
	if f := b.Styles.of(c.Style); f != nil {
		if f.Date || f.Time {
			if text, kind, ok := f.Moment(n, b.Dates1904); ok {
				c.Kind, c.Early = kind&^early, kind&early != 0
				row.Buf = append(row.Buf, text...)
				row.Add(c, from)
				return
			}
		}
		if text, ok := f.Pad(stored); ok {
			c.Kind = Padded
			row.Buf = append(row.Buf, text...)
			row.Add(c, from)
			return
		}
	}
	row.Buf = appendShortest(row.Buf, stored, n)
	row.Add(c, from)
}

// AddISO adds a date, a time, or both as ISO 8601 writes them, with the number that Excel has for one.
func (b *Book) AddISO(row *Row, c Cell, v []byte) {
	from := len(row.Buf)
	row.Buf = append(row.Buf, bytes.TrimSuffix(bytes.TrimSpace(v), []byte("Z"))...)
	c.Kind, c.Style = Date, -1
	if i := bytes.IndexByte(row.Buf[from:], 'T'); i >= 0 {
		row.Buf[from+i], c.Kind = ' ', Moment
	} else if bytes.IndexByte(row.Buf[from:], ':') >= 0 {
		c.Kind = Time
	}
	c.Value, _, _, _ = Serial(string(row.Buf[from:]))
	if b.Dates1904 && c.Value != 0 && c.Kind != Time {
		c.Value -= days1904
	}
	row.Add(c, from)
}

// storedDigits is how many digits Excel writes of a number, which tell every 64-bit float from the next.
const storedDigits = 17

// appendDouble appends a number as Excel writes it to an .xlsx: a whole one of up to 17 digits without an exponent.
func appendDouble(out []byte, n float64) []byte {
	if size := math.Abs(n); size != 0 && size < 1e-6 || size >= 1e15 && (size >= 1e17 || n != math.Trunc(n)) {
		return strconv.AppendFloat(out, n, 'E', -1, 64)
	}
	return strconv.AppendFloat(out, n, 'f', -1, 64)
}

// appendShortest appends a number as the shortest digits that are the same 64-bit float: Excel stores 19.99 as
// 19.989999999999998. A whole number, and one of more digits than Excel writes, stay as they are.
func appendShortest(out, v []byte, n float64) []byte {
	digits, broken, zero := 0, false, true
	for _, c := range v {
		if c|0x20 == 'e' {
			broken = true
			break
		}
		broken = broken || c == '.'
		zero = zero && (c < '1' || c > '9')
		if c >= '0' && c <= '9' && (digits > 0 || c != '0') {
			digits++
		}
	}
	if !broken || digits > storedDigits || math.IsInf(n, 0) || n == 0 && (!zero || math.Signbit(n)) {
		return append(out, v...)
	}
	// Past 15 digits a whole number would read as exact.
	if size := math.Abs(n); size != 0 && (size < 1e-6 || size >= 1e15) {
		return strconv.AppendFloat(out, n, 'E', -1, 64)
	}
	return strconv.AppendFloat(out, n, 'f', -1, 64)
}

// Numeric reports the letters of a decimal number alone: Go reads more as one.
func Numeric(v []byte) bool {
	for _, c := range v {
		if (c < '0' || c > '9') && c != '-' && c != '+' && c != '.' && c|0x20 != 'e' {
			return false
		}
	}
	return len(v) > 0
}
