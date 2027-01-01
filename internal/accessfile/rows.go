package accessfile

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind is what a Value is.
type Kind uint8

const (
	Null Kind = iota
	// Whole is Value.Whole, and Real Value.Real.
	Whole
	Real
	// Number is a decimal number's digits, in Value.Bytes, Text is UTF-8, and Bytes are any.
	Number
	Text
	Bytes
	// Moment is 2006-01-02 15:04:05, with a fraction where there is one, or 15:04:05 in a column of times alone.
	Moment
	// Bad is a value that cannot be read: Value.Err says why.
	Bad
)

// Value is one value of a row. Its Bytes hold until the next row.
type Value struct {
	Kind  Kind
	Whole int64
	Real  float64
	Bytes []byte
	Err   error
}

// maxHops is how many times a row may have moved.
const maxHops = 64

// checkEvery is how many pages are read between two looks at the context.
const checkEvery = 64

func (t *Table) live(page []byte) (int, error) {
	l := t.file.layout
	n := u16(page, l.rowsOnPage)
	if l.rowStart+2*n > len(page) {
		return 0, damaged("the table %s has a page of %d rows, which do not fit on it", t.Name, n)
	}
	rows := 0
	for i := range n {
		if u16(page, l.rowStart+2*i)&rowDeleted == 0 {
			rows++
		}
	}
	return rows, nil
}

func (t *Table) measure(ctx context.Context) error {
	f := t.file
	owned, err := f.usage(t.ownedPage, t.ownedRow)
	if err != nil {
		return err
	}
	t.pages, t.starts, t.rows = nil, nil, 0
	t.times = make([]bool, len(t.Columns))
	var dates []int
	for i, c := range t.Columns {
		if t.times[i] = c.Type == DateTime; t.times[i] {
			dates = append(dates, i)
		}
	}
	dated := make([]bool, len(t.Columns))
	for i, number := range owned {
		if i%checkEvery == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		page, err := f.pages.page(number)
		if err != nil {
			return err
		}
		if page[0] != pageData {
			return damaged("page %d of the table %s is not one of rows", number, t.Name)
		}
		if owner := u32(page, 4); owner != t.page {
			return damaged("page %d of the table %s is another's", number, t.Name)
		}
		n, err := t.live(page)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		t.pages, t.starts = append(t.pages, number), append(t.starts, t.rows)
		t.rows += int64(n)
		if len(dates) == 0 {
			continue
		}
		rows := Rows{table: t, page: page, at: len(t.pages) - 1, row: -1}
		for range n {
			if !rows.Next(ctx) {
				return rows.err
			}
			dates = slices.DeleteFunc(dates, func(i int) bool {
				b, null, err := rows.raw(i)
				if err != nil || null || len(b) != 8 {
					return false
				}
				dated[i] = true
				t.times[i] = math.Trunc(math.Float64frombits(binary.LittleEndian.Uint64(b))) == 0
				return !t.times[i]
			})
		}
	}
	for i := range t.times {
		// A column of no dates at all may yet be one of dates.
		t.times[i] = t.times[i] && dated[i]
	}
	return nil
}

// Count is how many rows there are, once Ready has returned.
func (t *Table) Count() int64 { return t.rows }

// Times reports a column of dates whose every value is a time of the day alone, once Ready has returned.
func (t *Table) Times(column int) bool { return column < len(t.times) && t.times[column] }

// Rows reads the table from a row on, the first being 0, in the order of the file.
func (t *Table) Rows(ctx context.Context, from int64) (*Rows, error) {
	if err := t.Ready(ctx); err != nil {
		return nil, err
	}
	r := &Rows{table: t, at: len(t.pages), row: -1}
	if from < 0 || from >= t.rows {
		return r, nil
	}
	at, found := slices.BinarySearch(t.starts, from)
	if !found {
		at--
	}
	r.at = at
	page, err := t.file.pages.page(t.pages[at])
	if err != nil {
		return nil, err
	}
	r.page = page
	for range from - t.starts[at] {
		r.forward()
	}
	return r, nil
}

// Rows is one read of a table's rows. Only one goroutine may use it.
type Rows struct {
	table *Table
	page  []byte
	// at is the page's place among the table's, and row the row's on it.
	at, row, pages int
	// bytes are the row's, offsets the places of its values of no one size, and mask which it has.
	bytes   []byte
	mask    []byte
	columns int
	offsets []int
	buf     []byte
	err     error
}

