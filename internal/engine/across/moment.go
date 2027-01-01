package across

import (
	"bytes"
	"cmp"
	"strconv"
	"strings"
	"time"
)

// byMoment is the collation of a date's, a time's, or a timestamp's text, by the moment it names: 2026-01-31 is the
// midnight it begins with, a T is a space, and an offset counts.
const byMoment = "dbselect_moment"

// A moment is what the text of a date, of a date and a time, or of a time names.
type moment struct {
	// time is a time of no day, whose nanos may be negative or more than a day's.
	time bool
	// day orders the days, those no calendar has too, as MySQL's 2026-00-00. end is an infinity's sign.
	end   int
	day   int64
	nanos int64
}

const dayNanos = int64(24 * time.Hour)

func (m moment) compare(o moment) int {
	if m.time != o.time {
		if m.time {
			return 1
		}
		return -1
	}
	return cmp.Or(cmp.Compare(m.end, o.end), cmp.Compare(m.day, o.day), cmp.Compare(m.nanos, o.nanos))
}

// dayOf places a day among the days: 13 months of 32 hold every one that is written, the zeroth too.
func dayOf(year, month, day int) int64 { return (int64(year)*13+int64(month))*32 + int64(day) }

func (m moment) date() (year, month, day int) {
	d := m.day
	day = int(((d % 32) + 32) % 32)
	d = (d - int64(day)) / 32
	month = int(((d % 13) + 13) % 13)
	return int((d - int64(month)) / 13), month, day
}

// real reports a day some calendar has, of the years that SQLite's own functions read.
func (m moment) real() bool {
	if m.time || m.end != 0 {
		return false
	}
	year, month, day := m.date()
	return year >= 1 && year <= 9999 && month >= 1 && day >= 1 && day <= time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// add moves a moment of a real day.
func (m moment) add(d time.Duration) moment {
	year, month, day := m.date()
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Add(time.Duration(m.nanos) + d)
	return moment{day: dayOf(t.Year(), int(t.Month()), t.Day()), nanos: int64(t.Sub(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)))}
}

func number2(b []byte) (int, bool) {
	if len(b) < 2 || b[0] < '0' || b[0] > '9' || b[1] < '0' || b[1] > '9' {
		return 0, false
	}
	return int(b[0]-'0')*10 + int(b[1]-'0'), true
}

// leading reads the digits b begins with.
func leading(b []byte, most int) (n, length int) {
	for length < len(b) && length < most && b[length] >= '0' && b[length] <= '9' {
		n = n*10 + int(b[length]-'0')
		length++
	}
	return n, length
}

// parseClock reads 15:04, 15:04:05, or 15:04:05.999999999.
func parseClock(b []byte, hours int) (nanos int64, rest []byte, ok bool) {
	hour, n := leading(b, hours)
	if n == 0 || len(b) < n+3 || b[n] != ':' {
		return 0, nil, false
	}
	minute, ok := number2(b[n+1:])
	if !ok || minute > 59 {
		return 0, nil, false
	}
	nanos = int64(hour)*int64(time.Hour) + int64(minute)*int64(time.Minute)
	b = b[n+3:]
	if len(b) == 0 || b[0] != ':' {
		return nanos, b, true
	}
	second, ok := number2(b[1:])
	if !ok || second > 60 {
		return 0, nil, false
	}
	nanos += int64(second) * int64(time.Second)
	b = b[3:]
	if len(b) == 0 || b[0] != '.' {
		return nanos, b, true
	}
	unit := int64(time.Second)
	n = 1
	for ; n < len(b) && b[n] >= '0' && b[n] <= '9'; n++ {
		unit /= 10
		if unit == 0 && b[n] != '0' {
			return 0, nil, false
		}
		nanos += int64(b[n]-'0') * unit
	}
	return nanos, b[n:], n > 1
}

// parseOffset reads Z, +02, +0200, +02:00, or +02:00:00.
func parseOffset(b []byte) (offset time.Duration, ok bool) {
	if string(b) == "Z" || string(b) == "z" {
		return 0, true
	}
	if len(b) < 3 || b[0] != '+' && b[0] != '-' {
		return 0, false
	}
	sign := time.Duration(1)
	if b[0] == '-' {
		sign = -1
	}
	unit := time.Hour
	for b = b[1:]; len(b) > 0; unit /= 60 {
		if unit < time.Second {
			return 0, false
		}
		if unit != time.Hour && b[0] == ':' {
			b = b[1:]
		}
		n, ok := number2(b)
		if !ok {
			return 0, false
		}
		offset += time.Duration(n) * unit
		b = b[2:]
	}
	return sign * offset, offset <= 24*time.Hour
}

