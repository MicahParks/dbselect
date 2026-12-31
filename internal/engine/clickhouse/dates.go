package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// span is the first and the last time a column holds.
type span struct{ first, last time.Time }

func (s span) holds(at time.Time) bool {
	return !at.Before(s.first) && !at.After(s.last)
}

// dated is a column that holds a date or a moment. ClickHouse stores a value past either end of what the column holds,
// or a day that is in no calendar, as another one without a word, so an import checks each value before it sends it.
type dated struct {
	typeName string
	// shown is what the column holds as its zone shows it, for text that names no zone, and utc the same in UTC.
	shown, utc span
}

func (d *dated) day() bool {
	return d != nil && strings.HasPrefix(d.typeName, "Date") && !d.moment()
}

// moment is whether the column is a DateTime or a DateTime64, which count from 1970: a zone is only how one is shown.
func (d *dated) moment() bool {
	return d != nil && strings.HasPrefix(d.typeName, "DateTime")
}

// wholeFraction is the longest fraction of a second: a column that keeps none cuts it.
const wholeFraction = time.Second - 1

// datedColumns are the columns of types that hold a date or a moment, nil for the others. A Date32 and a DateTime64
// hold more years on a newer server, and which times a DateTime holds depends on its zone, or else the session's, so
// the server says, once an import.
func datedColumns(ctx context.Context, conn *sql.Conn, types []string) ([]*dated, error) {
	out := make([]*dated, len(types))
	var asked []string
	var ends []*time.Time
	ask := func(s *span, first, last, typeName string) {
		asked = append(asked, "toString(CAST("+first+" AS "+typeName+"))", "toString(CAST("+last+" AS "+typeName+"))")
		ends = append(ends, &s.first, &s.last)
	}
	for i, t := range types {
		d := &dated{typeName: base(t)}
		switch family(t) {
		case "Date":
			d.shown = span{time.Unix(0, 0).UTC(), time.Unix(math.MaxUint16*24*60*60, 0).UTC()}
		case "Date32":
			ask(&d.shown, "'0000-01-01'", "'9999-12-31'", "Date32")
		case "DateTime":
			d.utc = span{time.Unix(0, 0).UTC(), time.Unix(math.MaxUint32, int64(wholeFraction)).UTC()}
			ask(&d.shown, "toUInt32(0)", "toUInt32("+strconv.Itoa(math.MaxUint32)+")", d.typeName)
		case "DateTime64":
			zone := ""
			if params := args(t); len(params) > 1 {
				zone = ", " + params[1]
			}
			// It takes a year 0 for this year.
			const first, last = "'0001-01-01 00:00:00'", "'9999-12-31 23:59:59'"
			ask(&d.shown, first, last, "DateTime64(0"+zone+")")
			ask(&d.utc, first, last, "DateTime64(0, 'UTC')")
		default:
			continue
		}
		out[i] = d
	}
	if len(asked) == 0 {
		return out, nil
	}
	texts := make([]string, len(asked))
	into := make([]any, len(asked))
	for i := range texts {
		into[i] = &texts[i]
	}
	if err := conn.QueryRowContext(ctx, "SELECT "+strings.Join(asked, ", ")).Scan(into...); err != nil {
		return nil, fmt.Errorf("failed to read which dates the columns hold: %w", err)
	}
	for i, text := range texts {
		layout, rest := time.DateOnly, time.Duration(0)
		if len(text) > len(layout) {
			layout = time.DateTime
			if i%2 == 1 {
				rest = wholeFraction
			}
		}
		at, err := time.Parse(layout, text)
		if err != nil {
			return nil, fmt.Errorf("failed to read which dates the columns hold: %w", err)
		}
		*ends[i] = at.Add(rest)
	}
	return out, nil
}

// digits refuses text, a time in UTC, that the column would store as another one, and says how many digits of a second
// carry it there.
func (d *dated) digits(text string) (int, error) {
	at, err := time.Parse(time.DateTime, text)
	if err != nil {
		return 0, fmt.Errorf("%s is no date and time", text)
	}
	digits := 6
	if at.Nanosecond()%1000 != 0 {
		digits = 9
	}
	if family(d.typeName) == "DateTime64" {
		digits = max(digits, precision(d.typeName))
	}
	held := d.utc
	if digits == 9 {
		// Nine digits count past 64 bits outside these.
		if first := time.Unix(0, math.MinInt64).UTC(); held.first.Before(first) {
			held.first = first
		}
		if last := time.Unix(0, math.MaxInt64).UTC(); held.last.After(last) {
			held.last = last
		}
	}
	if !held.holds(at) {
		return 0, d.outside(text+" UTC", at, held, true)
	}
	return digits, nil
}

// check refuses text that is no day or time, or that the column would store as another one. Digits of a second the
// column does not keep are cut. Text in a form it does not know is ClickHouse's to read or to refuse.
func (d *dated) check(text string) error {
	at, zoned, known, err := written(text)
	if err != nil || !known {
		return err
	}
	if d.day() {
		if day := at.Truncate(24 * time.Hour); !zoned && !d.shown.holds(day) {
			return d.outside(text, day, d.shown, false)
		}
		return nil
	}
	held := d.shown
	if zoned {
		held = d.utc
	}
	if !held.holds(at) {
		return d.outside(text, at, held, zoned)
	}
	return nil
}