// forward moves to the page's next row that is not deleted.
func (r *Rows) forward() bool {
	l := r.table.file.layout
	for n := u16(r.page, l.rowsOnPage); r.row+1 < n; {
		if r.row++; u16(r.page, l.rowStart+2*r.row)&rowDeleted == 0 {
			return true
		}
	}
	return false
}

// Next moves to the next row. It is false after the last, and where the rows cannot be read on: Err says which.
func (r *Rows) Next(ctx context.Context) bool {
	if r.err != nil {
		return false
	}
	for r.page == nil || !r.forward() {
		if r.page != nil {
			r.at++
		}
		if r.at >= len(r.table.pages) {
			r.page = nil
			r.err = r.table.file.pages.changed()
			return false
		}
		if r.pages++; r.pages%checkEvery == 0 && ctx.Err() != nil {
			r.err = ctx.Err()
			return false
		}
		if r.page, r.err = r.table.file.pages.page(r.table.pages[r.at]); r.err != nil {
			return false
		}
		r.row = -1
	}
	if r.err = r.position(); r.err != nil {
		return false
	}
	return true
}

func (r *Rows) Err() error { return r.err }

// position finds the row's bytes, wherever it has moved to, and what is in them.
func (r *Rows) position() error {
	f, l := r.table.file, r.table.file.layout
	b, _, moved, err := l.row(r.page, r.row)
	for hops := 0; moved && err == nil; hops++ {
		if len(b) < 4 || hops >= maxHops {
			return damaged("a row of the table %s has moved to nowhere", r.table.Name)
		}
		number, at := pointer(b)
		var page []byte
		if page, err = f.pages.page(at); err == nil {
			b, _, moved, err = l.row(page, number)
		}
	}
	if err != nil {
		return err
	}
	r.offsets, r.buf = r.offsets[:0], r.buf[:0]
	if len(b) < l.countSize {
		return damaged("a row of the table %s is too short", r.table.Name)
	}
	r.columns = int(b[0])
	if l.countSize == 2 {
		r.columns = u16(b, 0)
	}
	size := (r.columns + 7) / 8
	if size > len(b)-l.countSize {
		return damaged("a row of the table %s says it has %d columns, more than fit in it", r.table.Name, r.columns)
	}
	r.bytes, r.mask = b, b[len(b)-size:]
	return nil
}

// places finds where the row's values of no one size begin, each ending where the next begins.
func (r *Rows) places() error {
	l, end := r.table.file.layout, len(r.bytes)-len(r.mask)
	bad := damaged("a row of the table %s ends early", r.table.Name)
	if l.offsetSize == 2 {
		if end-2 < l.countSize {
			return bad
		}
		n := u16(r.bytes, end-2)
		at := end - 4 - 2*n
		if n > maxColumns || at < l.countSize {
			return bad
		}
		for i := range n + 1 {
			r.offsets = append(r.offsets, u16(r.bytes, end-4-2*i))
		}
		return nil
	}
	// A place takes one byte. Each time they pass 256, a byte before them says from which value on.
	if end-1 < l.countSize {
		return bad
	}
	n := int(r.bytes[end-1])
	jumps := (len(r.bytes) - 1) / 256
	first := end - 1 - jumps - 1
	if (first-n)/256 < jumps {
		// The last jump has its byte, which is not in use.
		jumps--
	}
	if first-n < l.countSize || jumps < 0 {
		return bad
	}
	used := 0
	for i := range n + 1 {
		for used < jumps && int(r.bytes[end-2-used]) == i {
			used++
		}
		r.offsets = append(r.offsets, int(r.bytes[first-i])+used*256)
	}
	return nil
}

// raw is a column's bytes in the row.
func (r *Rows) raw(i int) (b []byte, null bool, err error) {
	c := &r.table.Columns[i]
	l := r.table.file.layout
	if c.number >= r.columns || r.mask[c.number/8]&(1<<(c.number%8)) == 0 {
		return nil, true, nil
	}
	if c.fixed {
		size := c.Type.fixedSize()
		if c.Calculated || size == 0 {
			size = max(size, c.stored)
		}
		at := l.countSize + c.at
		if at+size > len(r.bytes)-len(r.mask) {
			return nil, false, damaged("a value of the column %s ends after its row", c.Name)
		}
		return r.bytes[at : at+size], false, nil
	}
	if len(r.offsets) == 0 {
		if err := r.places(); err != nil {
			return nil, false, err
		}
	}
	if c.nth+1 >= len(r.offsets) {
		return nil, false, damaged("a value of the column %s is not in its row", c.Name)
	}
	from, to := r.offsets[c.nth], r.offsets[c.nth+1]
	if from > to || to > len(r.bytes)-len(r.mask) {
		return nil, false, damaged("a value of the column %s ends before it begins", c.Name)
	}
	return r.bytes[from:to], false, nil
}

