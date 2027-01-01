package odsfile

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// reader reads rows, for one goroutine.
type reader struct {
	prefixes prefixes
	book     *bookfile.Book
	// null is the day that the workbook counts from.
	null time.Time
	// text is a cell's as it is read.
	text []byte
}

// errMore is a row that goes on past what was read.
var errMore = errors.New("the row goes on")

// Read takes a row to be its element, and what is ahead of it.
func (r *reader) Read(raw []byte, at int, last bool, row *bookfile.Row) (next int, ok bool, err error) {
	row.Reset()
	c := &cursor{raw: raw, at: at}
	for {
		t, err := c.next()
		switch {
		case err == errMore && c.at == len(raw) && last:
			row.None = true
			return len(raw), true, nil
		case err == nil && t.kind == end && r.prefixes.is(t.name, table, "table"):
			row.End = true
			return c.at, true, nil
		case err == nil && t.kind == start && r.prefixes.is(t.name, table, "table-row"):
			repeated := int64(0)
			if repeated, err = r.row(c, t, row); err == nil {
				if len(row.Cells) == 0 {
					row.After = repeated - 1
				}
				row.Done()
				return c.at, true, nil
			}
		}
		if err == errMore {
			if last {
				return at, false, bookfile.ErrCut
			}
			return at, false, nil
		}
		if err != nil {
			return at, false, err
		}
	}
}

// cursor goes through the tokens of raw. Its error is errMore where raw ends.
type cursor struct {
	raw []byte
	at  int
}

func (c *cursor) next() (token, error) {
	for {
		t, after, ok, err := next(c.raw, c.at)
		if err != nil {
			return t, err
		}
		if !ok {
			if t.kind == text {
				c.at = after
			}
			return t, errMore
		}
		if c.at = after; t.kind != other {
			return t, nil
		}
	}
}

