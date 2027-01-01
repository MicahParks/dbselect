package dbffile

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"time"
)

// State is why a value is not there, or that it is.
type State uint8

const (
	// Given is a value that is there, and Null none.
	Given State = iota
	Null
	// Overflow is a number that did not fit its field, which holds asterisks.
	Overflow
	// NoDate is a date that is none. The value is what the file holds in its place.
	NoDate
	// NoMemo is a memo without a memo file, BadMemo one that is not in it, and Bytes one that is no text.
	NoMemo
	BadMemo
	Bytes
	// NotRead is a value of a type that is not read.
	NotRead
)

// Deleted reports a record that is marked deleted.
func Deleted(record []byte) bool { return record[0] == '*' }

// Value appends the text of a record's field to out, in UTF-8. size is how many bytes a value of Bytes is.
func (t *Table) Value(out, record []byte, f *Field, encoding *Encoding, memos *Memos, budget *int64) (_ []byte, state State, size int64) {
	v := record[f.At : f.At+f.Width]
	bit := func(n int) bool { return n >= 0 && record[t.flags+n/8]>>(n%8)&1 == 1 }
	if f.varying {
		// Which of its two bits is which matters only where one alone is set.
		last := int(v[len(v)-1])
		switch short, null := bit(f.full), bit(f.null); {
		case short && null, null && last >= len(v):
			return out, Null, 0
		case short || null:
			v = v[:min(last, len(v)-1)]
		}
	} else if bit(f.null) {
		return out, Null, 0
	}
	switch f.Kind {
	case Text:
		if !f.varying {
			if !f.raw {
				if i := bytes.IndexByte(v, 0); i >= 0 {
					v = v[:i]
				}
			}
			v = bytes.TrimRight(v, " \x00")
		}
		return encoding.Append(out, v), Given, 0
	case Number, Integer:
		if f.Type == 'I' || f.Type == '+' {
			n := int32(binary.LittleEndian.Uint32(v))
			if t.seven {
				if n = int32(binary.BigEndian.Uint32(v) ^ 1<<31); binary.BigEndian.Uint32(v) == 0 {
					return out, Null, 0
				}
			}
			return strconv.AppendInt(out, int64(n), 10), Given, 0
		}
		v = bytes.Trim(v, " \x00")
		if len(v) == 0 {
			return out, Null, 0
		}
		if v[0] == '*' {
			return out, Overflow, 0
		}
		return encoding.Append(out, v), Given, 0
	case Currency:
		n := int64(binary.LittleEndian.Uint64(v))
		u := uint64(n)
		if n < 0 {
			out, u = append(out, '-'), -u
		}
		out = append(strconv.AppendUint(out, u/10000, 10), '.')
		return append(out, strconv.Itoa(10000 + int(u%10000))[1:]...), Given, 0
	case Double:
		bits := binary.LittleEndian.Uint64(v)
		if t.seven {
			switch bits = binary.BigEndian.Uint64(v); {
			case bits == 0:
				return out, Null, 0
			case bits>>63 == 1:
				bits ^= 1 << 63
			default:
				bits = ^bits
			}
		}
		n := math.Float64frombits(bits)
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return out, NotRead, 0
		}
		form := byte('f')
		if a := math.Abs(n); a != 0 && (a < 1e-6 || a >= 1e21) {
			form = 'e'
		}
		return strconv.AppendFloat(out, n, form, -1, 64), Given, 0
	case Bool:
		switch v[0] {
		case 'T', 't', 'Y', 'y':
			return append(out, "true"...), Given, 0
		case 'F', 'f', 'N', 'n':
			return append(out, "false"...), Given, 0
		}
		return out, Null, 0
	case Date:
		if len(bytes.Trim(v, " \x000")) == 0 {
			return out, Null, 0
		}
		from := len(out)
		out = append(out, v[:4]...)
		out = append(append(out, '-'), v[4:6]...)
		out = append(append(out, '-'), v[6:]...)
		if _, err := time.Parse(time.DateOnly, string(out[from:])); err != nil {
			return encoding.Append(out[:from], bytes.TrimSpace(v)), NoDate, 0
		}
		return out, Given, 0
	case Moment:
		return moment(out, v)
	case Memo:
		return memos.append(out, v, f, encoding, budget)
	case Binary:
		return out, Bytes, int64(len(v))
	}
	return out, NotRead, 0
}

// day1970 is 1 January 1970 as a Julian day.
const day1970 = 2440588

// moment reads a day by its Julian number, and the milliseconds since its midnight.
func moment(out, v []byte) ([]byte, State, int64) {
	day, clock := int64(int32(binary.LittleEndian.Uint32(v))), int64(int32(binary.LittleEndian.Uint32(v[4:])))
	if day == 0 && clock == 0 || len(bytes.Trim(v, " ")) == 0 {
		return out, Null, 0
	}
	at := time.Unix((day-day1970)*86400, 0).UTC()
	if at.Year() < 1 || at.Year() > 9999 || clock < 0 || clock > 86_400_000 {
		return strconv.AppendInt(append(strconv.AppendInt(append(out, "day "...), day, 10), ", ms "...), clock, 10), NoDate, 0
	}
	// FoxPro keeps whole seconds, and stores some a millisecond off: it shows them whole.
	if off := clock % 1000; off == 999 {
		clock++
	} else if off == 1 {
		clock--
	}
	return at.Add(time.Duration(clock)*time.Millisecond).AppendFormat(out, "2006-01-02 15:04:05.999"), Given, 0
}