func parseMoment(text []byte) (m moment, ok bool) {
	b := bytes.TrimSpace(text)
	switch strings.ToLower(string(b[:min(len(b), 10)])) {
	case "infinity":
		return moment{end: 1}, true
	case "-infinity":
		return moment{end: -1}, true
	}
	before, era := bytes.CutSuffix(b, []byte(" BC"))
	b = before
	minus := len(b) > 0 && b[0] == '-'
	if minus {
		b = b[1:]
	}
	year, n := leading(b, 6)
	if n == 0 || n >= len(b) {
		return moment{}, false
	}
	if b[n] == ':' {
		nanos, rest, ok := parseClock(b, 4)
		if minus {
			nanos = -nanos
		}
		return moment{time: true, nanos: nanos}, ok && len(rest) == 0 && !era
	}
	if n < 4 || b[n] != '-' || len(b) < n+6 || b[n+3] != '-' {
		return moment{}, false
	}
	month, ok1 := number2(b[n+1:])
	day, ok2 := number2(b[n+4:])
	if !ok1 || !ok2 || month > 12 || day > 31 {
		return moment{}, false
	}
	if era || minus {
		// There is no year 0 between the eras: 1 BC is the one before 1.
		year = 1 - year
	}
	m.day = dayOf(year, month, day)
	b = b[n+6:]
	if len(b) == 0 {
		return m, true
	}
	if b[0] != ' ' && b[0] != 'T' && b[0] != 't' {
		return moment{}, false
	}
	if m.nanos, b, ok = parseClock(b[1:], 2); !ok || m.nanos > dayNanos+int64(time.Second) {
		return moment{}, false
	}
	if m.nanos >= dayNanos && m.real() {
		// 24:00:00 is the midnight a day ends with.
		m = m.add(0)
	}
	if b = bytes.TrimLeft(b, " "); len(b) == 0 {
		return m, true
	}
	offset, ok := parseOffset(b)
	if !ok {
		return moment{}, false
	}
	if offset != 0 {
		if !m.real() {
			return moment{}, false
		}
		m = m.add(-offset)
	}
	return m, true
}

// zoned reports a date and a time with an offset after them, or a Z.
func zoned(text []byte) bool {
	b := bytes.TrimSpace(text)
	return len(b) > 11 && (b[len(b)-1]|0x20 == 'z' || bytes.LastIndexAny(b[11:], "+-") >= 0)
}

// appendClock writes 15:04:05, and what of a second there is.
func appendClock(out []byte, nanos int64) []byte {
	two := func(n int64) { out = append(out, byte('0'+n/10%10), byte('0'+n%10)) }
	if hours := nanos / int64(time.Hour); hours >= 100 {
		out = strconv.AppendInt(out, hours, 10)
	} else {
		two(hours)
	}
	out = append(out, ':')
	two(nanos / int64(time.Minute) % 60)
	out = append(out, ':')
	two(nanos / int64(time.Second) % 60)
	if f := nanos % int64(time.Second); f != 0 {
		out = append(out, '.')
		for unit := int64(time.Second) / 10; f > 0; unit /= 10 {
			out = append(out, byte('0'+f/unit))
			f %= unit
		}
	}
	return out
}

func (m moment) appendDate(out []byte) []byte {
	year, month, day := m.date()
	for unit := 1000; unit > 0; unit /= 10 {
		out = append(out, byte('0'+year/unit%10))
	}
	return append(out, '-', byte('0'+month/10), byte('0'+month%10), '-', byte('0'+day/10), byte('0'+day%10))
}

// appendTime writes a moment as SQLite's date functions read it.
func (m moment) appendTime(out []byte) []byte {
	return appendClock(append(m.appendDate(out), ' '), m.nanos)
}

// compareMoments orders what is a moment first, and what is none after, by its bytes.
func compareMoments(a, b string) int {
	if a == b {
		return 0
	}
	x, okX := parseMoment([]byte(a))
	y, okY := parseMoment([]byte(b))
	switch {
	case okX && okY:
		return x.compare(y)
	case okX:
		return -1
	case okY:
		return 1
	}
	return cmp.Compare(a, b)
}
