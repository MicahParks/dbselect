package odsfile

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

const (
	// mostRows is what LibreOffice gives its largest sheets.
	mostRows = 1 << 24
	// mostRuns is how many runs of rows a workbook may be in.
	mostRuns = 4 << 20
	// nearRow is how far apart two rows may be to be read as one run.
	nearRow = 1024
)

// mostCopies is how many bytes the rows of a workbook may come to, each that repeats as often as it does. Only tests
// change it.
var mostCopies int64 = 64 << 30

var (
	errRows   = fmt.Errorf("it has more than %d rows", mostRows)
	errCopies = fmt.Errorf("its repeated rows come to more than %d GB", mostCopies>>30)
	errRuns   = errors.New("its rows lie too far apart")
)

// run is rows that are together in the workbook's part: where they are in it, and how often they repeat there. at is
// where they begin among the sheet's rows put one after another, each as often as it repeats.
type run struct{ at, raw, length, copies int64 }

// sheet is where a sheet's rows are.
type sheet struct {
	name   string
	hidden bool
	runs   []run
	size   int64
	bookfile.Starts
	merges []bookfile.Range
	// err is why no more of its rows are read.
	err error
}

// area is a name of a range, as the workbook writes it.
type area struct{ name, at, base string }

// finder goes once through a workbook's part, as it is unpacked, and notes where each sheet's rows are.
type finder struct {
	prefixes  prefixes
	rows      *reader
	sheets    []*sheet
	areas     []area
	null      string
	hidden    map[string]bool
	style     string
	copies    int64
	runs      int
	merged    int
	done      bool
	documents int

	// held is what is not gone through yet, from a place in the part on, and at the place in it of the next token.
	held []byte
	from int64
	at   int
	// depth is how many elements are open, and the rest how many were as the one it is named for began: zero where it
	// is not open.
	depth, inBook, inSheet, inRow, skipped int

	sheet *sheet
	// number is how many rows come before the one that begins at begins, whose element does at element. ended is where
	// the row before it ended, and apart says that more than the marks of a group of rows is between the two.
	number, begins, element, ended int64
	apart                          bool
	repeated, column               int64
	// judging says that the row repeats, and is held to its end to see whether it holds something.
	judging bool
	row     bookfile.Row
}

// seen goes on with what was unpacked next.
func (f *finder) seen(_ int64, p []byte) error {
	// What was gone through is let go of, a row that is to be judged excepted.
	keep := f.at
	if f.judging {
		keep = int(f.element - f.from)
	}
	n := copy(f.held, f.held[keep:])
	f.held, f.from, f.at = append(f.held[:n], p...), f.from+int64(keep), f.at-keep
	if len(f.held) > 2*bookfile.Longest {
		return bookfile.ErrCorrupt
	}
	for f.at < len(f.held) {
		if f.held[f.at] != '<' {
			n := bytes.IndexByte(f.held[f.at:], '<')
			if n < 0 {
				f.at = len(f.held)
				return nil
			}
			f.at += n
		}
		t, after, ok, err := next(f.held, f.at)
		if err != nil || !ok {
			return err
		}
		begins := f.from + int64(f.at)
		f.at = after
		switch t.kind {
		case start:
			if f.depth == 0 {
				if f.documents++; f.documents > 1 {
					return bookfile.ErrCorrupt
				}
				f.prefixes = prefixesOf(t.attributes)
				f.rows.prefixes = f.prefixes
			}
			f.depth++
			if err := f.starts(t, begins); err != nil {
				return err
			}
			if t.alone {
				f.ends(begins)
			}
		case end:
			if f.depth == 0 {
				return bookfile.ErrCorrupt
			}
			f.ends(begins)
		}
	}
	return nil
}

// starts reads an element's beginning.
func (f *finder) starts(t token, begins int64) error {
	if f.skipped != 0 {
		return nil
	}
	s, local := f.prefixes.of(t.name)
	switch {
	case f.inRow != 0:
		if f.depth == f.inRow+1 && s == table && f.sheet.err == nil {
			f.cell(t)
		}
	case f.inSheet != 0 && s == table && string(local) == "table-row":
		f.inRow, f.element, f.begins = f.depth, begins, f.ended
		if f.apart || begins-f.ended > nearRow {
			f.begins = begins
		}
		f.repeated, f.column = 1, 0
		if v, ok := f.attribute(t, table, "number-rows-repeated"); ok {
			f.repeated = count(v)
		}
		f.judging = f.repeated > 1 && f.sheet.err == nil
	case f.inSheet != 0:
		return f.inside(t, s, string(local))
	case f.inBook != 0:
		return f.outside(t, s, string(local))
	case s == office && string(local) == "spreadsheet":
		f.inBook = f.depth
	case s == style && string(local) == "style":
		v, _ := f.attribute(t, style, "name")
		f.style = string(v)
	case s == style && string(local) == "table-properties":
		if v, _ := f.attribute(t, table, "display"); string(v) == "false" {
			f.hidden[f.style] = true
		}
	}
	return nil
}

// inside reads an element of a sheet that is no row.
func (f *finder) inside(t token, s space, local string) error {
	switch {
	case s == table && (local == "table-rows" || local == "table-header-rows" || local == "table-row-group"):
	case s == words && local == "soft-page-break":
	case s == table && local == "named-range":
		return f.named(t, "cell-range-address")
	case s == table && local == "named-expressions":
		f.apart = true
	case s == table && (local == "table" || local == "shapes"):
		f.skipped = f.depth
		f.apart = true
	default:
		f.apart = true
	}
	return nil
}