// outside says what the column holds, to the second where the days alone would not show why at is not among them.
func (d *dated) outside(text string, at time.Time, held span, zoned bool) error {
	first, last, what := held.first.Format(time.DateOnly), held.last.Format(time.DateOnly), "days"
	if day := at.Format(time.DateOnly); !d.day() && (day == first || day == last) {
		first, last, what = held.first.Format(time.DateTime), held.last.Format(time.DateTime), "times"
		if zoned {
			last += " UTC"
		}
	}
	return fmt.Errorf("%s is not from %s to %s, the %s a %s holds", text, first, last, what, d.typeName)
}

// written reads the forms of a date and a time that ClickHouse takes and that are written in numbers: a date, year
// first or last, with a time and an offset where text has them, and a count from 1970. known is false for any other
// text. The error is for a date or a time that no calendar or clock has.
func written(text string) (at time.Time, zoned, known bool, err error) {
	s := strings.TrimSpace(text)
	var year, month, day int
	lead := leading(s)
	switch whole := lead == len(s) || s[lead] == '.' && leading(s[lead+1:]) == len(s)-lead-1; {
	case lead == 14 && whole:
		return written(s[:4] + "-" + s[4:6] + "-" + s[6:8] + " " + s[8:10] + ":" + s[10:12] + ":" + s[12:])
	case whole && lead >= 9:
		n, err := strconv.ParseInt(s[:lead], 10, 64)
		if err != nil {
			return at, false, false, nil
		}
		// A longer count is of milliseconds, microseconds, or nanoseconds.
		switch lead {
		case 9, 10:
			return time.Unix(n, 0).UTC(), true, true, nil
		case 13:
			return time.UnixMilli(n).UTC(), true, true, nil
		case 16:
			return time.UnixMicro(n).UTC(), true, true, nil
		case 19:
			return time.Unix(0, n).UTC(), true, true, nil
		}
		return at, false, false, nil
	case lead == 8:
		year, month, day, s = integer(s[:4]), integer(s[4:6]), integer(s[6:8]), s[8:]
	case lead == 4:
		year, s = integer(s[:4]), s[4:]
		if month, s = part(s, 2); month < 0 {
			return at, false, false, nil
		}
		if day, s = part(s, 2); day < 0 {
			return at, false, false, nil
		}
	case lead == 1 || lead == 2:
		day, s = integer(s[:lead]), s[lead:]
		if month, s = part(s, 2); month < 0 {
			return at, false, false, nil
		}
		if len(s) < 5 || leading(s[1:]) != 4 {
			return at, false, false, nil
		}
		if year, s = part(s, 4); year < 0 || month > 12 {
			return at, false, false, nil
		}
	default:
		return at, false, false, nil
	}
	at = time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if at.Year() != year || at.Month() != time.Month(month) || at.Day() != day {
		return at, false, false, fmt.Errorf("%s is no date", text)
	}
	if s == "" {
		return at, false, true, nil
	}
	if s[0] != ' ' && s[0] != 'T' && s[0] != 't' {
		return at, false, false, nil
	}
	var clock [3]int
	for i := range clock {
		if i > 0 && (s == "" || s[0] != ':') {
			break
		}
		if clock[i], s = part(s, 2); clock[i] < 0 {
			return at, false, false, nil
		}
	}
	hour, minute, sec := clock[0], clock[1], clock[2]
	if hour > 23 && (hour != 24 || minute+sec > 0) || minute > 59 || sec > 59 {
		return at, false, false, fmt.Errorf("%s is no date and time", text)
	}
	nanos := 0
	if s != "" && s[0] == '.' {
		fraction := s[1 : 1+leading(s[1:])]
		s = s[1+len(fraction):]
		nanos = integer((fraction + "000000000")[:9])
	}
	at = at.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(sec)*time.Second + time.Duration(nanos))
	switch s = strings.TrimSpace(s); {
	case s == "":
		return at, false, true, nil
	case s == "Z" || s == "z" || s == "UTC" || s == "GMT":
		return at, true, true, nil
	case s[0] != '+' && s[0] != '-':
		return at, false, false, nil
	}
	offset := strings.Replace(s[1:], ":", "", 1)
	if n := len(offset); leading(offset) != n || n != 2 && n != 4 {
		return at, false, false, nil
	}
	ahead := time.Duration(integer(offset[:2])) * time.Hour
	if len(offset) == 4 {
		ahead += time.Duration(integer(offset[2:])) * time.Minute
	}
	if s[0] == '+' {
		ahead = -ahead
	}
	return at.Add(ahead), true, true, nil
}

// leading counts the digits s starts with.
func leading(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// part reads a number of at most so many digits after one character, and what follows it. It is -1 where there is none.
func part(s string, most int) (n int, rest string) {
	if s == "" {
		return -1, s
	}
	s = s[1:]
	digits := leading(s)
	if digits == 0 || digits > most {
		return -1, s
	}
	return integer(s[:digits]), s[digits:]
}

func integer(digits string) int {
	n := 0
	for _, c := range []byte(digits) {
		n = n*10 + int(c-'0')
	}
	return n
}
