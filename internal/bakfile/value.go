package bakfile

import (
	"bytes"
	"encoding/hex"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind is what a column's values are read as.
type ColumnKind int

const (
	KindText ColumnKind = iota
	KindInteger
	KindReal
	KindBoolean
	// KindDate is text as 2026-01-31, KindTimestamp as 2026-01-31 15:04:05.000, and KindDecimal every digit as text.
	KindDate
	KindTimestamp
	KindDecimal
	KindBytes
	KindJSON
	KindXML
)

// Value is one value of a row. It holds until the next.
type Value struct {
	Null    bool
	Integer int64
	Real    float64
	// Bytes are the value's, or its text in UTF-8.
	Bytes []byte
}

const (
	// wholeReal is as many digits as a REAL has after its first, so that it is written whole.
	wholeReal  = 112
	ticksOfDay = 864_000_000_000
	// lastDay is 9999-12-31.
	lastDay = 3_652_058
)

var firstDay = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)

func dayOf(days int) time.Time { return firstDay.AddDate(0, 0, days) }

// kindOf is what a type is read as, and false for one that is not read.
func kindOf(kind byte) (ColumnKind, bool) {
	switch kind {
	case typeTinyint, typeSmallint, typeInt, typeBigint:
		return KindInteger, true
	case typeBit:
		return KindBoolean, true
	case typeReal, typeFloat:
		return KindReal, true
	case typeDecimal, typeNumeric, typeMoney, typeSmallmoney:
		return KindDecimal, true
	case typeDate:
		return KindDate, true
	case typeDatetime, typeSmalldatetime, typeDatetime2:
		return KindTimestamp, true
	case typeText, typeNtext, typeChar, typeVarchar, typeNchar, typeNvarchar, typeGUID, typeTime, typeDatetimeOffset, typeVariant, typeVector:
		return KindText, true
	case typeBinary, typeVarbinary, typeImage, typeRowversion, typeCLR:
		return KindBytes, true
	case typeXML:
		return KindXML, true
	case typeJSON:
		return KindJSON, true
	}
	return KindText, false
}

// appendValue turns a value's bytes into what is shown of it, as SQL Server's own CONVERT writes it, style 121 for a date
// and a time. arena takes the text, and is returned longer.
func appendValue(arena []byte, c *physical, b []byte) (Value, []byte, error) {
	wrong := func() (Value, []byte, error) {
		return Value{}, arena, damaged("a value of %s is %d bytes long", c.name, len(b))
	}
	if size := c.width(); size > 0 && len(b) != size && !c.unpadded {
		return wrong()
	}
	from := len(arena)
	text := func() (Value, []byte, error) { return Value{Bytes: arena[from:len(arena):len(arena)]}, arena, nil }
	var err error
	switch c.kind {
	case typeTinyint, typeBit:
		return Value{Integer: int64(b[0])}, arena, nil
	case typeSmallint:
		return Value{Integer: int64(int16(u16(b, 0)))}, arena, nil
	case typeInt:
		return Value{Integer: int64(i32(b, 0))}, arena, nil
	case typeBigint:
		return Value{Integer: i64(b, 0)}, arena, nil
	case typeReal:
		// A float of the number a REAL is shown as, not of the one it is: 0.1, not 0.10000000149011612.
		v, err := strconv.ParseFloat(strconv.FormatFloat(float64(math.Float32frombits(u32(b, 0))), 'g', -1, 32), 64)
		return Value{Real: v}, arena, err
	case typeFloat:
		return Value{Real: math.Float64frombits(u64(b, 0))}, arena, nil
	case typeMoney:
		arena = appendMoney(arena, i64(b, 0))
	case typeSmallmoney:
		arena = appendMoney(arena, int64(i32(b, 0)))
	case typeDecimal, typeNumeric:
		arena = appendDecimal(arena, b, c.scale)
	case typeDate:
		days := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
		if days > lastDay {
			return wrong()
		}
		arena = dayOf(days).AppendFormat(arena, time.DateOnly)
	case typeDatetime:
		ticks, days := i64(b, 0)&math.MaxUint32, int(i32(b, 4))
		if ticks >= 300*86400 || days < -53690 || days > 2958463 {
			return wrong()
		}
		// Three thousandths and a third, to the nearest thousandth.
		at := time.Date(1900, 1, 1+days, 0, 0, 0, 0, time.UTC).Add(time.Duration((ticks*10+1)/3) * time.Millisecond)
		arena = at.AppendFormat(arena, "2006-01-02 15:04:05.000")
	case typeSmalldatetime:
		minutes := u16(b, 0)
		if minutes >= 1440 {
			return wrong()
		}
		arena = time.Date(1900, 1, 1+u16(b, 2), 0, minutes, 0, 0, time.UTC).AppendFormat(arena, "2006-01-02 15:04:05.000")
	case typeTime, typeDatetime2, typeDatetimeOffset:
		var ok bool
		if arena, ok = appendTime(arena, c.kind, c.scale, b); !ok {
			return wrong()
		}
	case typeGUID:
		arena = append(arena, strings.ToUpper(GUID(b).String())...)
	case typeChar, typeVarchar, typeText:
		if arena, err = appendText(arena, b, c.collation); err != nil {
			return Value{}, arena, err
		}
	case typeNchar, typeNvarchar, typeNtext:
		if len(b)%2 != 0 {
			return wrong()
		}
		arena = appendWide(arena, b)
	case typeBinary, typeVarbinary, typeImage, typeCLR, typeRowversion:
		return Value{Bytes: b}, arena, nil
	case typeXML:
		out, err := appendXML(arena, b)
		if err != nil {
			return Value{}, arena, err
		}
		arena = out
	case typeJSON:
		out, err := appendJSON(arena, b)
		if err != nil {
			return Value{}, arena, err
		}
		arena = out
	case typeVector:
		out, err := appendVector(arena, b, c.unpadded)
		if err != nil {
			return Value{}, arena, err
		}
		arena = out
	case typeVariant:
		return appendVariant(arena, b)
	default:
		return Value{}, arena, unread("the type of %s is not one dbSelect reads (%d)", c.name, c.kind)
	}
	return text()
}

