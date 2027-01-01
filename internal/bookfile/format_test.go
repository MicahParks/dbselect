package bookfile

import (
	"math"
	"strings"
	"testing"
)

func TestParseRange(t *testing.T) {
	for text, want := range map[string]Range{
		"B3:H1204": {2, 3, 8, 1204}, "$B$3:$H$40": {2, 3, 8, 40}, "h40:b3": {2, 3, 8, 40}, "B3": {2, 3, 2, 3}, " A1 ": {1, 1, 1, 1},
		"B:H": {2, 1, 8, MostRows}, "3:20": {1, 3, MostColumns, 20}, "XFD1:XFD2": {MostColumns, 1, MostColumns, 2},
		"": {}, "B": {}, "3": {}, "B3:H": {}, "B3:H-1": {}, "B0:C2": {}, "XFE1": {}, "A1:B2:C3": {}, "A+1": {}, "A1:B99999999999999999999": {}, "Q1!A1": {}, "é1": {},
	} {
		got, err := ParseRange(text)
		if got != want || (err == nil) != (want != Range{}) {
			t.Errorf("%q is %v, %v, want %v", text, got, err, want)
		}
	}
	if got := (Range{Left: 27, Top: 1, Right: 703, Bottom: 9}).String(); got != "AA1:AAA9" {
		t.Error(got)
	}
}

func TestCutSheet(t *testing.T) {
	for text, want := range map[string][2]string{
		"Q1!$A$1:$B$2": {"Q1", "$A$1:$B$2"}, "'Q1 sales'!A1": {"Q1 sales", "A1"}, "'It''s'!B2": {"It's", "B2"},
		"'open": {}, "'a'": {}, "'": {}, "": {}, "A1": {}, "''!A1": {"", "A1"},
	} {
		sheet, cells, ok := CutSheet(text)
		if !ok {
			sheet, cells = "", ""
		}
		if ok != (want[1] != "") || sheet != want[0] || cells != want[1] {
			t.Errorf("%q is %q, %q, %v, want %q", text, sheet, cells, ok, want)
		}
	}
}

