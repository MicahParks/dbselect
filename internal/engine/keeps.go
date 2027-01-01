package engine

import (
	"math"
	"regexp"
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
	// The fewest digits that read back as the float are not one text: PostgreSQL writes 9.999999999999999e+22 for 1e+23.
	for _, places := range []int{-1, max(len(digits)-1, 0)} {
		if got, at, _ := NumberParts(strconv.FormatFloat(f, 'e', places, bits)); got == digits && at == point {
			return false, false
		}
	}
	return true, false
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

// PastScale reports a number written in text with more decimals than scale, which a column of that scale rounds or cuts.
// Other text is the database's to refuse.
func PastScale(text string, scale int) bool {
	digits, point, ok := NumberParts(strings.TrimSpace(text))
	return ok && digits != "" && len(digits)-point > scale
}

// Clock is the time of day in the text of a date and a time, as the databases read it, and its zone.
type Clock struct {
	// Before is the text in front of it: a date's, where there is one.
	Before string
	// Hours, Minutes, and Seconds say that the time has some: none has any at midnight.
	Hours, Minutes, Seconds bool
	// Fraction is the digits after the second's point, without the zeros at their end.
	Fraction string
	// Zone is its offset, or its zone's name.
	Zone string
}

var (
	clockText = regexp.MustCompile(`(?i)(?:^|[\sT])(\d{1,2})(?::(\d{2})(?::(\d{2})(?:[.,:](\d+))?)?\s*([ap]m\b)?|\s*([ap]m\b))(?:\s*(z|[+-]\d{1,2}(?::?\d{2}){0,2}|[a-z][a-z_]*(?:/[a-z_]+)*)\s*$)?`)
	dayZone   = regexp.MustCompile(`(?i)\d(z|[+-]\d{2}:\d{2})\s*$`)
)

// ClockOf reads the time of day in text, and a date's zone where text has no time. Text with neither has a zero Clock.
func ClockOf(text string) Clock {
	at := clockText.FindStringSubmatchIndex(text)
	if at == nil {
		c := Clock{Before: text}
		if m := dayZone.FindStringSubmatch(text); m != nil {
			c.Zone = m[1]
		}
		return c
	}
	part := func(n int) string {
		if at[2*n] < 0 {
			return ""
		}
		return text[at[2*n]:at[2*n+1]]
	}
	some := func(digits string) bool { return strings.Trim(digits, "0") != "" }
	c := Clock{Before: strings.TrimSpace(text[:at[0]]), Hours: some(part(1)), Minutes: some(part(2)), Seconds: some(part(3)),
		Fraction: strings.TrimRight(part(4), "0"), Zone: part(7)}
	if half := part(5) + part(6); part(1) == "12" && strings.EqualFold(half, "am") {
		c.Hours = false
	}
	// An era is no zone.
	if strings.EqualFold(c.Zone, "bc") || strings.EqualFold(c.Zone, "ad") {
		c.Zone = ""
	}
	return c
}

// Midnight is a time a date alone says as well.
func (c Clock) Midnight() bool { return !c.Hours && !c.Minutes && !c.Seconds && c.Fraction == "" }

// Shifted is a zone that may not be UTC's.
func (c Clock) Shifted() bool { return strings.Trim(c.Zone, "zZ+-0:") != "" }