// calculatedExtra is what is about a calculated value: how long it is, at calculatedSize, and then the value.
const (
	calculatedExtra = 23
	calculatedSize  = 16
)

func calculated(b []byte) []byte {
	if len(b) < calculatedSize+4 {
		return b
	}
	size := u32(b, calculatedSize)
	b = b[calculatedSize+4:]
	return b[:min(uint64(size), uint64(len(b)))]
}

var errNoSize = errors.New("the value is not of its type's size")

// Value is the row's value in a column, by its place in the table's Columns.
func (r *Rows) Value(i int) Value {
	v, err := r.value(i)
	if err != nil {
		return Value{Kind: Bad, Err: err}
	}
	return v
}

func (r *Rows) value(i int) (Value, error) {
	c := &r.table.Columns[i]
	f := r.table.file
	if c.Type == Boolean && !c.Calculated {
		// Its value is the mark that says others are there.
		whole := int64(0)
		if c.number < r.columns && r.mask[c.number/8]&(1<<(c.number%8)) != 0 {
			whole = 1
		}
		return Value{Kind: Whole, Whole: whole}, nil
	}
	b, null, err := r.raw(i)
	if null || err != nil {
		return Value{}, err
	}
	if !c.Type.known() {
		return Value{}, fmt.Errorf("the column %s is of a type of Access's that dbSelect does not know (%d)", c.Name, c.Type)
	}
	if c.Type == OLE || c.Type == LongText {
		if len(b) == 0 {
			return Value{}, nil
		}
		if b, err = f.long(b); err != nil {
			return Value{}, err
		}
	}
	if c.attached {
		b, err = attached(b)
		return Value{Kind: Bytes, Bytes: b}, err
	}
	if c.Calculated {
		if b = calculated(b); len(b) == 0 {
			switch c.Type {
			case Boolean:
				return Value{Kind: Whole}, nil
			case ShortText, LongText, Binary, OLE:
			default:
				return Value{}, nil
			}
		}
	}
	if size := c.Type.fixedSize(); size > 0 && len(b) < size && c.Type != BigBinary && (c.Type != Decimal || !c.Calculated) {
		return Value{}, errNoSize
	}
	return f.value(c, b, &r.buf, r.table.Times(i))
}

// add writes a value after what is in the buffer, which other values of the row are still in.
func add(buf *[]byte, kind Kind, write func([]byte) []byte) Value {
	from := len(*buf)
	*buf = write(*buf)
	return Value{Kind: kind, Bytes: (*buf)[from:len(*buf):len(*buf)]}
}

// thousandths rounds a fraction of a second, a half to the even one.
func thousandths(second float64) int {
	n, _ := strconv.Atoi(strings.Replace(strconv.FormatFloat(second, 'f', 3, 64), ".", "", 1))
	return n
}

// value is a value from its bytes. buf is what its text may be written in.
func (f *File) value(c *Column, b []byte, buf *[]byte, timeOnly bool) (Value, error) {
	switch c.Type {
	case Boolean:
		whole := int64(0)
		if b[0] != 0 {
			whole = 1
		}
		return Value{Kind: Whole, Whole: whole}, nil
	case Byte:
		return Value{Kind: Whole, Whole: int64(b[0])}, nil
	case Integer:
		return Value{Kind: Whole, Whole: int64(int16(binary.LittleEndian.Uint16(b)))}, nil
	case Long, Complex:
		return Value{Kind: Whole, Whole: int64(int32(binary.LittleEndian.Uint32(b)))}, nil
	case BigInteger:
		return Value{Kind: Whole, Whole: int64(binary.LittleEndian.Uint64(b))}, nil
	case Single:
		// The shortest decimal of the same single, which Access shows, not the double nearest to it.
		single := math.Float32frombits(binary.LittleEndian.Uint32(b))
		real, _ := strconv.ParseFloat(strconv.FormatFloat(float64(single), 'g', -1, 32), 64)
		return Value{Kind: Real, Real: real}, nil
	case Double:
		return Value{Kind: Real, Real: math.Float64frombits(binary.LittleEndian.Uint64(b))}, nil
	case Currency:
		return add(buf, Number, func(out []byte) []byte { return appendScaled(out, big.NewInt(int64(binary.LittleEndian.Uint64(b))), 4) }), nil
	case Decimal:
		return f.decimal(c, b, buf)
	case DateTime:
		return moment(math.Float64frombits(binary.LittleEndian.Uint64(b)), buf, timeOnly)
	case DateTimeExtended:
		return extended(b, buf)
	case GUID:
		return add(buf, Text, func(out []byte) []byte { return appendGUID(out, b) }), nil
	case ShortText, LongText:
		var err error
		v := add(buf, Text, func(out []byte) []byte {
			text, bad := f.text(out, b)
			err = bad
			return text
		})
		return v, err
	}
	if b == nil {
		b = []byte{}
	}
	return Value{Kind: Bytes, Bytes: b}, nil
}