func TestParseFormat(t *testing.T) {
	date, clock, both, elapsed := Format{Date: true}, Format{Time: true}, Format{Date: true, Time: true}, Format{Time: true, Elapsed: true}
	for code, want := range map[string]Format{
		"General": {}, "": {}, "@": {}, "0.00": {}, "#,##0": {}, "0%": {}, "0": {}, "0.00E+00": {}, `"day" 0`: {}, `[Red]0.00;[Blue]-0.00`: {}, `0.0"m"`: {}, `0\m`: {}, `_-* #,##0.00_-`: {},
		"[$-409]#,##0": {}, `[>=100]0;0.0`: {}, "# ?/?": {},
		"m/d/yyyy": date, "yyyy-mm-dd": date, "mmm": date, "mmmm yy": date, "[$-409]d mmmm yyyy;@": date, `yyyy"年"m"月"d"日"`: date, `[Red]dd\.mm\.yy`: date, "MM/DD": date, "[Black]m": date,
		"h:mm": clock, "hh:mm:ss.000": clock, "mm:ss": clock, "h:mm AM/PM": clock, "s": clock, `h"h "mm`: clock, "hmm": clock,
		"m/d/yy h:mm": both, `yyyy\-mm\-dd\ hh:mm:ss`: both, `d.m.yyyy h:mm;@`: both, `yyyy-mm-dd"T"hh:mm`: both,
		"[h]:mm:ss": elapsed, "[mm]:ss": elapsed, "[ss]": elapsed,
		"00000": {Zeros: "00000"}, "000-00-0000": {Zeros: "000-00-0000"}, `00000\-0000`: {Zeros: "00000-0000"}, "00000;-00000": {Zeros: "00000"}, `"x"000`: {},
		`"open`: {}, "[open": {}, `\`: {}, strings.Repeat("0", 5000): {}, strings.Repeat("0", 100): {},
	} {
		if got := ParseFormat(code); got != want {
			t.Errorf("%.40q is %+v, want %+v", code, got, want)
		}
	}
}

func TestMoment(t *testing.T) {
	date, clock, both, elapsed := Format{Date: true}, Format{Time: true}, Format{Date: true, Time: true}, Format{Time: true, Elapsed: true}
	for name, c := range map[string]struct {
		format Format
		number float64
		mac    bool
		want   string
	}{
		"the first day":      {date, 1, false, "1900-01-01"},
		"28 February":        {date, 59, false, "1900-02-28"},
		"never was":          {date, 60, false, "1900-02-29"},
		"1 March":            {date, 61, false, "1900-03-01"},
		"the last day":       {date, 2958465, false, "9999-12-31"},
		"past it":            {date, 2958466, false, ""},
		"below zero":         {date, -1, false, ""},
		"no day":             {date, 0, false, ""},
		"no day of 1904":     {date, 0, true, "1904-01-01"},
		"1904":               {date, 1, true, "1904-01-02"},
		"the last of 1904":   {date, 2957003, true, "9999-12-31"},
		"past that":          {date, 2957004, true, ""},
		"a time":             {clock, 0.75, false, "18:00:00"},
		"a time of 1904":     {clock, 0.75, true, "18:00:00"},
		"milliseconds":       {clock, 0.5 + 0.007/86400, false, "12:00:00.007"},
		"rounded up":         {both, 45351.9999999999, false, "2024-03-01 00:00:00"},
		"a time in a date":   {date, 45352.5, false, "2024-03-01 12:00:00"},
		"more than a day":    {elapsed, 2.5, false, "60:00:00"},
		"a day by the clock": {clock, 45352.25, false, "2024-03-01 06:00:00"},
		"centuries":          {elapsed, 1234567.891, false, "29629629:23:02.400"},
		"the last moment":    {both, 2958465 + 86_399_997.0/86_400_000, false, "9999-12-31 23:59:59.997"},
		"rounded up past it": {both, 2958465.999999999, false, ""},
	} {
		if got, _, ok := c.format.Moment(c.number, c.mac); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestSerial(t *testing.T) {
	for text, want := range map[string]float64{
		"1900-03-01": 61, "2026-01-31": 46053, "2026-01-31 12:00:00": 46053.5, "2192-04-12": 106755, "2500-01-01": 219148, "9999-12-31": 2958465,
		"1900-02-28": 0, "10000-01-01": 0, "18:00": 0, "18:00:00": 0.75,
	} {
		number, kind, _, ok := Serial(text)
		if number != want || ok != (want != 0) {
			t.Errorf("%s is %v, %v, want %v", text, number, ok, want)
		}
		if back, _, _ := (Format{Date: kind != Time, Time: kind != Date}).Moment(number, false); ok && back != text {
			t.Errorf("%s comes back as %s", text, back)
		}
	}
}

func TestPad(t *testing.T) {
	for name, c := range map[string]struct{ zeros, number, want string }{
		"a code": {"00000", "501", "00501"}, "a long one": {"000", "12345", "12345"}, "with dashes": {"000-00-0000", "12345678", "012-34-5678"},
		"longer than its dashes": {"00-00", "1234567", "12345-67"}, "a fraction": {"00000", "1.5", ""}, "below zero": {"00000", "-5", ""}, "none": {"", "5", ""},
	} {
		if got, ok := (Format{Zeros: c.zeros}).Pad([]byte(c.number)); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func FuzzFormat(f *testing.F) {
	for _, code := range []string{"yyyy-mm-dd hh:mm:ss.000", "[h]:mm", `"x"0\-0`, "h:mm AM/PM", "000-00-0000;;", "[$-409]d mmm"} {
		f.Add(code, 45352.5)
	}
	f.Fuzz(func(t *testing.T, code string, number float64) {
		format := ParseFormat(code)
		for _, mac := range []bool{false, true} {
			text, _, ok := format.Moment(number, mac)
			if ok != (text != "") || ok && (number < 0 || math.IsNaN(number)) {
				t.Fatalf("%q of %v is %q, %v", code, number, text, ok)
			}
		}
		if text, ok := format.Pad([]byte("1234567")); ok && strings.ReplaceAll(strings.ReplaceAll(strings.TrimLeft(text, "0- "), "-", ""), " ", "") != "1234567" {
			t.Fatalf("%q pads to %q", code, text)
		}
	})
}
