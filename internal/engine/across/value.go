package across

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"
)

// kind is the class SQLite keeps a value in.
type kind uint8

const (
	null kind = iota
	integer
	float
	text
	blob
	// refused is a value SQLite has no class for that keeps it whole. Its text says so, and the statement that reads it
	// ends with that.
	refused
)

// value is one value of a row. Its text is the row's, and holds while that does.
type value struct {
	kind kind
	// n is an integer, or a float's bits.
	n    int64
	text []byte
}

func integerValue(n int64) value { return value{kind: integer, n: n} }
func floatValue(f float64) value { return value{kind: float, n: int64(math.Float64bits(f))} }
func textValue(v []byte) value   { return value{kind: text, text: v} }
func blobValue(v []byte) value   { return value{kind: blob, text: v} }

func refusedValue(format string, args ...any) value {
	return value{kind: refused, text: fmt.Appendf(nil, format, args...)}
}

func (v value) float() float64 { return math.Float64frombits(uint64(v.n)) }

// same reports the same value of the same class.
func (v value) same(o value) bool {
	return v.kind == o.kind && v.n == o.n && string(v.text) == string(o.text)
}

// argument is a value SQLite hands over, its text its own.
func argument(v zombiezen.Value) value {
	switch v.Type() {
	case zombiezen.TypeInteger:
		return integerValue(v.Int64())
	case zombiezen.TypeFloat:
		return floatValue(v.Float())
	case zombiezen.TypeText:
		return textValue([]byte(v.Text()))
	case zombiezen.TypeBlob:
		return blobValue(v.Blob())
	}
	return value{}
}

// given is a value as SQLite is handed it, refused ones aside.
func (v value) given() zombiezen.Value {
	switch v.kind {
	case integer:
		return zombiezen.IntegerValue(v.n)
	case float:
		return zombiezen.FloatValue(v.float())
	case text:
		return zombiezen.TextValue(string(v.text))
	case blob:
		return zombiezen.BlobValue(v.text)
	}
	return zombiezen.Value{}
}

// batchRows and batchBytes are what a batch holds before the next is begun: a longer row is one alone.
const (
	batchRows  = 1024
	batchBytes = 1 << 20
)

// batch is some of a read's rows, each the values of the read's columns one after another.
type batch struct {
	data []byte
	ends []int
}

func (b *batch) rows() int { return len(b.ends) }

// size is about what the batch takes in memory.
func (b *batch) size() int64 { return int64(cap(b.data)) + int64(cap(b.ends))*8 + 64 }

func (b *batch) full() bool { return len(b.ends) >= batchRows || len(b.data) >= batchBytes }

func (b *batch) add(v value) {
	b.data = append(b.data, byte(v.kind))
	switch v.kind {
	case null:
	case integer, float:
		b.data = binary.LittleEndian.AppendUint64(b.data, uint64(v.n))
	default:
		b.data = append(binary.AppendUvarint(b.data, uint64(len(v.text))), v.text...)
	}
}

func (b *batch) end() { b.ends = append(b.ends, len(b.data)) }

// trim gives back the room a batch did not use, for one that is kept.
func (b *batch) trim() {
	if cap(b.data) > len(b.data)+len(b.data)/8 {
		b.data = append(make([]byte, 0, len(b.data)), b.data...)
	}
	if cap(b.ends) > len(b.ends)+len(b.ends)/8 {
		b.ends = append(make([]int, 0, len(b.ends)), b.ends...)
	}
}

// row reads a row's values into out, which has as many places as the read has columns.
func (b *batch) row(i int, out []value) {
	at := 0
	if i > 0 {
		at = b.ends[i-1]
	}
	for j := range out {
		out[j], at = b.value(at)
	}
}

// at is one value of a row.
func (b *batch) at(i, column int) value {
	at := 0
	if i > 0 {
		at = b.ends[i-1]
	}
	var v value
	for range column + 1 {
		v, at = b.value(at)
	}
	return v
}

func (b *batch) value(at int) (value, int) {
	v := value{kind: kind(b.data[at])}
	at++
	switch v.kind {
	case null:
	case integer, float:
		v.n = int64(binary.LittleEndian.Uint64(b.data[at:]))
		at += 8
	default:
		length, n := binary.Uvarint(b.data[at:])
		at += n
		v.text = b.data[at : at+int(length) : at+int(length)]
		at += int(length)
	}
	return v, at
}

// shownText is a value's text in a message, its start where it is long.
func shownText(v []byte) string {
	const most = 60
	s := strings.ToValidUTF8(string(v[:min(len(v), most*4)]), "\uFFFD")
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}
