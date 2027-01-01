package engine

import (
	"math"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// NumberParts are a decimal number's digits with no zero at either end, and how many of them stand before its point.
func NumberParts(text string) (digits string, point int, ok bool) {
	s := strings.TrimLeft(text, "+-")
	if at := strings.IndexAny(s, "eE"); at >= 0 {
		exponent, err := strconv.Atoi(s[at+1:])
		if err != nil {
			return "", 0, false
		}
		point, s = exponent, s[:at]
	}
	whole, rest, _ := strings.Cut(s, ".")
	if s = whole + rest; s == "" || strings.Trim(s, "0123456789") != "" {
		return "", 0, false
	}
	point += len(whole)
	digits = strings.TrimLeft(s, "0")
	point -= len(s) - len(digits)
	if digits = strings.TrimRight(digits, "0"); digits == "" {
		return "", 0, true
	}
	return digits, point, true
}

// Float says whether a number written in text reads back from a float of so many bits with other digits, and whether it
// is past the largest one.
func Float(text string, bits int) (rounded, past bool) {
	sure := 15
	if bits == 32 {
		sure = 6
	}
	if len(text) <= sure && !strings.ContainsAny(text, "eE") {
		return false, false
	}
	digits, point, ok := NumberParts(text)
	if !ok {
		return false, false
	}
	f, err := strconv.ParseFloat(text, bits)
	if math.IsInf(f, 0) {
		return false, true
	}
	if err != nil {
		return false, false
	}
	got, at, _ := NumberParts(strconv.FormatFloat(f, 'e', -1, bits))
	return got != digits || at != point, false
}

// Cuts counts the values of an import that their column keeps less of.
type Cuts struct {
	columns, types []string
	counted        []cut
}

type cut struct {
	count, first uint64
}

// NewCuts counts for an import's columns, whose types are types.
func NewCuts(columns, types []string) Cuts {
	return Cuts{columns: columns, types: types, counted: make([]cut, len(columns))}
}

// Add notes a value of the nth column, in a row of the file counted from 1.
func (c *Cuts) Add(n int, row uint64) {
	if c.counted[n].count == 0 {
		c.counted[n].first = row
	}
	c.counted[n].count++
}

// Values are the columns with values cut, in the import's order.
func (c *Cuts) Values() []*dbselectv1.CutValues {
	var out []*dbselectv1.CutValues
	for i, n := range c.counted {
		if n.count > 0 {
			out = append(out, dbselectv1.CutValues_builder{Column: &c.columns[i], DataType: &c.types[i], Count: &n.count, FirstRow: &n.first}.Build())
		}
	}
	return out
}

// Clip is text as an error shows it.
func Clip(text string) string {
	const most = 200
	if len(text) <= most {
		return text
	}
	return strings.ToValidUTF8(text[:most], "") + "…"
}
