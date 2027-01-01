package bookfile

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// builtin are the number formats a workbook names by number alone, those that are dates or times.
var builtin = map[int]string{
	14: "m/d/yyyy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy", 18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yyyy h:mm",
	27: "yyyy/m/d", 28: "m/d", 29: "m/d", 30: "m/d/yy", 31: "yyyy/m/d", 32: "h:mm", 33: "h:mm:ss", 34: "h:mm", 35: "h:mm:ss", 36: "yyyy/m/d",
	45: "mm:ss", 46: "[h]:mm:ss", 47: "mm:ss.0",
	50: "yyyy/m/d", 51: "m/d", 52: "yyyy/m", 53: "m/d", 54: "m/d", 55: "h:mm", 56: "h:mm:ss", 57: "yyyy/m/d", 58: "m/d",
}

// Styles are the number formats of a workbook's cells, by the numbers their styles have.
type Styles struct {
	codes map[int]Format
	cells []Format
}

// Code keeps the code of a number format that the workbook names by number.
func (s *Styles) Code(id int, code string) {
	if s.codes == nil {
		s.codes = make(map[int]Format, len(builtin)+len(builtinNumbers))
		for id, code := range builtin {
			s.codes[id] = formatOf(code)
		}
		for id, code := range builtinNumbers {
			s.codes[id] = formatOf(code)
		}
	}
	if _, known := s.codes[id]; known || len(s.codes) < Listed {
		s.codes[id] = formatOf(code)
	}
}

// Cell adds the next style, which has the number format named by a number.
func (s *Styles) Cell(id int) {
	if s.codes == nil {
		s.Code(0, "General")
	}
	if len(s.cells) < Listed {
		s.cells = append(s.cells, s.codes[id])
	}
}

// of is a style's format, nil where the workbook has no such style.
func (s *Styles) of(style int) *Format {
	if style < 0 || style >= len(s.cells) {
		return nil
	}
	return &s.cells[style]
}

func formatOf(code string) Format {
	f := ParseFormat(code)
	if f.code = code; len(code) > longestCode || strings.EqualFold(code, "General") || code == "@" {
		f.code = ""
	}
	return f
}

// Format is what a number format says a number is.
type Format struct {
	// Date and Time are its parts of a moment, and Elapsed a time that counts past 24 hours.
	Date, Time, Elapsed bool
	// Zeros is a format that pads a number, as "00000" or "000-00-0000", empty where it does not.
	Zeros string

	// code is what a number is shown by, empty where that is as it is.
	code string
}

// ParseFormat reads a number format's code.
func ParseFormat(code string) Format {
	if code == "" || len(code) > longestCode || strings.EqualFold(code, "General") || code == "@" {
		return Format{}
	}
	var f Format
	var plain strings.Builder
	// letters are the parts of a moment in their order, a run of one letter once, M a month's name.
	var letters []byte
	for i := 0; i < len(code); i++ {
		switch c := code[i]; c {
		case ';':
			// The rest is for numbers below zero, zero, and text.
			i = len(code)
		case '"':
			end := strings.IndexByte(code[i+1:], '"')
			if end < 0 {
				return Format{}
			}
			plain.WriteByte('"')
			i += end + 1
		case '\\', '_', '*':
			if c == '\\' && i+1 < len(code) && (code[i+1] == '-' || code[i+1] == ' ') {
				plain.WriteByte(code[i+1])
			} else {
				plain.WriteByte('"')
			}
			i++
		case '[':
			end := strings.IndexByte(code[i:], ']')
			if end < 0 {
				return Format{}
			}
			switch inner := strings.ToLower(code[i+1 : i+end]); {
			case inner != "" && strings.Trim(inner, "h") == "", inner != "" && strings.Trim(inner, "m") == "", inner != "" && strings.Trim(inner, "s") == "":
				f.Time, f.Elapsed = true, true
				letters = append(letters, inner[0])
			}
			i += end
		default:
			switch letter := c | 0x20; letter {
			case 'y', 'd', 'h', 's', 'm':
				run := i
				for run < len(code) && code[run]|0x20 == letter {
					run++
				}
				if letter == 'm' && run-i > 2 {
					letter = 'M'
				}
				letters = append(letters, letter)
				i = run - 1
			case 'a':
				if rest := strings.ToUpper(code[i:]); strings.HasPrefix(rest, "AM/PM") || strings.HasPrefix(rest, "A/P") {
					f.Time = true
					i += strings.IndexByte(rest, 'P')
					if strings.HasPrefix(rest, "AM/PM") {
						i++
					}
				}
			}
			plain.WriteByte(c)
		}
	}
	for i, letter := range letters {
		switch letter {
		case 'y', 'd', 'M':
			f.Date = true
		case 'h', 's':
			f.Time = true
		case 'm':
			// Minutes follow hours, or come before seconds.
			minutes := i > 0 && letters[i-1] == 'h' || i+1 < len(letters) && letters[i+1] == 's'
			f.Date, f.Time = f.Date || !minutes, f.Time || minutes
		}
	}
	if f.Date || f.Time {
		return f
	}
	if text := plain.String(); len(text) <= longestZeros && strings.Count(text, "0") > 1 && strings.Trim(text, "0- ") == "" {
		f.Zeros = text
	}
	return f
}

