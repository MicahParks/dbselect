package bookfile

import (
	"bytes"
	"math"
	"strconv"
	"strings"
	"time"
)

// ExactDigits is how many digits of a number Excel keeps.
const ExactDigits = 15

// SameNumber reports a number of a cell that is another as Excel keeps one: a 64-bit float, and of a number typed or
// entered again its first 15 digits.
func SameNumber(cell float64, exact string) bool {
	n, err := strconv.ParseFloat(strings.TrimSpace(exact), 64)
	if err != nil || math.IsInf(n, 0) || math.IsNaN(n) || strings.ContainsAny(exact, "xXpP_") {
		return false
	}
	return SameDigits(cell, n) || cut15(exact) == cell
}

// SameDigits reports a cell that is a number, or its first 15 digits as Excel or as LibreOffice rounds to them.
func SameDigits(cell, n float64) bool {
	return n == cell || strconv.FormatFloat(n, 'e', ExactDigits-1, 64) == strconv.FormatFloat(cell, 'e', ExactDigits-1, 64) || halfUp(n) == cell
}

// halfUp is a number of 15 digits, rounded by the decimals it is written with and not by the float they stand for, which
// may be just below the half that they show.
func halfUp(n float64) float64 {
	text, power, _ := strings.Cut(strconv.FormatFloat(math.Abs(n), 'e', -1, 64), "e")
	digits := strings.Replace(text, ".", "", 1)
	exponent, err := strconv.Atoi(power)
	if err != nil || len(digits) <= ExactDigits {
		return n
	}
	kept, _ := strconv.ParseInt(digits[:ExactDigits], 10, 64)
	if digits[ExactDigits] >= '5' {
		kept++
	}
	out, err := strconv.ParseFloat(strconv.FormatInt(kept, 10)+"e"+strconv.Itoa(exponent-ExactDigits+1), 64)
	if err != nil {
		return n
	}
	return math.Copysign(out, n)
}

// cut15 is a whole number with every digit past the 15th a zero, as Excel reads one that is typed.
func cut15(exact string) float64 {
	digits := strings.TrimLeft(strings.TrimSpace(exact), "+-0")
	if len(digits) <= ExactDigits || strings.Trim(digits, "0123456789") != "" {
		return math.NaN()
	}
	n, err := strconv.ParseFloat(digits[:ExactDigits]+strings.Repeat("0", len(digits)-ExactDigits), 64)
	if err != nil {
		return math.NaN()
	}
	if strings.HasPrefix(strings.TrimSpace(exact), "-") {
		n = -n
	}
	return n
}

// Rounded reports a number of 16 digits or more, of which Excel keeps the first 15: its last digits may be lost.
func Rounded(cell float64) bool {
	size := math.Abs(cell)
	return size >= 1e15 && !math.IsInf(size, 0) && !math.IsNaN(size)
}

// Lost reports a number that may have had more digits as it was typed than the 15 Excel keeps, where its column keeps
// them: scale after the point, any where that is below zero. The last ones kept may be zeros, which a cell does not
// show, so one a few short of 15 counts too.
func Lost(cell float64, scale int) bool {
	text, power, _ := strings.Cut(strconv.FormatFloat(math.Abs(cell), 'e', -1, 64), "e")
	digits := len(strings.Replace(text, ".", "", 1))
	first, err := strconv.Atoi(power)
	if err != nil {
		return false
	}
	// after is how many digits past the point the 15 reach.
	after := ExactDigits - 1 - first
	if scale < 0 {
		return digits >= ExactDigits-1 && after > 0
	}
	return digits >= ExactDigits-3 && scale > after
}

// clocks are the ways a date and a time are written, to be compared as Excel keeps them, to the millisecond.
var clocks = []string{"2006-01-02 15:04:05.999999999", "2006-01-02 15:04", time.DateOnly, "15:04:05.999999999", "15:04"}

func clock(v string) (time.Time, bool) {
	v = strings.Replace(strings.TrimSpace(v), "T", " ", 1)
	for _, layout := range clocks {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// SameMoment reports a date or a time of a cell that is another as Excel keeps one, to the millisecond.
func SameMoment(cell, exact string) bool {
	if cell == exact {
		return true
	}
	a, ok := clock(cell)
	b, ok2 := clock(exact)
	return ok && ok2 && a.Sub(b).Abs() <= time.Millisecond/2
}

// Unbroken is a text with each line break as Excel keeps it, a line feed alone.
func Unbroken(text []byte) []byte {
	if bytes.IndexByte(text, '\r') < 0 {
		return text
	}
	return bytes.ReplaceAll(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))
}

// days1904 is how many days after the dates of Excel's own system those of 1904's begin.
const days1904 = 1462

// Serial is a date and a time as the number Excel keeps, and how it is to be shown. It is not ok of a date that no
// number is right for in every program: one before March 1900, or none at all.
func Serial(text string) (number float64, shown Kind, fraction, ok bool) {
	first, rest, both := strings.Cut(strings.Replace(text, "T", " ", 1), " ")
	date := time.Time{}
	if strings.IndexByte(first, ':') > 0 {
		if both {
			return 0, 0, false, false
		}
		rest = first
	} else {
		t, err := time.Parse(time.DateOnly, first)
		if err != nil {
			return 0, 0, false, false
		}
		date, shown = t, Date
		// A time.Duration ends at 292 years.
		if number = float64((t.Unix() - time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).Unix()) / (24 * 60 * 60)); number <= noDay || number > lastDay {
			return 0, 0, false, false
		}
	}
	if rest != "" {
		t, err := time.Parse("15:04:05.999999999", rest)
		if err != nil {
			return 0, 0, false, false
		}
		since := time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
		if since%time.Second != 0 {
			fraction = true
		}
		kept := since.Round(time.Millisecond)
		if kept >= day {
			return 0, 0, false, false
		}
		number += float64(kept) / float64(day)
		if shown = Moment; date.IsZero() {
			shown = Time
		}
	}
	return number, shown, fraction, shown != 0
}

// Show is a number as the moment that a column of dates, of dates and times, or of times has it, for a cell whose own
// format says none of these. It is not ok where there is none.
func (b *Book) Show(number float64, as Kind) (string, bool) {
	f := Format{Date: as != Time, Time: as != Date}
	text, _, ok := f.Moment(number, b.Dates1904)
	return text, ok
}
