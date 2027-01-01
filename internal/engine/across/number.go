package across

import (
	"bytes"
	"math"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/sortkey"
)

// byNumber is the collation of a number's own text, by its value.
const byNumber = "dbselect_number"

// digitsType is the type of a hidden column of a number's digits, whose last six letters name its collation too: where
// SQLite takes the word HIDDEN out of a virtual table's type, it leaves as many bytes of the type's own end in the
// place it then reads the collation's name from.
const (
	digitsType     = "TEXT DIGITS"
	hiddenByNumber = "DIGITS"
)

// wholeFloats is how far every integer is a float too.
const wholeFloats = 1 << 53

// numberOf is a number's text as SQLite's integer or float where one of them is that number: the float whose shortest
// digits are the number's. whole is a column of integers: one of another has floats, which SQLite divides without
// dropping the fraction.
func numberOf(v []byte, whole bool) (value, bool) {
	s := string(bytes.TrimSpace(v))
	if before, after, has := strings.Cut(s, "."); has && before != "" && strings.Trim(after, "0") == "" {
		s = before
	}
	n, err := strconv.ParseInt(s, 10, 64)
	isInt := err == nil && !strings.HasPrefix(s, "+")
	if isInt && (whole || n > wholeFloats || n < -wholeFloats) {
		return integerValue(n), true
	}
	if isInt {
		return floatValue(float64(n)), true
	}
	if !numeral(s) {
		switch strings.ToLower(s) {
		case "infinity", "inf", "+infinity", "+inf":
			return floatValue(math.Inf(1)), true
		case "-infinity", "-inf":
			return floatValue(math.Inf(-1)), true
		}
		return value{}, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return value{}, false
	}
	var room [32]byte
	if sortkey.CompareNumbers(s, string(strconv.AppendFloat(room[:0], f, 'g', -1, 64))) != 0 {
		return value{}, false
	}
	if f == 0 {
		// A decimal has no negative zero.
		f = 0
	}
	if whole && f == math.Trunc(f) && math.Abs(f) < 1<<63 {
		return integerValue(int64(f)), true
	}
	return floatValue(f), true
}

// floatOf is a float's text, one of 32 bits as the float it is in 64.
func floatOf(v []byte, bits int) (value, bool) {
	if bits == 0 {
		bits = 64
	}
	f, err := strconv.ParseFloat(string(bytes.TrimSpace(v)), bits)
	if err != nil || math.IsNaN(f) {
		return value{}, false
	}
	return floatValue(f), true
}

// numeral reports digits with a sign, a point, and an exponent at most.
func numeral(s string) bool {
	if s != "" && (s[0] == '-' || s[0] == '+') {
		s = s[1:]
	}
	s, exponent, has := cutExponent(s)
	if has && !digits(strings.TrimLeft(exponent, "+-")) || has && len(exponent)-len(strings.TrimLeft(exponent, "+-")) > 1 {
		return false
	}
	whole, fraction, _ := strings.Cut(s, ".")
	return whole+fraction != "" && (whole == "" || digits(whole)) && (fraction == "" || digits(fraction))
}

func cutExponent(s string) (before, after string, found bool) {
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

func digits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// literalDigits is the longest number written into a statement: every engine reads one of so many digits.
const literalDigits = 30

// numberLiteral is a number in plain digits, for a statement, and the same for two that are equal. It is not ok for
// one whose float is not that number's own digits, as those past 2^53 are not.
func numberLiteral(v value) (string, bool) {
	switch v.kind {
	case integer:
		return strconv.FormatInt(v.n, 10), true
	case float:
		f := v.float()
		if math.IsInf(f, 0) || math.IsNaN(f) || math.Abs(f) >= wholeFloats {
			return "", false
		}
		if f == 0 {
			return "0", true
		}
		s := strconv.FormatFloat(f, 'f', -1, 64)
		return s, len(s) <= literalDigits
	}
	return "", false
}

// readNumber is text as SQLite reads a number in it, where the whole text is one.
func readNumber(v []byte) (value, bool) {
	s := strings.Trim(string(v), " \t\n\v\f\r")
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return integerValue(n), true
	}
	if !numeral(s) {
		return value{}, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !math.IsInf(f, 0) {
		return value{}, false
	}
	return floatValue(f), true
}
