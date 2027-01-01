package xlsbfile

import (
	"encoding/binary"
	"io"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/codepage"
)

// The records that are read, by their numbers in [MS-XLSB].
const (
	rowHeader     = 0
	cellRK        = 2
	cellError     = 3
	cellBool      = 4
	cellReal      = 5
	cellText      = 6
	cellShared    = 7
	formulaText   = 8
	formulaNumber = 9
	formulaBool   = 10
	formulaError  = 11
	shortBlank    = 12
	shortRK       = 13
	shortError    = 14
	shortBool     = 15
	shortReal     = 16
	shortText     = 17
	shortShared   = 18
	sharedText    = 19
	definedName   = 39
	numberFormat  = 44
	cellStyle     = 47
	cellRich      = 62
	fileVersion   = 128
	sheetEnd      = 130
	rowsBegin     = 145
	rowsEnd       = 146
	bookFacts     = 153
	listedSheet   = 156
	bookView      = 158
	mergedCells   = 176
	mergesEnd     = 178
	tableBegin    = 343
	outerBook     = 355
	thisBook      = 357
	thisSheet     = 358
	outerSheets   = 362
	stylesBegin   = 617
	stylesEnd     = 618
	addIns        = 667
)

// header reads what a record begins with: its number, and how many bytes follow. It is not ok where b ends first.
func header(b []byte) (number, size, length int, ok bool) {
	if len(b) == 0 {
		return 0, 0, 0, false
	}
	number, length = int(b[0]), 1
	if b[0]&0x80 != 0 {
		if len(b) < 2 {
			return 0, 0, 0, false
		}
		number, length = int(b[0]&0x7F)|int(b[1]&0x7F)<<7, 2
	}
	for shift := 0; ; shift += 7 {
		if length == len(b) {
			return 0, 0, 0, false
		}
		c := b[length]
		size |= int(c&0x7F) << shift
		if length++; c&0x80 == 0 || shift == 21 {
			return number, size, length, true
		}
	}
}

// longestHeader is a record's number and length at most.
const longestHeader = 6

// fields reads what a record holds. What lies past its end is zero, and sets short.
type fields struct {
	b     []byte
	short bool
}

func (f *fields) take(n int) []byte {
	if n < 0 || n > len(f.b) {
		f.short, f.b = true, nil
		return make([]byte, min(max(n, 0), 64))
	}
	out := f.b[:n]
	f.b = f.b[n:]
	return out
}

func (f *fields) u8() byte    { return f.take(1)[0] }
func (f *fields) u16() int    { return int(binary.LittleEndian.Uint16(f.take(2))) }
func (f *fields) u32() uint32 { return binary.LittleEndian.Uint32(f.take(4)) }

// text appends a text of UTF-16, whose length goes ahead of it. A length of all ones is no text.
func (f *fields) text(out []byte) []byte {
	n := f.u32()
	if n == 1<<32-1 || f.short {
		return out
	}
	if int64(n)*2 > int64(len(f.b)) {
		f.short = true
		return out
	}
	return codepage.AppendWide(out, f.take(int(n)*2))
}

func (f *fields) string() string { return string(f.text(nil)) }

// longestRecord bounds one that is held, which a text and its runs of fonts may be.
const longestRecord = 16 << 20

// each hands fn a part's records, until the part ends or fn is io.EOF.
func each(r io.Reader, fn func(number int, f *fields) error) error {
	var head [longestHeader]byte
	var held []byte
	have := 0
	for {
		n, err := io.ReadFull(r, head[have:])
		if have += n; have == 0 && err == io.EOF {
			return nil
		}
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		number, size, length, ok := header(head[:have])
		if !ok || size > longestRecord {
			return bookfile.ErrCorrupt
		}
		if cap(held) < size {
			held = make([]byte, size)
		}
		held = held[:size]
		rest := copy(held, head[length:have])
		have = copy(head[:], head[min(length+size, have):have])
		if rest < size {
			if _, err := io.ReadFull(r, held[rest:]); err == io.EOF || err == io.ErrUnexpectedEOF {
				return bookfile.ErrCorrupt
			} else if err != nil {
				return err
			}
		}
		if err := fn(number, &fields{b: held}); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}
