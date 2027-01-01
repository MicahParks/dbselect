package xlsxfile

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// reader reads rows, for one goroutine.
type reader struct {
	book  *bookfile.Book
	raw   []byte
	pos   int
	in    *bytes.Reader
	d     *xml.Decoder
	base  int
	value []byte
}

func (s *sheet) Reader() bookfile.Reader { return &reader{book: s.book} }

// Read reads the row at a place in raw. It is not ok where raw ends before the row does; last says raw is all there is.
func (r *reader) Read(raw []byte, at int, last bool, row *bookfile.Row) (next int, ok bool, err error) {
	if r.d == nil || at == 0 || at != r.pos || len(raw) != len(r.raw) || &raw[0] != &r.raw[0] {
		r.raw, r.base = raw, at
		r.in = bytes.NewReader(raw[at:])
		r.d = xml.NewDecoder(r.in)
	}
	r.pos = -1
	row.Reset()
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
			return at, false, bookfile.ErrCut
		}
		return at, false, err
	}
	r.pos = next
	return next, true, nil
}

func (r *reader) read(row *bookfile.Row) (int, error) {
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
			if n := bookfile.Attr(e, "r"); n != "" {
				if row.Number, err = strconv.ParseInt(n, 10, 64); err != nil || row.Number < 1 || row.Number > bookfile.MostRows {
					return 0, fmt.Errorf("a row has the number %q", n)
				}
			}
			row.Hidden = isTrue(bookfile.Attr(e, "hidden"))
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
func (r *reader) cells(row *bookfile.Row) (int, error) {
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
					at, _, ok := bookfile.ParseCell(a.Value)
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
			if column > bookfile.MostColumns {
				return 0, fmt.Errorf("a row has more than %d cells", bookfile.MostColumns)
			}
			if err := r.cell(row, column, style, kind); err != nil {
				return 0, err
			}
		case xml.EndElement:
			if e.Name.Local == "row" {
				row.Done()
				return r.base + int(r.d.InputOffset()), nil
			}
		}
	}
}

// cell reads a cell that has begun, and adds it to the row where it holds something.
func (r *reader) cell(row *bookfile.Row, column, style int, kind string) error {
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
			if len(row.Buf)-from > bookfile.LongestText || len(r.value) > bookfile.LongestText {
				return bookfile.ErrLongText
			}
		case xml.EndElement:
			in.end(e.Name.Local)
			if depth--; depth == 0 {
				inValue, inline = false, false
			}
			if e.Name.Local == "c" {
				if !has || len(r.value) == 0 && kind != "inlineStr" && kind != "str" {
					if formula {
						row.AddHeld(bookfile.Cell{Column: column, Kind: bookfile.Uncalculated, Style: -1, Formula: true})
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

// finish makes the cell of what was read of it: its value, or the text that is in Buf from a place on.
func (r *reader) finish(row *bookfile.Row, column, style int, kind string, from int) error {
	c := bookfile.Cell{Column: column, Style: -1}
	put := func(text []byte) {
		row.Buf = append(row.Buf, text...)
		row.Add(c, from)
	}
	switch kind {
	case "s":
		i, err := strconv.Atoi(string(bytes.TrimSpace(r.value)))
		if err != nil || i < 0 {
			return fmt.Errorf("a cell is the text number %q", r.value)
		}
		// It holds as long as the workbook is open.
		if c.Text, err = r.book.Texts.At(i); err != nil {
			return err
		}
		row.AddHeld(c)
	case "inlineStr", "str":
		row.Buf = append(row.Buf, r.value...)
		row.Buf = unescape(row.Buf, from)
		put(nil)
	case "b":
		c.Kind = bookfile.Bool
		text := "false"
		if v := string(bytes.TrimSpace(r.value)); isTrue(v) {
			text = "true"
		}
		put([]byte(text))
	case "e":
		c.Kind = bookfile.Error
		put(r.value)
	case "d":
		// An ISO date, as few programs write.
		r.book.AddISO(row, c, r.value)
	default:
		return r.number(row, column, style, from)
	}
	return nil
}

func (r *reader) number(row *bookfile.Row, column, style, from int) error {
	c := bookfile.Cell{Column: column, Style: style}
	v := bytes.TrimSpace(r.value)
	n, err := strconv.ParseFloat(string(v), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) || !bookfile.Numeric(v) {
		// It is kept as what is there.
		c.Style, c.Value = -1, n
		row.Buf = append(row.Buf, r.value...)
		row.Add(c, from)
		return nil
	}
	r.book.AddNumber(row, c, n, v)
	return nil
}