func appendMoney(out []byte, v int64) []byte {
	u := uint64(v)
	if v < 0 {
		out, u = append(out, '-'), -u
	}
	out = append(strconv.AppendUint(out, u/10000, 10), '.')
	part := strconv.AppendUint(nil, 10000+u%10000, 10)
	return append(out, part[1:]...)
}

// appendDecimal writes a number held as a byte for its sign, 1 for one that is not below zero, and its digits as a whole
// number, the lowest byte first.
func appendDecimal(out, b []byte, scale int) []byte {
	var words [4]uint32
	for i, c := range b[1:] {
		words[i/4] |= uint32(c) << (8 * (i % 4))
	}
	var digits [48]byte
	n := 0
	for {
		rest, more := uint64(0), false
		for i := 3; i >= 0; i-- {
			v := rest<<32 | uint64(words[i])
			words[i], rest = uint32(v/10), v%10
			more = more || words[i] != 0
		}
		digits[n] = byte('0' + rest)
		n++
		if !more {
			break
		}
	}
	for n <= scale {
		digits[n] = '0'
		n++
	}
	if b[0] == 0 {
		out = append(out, '-')
	}
	for i := n - 1; i >= 0; i-- {
		out = append(out, digits[i])
		if i == scale && scale > 0 {
			out = append(out, '.')
		}
	}
	return out
}

var fractions = [8]string{"", ".0", ".00", ".000", ".0000", ".00000", ".000000", ".0000000"}

func appendTime(out []byte, kind byte, scale int, b []byte) ([]byte, bool) {
	if scale > 7 {
		return out, false
	}
	size := timeSize(scale)
	ticks := uint64(0)
	for i, c := range b[:size] {
		ticks |= uint64(c) << (8 * i)
	}
	for i := scale; i < 7; i++ {
		ticks *= 10
	}
	days := 0
	if kind != typeTime {
		days = int(b[size]) | int(b[size+1])<<8 | int(b[size+2])<<16
	}
	if ticks >= ticksOfDay || days > lastDay {
		return out, false
	}
	at := dayOf(days).Add(time.Duration(ticks) * 100)
	switch kind {
	case typeTime:
		return at.AppendFormat(out, "15:04:05"+fractions[scale]), true
	case typeDatetime2:
		return at.AppendFormat(out, "2006-01-02 15:04:05"+fractions[scale]), true
	}
	offset := int(int16(u16(b, size+3)))
	if offset < -14*60 || offset > 14*60 {
		return out, false
	}
	return at.In(time.FixedZone("", offset*60)).AppendFormat(out, "2006-01-02 15:04:05"+fractions[scale]+" -07:00"), true
}

