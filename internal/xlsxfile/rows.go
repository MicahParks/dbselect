package xlsxfile

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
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
}

// Row is a row of a sheet, whose cells hold until the next is read.
type Row struct {
	// Number is the row's in the sheet, zero where the file leaves it out: one more than the row before it.
	Number int64
	Cells  []Cell
	// End is what ends the rows, and None white space.
	End, None bool
	// Hidden is a row the sheet does not show, by a filter or by hand.
	Hidden bool
	// Buf holds the cells' text. A reader appends to it.
	Buf []byte
}

var errCut = errors.New("it ends inside a row")

// Reader reads rows, for one goroutine.
type Reader struct {
	rows *Rows
	raw  []byte
	pos  int
	in   *bytes.Reader
	d    *xml.Decoder
	base int
	// spans are the cells' texts in Buf, which may move as it grows.
	spans [][2]int
	value []byte
}

func (r *Rows) Reader() *Reader { return &Reader{rows: r} }

// Read reads the row at a place in raw. It is not ok where raw ends before the row does; last says raw is all there is.
func (r *Reader) Read(raw []byte, at int, last bool, row *Row) (next int, ok bool, err error) {
	if r.d == nil || at == 0 || at != r.pos || len(raw) != len(r.raw) || &raw[0] != &r.raw[0] {
		r.raw, r.base = raw, at
		r.in = bytes.NewReader(raw[at:])
		r.d = xml.NewDecoder(r.in)
	}
	r.pos = -1
	*row = Row{Cells: row.Cells[:0], Buf: row.Buf}
	next, err = r.read(row)
	if err != nil {
		short := r.in.Len() == 0
		r.d = nil
		switch {
		case short && !last:
			return at, false, nil
		case short && err == io.EOF && row.Number < 0:
			row.None = true
			return len(raw), true, nil
		case short:
			return at, false, errCut
		}
		return at, false, err
	}
	r.pos = next
	return next, true, nil
}

func (r *Reader) read(row *Row) (int, error) {
	row.Number = -1
	for {
		t, err := r.d.RawToken()
		if err != nil {
			return 0, err
		}
		switch e := t.(type) {
		case xml.StartElement:
			if e.Name.Local != "row" {
				return 0, fmt.Errorf("%s is among its rows", e.Name.Local)
			}
			row.Number = 0
			if n := attr(e, "r"); n != "" {
				if row.Number, err = strconv.ParseInt(n, 10, 64); err != nil || row.Number < 1 || row.Number > MostRows {
					return 0, fmt.Errorf("a row has the number %q", n)
				}
			}
			row.Hidden = isTrue(attr(e, "hidden"))
			return r.cells(row)
		case xml.EndElement:
			if e.Name.Local == "sheetData" {
				row.End = true
				return r.base + int(r.d.InputOffset()), nil
			}
		}
	}
}

// cells reads a row's to its end.
func (r *Reader) cells(row *Row) (int, error) {
	r.spans = r.spans[:0]
	column := 0
	for {
		t, err := r.d.RawToken()
		if err != nil {
			return 0, err
		}
		switch e := t.(type) {
		case xml.StartElement:
			if e.Name.Local != "c" {
				continue
			}
			column++
			style, kind := 0, ""
			for _, a := range e.Attr {
				switch a.Name.Local {
				case "r":
					at, _, ok := parseCell(a.Value)
					if !ok || at == 0 {
						return 0, fmt.Errorf("a cell has the place %q", a.Value)
					}
					column = at
				case "s":
					style, _ = strconv.Atoi(a.Value)
				case "t":
					kind = a.Value
				}
			}
			if column > MostColumns {
				return 0, fmt.Errorf("a row has more than %d cells", MostColumns)
			}
			if err := r.cell(row, column, style, kind); err != nil {
				return 0, err
			}
		case xml.EndElement:
			if e.Name.Local == "row" {
				for i, s := range r.spans {
					if s[0] >= 0 {
						row.Cells[i].Text = row.Buf[s[0]:s[1]:s[1]]
					}
				}
				return r.base + int(r.d.InputOffset()), nil
			}
		}
	}
}

