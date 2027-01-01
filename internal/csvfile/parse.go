package csvfile

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// field is a field's place in a buffer's view.
type field struct {
	start, end int
	form       form
}

// form is how a field is written.
type form uint8

const (
	// quoted is a field between quotes, which start and end leave out, and doubled one that holds a quote written twice.
	quoted form = 1 << iota
	doubled
	// trailed is a quoted field with text after its closing quote, which is part of its value: start and end hold it all.
	trailed
)

// buffer is a run of a file's bytes and the row read from it last.
type buffer struct {
	layout Layout
	decoder
	stop [256]bool
	raw  []byte
	// view is raw with a byte a unit, in which only a delimiter, a quote, and a line break look like one.
	view []byte
	own  []byte
	// clean says that every byte of raw is text its encoding reads.
	clean  bool
	fields []field
	// narrow is a file of one column, where an empty line is a row: its field has no value, and is written so.
	narrow bool

	// foreign reads the rows where they are not CSV, and cells is the one read last, raw's bytes from and to.
	foreign  RowReader
	cells    Cells
	from, to int
}

func newBuffer(l Layout) *buffer {
	b := &buffer{layout: l, decoder: newDecoder(l.Encoding)}
	b.stop[l.Delimiter], b.stop['\r'], b.stop['\n'] = true, true, true
	return b
}

// mask makes the view of raw, which begins a character at from.
func (b *buffer) mask(from int) {
	if b.foreign != nil || !b.masks(b.layout) {
		b.view = b.raw
		return
	}
	n := len(b.raw) / b.unit
	if cap(b.own) < n {
		b.own = make([]byte, n+n/4)
	}
	b.view = b.own[:n]
	b.codec.mask(b.view[from:], b.raw[from*b.unit:n*b.unit])
}

// next reads the row at a place in the view and returns where the one after it begins. It is not ok where the view
// ends before the row does; last says that the view ends the file.
func (b *buffer) next(at int, last bool) (after int, ok bool, err error) {
	if b.foreign != nil {
		return b.readForeign(at, last)
	}
	v, i, quote := b.view, at, b.layout.Quote
	b.fields = b.fields[:0]
	for {
		start := i
		if quote != 0 && i < len(v) && v[i] == quote {
			i++
			how := quoted
			for {
				j := bytes.IndexByte(v[i:], quote)
				if j < 0 {
					if last {
						return at, false, ErrUnclosed
					}
					return at, false, nil
				}
				if i += j + 1; i == len(v) {
					if !last {
						return at, false, nil
					}
					break
				}
				if v[i] != quote {
					break
				}
				how |= doubled
				i++
			}
			if i < len(v) && !b.stop[v[i]] {
				for i < len(v) && !b.stop[v[i]] {
					i++
				}
				b.fields = append(b.fields, field{start, i, how | trailed})
			} else {
				b.fields = append(b.fields, field{start + 1, i - 1, how})
			}
		} else {
			for i < len(v) && !b.stop[v[i]] {
				i++
			}
			b.fields = append(b.fields, field{start: start, end: i})
		}
		if i == len(v) {
			return i, last, nil
		}
		c := v[i]
		i++
		switch c {
		case '\n':
			return i, true, nil
		case '\r':
			if i == len(v) {
				return i, last, nil
			}
			if v[i] == '\n' {
				i++
			}
			return i, true, nil
		}
	}
}

// blank reports the row read last as an empty line, which is no row but in a file of one column.
func (b *buffer) blank() bool {
	if b.foreign != nil {
		return b.cells.None || b.cells.LeftOut || b.cells.End
	}
	return !b.narrow && len(b.fields) == 1 && b.fields[0].form == 0 && b.fields[0].start == b.fields[0].end
}

// Row is one row as it is read. It and its values hold until the next is read.
type Row struct {
	// Number is the row's place in the file, from 0, the header not counted.
	Number int64
	// Label is its number as whoever reads the file counts it.
	Label int64
	// Offset is the byte it begins at.
	Offset  int64
	b       *buffer
	scratch []byte
}