// skip goes past the end of the element whose beginning was just read.
func (c *cursor) skip(t token) error {
	for depth := btoi(!t.alone); depth > 0; {
		t, err := c.next()
		if err != nil {
			return err
		}
		switch {
		case t.kind == end:
			depth--
		case t.kind == start && !t.alone:
			depth++
		}
	}
	return nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (r *reader) row(c *cursor, begins token, row *bookfile.Row) (repeated int64, err error) {
	repeated = 1
	for b := begins.attributes; ; {
		name, value, rest, ok := attribute(b)
		if !ok {
			break
		}
		switch s, name := r.prefixes.of(name); {
		case s != table:
		case string(name) == "number-rows-repeated":
			repeated = count(value)
		case string(name) == "visibility":
			row.Hidden = string(value) == "collapse" || string(value) == "filter"
		}
		b = rest
	}
	column := 0
	for !begins.alone {
		t, err := c.next()
		if err != nil {
			return 0, err
		}
		switch t.kind {
		case end:
			// What is not a cell is gone past whole, so this is the row's.
			return repeated, nil
		case start:
			if !r.prefixes.is(t.name, table, "table-cell") && !r.prefixes.is(t.name, table, "covered-table-cell") {
				if err := c.skip(t); err != nil {
					return 0, err
				}
				continue
			}
			if column, err = r.cell(c, t, column, row); err != nil {
				return 0, err
			}
		}
	}
	return repeated, nil
}

// cell is what a cell's element says of it.
type cell struct {
	kind, extended string
	value          []byte
	stated         bool
	formula        bool
	repeated       int64
}

// cell adds a cell to the row, as often as it repeats, where it holds something. It is the last column it takes.
func (r *reader) cell(c *cursor, t token, column int, row *bookfile.Row) (int, error) {
	x := cell{repeated: 1}
	for b := t.attributes; ; {
		name, value, rest, ok := attribute(b)
		if !ok {
			break
		}
		b = rest
		switch s, name := r.prefixes.of(name); s {
		case table:
			switch string(name) {
			case "number-columns-repeated":
				x.repeated = count(value)
			case "formula":
				x.formula = true
			}
		case office:
			switch string(name) {
			case "value-type":
				x.kind = string(value)
			case "value", "date-value", "time-value", "boolean-value", "string-value":
				x.value, x.stated = value, true
			}
		case extended:
			if string(name) == "value-type" {
				x.extended = string(value)
			}
		}
	}
	r.text = r.text[:0]
	paragraphs := 0
	if !t.alone {
		var err error
		if paragraphs, err = r.content(c); err != nil {
			return column, err
		}
	}
	after := int64(column) + x.repeated
	if x.kind == "" && paragraphs == 0 && !x.formula || (x.kind == "string" || x.kind == "") && !x.formula && !x.stated && len(r.text) == 0 {
		return int(min(after, bookfile.MostColumns+1)), nil
	}
	if after > bookfile.MostColumns {
		return column, fmt.Errorf("a row has more than %d cells", bookfile.MostColumns)
	}
	if err := r.add(row, bookfile.Cell{Column: column + 1, Style: -1, Formula: x.formula}, &x, paragraphs > 0); err != nil {
		return column, err
	}
	for range x.repeated - 1 {
		row.Repeat()
	}
	return int(after), nil
}

// add adds a cell by its stated value, and by its text where that says more.
func (r *reader) add(row *bookfile.Row, c bookfile.Cell, x *cell, shown bool) error {
	from := len(row.Buf)
	// A number that shows an error is one of an array's, whose formula is in its first cell.
	if x.extended == "error" || (x.formula || x.kind == "float") && isError(r.text) {
		row.Buf = append(row.Buf, r.text...)
		c.Kind = bookfile.Error
		row.Add(c, from)
		return nil
	}
	if x.kind == "" && x.formula && !shown {
		c.Kind = bookfile.Uncalculated
		row.AddHeld(c)
		return nil
	}
	if x.kind == "" && x.formula && len(bytes.TrimSpace(r.text)) == 0 {
		// An empty text, in a format that puts spaces around one.
		r.text = r.text[:0]
	}
	value := bytes.TrimSpace(x.value)
	switch x.kind {
	case "boolean":
		if v := string(value); v == "true" || v == "false" {
			row.AddBool(c, v == "true")
			r.show(row, from)
			return nil
		}
		// A number that shows as one has itself here.
		fallthrough
	case "float", "percentage", "currency":
		n, err := strconv.ParseFloat(string(value), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) || !bookfile.Numeric(value) {
			break
		}
		if padded(r.text, value) {
			c.Kind, c.Value = bookfile.Padded, n
			row.Buf = append(row.Buf, r.text...)
			row.Add(c, from)
			return nil
		}
		r.book.AddNumber(row, c, n, value)
		r.show(row, from)
		return nil
	case "date":
		if !dated(value) {
			break
		}
		r.book.AddISO(row, c, value)
		r.show(row, from)
		return nil
	case "time":
		var ok bool
		if row.Buf, c.Value, ok = appendClock(row.Buf, value); !ok {
			break
		}
		if at, moment := r.moment(c.Value); moment {
			row.Buf, c.Value = row.Buf[:from], 0
			r.book.AddISO(row, c, []byte(at))
			r.show(row, from)
			return nil
		}
		c.Kind = bookfile.Time
		row.Add(c, from)
		r.show(row, from)
		return nil
	}
	var err error
	if x.kind == "string" && x.stated && (x.formula || len(x.value) > 0 || !shown) {
		row.Buf, err = plain(row.Buf, x.value)
	} else if row.Buf = append(row.Buf, r.text...); !shown {
		// Its type is one that is not known, or its value is not of its type.
		row.Buf, err = plain(row.Buf, x.value)
	}
	if len(row.Buf)-from > bookfile.LongestText {
		err = bookfile.ErrLongText
	}
	row.Add(c, from)
	return err
}

// moment is the date of a length of time that is none: a date whose format shows its hours alone is written as the time
// since the workbook's first day, and LibreOffice too takes one of so many hours for a date. One that shows them all is
// a length.
func (r *reader) moment(days float64) (string, bool) {
	const hours = 0x7FFF
	shown := bytes.TrimSpace(r.text)
	all, _ := strconv.ParseInt(string(shown[:len(shown)-len(bytes.TrimLeft(shown, "0123456789"))]), 10, 64)
	if days*24 < hours || all >= hours {
		return "", false
	}
	whole, part := math.Modf(days)
	at := r.null.AddDate(0, 0, int(min(whole, 1<<30))).Add(time.Duration(math.Round(part*24*60*60*1000)) * time.Millisecond)
	return at.Format("2006-01-02T15:04:05.999"), at.Year() < 10_000
}

// show keeps a cell's text where it is not the value that Buf holds from a place on.
func (r *reader) show(row *bookfile.Row, from int) {
	text := bytes.TrimSpace(r.text)
	if to := len(row.Buf); len(text) > 0 && !bytes.Equal(row.Buf[from:], text) {
		row.Buf = append(row.Buf, text...)
		row.Show(to)
	}
}

// dated says whether a date begins with a day as ISO 8601 writes one.
func dated(v []byte) bool {
	v = bytes.TrimPrefix(v, []byte("-"))
	n := bytes.IndexByte(v, '-')
	if n < 4 || len(v) < n+6 || v[n+3] != '-' || len(v) > n+6 && v[n+6] != 'T' {
		return false
	}
	for i, c := range v[:n+6] {
		if (c < '0' || c > '9') && i != n && i != n+3 {
			return false
		}
	}
	return true
}

// isError says whether a formula's text is an error's, as Excel or LibreOffice has it.
func isError(text []byte) bool {
	switch string(text) {
	case "#DIV/0!", "#N/A", "#NAME?", "#NULL!", "#NUM!", "#REF!", "#VALUE!", "#GETTING_DATA", "#SPILL!", "#CALC!":
		return true
	}
	number, ok := bytes.CutPrefix(text, []byte("Err:"))
	return ok && len(number) == 3 && number[0] >= '0' && number[0] <= '9'
}

// padded says whether a text is a whole number with more zeros ahead of it, or with dashes in it.
func padded(text, number []byte) bool {
	if len(text) <= len(number) || len(number) == 0 {
		return false
	}
	at, begun := len(number), text[0] != '-'
	for i := len(text) - 1; i >= 0; i-- {
		switch c := text[i]; {
		case c == '-':
		case c < '0' || c > '9':
			return false
		case at > 0:
			if at--; number[at] != c {
				return false
			}
		case c != '0':
			return false
		}
	}
	return begun && at == 0
}

// content reads what a cell's element holds: its text, in paragraphs, and how many those are.
func (r *reader) content(c *cursor) (paragraphs int, err error) {
	for depth := 0; ; {
		t, err := c.next()
		if err != nil {
			return 0, err
		}
		switch t.kind {
		case text:
			if depth == 0 {
				continue
			}
			if t.literal {
				r.text = append(r.text, t.text...)
			} else if r.text, err = plain(r.text, t.text); err != nil {
				return 0, err
			}
		case end:
			if depth == 0 {
				return paragraphs, nil
			}
			depth--
		case start:
			s, name := r.prefixes.of(t.name)
			switch {
			case depth == 0 && s == words && (string(name) == "p" || string(name) == "h"):
				if paragraphs++; paragraphs > 1 {
					r.text = append(r.text, '\n')
				}
			case depth == 0 || s != words:
				// A comment, or a drawing.
				if err := c.skip(t); err != nil {
					return 0, err
				}
				continue
			default:
				if skipped := r.special(name, t.attributes); skipped {
					if err := c.skip(t); err != nil {
						return 0, err
					}
					continue
				}
			}
			depth += btoi(!t.alone)
		}
		if len(r.text) > bookfile.LongestText {
			return 0, bookfile.ErrLongText
		}
	}
}

// special adds what an element of a paragraph stands for. It is true of one whose own text is none of the cell's.
func (r *reader) special(name, attributes []byte) bool {
	switch string(name) {
	case "s":
		n := int64(1)
		for {
			name, value, rest, ok := attribute(attributes)
			if !ok {
				break
			}
			if _, local := r.prefixes.of(name); string(local) == "c" {
				n = count(value)
			}
			attributes = rest
		}
		for range min(n, bookfile.LongestText+1) {
			r.text = append(r.text, ' ')
		}
	case "tab":
		r.text = append(r.text, '\t')
	case "line-break":
		r.text = append(r.text, '\n')
	case "note", "ruby-text":
		return true
	}
	return false
}

// appendClock appends a length of time, which the file has as "PT36H05M07.5S", as "36:05:07.5", and its part of a day.
func appendClock(out, v []byte) (_ []byte, days float64, ok bool) {
	negative := false
	if len(v) > 0 && v[0] == '-' {
		negative, v = true, v[1:]
	}
	if len(v) < 3 || v[0] != 'P' {
		return out, 0, false
	}
	var d, h, m, s int64
	var fraction []byte
	clock := false
	for v = v[1:]; len(v) > 0; {
		if v[0] == 'T' {
			clock, v = true, v[1:]
			continue
		}
		n := 0
		for n < len(v) && v[n] >= '0' && v[n] <= '9' {
			n++
		}
		number, err := strconv.ParseInt(string(v[:n]), 10, 32)
		if v = v[n:]; err != nil || len(v) == 0 {
			return out, 0, false
		}
		if v[0] == '.' || v[0] == ',' {
			n = bytes.IndexByte(v, 'S')
			if n < 0 || !clock || !bookfile.Numeric(v[1:n]) {
				return out, 0, false
			}
			fraction, v = bytes.TrimRight(v[1:n], "0"), v[n:]
		}
		switch unit := v[0]; {
		case unit == 'D' && !clock:
			d = number
		case unit == 'H' && clock:
			h = number
		case unit == 'M' && clock:
			m = number
		case unit == 'S' && clock:
			s = number
		default:
			return out, 0, false
		}
		v = v[1:]
	}
	all := ((d*24+h)*60+m)*60 + s
	part, _ := strconv.ParseFloat("0."+string(fraction)+"0", 64)
	days = (float64(all) + part) / (24 * 60 * 60)
	if negative {
		out, days = append(out, '-'), math.Copysign(days, -1)
	}
	out = fmt.Appendf(out, "%02d:%02d:%02d", all/3600, all/60%60, all%60)
	if len(fraction) > 0 {
		out = append(append(out, '.'), fraction...)
	}
	return out, days, true
}