// cell reads a cell that has begun, and adds it to the row where it holds something.
func (r *Reader) cell(row *Row, column, style int, kind string) error {
	from := len(row.Buf)
	r.value = r.value[:0]
	inValue, has, formula := false, false, false
	var in rich
	inline, depth := false, 0
	for {
		t, err := r.d.RawToken()
		if err != nil {
			return err
		}
		switch e := t.(type) {
		case xml.StartElement:
			// What is deeper is an extension's.
			if depth++; depth == 1 {
				switch e.Name.Local {
				case "v":
					inValue, has = true, true
				case "f":
					formula = true
				case "is":
					inline, has = true, true
				}
			}
			in.start(e.Name.Local)
		case xml.CharData:
			switch {
			case inValue:
				r.value = append(r.value, e...)
			case inline && in.reads():
				row.Buf = append(row.Buf, e...)
			}
			if len(row.Buf)-from > longestText || len(r.value) > longestText {
				return errLongText
			}
		case xml.EndElement:
			in.end(e.Name.Local)
			if depth--; depth == 0 {
				inValue, inline = false, false
			}
			if e.Name.Local == "c" {
				if !has || len(r.value) == 0 && kind != "inlineStr" && kind != "str" {
					if formula {
						r.add(row, Cell{Column: column, Kind: Uncalculated, Style: -1, Formula: true}, nil)
					}
					return nil
				}
				had := len(row.Cells)
				if err := r.finish(row, column, style, kind, from); err != nil {
					return err
				}
				if len(row.Cells) > had {
					row.Cells[had].Formula = formula
				}
				return nil
			}
		}
	}
}

func (r *Reader) add(row *Row, c Cell, span *[2]int) {
	row.Cells = append(row.Cells, c)
	if span == nil {
		span = &[2]int{-1, -1}
	}
	r.spans = append(r.spans, *span)
}

// finish makes the cell of what was read of it: its value, or the text that is in Buf from a place on.
func (r *Reader) finish(row *Row, column, style int, kind string, from int) error {
	c := Cell{Column: column, Style: -1}
	put := func(text []byte) {
		row.Buf = append(row.Buf, text...)
		r.add(row, c, &[2]int{from, len(row.Buf)})
	}
	switch kind {
	case "s":
		i, err := strconv.Atoi(string(bytes.TrimSpace(r.value)))
		if err != nil || i < 0 {
			return fmt.Errorf("a cell is the text number %q", r.value)
		}
		// It holds as long as the workbook is open.
		if c.Text, err = r.rows.book.texts.at(i); err != nil {
			return err
		}
		r.add(row, c, nil)
	case "inlineStr", "str":
		row.Buf = append(row.Buf, r.value...)
		row.Buf = unescape(row.Buf, from)
		put(nil)
	case "b":
		c.Kind = Bool
		text := "false"
		if v := string(bytes.TrimSpace(r.value)); isTrue(v) {
			text = "true"
		}
		put([]byte(text))
	case "e":
		c.Kind = Error
		put(r.value)
	case "d":
		// An ISO date, as few programs write.
		c.Kind = Date
		v := bytes.TrimSuffix(bytes.TrimSpace(r.value), []byte("Z"))
		if i := bytes.IndexByte(v, 'T'); i >= 0 {
			v[i], c.Kind = ' ', Moment
		} else if bytes.IndexByte(v, ':') >= 0 {
			c.Kind = Time
		}
		put(v)
	default:
		return r.number(row, column, style, from)
	}
	return nil
}

func (r *Reader) number(row *Row, column, style, from int) error {
	c := Cell{Column: column, Kind: Number, Style: style}
	v := bytes.TrimSpace(r.value)
	n, err := strconv.ParseFloat(string(v), 64)
	c.Value = n
	if err != nil && !errors.Is(err, strconv.ErrRange) || !numeric(v) {
		// It is kept as what is there.
		c.Kind, c.Style = Text, -1
		row.Buf = append(row.Buf, r.value...)
		r.add(row, c, &[2]int{from, len(row.Buf)})
		return nil
	}
	c.Value = n
	if style >= 0 && style < len(r.rows.book.formats) {
		f := r.rows.book.formats[style]
		if f.Date || f.Time {
			if text, kind, ok := f.Moment(n, r.rows.book.Dates1904); ok {
				c.Kind, c.Early = kind&^early, kind&early != 0
				row.Buf = append(row.Buf, text...)
				r.add(row, c, &[2]int{from, len(row.Buf)})
				return nil
			}
		}
		if text, ok := f.Pad(v); ok {
			c.Kind = Padded
			row.Buf = append(row.Buf, text...)
			r.add(row, c, &[2]int{from, len(row.Buf)})
			return nil
		}
	}
	row.Buf = appendShortest(row.Buf, v, n)
	r.add(row, c, &[2]int{from, len(row.Buf)})
	return nil
}

// storedDigits is how many digits Excel writes of a number, which tell every 64-bit float from the next.
const storedDigits = 17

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

// numeric reports the letters of a decimal number alone: Go reads more as one.
func numeric(v []byte) bool {
	for _, c := range v {
		if (c < '0' || c > '9') && c != '-' && c != '+' && c != '.' && c|0x20 != 'e' {
			return false
		}
	}
	return len(v) > 0
}