// decimal reads a number of up to 38 digits: a byte for its sign, then 16 of it, four at a time.
func (f *File) decimal(c *Column, b []byte, buf *[]byte) (Value, error) {
	negative, scale, digits := b[0] != 0, c.Scale, []byte(nil)
	if c.Calculated {
		// A calculated one has its own scale, and its bytes eight at a time.
		if len(b) < 4 {
			return Value{}, errNoSize
		}
		size := int(int16(binary.LittleEndian.Uint16(b)))
		if size <= 0 {
			size = len(b)
		}
		size = min((size-2)/4*4, 16)
		if scale, negative = int(b[2]), b[3] != 0; size < 0 || len(b) < 4+size || scale > 38 {
			return Value{}, errNoSize
		}
		words := b[4 : 4+size]
		if size%8 != 0 {
			digits = reversed(digits, words[:4])
			words = words[4:]
		}
		for ; len(words) > 0; words = words[8:] {
			digits = reversed(digits, words[:8])
		}
	} else {
		for at := 1; at < 17; at += 4 {
			digits = reversed(digits, b[at:at+4])
		}
	}
	n := new(big.Int).SetBytes(digits)
	if negative {
		n.Neg(n)
	}
	return add(buf, Number, func(out []byte) []byte { return appendScaled(out, n, scale) }), nil
}

func reversed(out, b []byte) []byte {
	for i := len(b) - 1; i >= 0; i-- {
		out = append(out, b[i])
	}
	return out
}

// appendScaled is a whole number with a decimal point before its last digits.
func appendScaled(out []byte, n *big.Int, scale int) []byte {
	if n.Sign() < 0 {
		out = append(out, '-')
	}
	digits := new(big.Int).Abs(n).Append(nil, 10)
	if scale == 0 {
		return append(out, digits...)
	}
	for range scale + 1 - len(digits) {
		digits = append([]byte{'0'}, digits...)
	}
	whole := len(digits) - scale
	out = append(append(out, digits[:whole]...), '.')
	return append(out, digits[whole:]...)
}

// Dates are days since the last but one of 1899, from the year 100 to 9999.
var dayZero = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

const (
	firstDay = -657434
	lastDay  = 2958465
	daySpan  = 24 * 60 * 60
)

var errNoDate = errors.New("the value is no date: it is out of Access's years, 100 to 9999")

// moment is a date from its number of days. Before day zero the time of the day still counts forward.
func moment(days float64, buf *[]byte, timeOnly bool) (Value, error) {
	if !(days > firstDay-1 && days < lastDay+1) {
		return Value{}, errNoDate
	}
	whole := math.Trunc(days)
	seconds := math.Mod(math.Abs(days), 1) * daySpan
	at := dayZero.AddDate(0, 0, int(whole)).Add(time.Duration(math.Trunc(seconds)) * time.Second)
	at = at.Add(time.Duration(thousandths(math.Mod(seconds, 1))) * time.Millisecond)
	layout := time.DateTime
	if timeOnly {
		layout = time.TimeOnly
	}
	return add(buf, Moment, func(out []byte) []byte {
		out = at.AppendFormat(out, layout)
		if ms := at.Nanosecond() / 1e6; ms != 0 {
			out = fmt.Appendf(out, ".%03d", ms)
		}
		return out
	}), nil
}

