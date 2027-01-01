package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	// Windows has no time zones of its own that time.LoadLocation reads.
	_ "time/tzdata"
	"unicode"
)

// span is the first and the last time a column holds.
type span struct{ first, last time.Time }

func (s span) holds(at time.Time) bool {
	return !at.Before(s.first) && !at.After(s.last)
}

// dated is a type that holds a date or a moment, a column's own or one inside its Array, Map, or Tuple. ClickHouse
// stores a value past either end of what the type holds, or a day that is in no calendar, as another one without a
// word, and fills in the parts of a date that text leaves out, so each value is read here before it is sent.
type dated struct {
	typeName string
	// shown is what the type holds as its zone shows it, for text that names no zone, and utc the same in UTC.
	shown, utc span
	// dayFirst and monthFirst are the first values with the year last whose day, or month, can only be the first part.
	// Where either can be, the day is, as ClickHouse has it. A column with both is written in two ways.
	dayFirst, monthFirst string
	// zone is where its times are, for text that names none: nil where it is not known here.
	zone *time.Location
}

func (d *dated) day() bool {
	return !strings.HasPrefix(d.typeName, "DateTime")
}

// wholeFraction is the longest fraction of a second: a column that keeps none cuts it.
const wholeFraction = time.Second - 1

// location is the zone a type names in quotes, nil for one that is not known here.
func location(quoted string) *time.Location {
	name, err := unquote(quoted)
	if err != nil {
		return nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return zone
}

// limits asks the server what each type holds, and for the session's zone. A Date32 and a DateTime64 hold more years on a
// newer server, and which times a DateTime holds depends on its zone, or else the session's.
func limits(ctx context.Context, conn *sql.Conn, types []*dated) (*time.Location, error) {
	asked := []string{"timezone()"}
	var ends []*time.Time
	ask := func(s *span, first, last, typeName string) {
		asked = append(asked, "toString(CAST("+first+" AS "+typeName+"))", "toString(CAST("+last+" AS "+typeName+"))")
		ends = append(ends, &s.first, &s.last)
	}
	for _, d := range types {
		switch family(d.typeName) {
		case "Date":
			d.shown = span{time.Unix(0, 0).UTC(), time.Unix(math.MaxUint16*24*60*60, 0).UTC()}
		case "Date32":
			ask(&d.shown, "'0000-01-01'", "'9999-12-31'", "Date32")
		case "DateTime":
			d.utc = span{time.Unix(0, 0).UTC(), time.Unix(math.MaxUint32, int64(wholeFraction)).UTC()}
			ask(&d.shown, "toUInt32(0)", "toUInt32("+strconv.Itoa(math.MaxUint32)+")", d.typeName)
		case "DateTime64":
			zone := ""
			if params := args(d.typeName); len(params) > 1 {
				zone = ", " + params[1]
			}
			// It takes a year 0 for this year.
			const first, last = "'0001-01-01 00:00:00'", "'9999-12-31 23:59:59'"
			ask(&d.shown, first, last, "DateTime64(0"+zone+")")
			ask(&d.utc, first, last, "DateTime64(0, 'UTC')")
		}
	}
	texts := make([]string, len(asked))
	into := make([]any, len(asked))
	for i := range texts {
		into[i] = &texts[i]
	}
	if err := conn.QueryRowContext(ctx, "SELECT "+strings.Join(asked, ", ")).Scan(into...); err != nil {
		return nil, fmt.Errorf("failed to read which dates the columns hold: %w", err)
	}
	session := location(quoteValue(texts[0]))
	for _, d := range types {
		d.zone = session
		if params := args(d.typeName); !d.day() && len(params) > 0 && strings.HasPrefix(params[len(params)-1], "'") {
			d.zone = location(params[len(params)-1])
		}
	}
	for i, text := range texts[1:] {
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
	return session, nil
}

// skipped reports a time of day that the zone's clocks passed over as they were set forward.
func (d *dated) skipped(at time.Time) bool {
	if d.zone == nil || d.zone == time.UTC {
		return false
	}
	there := time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), 0, d.zone)
	return there.Hour() != at.Hour() || there.Minute() != at.Minute()
}

