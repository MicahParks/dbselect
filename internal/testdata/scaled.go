package testdata

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// coordinatePlaces are the digits a latitude keeps after its point, enough to tell two streets apart.
const coordinatePlaces = 4

var errRange = errors.New("it has more digits than dbSelect counts in, 18")

// scaled reads a decimal as a whole number of its last place: 12.5 at two places is 1250. Digits past the last are
// cut.
func scaled(text string, places int) (int64, error) {
	text = strings.TrimSpace(text)
	digits, negative := strings.CutPrefix(text, "-")
	digits = strings.TrimPrefix(digits, "+")
	whole, fraction, _ := strings.Cut(digits, ".")
	if whole == "" && fraction == "" {
		return 0, errors.New("it is not a number")
	}
	for _, c := range whole + fraction {
		if c < '0' || c > '9' {
			return 0, errors.New("it is not a number")
		}
	}
	if len(fraction) > places {
		fraction = fraction[:places]
	}
	whole = strings.TrimLeft(whole+fraction+strings.Repeat("0", places-len(fraction)), "0")
	if whole == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || n > math.MaxInt64/8 {
		return 0, errRange
	}
	if negative {
		n = -n
	}
	return n, nil
}

func mustScaled(text string, places int) int64 {
	n, err := scaled(text, places)
	if err != nil {
		panic(text + ": " + err.Error())
	}
	return n
}

// appendScaled writes a number of places, without the zeros at its end where it is short.
func appendScaled(buf []byte, n int64, places int, short bool) []byte {
	if n < 0 {
		buf, n = append(buf, '-'), -n
	}
	unit := int64(1)
	for range places {
		unit *= 10
	}
	buf = strconv.AppendInt(buf, n/unit, 10)
	if places == 0 || short && n%unit == 0 {
		return buf
	}
	fraction := strconv.FormatInt(unit+n%unit, 10)[1:]
	if short {
		fraction = strings.TrimRight(fraction, "0")
	}
	return append(append(buf, '.'), fraction...)
}

const (
	day        = 24 * 60 * 60
	dayText    = time.DateOnly
	momentText = "2006-01-02 15:04:05"
)

// Three units: a date is counted in days, a moment in seconds, and a time in the seconds of its day.

func readDay(text string) (int64, error) {
	t, err := time.Parse(dayText, strings.TrimSpace(text))
	if err != nil {
		return 0, errors.New("it is not a date, such as 2026-12-31")
	}
	return t.Unix() / day, nil
}

// readMoment reads a date alone as its first second, or where it ends a range as its last.
func readMoment(text string, last bool) (int64, error) {
	text = strings.Replace(strings.TrimSpace(text), "T", " ", 1)
	for _, layout := range []string{momentText, "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, text); err == nil {
			return t.Unix(), nil
		}
	}
	d, err := readDay(text)
	if err != nil {
		return 0, errors.New("it is not a date and a time, such as 2026-12-31 18:00:00")
	}
	if last {
		return d*day + day - 1, nil
	}
	return d * day, nil
}

func readClock(text string) (int64, error) {
	text = strings.TrimSpace(text)
	for _, layout := range []string{time.TimeOnly, "15:04"} {
		if t, err := time.Parse(layout, text); err == nil {
			return int64(t.Hour()*3600 + t.Minute()*60 + t.Second()), nil
		}
	}
	return 0, errors.New("it is not a time, such as 18:00:00")
}

func appendDay(buf []byte, d int64) []byte {
	return time.Unix(d*day, 0).UTC().AppendFormat(buf, dayText)
}

func appendMoment(buf []byte, s int64) []byte {
	return time.Unix(s, 0).UTC().AppendFormat(buf, momentText)
}

func appendClock(buf []byte, s int64) []byte {
	return time.Unix(s, 0).UTC().AppendFormat(buf, time.TimeOnly)
}
