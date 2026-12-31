// Package dbffile reads dBASE tables (.dbf) as dBASE III, IV, and 7, Clipper, FoxPro, and Visual FoxPro write them,
// with their memo files. It reads a record from its bytes alone, so records are read in any order and by many
// goroutines at once, and it writes nothing.
package dbffile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
)

// MostFields is far more than any dBASE allows in a table.
const MostFields = 4096

var (
	errNotTable  = errors.New("it is not a dBASE table: it does not begin as one")
	errOld       = errors.New("it is a dBASE II table, which is not read")
	errEncrypted = errors.New("it is encrypted by dBASE and can't be read")
	errCut       = errors.New("it is cut short inside its header")
	errNoFields  = errors.New("its header names no column")
	// ErrEndMark is a record that is the mark of the table's end.
	ErrEndMark = errors.New("the mark of the table's end is where the header promises a record")
)

// Kind is what a field's bytes are.
type Kind uint8

const (
	// Unread is a field of a type that is not read, or of a width its type can't have.
	Unread Kind = iota
	Text
	// Number is one written in digits, Integer that without a decimal place, or a 32-bit one.
	Number
	Integer
	Date
	Moment
	Bool
	Memo
	// Binary is a picture, an object, or bytes that are no text.
	Binary
	// Currency has four decimal places, and Double is a 64-bit float.
	Currency
	Double
)

// Field is a column.
type Field struct {
	// Name is as the file has it, in its encoding.
	Name []byte
	// Type is the letter the file gives it.
	Type byte
	Kind Kind
	// At is where it begins in a record, and Width how many bytes it is.
	At, Width int
	Decimals  int
	// varying is a field whose last byte is its length where it is not full.
	varying bool
	// full and null are the bits in the record's flags that say it varies and is NULL, below zero where none does.
	full, null int
	raw        bool
}

// Table is what a file's header says.
type Table struct {
	// Version is the program whose kind of file it is, "dBASE IV".
	Version string
	Fields  []Field
	// Records is how many the header promises, from Start on, each of Width bytes.
	Records int64
	Start   int64
	Width   int
	// Driver is the number the header names its encoding by, zero where it does not, and Encoding the encoding's name,
	// empty where the number is not known or not read.
	Driver   byte
	Encoding string

	seven, fox bool
	flags      int
}

var versions = map[byte]string{
	0x03: "dBASE III", 0x83: "dBASE III", 0x43: "dBASE IV", 0x63: "dBASE IV", 0x8B: "dBASE IV", 0x8E: "dBASE IV", 0xCB: "dBASE IV",
	0x04: "dBASE 7", 0x8C: "dBASE 7", 0x05: "dBASE 5", 0xF5: "FoxPro 2", 0xFB: "FoxBASE", 0xE5: "Clipper",
	0x30: "Visual FoxPro", 0x31: "Visual FoxPro", 0x32: "Visual FoxPro",
}