// Len is how many fields the row has, whatever its file's others have.
func (r *Row) Len() int {
	if r.b.foreign != nil {
		return len(r.b.cells.cells)
	}
	return len(r.b.fields)
}

// Has reports a field the row has, though it may have no value.
func (r *Row) Has(i int) bool {
	if r.b.foreign == nil {
		return i < len(r.b.fields)
	}
	_, set := r.Cell(i)
	return set || !r.b.cells.named
}

// Cell is a value of a file that is not CSV, and whether the row has it.
func (r *Row) Cell(i int) (Cell, bool) {
	if i >= len(r.b.cells.cells) {
		return Cell{}, false
	}
	c := r.b.cells.cells[i]
	return c, c.set
}

// Problems are what is wrong with a row of a file that is not CSV.
func (r *Row) Problems() []CellProblem { return r.b.cells.Problems }

// Value is a field's text in UTF-8, and nil where the row has no such field or gives it no value: an empty field that
// is not quoted. A quoted empty field is empty text.
func (r *Row) Value(i int) []byte {
	if r.b.foreign != nil {
		c, _ := r.Cell(i)
		return c.Text
	}
	if i >= len(r.b.fields) {
		return nil
	}
	f := r.b.fields[i]
	if f.form == 0 && f.start == f.end {
		return nil
	}
	raw := r.b.raw[f.start*r.b.unit : f.end*r.b.unit]
	if f.form&(doubled|trailed) == 0 && (r.b.plain() && (r.b.clean || utf8.Valid(raw)) || r.b.unit == 1 && ascii(raw)) {
		return raw
	}
	from := len(r.scratch)
	r.scratch = r.b.decode(r.scratch, raw)
	if f.form&(doubled|trailed) != 0 {
		r.scratch = append(r.scratch[:from], unquote(r.scratch[from:], r.b.layout.Quote, f.form&trailed != 0)...)
	}
	return r.scratch[from:len(r.scratch):len(r.scratch)]
}

// Text is the row as the file has it, up to about limit bytes, and whether that is all of it.
func (r *Row) Text(limit int) (string, bool) {
	raw := r.raw()
	all := len(raw) <= limit
	if !all {
		raw = raw[:limit/2*2]
	}
	text := string(r.b.decode(nil, raw))
	if !all {
		// The last character may be cut.
		text = strings.TrimRight(text, "\uFFFD")
	}
	return text, all
}

// Readable reports a row whose every byte is text in the file's encoding.
func (r *Row) Readable() bool { return r.b.foreign != nil || r.b.clean || r.b.readable(r.raw()) }

// plain reports a file in UTF-8, whose bytes are its text.
func (b *buffer) plain() bool { return b.unit == 1 && b.single == nil && b.multi == nil }

// raw is the row's bytes as the file has them, without its line ending.
func (r *Row) raw() []byte {
	if r.b.foreign != nil {
		return r.b.raw[r.b.from:r.b.to]
	}
	first, last := r.b.fields[0], r.b.fields[len(r.b.fields)-1]
	from, to := first.start, last.end
	if first.form&quoted != 0 && first.form&trailed == 0 {
		from--
	}
	if last.form&quoted != 0 && last.form&trailed == 0 {
		to++
	}
	return r.b.raw[from*r.b.unit : to*r.b.unit]
}

// unquote takes the doubling from a value's quotes in place. A trailed one still has the quotes around it, and what
// follows the closing one is as it stands.
func unquote(v []byte, quote byte, trailed bool) []byte {
	out := v[:0]
	i := 0
	if trailed {
		i = 1
	}
	for ; i < len(v); i++ {
		if v[i] == quote {
			if i+1 < len(v) && v[i+1] == quote {
				i++
			} else if trailed {
				return append(out, v[i+1:]...)
			}
		}
		out = append(out, v[i])
	}
	return out
}