const (
	// longestZeros is more than any code of digits has.
	longestZeros = 64

	day = 24 * time.Hour
	// lastDay is 31 December 9999, after which Excel has no date.
	lastDay = 2958465
	// noDay is the 29 February 1900 that Excel counts and that never was.
	noDay = 60
)

// Moment is a number as the date or the time that its format says it is. It is not ok where Excel shows none.
func (f Format) Moment(number float64, dates1904 bool) (text string, kind Kind, ok bool) {
	last := float64(lastDay)
	if dates1904 {
		last -= days1904
	}
	if number < 0 || math.IsNaN(number) || number >= last+1 {
		return "", 0, false
	}
	days := math.Floor(number)
	clock := time.Duration(math.Round((number-days)*float64(day/time.Millisecond))) * time.Millisecond
	if clock >= day {
		days, clock = days+1, clock-day
	}
	if days > last {
		return "", 0, false
	}
	if f.Elapsed {
		hours := int64(days)*24 + int64(clock/time.Hour)
		return strconv.FormatInt(hours, 10) + time.Time{}.Add(clock).Format(":04:05") + millis(clock), Time, true
	}
	times := time.Time{}.Add(clock).Format(time.TimeOnly) + millis(clock)
	if days == 0 && !dates1904 && (f.Time || clock > 0) || dates1904 && days == 0 && !f.Date {
		return times, Time, true
	}
	var date string
	switch {
	case dates1904:
		date = time.Date(1904, 1, 1+int(days), 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	case days == 0:
		// Excel shows it as the day before the first.
		return "", 0, false
	case days == noDay:
		date = "1900-02-29"
	case days < noDay:
		date = time.Date(1899, 12, 31+int(days), 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	default:
		date = time.Date(1899, 12, 30+int(days), 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	kind = Date
	if f.Time || clock > 0 {
		date, kind = date+" "+times, Moment
	}
	if !dates1904 && days <= noDay {
		kind |= early
	}
	return date, kind, true
}

func millis(d time.Duration) string {
	if ms := d % time.Second / time.Millisecond; ms > 0 {
		return "." + strconv.Itoa(1000 + int(ms))[1:]
	}
	return ""
}

// Pad is a whole number with its format's zeros. It is not ok of any other number.
func (f Format) Pad(number []byte) (string, bool) {
	for _, c := range number {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	if f.Zeros == "" || len(number) == 0 {
		return "", false
	}
	out, left := make([]byte, 0, len(f.Zeros)+len(number)), len(number)
	first := strings.IndexByte(f.Zeros, '0')
	for i := len(f.Zeros) - 1; i >= 0; i-- {
		switch {
		case f.Zeros[i] != '0':
			out = append(out, f.Zeros[i])
		case left > 0:
			left--
			out = append(out, number[left])
		default:
			out = append(out, '0')
		}
		if i == first {
			for ; left > 0; left-- {
				out = append(out, number[left-1])
			}
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out), true
}