// digits refuses a moment in UTC that the type would store as another one, and says how many digits of a second carry
// it there.
func (d *dated) digits(text string, at time.Time) (int, error) {
	digits := max(6, precision(d.typeName))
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
		return 0, d.outside(text, at, held, true)
	}
	return digits, nil
}

// momentLayout writes a date and a time with the digits of a second it has.
const momentLayout = "2006-01-02 15:04:05.999999999"

// check reads text and writes it as the type keeps it, so nothing is left to the server's reading. It refuses text
// that names no whole date, that is no day or time, or that the type would store as another one. inside is a value
// within an Array, a Map, or a Tuple, which has no place of its own in a statement. No text at all is the server's to
// refuse.
func (d *dated) check(text string, inside bool) (sent, error) {
	if strings.TrimSpace(text) == "" {
		return sent{text: text}, nil
	}
	w, err := written(text)
	if err != nil {
		return sent{}, err
	}
	if err := d.order(text, w); err != nil {
		return sent{}, err
	}
	if d.day() {
		if w.zoned {
			return sent{}, fmt.Errorf("%s is a moment in a zone, and a %s holds a day alone", text, d.typeName)
		}
		if !d.shown.holds(w.day) {
			return sent{}, d.outside(text, w.day, d.shown, false)
		}
		kept := sent{text: w.day.Format(time.DateOnly)}
		if w.fine || !w.at.Equal(w.day) {
			kept.cut, kept.lost = true, fmt.Sprintf("%s has a time of day, and a %s keeps none", text, d.typeName)
		}
		return kept, nil
	}
	held := d.shown
	if w.zoned {
		held = d.utc
	}
	if !held.holds(w.at) {
		return sent{}, d.outside(text, w.at, held, w.zoned)
	}
	if !w.zoned && d.skipped(w.at) {
		return sent{}, fmt.Errorf("%s is no time in %s, whose clocks were set forward past it, and ClickHouse would store another", text, d.zone)
	}
	kept := w.at.Truncate(time.Second)
	if digits := precision(d.typeName); family(d.typeName) == "DateTime64" {
		kept = w.at.Truncate(time.Duration(math.Pow10(9 - min(digits, 9))))
	}
	out := sent{text: kept.Format(momentLayout)}
	if w.fine || !w.at.Equal(kept) {
		out.cut, out.lost = true, fmt.Sprintf("%s has more digits of a second than a %s keeps", text, d.typeName)
	}
	switch {
	case !w.zoned:
	case !inside:
		digits, err := d.digits(text, kept)
		if err != nil {
			return sent{}, err
		}
		out.place = "toDateTime64(?, " + strconv.Itoa(digits) + ", 'UTC')"
	case w.count:
		out.text = text
	default:
		out.text += "Z"
	}
	return out, nil
}