// outside reads an element that is beside the sheets.
func (f *finder) outside(t token, s space, local string) (err error) {
	if s != table {
		return nil
	}
	switch local {
	case "dde-links", "tracked-changes":
		f.skipped = f.depth
	case "null-date":
		v, _ := f.attribute(t, table, "date-value")
		f.null = string(v)
	case "named-range":
		return f.named(t, "cell-range-address")
	case "database-range":
		return f.named(t, "target-range-address")
	case "table":
		f.inSheet = f.depth
		x := &sheet{}
		v, _ := f.attribute(t, table, "name")
		if x.name, err = worth(v); err != nil {
			return err
		}
		styled, _ := f.attribute(t, table, "style-name")
		x.hidden = f.hidden[string(styled)]
		f.sheet, f.number, f.ended, f.apart = x, 0, f.from+int64(f.at), false
		// LibreOffice keeps what its cells refer to in other files as sheets of their names.
		if string(styled) == "ta_extref" || strings.HasPrefix(x.name, "'") && strings.Contains(x.name, "'#") {
			return nil
		}
		if x.name == "" {
			x.name = fmt.Sprintf("Sheet%d", len(f.sheets)+1)
		}
		if f.sheets = append(f.sheets, x); len(f.sheets) > bookfile.MostSheets {
			return bookfile.ErrSheets
		}
	}
	return nil
}

func (f *finder) attribute(t token, s space, local string) ([]byte, bool) {
	for b := t.attributes; ; {
		name, value, rest, ok := attribute(b)
		if !ok {
			return nil, false
		}
		if f.prefixes.is(name, s, local) {
			return value, true
		}
		b = rest
	}
}

func (f *finder) named(t token, at string) error {
	name, _ := f.attribute(t, table, "name")
	where, _ := f.attribute(t, table, at)
	// A filter's range has a name that no one gave it.
	if len(f.areas) >= bookfile.Listed || bytes.HasPrefix(name, []byte("__Anonymous")) {
		return nil
	}
	var a area
	var err error
	if a.name, err = worth(name); err == nil {
		a.at, err = worth(where)
	}
	if base, ok := f.attribute(t, table, "base-cell-address"); ok && err == nil {
		a.base, err = worth(base)
	}
	f.areas = append(f.areas, a)
	return err
}

// cell notes the cells that one covers.
func (f *finder) cell(t token) {
	if !bytes.Contains(t.attributes, []byte("number-")) {
		f.column++
		return
	}
	repeated, across, down := int64(1), int64(1), int64(1)
	for b := t.attributes; ; {
		name, value, rest, ok := attribute(b)
		if !ok {
			break
		}
		if s, local := f.prefixes.of(name); s == table {
			switch string(local) {
			case "number-columns-repeated":
				repeated = count(value)
			case "number-columns-spanned":
				across = count(value)
			case "number-rows-spanned":
				down = count(value)
			}
		}
		b = rest
	}
	if (across > 1 || down > 1) && f.column+across <= bookfile.MostColumns && f.number+down <= mostRows {
		at := bookfile.Range{Left: int(f.column) + 1, Top: int(f.number) + 1, Right: int(f.column + across), Bottom: int(f.number + down)}
		if f.merged++; f.merged > bookfile.MostMerges {
			f.sheet.err = bookfile.ErrMerges
			return
		}
		f.sheet.merges = append(f.sheet.merges, at)
	}
	f.column = min(f.column+repeated, bookfile.MostColumns)
}

// ends reads an element's end, which begins at a place in the part. Its own end is where the next token is.
func (f *finder) ends(begins int64) {
	after := f.from + int64(f.at)
	switch f.depth {
	case f.skipped:
		f.skipped = 0
	case f.inRow:
		f.inRow = 0
		f.ended, f.apart = after, false
		if f.sheet.err == nil {
			f.sheet.err = f.keep(after)
		}
		f.judging = false
	case f.inSheet:
		f.inSheet = 0
		if f.sheet.err == nil && len(f.sheet.runs) > 0 {
			f.sheet.Add(f.sheet.size, f.number)
			f.sheet.err = f.add(begins, after, 1)
		}
		f.sheet = nil
	case f.inBook:
		f.inBook = 0
		f.done = true
	}
	f.depth--
}

// keep notes the row that ends at a place.
func (f *finder) keep(after int64) error {
	copies := int64(1)
	if f.judging {
		// One that can't be read says so where it is.
		_, _, err := f.rows.Read(f.held[f.element-f.from:f.at], 0, true, &f.row)
		f.row.Buf = f.row.Buf[:0]
		if err == nil && len(f.row.Cells) > 0 {
			copies, f.begins = f.repeated, f.element
		}
	}
	if f.number+copies > mostRows {
		// Past the last row that a program has are empty ones at most.
		if f.repeated > 1 && copies == 1 {
			f.number += f.repeated
			return nil
		}
		return errRows
	}
	at := f.sheet.size
	if err := f.add(f.begins, after, copies); err != nil {
		return err
	}
	if copies > 1 {
		f.sheet.AddEach(at, f.number, after-f.begins, copies)
	} else {
		f.sheet.Add(at, f.number)
	}
	f.number += f.repeated
	return nil
}

// add puts a run of the part after the sheet's rows so far.
func (f *finder) add(from, to, copies int64) error {
	x, length := f.sheet, to-from
	if f.copies += length * copies; f.copies > mostCopies || length > mostCopies {
		return errCopies
	}
	if last := len(x.runs) - 1; copies == 1 && last >= 0 && x.runs[last].copies == 1 && x.runs[last].raw+x.runs[last].length == from {
		x.runs[last].length += length
	} else {
		if f.runs++; f.runs > mostRuns {
			return errRuns
		}
		x.runs = append(x.runs, run{at: x.size, raw: from, length: length, copies: copies})
	}
	x.size += length * copies
	return nil
}