// extended reads a Date/Time Extended: days since the year 1, seconds, and tenths of a microsecond, as digits.
func extended(b []byte, buf *[]byte) (Value, error) {
	number := func(b []byte) (int64, bool) {
		n := int64(0)
		for _, c := range b {
			if c < '0' || c > '9' || n > math.MaxInt64/10-9 {
				return 0, false
			}
			n = n*10 + int64(c-'0')
		}
		return n, true
	}
	days, ok := number(b[:19])
	seconds, fine := number(b[20:32])
	ticks, last := number(b[32:39])
	if !ok || !fine || !last || days > 3652058 || seconds >= daySpan {
		return Value{}, errNoDate
	}
	at := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days)).Add(time.Duration(seconds)*time.Second + time.Duration(ticks)*100)
	return add(buf, Moment, func(out []byte) []byte {
		out = at.AppendFormat(out, time.DateTime)
		if ticks != 0 {
			out = fmt.Appendf(out, ".%07d", ticks)
		}
		return out
	}), nil
}

func appendGUID(out, b []byte) []byte {
	var g [16]byte
	copy(g[:], b)
	slices.Reverse(g[:4])
	slices.Reverse(g[4:6])
	slices.Reverse(g[6:8])
	for i, part := range [][]byte{g[:4], g[4:6], g[6:8], g[8:10], g[10:]} {
		if i > 0 {
			out = append(out, '-')
		}
		out = hex.AppendEncode(out, part)
	}
	return out
}

// long follows a long value from what its row holds of it.
func (f *File) long(b []byte) ([]byte, error) {
	if len(b) < 12 {
		return nil, damaged("a long value's place ends early")
	}
	size := int64(u32(b, 0) & 0x3fffffff)
	kind := b[3] >> 6
	number, at := pointer(b[4:])
	const (
		onPages = 0
		onPage  = 1
		inRow   = 2
	)
	switch kind {
	case inRow:
		if size > int64(len(b)-12) {
			return nil, damaged("a long value is of %d bytes, and %d are there", size, len(b)-12)
		}
		return b[12 : 12+size], nil
	case onPage:
		row, err := f.rowAt(at, number)
		if err != nil {
			return nil, err
		}
		if size > int64(len(row)) {
			return nil, damaged("a long value is of %d bytes, and %d are there", size, len(row))
		}
		return row[:size], nil
	case onPages:
		if size > f.pages.info.Size() {
			return nil, damaged("a long value is of %d bytes, more than the file", size)
		}
		var out []byte
		for hops := uint32(0); int64(len(out)) < size; hops++ {
			if hops > f.pages.count {
				return nil, damaged("a long value has no end")
			}
			row, err := f.rowAt(at, number)
			if err != nil {
				return nil, err
			}
			if len(row) <= 4 {
				return nil, damaged("a part of a long value is empty")
			}
			number, at = pointer(row)
			out = append(out, row[4:min(int64(len(row)), 4+size-int64(len(out)))]...)
		}
		return out, nil
	}
	return nil, damaged("a long value is of an unknown kind")
}

// maxAttached is the largest file Access attaches.
const maxAttached = 256 << 20

// attached is an attached file's own bytes, without what Access keeps before them and with their packing undone.
func attached(b []byte) ([]byte, error) {
	r := &reader{b: b}
	packed, size := r.u32(), r.u32()
	if r.err != nil {
		return nil, r.err
	}
	b = b[r.at:]
	switch packed {
	case 0:
	case 1:
		if size > maxAttached+attachedHead {
			return nil, damaged("an attached file is of %d bytes, more than Access attaches", size)
		}
		z, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, damaged("an attached file cannot be unpacked")
		}
		var out bytes.Buffer
		if _, err := io.Copy(&out, io.LimitReader(z, int64(size))); err != nil {
			return nil, damaged("an attached file cannot be unpacked")
		}
		b = out.Bytes()
	default:
		return nil, fmt.Errorf("an attached file is packed in a way that is not read (%d)", packed)
	}
	if len(b) < 4 {
		return nil, damaged("an attached file ends early")
	}
	head := u32(b, 0)
	if head < 4 || head > size || uint64(size) > uint64(len(b)) {
		return nil, damaged("an attached file is of %d bytes, and %d are there", size, len(b))
	}
	return b[head:size], nil
}

// attachedHead is room for what is before an attached file's bytes: the extension of its name.
const attachedHead = 4096
