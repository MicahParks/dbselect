// Package sortkey writes a value's text as bytes that order as the value does, however many digits it has.
package sortkey

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
)

// The first byte of a number's key.
const (
	leastInfinity = iota + 1
	negative
	zero
	positive
	infinity
	notANumber
	// other is text that is no number, after them all.
	other
)

// Number appends the key of a number written in decimal, with or without an exponent. Two of one value have one key:
// 1.5 and 1.50.
func Number(out, text []byte) []byte {
	b := bytes.TrimSpace(text)
	sign, digits, exponent, ok := parse(b)
	switch {
	case !ok:
		switch strings.ToLower(string(b[:min(len(b), 10)])) {
		case "nan":
			return append(out, notANumber)
		case "infinity", "inf", "+infinity", "+inf":
			return append(out, infinity)
		case "-infinity", "-inf":
			return append(out, leastInfinity)
		}
		return Text(append(out, other), text)
	case len(digits) == 0:
		return append(out, zero)
	}
	from := len(out)
	out = append(out, positive)
	if sign {
		out[from] = negative
	}
	out = binary.BigEndian.AppendUint64(out, uint64(exponent)^1<<63)
	for _, c := range digits {
		if c != '.' {
			out = append(out, c)
		}
	}
	out = append(bytes.TrimRight(out, "0"), 0)
	if sign {
		Invert(out[from+1:])
	}
	return out
}

// parse splits a number into its sign, its digits from the first that is not zero, and the power of ten those begin
// at: 0.digits × 10^exponent.
func parse(b []byte) (sign bool, digits []byte, exponent int64, ok bool) {
	if len(b) > 0 && (b[0] == '-' || b[0] == '+') {
		sign, b = b[0] == '-', b[1:]
	}
	if e := bytes.IndexAny(b, "eE"); e >= 0 {
		power := b[e+1:]
		down := false
		if len(power) > 0 && (power[0] == '-' || power[0] == '+') {
			down, power = power[0] == '-', power[1:]
		}
		if len(power) == 0 {
			return false, nil, 0, false
		}
		for _, c := range power {
			if c < '0' || c > '9' {
				return false, nil, 0, false
			}
			if exponent < math.MaxInt32 {
				exponent = exponent*10 + int64(c-'0')
			}
		}
		if down {
			exponent = -exponent
		}
		b = b[:e]
	}
	whole, any, point := 0, false, false
	for _, c := range b {
		switch {
		case c == '.' && !point:
			point = true
		case c < '0' || c > '9':
			return false, nil, 0, false
		default:
			any = true
			if !point {
				whole++
			}
		}
	}
	if !any {
		return false, nil, 0, false
	}
	exponent += int64(whole)
	for len(b) > 0 && (b[0] == '0' || b[0] == '.') {
		if b[0] == '0' {
			exponent--
		}
		b = b[1:]
	}
	if len(bytes.Trim(b, "0.")) == 0 {
		return sign, nil, 0, true
	}
	return sign, b, exponent, true
}

// Text appends the key of text, which orders by its bytes, and ends before whatever comes after it.
func Text(out, text []byte) []byte {
	for _, c := range text {
		if out = append(out, c); c == 0 {
			out = append(out, 0xff)
		}
	}
	return append(out, 0, 0)
}

// Time appends the key of a date, or a date and a time, as PostgreSQL and MySQL write one: 2026-01-31 15:04:05,
// 0044-03-15 BC, infinity.
func Time(out, text []byte) []byte {
	switch string(text) {
	case "-infinity":
		return append(out, 0)
	case "infinity":
		return append(out, 9)
	}
	year := bytes.IndexByte(text, '-')
	if year < 1 {
		return Text(append(out, 8), text)
	}
	if before, ok := bytes.CutSuffix(text, []byte(" BC")); ok {
		// The years count down, and what is within one up.
		at := len(out) + 1
		out = append(append(out, 1, byte(year)), before[:year]...)
		Invert(out[at:])
		return Text(out, before[year:])
	}
	return Text(append(append(out, 2, byte(min(year, 255))), text[:year]...), text[year:])
}

// Invert turns a key's order around.
func Invert(key []byte) {
	for i := range key {
		key[i] = ^key[i]
	}
}

// CompareNumbers orders two numbers' text by their values.
func CompareNumbers(a, b string) int {
	if a == b {
		return 0
	}
	var room [2][64]byte
	return bytes.Compare(Number(room[0][:0], []byte(a)), Number(room[1][:0], []byte(b)))
}
