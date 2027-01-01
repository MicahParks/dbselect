package csvfile

import (
	"bytes"
	"math/bits"
	"strconv"
	"time"
)

// Kind is what every value of a column is.
type Kind uint8

const (
	Text Kind = iota
	// Integer is whole numbers of up to 18 digits, none with a zero before it.
	Integer
	// Number is decimal numbers, none with a zero before it and none a 64-bit float cannot give back digit for digit.
	Number
	// Date is 2026-01-31, and Timestamp that, a space or a T, and a time, with an offset or not.
	Date
	Timestamp
	// Boolean is true or false, and JSON a value of that form. Only a format that says so has them.
	Boolean
	JSON
)

func (k Kind) String() string {
	return [...]string{"text", "integer", "number", "date", "timestamp", "boolean", "json"}[k]
}

// kinds are the kinds a value, or all of a column's, may be: a bit each.
type kinds uint8

const allKinds = kinds(1<<Integer | 1<<Number | 1<<Date | 1<<Timestamp | 1<<Boolean | 1<<JSON)

// kind is the narrowest of them, text where there is none.
func (k kinds) kind() Kind {
	if k == 0 {
		return Text
	}
	return Kind(bits.TrailingZeros8(uint8(k)))
}

// longest is the longest value that is not text by its length alone.
const longest = 40

// classify is what a value of some length may be.
func classify(v []byte) kinds {
	if len(v) > longest {
		return 0
	}
	c := v[0]
	if c != '-' && (c < '0' || c > '9') {
		return 0
	}
	if len(v) >= 10 && v[4] == '-' {
		return classifyMoment(v)
	}
	return classifyNumber(v)
}

func classifyNumber(v []byte) kinds {
	all := v
	if v[0] == '-' {
		v = v[1:]
	}
	i := 0
	for i < len(v) && v[i]-'0' <= 9 {
		i++
	}
	if i == 0 || v[0] == '0' && i > 1 {
		return 0
	}
	digits := i
	if i == len(v) {
		switch {
		case i > 18 || len(all) > i && v[0] == '0':
			return 0
		case i > 15:
			return 1<<Integer | kept(all)
		}
		return 1<<Integer | 1<<Number
	}
	if v[i] == '.' {
		from := i + 1
		for i = from; i < len(v) && v[i]-'0' <= 9; i++ {
		}
		if i == from {
			return 0
		}
		digits += i - from
	}
	if i < len(v) {
		// 1E5 may be a code, so an exponent needs a point before it or a sign after it.
		if v[i]|0x20 != 'e' || i+1 == len(v) {
			return 0
		}
		pointed := bytes.IndexByte(v[:i], '.') >= 0
		i++
		if v[i] == '+' || v[i] == '-' {
			i++
		} else if !pointed {
			return 0
		}
		from := i
		for i < len(v) && v[i]-'0' <= 9 {
			i++
		}
		if i == from || i < len(v) || i-from > 3 {
			return 0
		}
		return kept(all)
	}
	if digits > 15 {
		return kept(all)
	}
	return 1 << Number
}

// kept is Number for a value whose digits a 64-bit float gives back.
func kept(v []byte) kinds {
	f, err := strconv.ParseFloat(string(v), 64)
	if err != nil {
		return 0
	}
	var text [32]byte
	if !bytes.Equal(significant(v), significant(strconv.AppendFloat(text[:0], f, 'e', -1, 64))) {
		return 0
	}
	return 1 << Number
}

// significant is a number's digits without the zeros around them.
func significant(v []byte) []byte {
	out := make([]byte, 0, len(v))
	for _, c := range v {
		if c|0x20 == 'e' {
			break
		}
		if c-'0' <= 9 && (c != '0' || len(out) > 0) {
			out = append(out, c)
		}
	}
	return bytes.TrimRight(out, "0")
}

func classifyMoment(v []byte) kinds {
	if _, err := time.Parse(time.DateOnly, string(v[:10])); err != nil {
		return 0
	}
	if len(v) == 10 {
		return 1<<Date | 1<<Timestamp
	}
	if v[10] != ' ' && v[10] != 'T' || !clock(v[11:]) {
		return 0
	}
	return 1 << Timestamp
}

// clock reads 15:04, 15:04:05, or 15:04:05.999, and Z or an offset after either.
func clock(v []byte) bool {
	pair := func(limit byte) bool {
		if len(v) < 2 || v[0]-'0' > 9 || v[1]-'0' > 9 || (v[0]-'0')*10+v[1]-'0' > limit {
			return false
		}
		v = v[2:]
		return true
	}
	take := func(c byte) bool {
		if len(v) == 0 || v[0] != c {
			return false
		}
		v = v[1:]
		return true
	}
	if !pair(24) || !take(':') || !pair(59) {
		return false
	}
	if take(':') {
		if !pair(60) {
			return false
		}
		if take('.') {
			n := 0
			for len(v) > 0 && v[0]-'0' <= 9 {
				v = v[1:]
				n++
			}
			if n == 0 {
				return false
			}
		}
	}
	take(' ')
	switch {
	case len(v) == 0, string(v) == "Z", string(v) == "UTC":
		return true
	case !take('+') && !take('-'):
		return false
	case !pair(24):
		return false
	}
	return len(v) == 0 || (take(':') || true) && pair(59) && len(v) == 0
}