// appendVector writes a vector's numbers. One that is unpadded was made with ANSI_PADDING off, and lacks the zeros at its
// end.
func appendVector(out, b []byte, unpadded bool) ([]byte, error) {
	if unpadded && len(b) < 8 {
		b = append(slices.Clone(b), make([]byte, 8-len(b))...)
	}
	if len(b) < 8 || b[0] != 0xA9 || b[1] != 1 {
		return nil, unread("a vector is stored in a form dbSelect does not know")
	}
	n := u16(b, 2)
	if b[4] != 0 {
		return nil, unread("a vector's numbers are of a type dbSelect does not read")
	}
	if unpadded && len(b) < 8+4*n {
		b = append(slices.Clone(b), make([]byte, 8+4*n-len(b))...)
	}
	if len(b) != 8+4*n {
		return nil, damaged("a vector does not have the numbers it says")
	}
	out = append(out, '[')
	for i := range n {
		if i > 0 {
			out = append(out, ',')
		}
		out = appendExponent(out, float64(math.Float32frombits(u32(b, 8+4*i))), 7, 32)
	}
	return append(out, ']'), nil
}

// appendExponent writes a number with an exponent of three digits, as SQL Server does.
func appendExponent(out []byte, v float64, digits, size int) []byte {
	from := len(out)
	// The server rounds a half away from zero, and Go to the even digit.
	exact, _, _ := strings.Cut(strconv.FormatFloat(math.Abs(v), 'e', wholeReal, 64), "e")
	if len(exact) > digits+2 && strings.TrimRight(exact[digits+2:], "0") == "5" {
		v, size = math.Nextafter(v, math.Copysign(math.Inf(1), v)), 64
	}
	out = strconv.AppendFloat(out, v, 'e', digits, size)
	if e := bytes.LastIndexByte(out[from:], 'e'); e >= 0 {
		for len(out)-from-e < 5 {
			out = append(out, 0)
			copy(out[from+e+3:], out[from+e+2:])
			out[from+e+2] = '0'
		}
	}
	return out
}

// variant splits a SQL_VARIANT into its type and its value.
func variant(b []byte) (*physical, []byte, error) {
	if len(b) < 2 || b[1] != 1 {
		return nil, nil, damaged("a SQL_VARIANT value has no type")
	}
	c := &physical{name: "a SQL_VARIANT", kind: b[0], length: len(b) - 2}
	at := 2
	switch c.kind {
	case typeTime, typeDatetime2, typeDatetimeOffset:
		c.scale = int(b[at])
		at++
	case typeDecimal, typeNumeric:
		c.precision, c.scale = int(b[at]), int(b[at+1])
		at += 2
	case typeBinary, typeVarbinary:
		at += 2
	case typeChar, typeVarchar, typeNchar, typeNvarchar:
		c.collation = i32(b, at+2)
		at += 6
	case typeVariant, typeText, typeNtext, typeImage, typeXML, typeCLR, typeJSON, typeVector, typeRowversion:
		return nil, nil, damaged("a SQL_VARIANT value has a type it can't")
	}
	b = b[at:]
	c.length = len(b)
	if (c.kind == typeDecimal || c.kind == typeNumeric) && len(b) >= 5 && len(b) <= 17 {
		// Held in as few bytes as its digits take, whatever its precision.
		whole := make([]byte, c.width())
		if copy(whole, b); len(whole) < len(b) {
			return nil, nil, damaged("a SQL_VARIANT value is longer than its type")
		}
		b = whole
	}
	return c, b, nil
}

// appendVariant writes a value of any type, with the type's own letters.
func appendVariant(arena, b []byte) (Value, []byte, error) {
	c, b, err := variant(b)
	if err != nil {
		return Value{}, arena, err
	}
	v, arena, err := appendValue(arena, c, b)
	if err != nil {
		return Value{}, arena, err
	}
	kind, ok := kindOf(c.kind)
	if !ok {
		return Value{}, arena, unread("a SQL_VARIANT holds a type dbSelect does not read (%d)", c.kind)
	}
	from := len(arena)
	switch kind {
	case KindInteger, KindBoolean:
		arena = strconv.AppendInt(arena, v.Integer, 10)
	case KindReal:
		arena = strconv.AppendFloat(arena, v.Real, 'g', -1, 64)
	case KindBytes:
		arena = append(append(arena, "0x"...), strings.ToUpper(hex.EncodeToString(v.Bytes))...)
	default:
		return v, arena, nil
	}
	return Value{Bytes: arena[from:len(arena):len(arena)]}, arena, nil
}