// Read reads a table's header.
func Read(file io.ReaderAt, size int64) (*Table, error) {
	var head [68]byte
	n, err := file.ReadAt(head[:], 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if n < 33 {
		return nil, errNotTable
	}
	t := &Table{
		Version: versions[head[0]], Records: int64(binary.LittleEndian.Uint32(head[4:])),
		Start: int64(binary.LittleEndian.Uint16(head[8:])), Width: int(binary.LittleEndian.Uint16(head[10:])), Driver: head[29],
	}
	if head[0] == 2 {
		return nil, errOld
	}
	if t.Version == "" || head[2] > 12 || head[3] > 31 || t.Start < 33 || t.Width < 1 {
		return nil, errNotTable
	}
	if head[15] == 1 && t.Version == "dBASE IV" {
		return nil, errEncrypted
	}
	if t.Start > size {
		return nil, errCut
	}
	t.seven, t.fox = t.Version == "dBASE 7", t.Version == "Visual FoxPro"
	from, each := 32, 32
	if t.seven {
		from, each = 68, 48
	}
	header := make([]byte, t.Start)
	if _, err := file.ReadAt(header, 0); err != nil && err != io.EOF {
		return nil, err
	}
	var list [][]byte
	for at := from; at+each <= len(header) && header[at] != 0x0D; at += each {
		list = append(list, header[at:at+each])
	}
	if len(list) == 0 {
		return nil, errNoFields
	}
	if len(list) > MostFields {
		return nil, errNotTable
	}
	if !t.layOut(list, false) {
		return nil, fmt.Errorf("its header is damaged: its columns are wider than its records of %d bytes", t.Width)
	}
	if len(t.Fields) == 0 {
		return nil, errNoFields
	}
	t.Encoding = drivers[t.Driver]
	if t.seven && t.Encoding == "" {
		t.Encoding = driverNamed(head[32:64])
	}
	return t, nil
}

// layOut places the fields in a record. It is false where they do not fit one. Clipper and FoxPro keep the high byte
// of a long text's width where a number has its decimals: that is tried where the fields leave some of a record over.
func (t *Table) layOut(list [][]byte, long bool) bool {
	fields, at, bit, flags := []Field{}, 1, 0, 0
	for _, d := range list {
		f := Field{Type: d[11], Width: int(d[16]), Decimals: int(d[17]), At: at, full: -1, null: -1}
		name, about := d[:11], d[18]
		if t.seven {
			name, f.Type, f.Width, f.Decimals, about = d[:32], d[32], int(d[33]), int(d[34]), 0
		}
		if i := bytes.IndexByte(name, 0); i >= 0 {
			name = name[:i]
		}
		f.Name = slices.Clone(bytes.TrimSpace(name))
		if f.Type == 'C' && long {
			f.Width |= f.Decimals << 8
		}
		if !t.fox {
			about = 0
		}
		if at += f.Width; at > t.Width {
			return false
		}
		f.raw = about&4 != 0
		f.Kind = t.kind(f)
		if (f.Type == 'V' || f.Type == 'Q') && f.Kind != Unread {
			f.varying, f.full, bit = true, bit, bit+1
		}
		if about&2 != 0 {
			f.null, bit = bit, bit+1
		}
		if t.fox && (f.Type == '0' || about&1 != 0) {
			// Visual FoxPro's own field, which says what of the others is NULL.
			if f.Type == '0' {
				flags = f.At
			}
			continue
		}
		fields = append(fields, f)
	}
	if !long && at < t.Width && slices.ContainsFunc(fields, func(f Field) bool { return f.Type == 'C' && f.Decimals > 0 }) {
		// They stand without the high bytes where those are too wide.
		if t.layOut(list, true) {
			return true
		}
	}
	for i := range fields {
		f := &fields[i]
		if last := max(f.full, f.null); flags == 0 || flags+last/8 >= t.Width {
			f.varying, f.full, f.null = false, -1, -1
		}
	}
	t.Fields, t.flags = fields, flags
	return true
}

func (t *Table) kind(f Field) Kind {
	wide := func(k Kind, widths ...int) Kind {
		if slices.Contains(widths, f.Width) {
			return k
		}
		return Unread
	}
	switch f.Type {
	case 'C':
		return Text
	case 'V':
		if t.fox && f.Width > 0 {
			return Text
		}
	case 'N':
		if f.Decimals == 0 {
			return Integer
		}
		return Number
	case 'F':
		return Number
	case 'D':
		return wide(Date, 8)
	case 'L':
		return wide(Bool, 1)
	case 'M':
		return wide(Memo, 4, 10)
	case 'G', 'P', 'W':
		return wide(Memo, 4, 10)
	case 'I':
		return wide(Integer, 4)
	case '+':
		if t.seven {
			return wide(Integer, 4)
		}
	case 'T':
		return wide(Moment, 8)
	case 'Y':
		return wide(Currency, 8)
	case 'O':
		if t.seven {
			return wide(Double, 8)
		}
	case 'B':
		if f.Width == 8 && !t.seven {
			return Double
		}
		return wide(Memo, 10)
	case 'Q':
		if t.fox && f.Width > 0 {
			return Binary
		}
	}
	return Unread
}

// Whole is how many whole records a file of some size holds of the ones promised.
func (t *Table) Whole(size int64) int64 {
	return min(t.Records, max(size-t.Start, 0)/int64(t.Width))
}

// Extra is how many whole records follow the last one the header counts.
func (t *Table) Extra(file io.ReaderAt, size int64) int64 {
	from, n := t.Start+t.Records*int64(t.Width), int64(0)
	if n = (size - from) / int64(t.Width); from >= size || n == 0 {
		return 0
	}
	var mark [1]byte
	if _, err := file.ReadAt(mark[:], from); err != nil || mark[0] != ' ' && mark[0] != '*' {
		return 0
	}
	return n
}

// Memos reports whether a column's values are in a memo file.
func (t *Table) Memos() bool {
	return slices.ContainsFunc(t.Fields, func(f Field) bool { return f.Kind == Memo })
}
