package bookfile

import (
	"encoding/binary"
	"fmt"
	"math"
)

// The binary formats, .xls and .xlsb, write some things alike.

// RK is a number kept in 32 bits: a whole one of 30, or the upper 30 bits of a 64-bit float, either of them maybe a
// hundred times the number.
func RK(v uint32) float64 {
	n := math.Float64frombits(uint64(v&^3) << 32)
	if v&2 != 0 {
		n = float64(int32(v) >> 2)
	}
	if v&1 != 0 {
		n /= 100
	}
	return n
}

// Double is a number kept as its 64 bits.
func Double(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }

var errorNames = map[byte]string{0x00: "#NULL!", 0x07: "#DIV/0!", 0x0F: "#VALUE!", 0x17: "#REF!", 0x1D: "#NAME?", 0x24: "#NUM!", 0x2A: "#N/A", 0x2B: "#GETTING_DATA"}

// AddError adds one of Excel's errors, by its number.
func (r *Row) AddError(c Cell, number byte) {
	from := len(r.Buf)
	if name, ok := errorNames[number]; ok {
		r.Buf = append(r.Buf, name...)
	} else {
		r.Buf = fmt.Appendf(r.Buf, "#ERROR %d", number)
	}
	c.Kind, c.Style = Error, -1
	r.Add(c, from)
}

// AddBool adds true or false.
func (r *Row) AddBool(c Cell, v bool) {
	from := len(r.Buf)
	if v {
		r.Buf = append(r.Buf, "true"...)
	} else {
		r.Buf = append(r.Buf, "false"...)
	}
	c.Kind, c.Style = Bool, -1
	r.Add(c, from)
}