// order refuses a date with the month first in a column that has one with the day first, and the other way around: the
// dates that could be either would be read the wrong way in one of the two.
func (d *dated) order(text string, w reading) error {
	seen, other, first, before := &d.dayFirst, d.monthFirst, "day", "month"
	switch w.order {
	case yearFirst:
		return nil
	case monthThenDay:
		seen, other, first, before = &d.monthFirst, d.dayFirst, "month", "day"
	}
	if other != "" {
		return fmt.Errorf("%s has the %s first, and %s in the same column the %s: write the year first, as in 2026-01-31", text, first, other, before)
	}
	if *seen == "" {
		*seen = text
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

// partOrder is which part of a date in numbers comes first.
type partOrder int

const (
	yearFirst partOrder = iota
	dayThenMonth
	monthThenDay
)

// reading is a date, with the time and the zone its text has.
type reading struct {
	at time.Time
	// day is the date as it is written, which midnight at its end is not on.
	day time.Time
	// zoned is a moment, at in UTC, and count one written as a count from 1970.
	zoned, count bool
	// fine is a fraction of a second with more digits than at has.
	fine  bool
	order partOrder
}

func unread(text string) error {
	return fmt.Errorf("%s is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30", text)
}

const monthWord = `(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec|january|february|march|april|june|july|august|september|october|november|december)`

// The forms of a date with its month as a word. A day of the week before one is not checked against it.
var (
	weekday   = regexp.MustCompile(`^(?:mon|tue|wed|thu|fri|sat|sun|monday|tuesday|wednesday|thursday|friday|saturday|sunday),? +`)
	dayWord   = regexp.MustCompile(`^([0-9]{1,2})[ -]` + monthWord + `[ -]([0-9]{4}|[0-9]{2}\b)`)
	wordDay   = regexp.MustCompile(`^` + monthWord + `[ -]([0-9]{1,2})(?:, ?|[ -])([0-9]{4})`)
	yearWord  = regexp.MustCompile(`^([0-9]{4})[ -]` + monthWord + `[ -]([0-9]{1,2})`)
	clockYear = regexp.MustCompile(`^(` + monthWord + ` +[0-9]{1,2}) +([0-9:.]+) +([0-9]{4})$`)
)

// worded rewrites a date with its month as a word in numbers, the year first, and leaves other text as it is.
func worded(s string) string {
	// The word is among the first characters, where a date in numbers has none.
	if !strings.ContainsFunc(s[:min(len(s), 6)], unicode.IsLetter) {
		return s
	}
	lower := strings.ToLower(s)
	lower = lower[len(weekday.FindString(lower)):]
	if m := clockYear.FindStringSubmatch(lower); m != nil {
		lower = strings.Join(strings.Fields(m[1]), " ") + " " + m[4] + " " + m[3]
	}
	var year, month, day, rest string
	if m := dayWord.FindStringSubmatch(lower); m != nil {
		year, month, day, rest = m[3], m[2], m[1], lower[len(m[0]):]
	} else if m := wordDay.FindStringSubmatch(lower); m != nil {
		year, month, day, rest = m[3], m[1], m[2], lower[len(m[0]):]
	} else if m := yearWord.FindStringSubmatch(lower); m != nil {
		year, month, day, rest = m[1], m[2], m[3], lower[len(m[0]):]
	} else {
		return s
	}
	if len(year) == 2 {
		year = strconv.Itoa(century(integer(year)))
	}
	n := strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", month[:3])/3 + 1
	return year + "-" + strconv.Itoa(n) + "-" + day + strings.TrimPrefix(rest, ",")
}

// century is the year of two digits, as ClickHouse has it.
func century(year int) int {
	if year < 70 {
		return 2000 + year
	}
	return 1900 + year
}

// written reads a date, year first or last or its month as a word, with a time and an offset where text has them, and
// a count from 1970. The error is for a date or a time that no calendar or clock has, and for any other text: one that
// names no day, month, or year is among them, which ClickHouse would take from today.
func written(text string) (reading, error) {
	s := worded(strings.TrimSpace(text))
	var year, month, day int
	var r reading
	none := unread(text)
	lead := leading(s)
	switch whole := lead == len(s) || s[lead] == '.' && leading(s[lead+1:]) == len(s)-lead-1; {
	case lead == 14 && whole:
		s = s[:4] + "-" + s[4:6] + "-" + s[6:8] + " " + s[8:10] + ":" + s[10:12] + ":" + s[12:]
		year, month, day, s = integer(s[:4]), integer(s[5:7]), integer(s[8:10]), s[10:]
	case whole && lead >= 9:
		n, err := strconv.ParseInt(s[:lead], 10, 64)
		if err != nil {
			return r, none
		}
		r.zoned, r.count = true, true
		nanos := 0
		if lead < len(s) {
			nanos, r.fine = subSecond(s[lead+1:])
		}
		// A longer count is of milliseconds, microseconds, or nanoseconds.
		switch {
		case lead <= 10:
			r.at = time.Unix(n, int64(nanos)).UTC()
		case lead < len(s):
			return r, none
		case lead == 13:
			r.at = time.UnixMilli(n).UTC()
		case lead == 16:
			r.at = time.UnixMicro(n).UTC()
		case lead == 19:
			r.at = time.Unix(0, n).UTC()
		default:
			return r, none
		}
		return r, nil
	case lead == 8:
		year, month, day, s = integer(s[:4]), integer(s[4:6]), integer(s[6:8]), s[8:]
	case lead == 4:
		year, s = integer(s[:4]), s[4:]
		if !strings.ContainsAny(s[:min(len(s), 1)], "-/.") {
			return r, none
		}
		if month, s = part(s, 2); month < 0 {
			return r, none
		}
		if !strings.ContainsAny(s[:min(len(s), 1)], "-/.") {
			return r, none
		}
		if day, s = part(s, 2); day < 0 {
			return r, none
		}
	case lead == 1 || lead == 2:
		if lead == len(s) || !strings.ContainsAny(s[lead:lead+1], "-/.") {
			return r, none
		}
		dashed := s[lead] == '-'
		day, s = integer(s[:lead]), s[lead:]
		if month, s = part(s, 2); month < 0 {
			return r, none
		}
		if s == "" || !strings.ContainsAny(s[:1], "-/.") {
			return r, none
		}
		digits := leading(s[1:])
		if digits != 4 && digits != 2 {
			return r, none
		}
		if digits == 2 && dashed {
			// ClickHouse takes the last part for the year, and 26-01-05 is as often written with the first.
			return r, fmt.Errorf("%s does not say which part is the year: write it with four digits", text)
		}
		year, s = part(s, 4)
		if digits == 2 {
			year = century(year)
		}
		switch {
		case month > 12 && day <= 12:
			day, month, r.order = month, day, monthThenDay
		case day != month:
			// Where it could be either it is read with the day first.
			r.order = dayThenMonth
		}
	default:
		return r, none
	}
	r.day = time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	r.at = r.day
	if r.day.Year() != year || r.day.Month() != time.Month(month) || r.day.Day() != day {
		return r, fmt.Errorf("%s is no date", text)
	}
	if s == "" {
		return r, nil
	}
	if s[0] != ' ' && s[0] != 'T' && s[0] != 't' {
		return r, none
	}
	s = " " + strings.TrimLeft(s[1:], " ")
	var clock [3]int
	parts := 0
	for i := range clock {
		if i > 0 && (s == "" || s[0] != ':') {
			break
		}
		if clock[i], s = part(s, 2); clock[i] < 0 {
			return r, none
		}
		parts++
	}
	hour, minute, sec := clock[0], clock[1], clock[2]
	nanos := 0
	if parts == 3 && s != "" && s[0] == '.' {
		digits := leading(s[1:])
		nanos, r.fine = subSecond(s[1 : 1+digits])
		s = s[1+digits:]
	}
	s = strings.TrimSpace(s)
	if half := strings.ToUpper(s[:min(len(s), 2)]); half == "AM" || half == "PM" {
		if hour < 1 || hour > 12 {
			return r, fmt.Errorf("%s is no date and time", text)
		}
		hour %= 12
		if half == "PM" {
			hour += 12
		}
		s = strings.TrimSpace(s[2:])
	}
	if hour > 23 && (hour != 24 || minute+sec > 0) || minute > 59 || sec > 59 {
		return r, fmt.Errorf("%s is no date and time", text)
	}
	r.at = r.at.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(sec)*time.Second + time.Duration(nanos))
	if s == "" {
		return r, nil
	}
	r.zoned = true
	upper := strings.ToUpper(s)
	if upper == "Z" || upper == "UTC" || upper == "GMT" {
		return r, nil
	}
	named := strings.HasPrefix(upper, "UTC") || strings.HasPrefix(upper, "GMT")
	if named {
		upper = upper[3:]
	}
	if upper[0] != '+' && upper[0] != '-' {
		return r, none
	}
	offset := strings.Replace(upper[1:], ":", "", 1)
	if named && len(offset) == 1 {
		offset = "0" + offset
	}
	if n := len(offset); leading(offset) != n || n != 2 && n != 4 {
		return r, none
	}
	ahead := time.Duration(integer(offset[:2])) * time.Hour
	if len(offset) == 4 {
		ahead += time.Duration(integer(offset[2:])) * time.Minute
	}
	if upper[0] == '+' {
		ahead = -ahead
	}
	r.at = r.at.Add(ahead)
	return r, nil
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

// subSecond is the nanoseconds of a second's digits, and whether they hold more than those.
func subSecond(digits string) (nanos int, fine bool) {
	return integer((digits + "000000000")[:9]), strings.Trim(digits[min(len(digits), 9):], "0") != ""
}

func integer(digits string) int {
	n := 0
	for _, c := range []byte(digits) {
		n = n*10 + int(c-'0')
	}
	return n
}
