package clickhouse

import (
	"math"
	"testing"
	"time"
)

func years(first, last int) span {
	return span{time.Date(first, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(last, 12, 31, 23, 59, 59, int(wholeFraction), time.UTC)}
}

// held is a column as a server might describe it, a DateTime's zone five hours behind UTC and a DateTime64's UTC.
func held(typeName string) *dated {
	seconds := span{time.Unix(0, 0).UTC(), time.Unix(math.MaxUint32, int64(wholeFraction)).UTC()}
	switch typeName {
	case "Date":
		return &dated{typeName: typeName, shown: span{time.Unix(0, 0).UTC(), time.Date(2149, 6, 6, 0, 0, 0, 0, time.UTC)}}
	case "Date32":
		return &dated{typeName: typeName, shown: years(1900, 2299)}
	case "DateTime":
		return &dated{typeName: typeName, utc: seconds, shown: span{seconds.first.Add(-5 * time.Hour), seconds.last.Add(-5 * time.Hour)}}
	}
	return &dated{typeName: typeName, utc: years(1, 9999), shown: years(1, 9999)}
}

func TestInstantDigits(t *testing.T) {
	tests := map[string]struct {
		typeName, text string
		digits         int
		refused        string
	}{
		"a DateTime's first":           {"DateTime", "1970-01-01 00:00:00", 6, ""},
		"a DateTime's last":            {"DateTime", "2106-02-07 06:28:15.9", 6, ""},
		"before a DateTime":            {"DateTime", "1969-12-31 23:59:59", 0, "1969-12-31 23:59:59 UTC is not from 1970-01-01 to 2106-02-07, the days a DateTime holds"},
		"a second after a DateTime":    {"DateTime", "2106-02-07 06:28:16", 0, "2106-02-07 06:28:16 UTC is not from 1970-01-01 00:00:00 to 2106-02-07 06:28:15 UTC, the times a DateTime holds"},
		"nanoseconds for a DateTime":   {"DateTime", "2200-01-01 00:00:00.000000001", 0, "2200-01-01 00:00:00.000000001 UTC is not from 1970-01-01 to 2106-02-07, the days a DateTime holds"},
		"a DateTime64's first":         {"DateTime64(3)", "0001-01-01 00:00:00", 6, ""},
		"a DateTime64's last":          {"DateTime64(3)", "9999-12-31 23:59:59.999999", 6, ""},
		"eight digits":                 {"DateTime64(8)", "2299-01-01 00:00:00", 8, ""},
		"nine digits' last":            {"DateTime64(9)", "2262-04-11 23:47:16.854775807", 9, ""},
		"after nine digits":            {"DateTime64(9)", "2262-04-12 00:00:00", 0, "2262-04-12 00:00:00 UTC is not from 1677-09-21 to 2262-04-11, the days a DateTime64(9) holds"},
		"before nine digits":           {"DateTime64(9)", "1677-09-20 00:00:00", 0, "1677-09-20 00:00:00 UTC is not from 1677-09-21 to 2262-04-11, the days a DateTime64(9) holds"},
		"nanoseconds for three digits": {"DateTime64(3)", "2026-01-31 10:20:30.123456789", 9, ""},
		"no time":                      {"DateTime", "soon", 0, "soon is no date and time"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			digits, err := held(tt.typeName).digits(tt.text)
			refused := ""
			if err != nil {
				refused = err.Error()
			}
			if digits != tt.digits || refused != tt.refused {
				t.Errorf("%d digits, refused %q, want %d and %q", digits, refused, tt.digits, tt.refused)
			}
		})
	}
}

func TestDatesChecked(t *testing.T) {
	tests := map[string]struct {
		typeName, text, refused string
	}{
		"a Date's first":                  {"Date", "1970-01-01", ""},
		"a Date's last":                   {"Date", "2149-06-06", ""},
		"a Date's last, late in the day":  {"Date", "2149-06-06 23:59:59", ""},
		"before a Date":                   {"Date", "1900-01-01", "1900-01-01 is not from 1970-01-01 to 2149-06-06, the days a Date holds"},
		"after a Date":                    {"Date", "2149-06-07", "2149-06-07 is not from 1970-01-01 to 2149-06-06, the days a Date holds"},
		"after a Date, with no dashes":    {"Date", "21500101", "21500101 is not from 1970-01-01 to 2149-06-06, the days a Date holds"},
		"after a Date, with a time":       {"Date", "2150-01-01T10:20:30", "2150-01-01T10:20:30 is not from 1970-01-01 to 2149-06-06, the days a Date holds"},
		"a Date32 before 1970":            {"Date32", "1900-01-01", ""},
		"before a Date32":                 {"Date32", "1899-12-31", "1899-12-31 is not from 1900-01-01 to 2299-12-31, the days a Date32 holds"},
		"after a Date32":                  {"Date32", "2300-01-01", "2300-01-01 is not from 1900-01-01 to 2299-12-31, the days a Date32 holds"},
		"30 February":                     {"Date32", "2026-02-30", "2026-02-30 is no date"},
		"a 13th month":                    {"DateTime", "2026-13-01 00:00:00", "2026-13-01 00:00:00 is no date"},
		"a day 0":                         {"DateTime64(3)", "2026-01-00", "2026-01-00 is no date"},
		"a 25th hour":                     {"DateTime", "2026-01-05 25:00:00", "2026-01-05 25:00:00 is no date and time"},
		"a 60th minute":                   {"DateTime", "2026-01-05 10:60", "2026-01-05 10:60 is no date and time"},
		"midnight at a day's end":         {"DateTime", "2026-01-05 24:00:00", ""},
		"a DateTime's first in its zone":  {"DateTime", "1969-12-31 19:00:00", ""},
		"before a DateTime in its zone":   {"DateTime", "1969-12-31 18:59:59", "1969-12-31 18:59:59 is not from 1969-12-31 19:00:00 to 2106-02-07 01:28:15, the times a DateTime holds"},
		"a DateTime's last in its zone":   {"DateTime", "2106-02-07 01:28:15.999", ""},
		"after a DateTime in its zone":    {"DateTime", "2106-02-07 01:28:16", "2106-02-07 01:28:16 is not from 1969-12-31 19:00:00 to 2106-02-07 01:28:15, the times a DateTime holds"},
		"a day after a DateTime":          {"DateTime", "2200-01-01", "2200-01-01 is not from 1969-12-31 to 2106-02-07, the days a DateTime holds"},
		"a day after a DateTime, day 1st": {"DateTime", "05/01/2200", "05/01/2200 is not from 1969-12-31 to 2106-02-07, the days a DateTime holds"},
		"digits a DateTime cuts":          {"DateTime", "2026-01-05 10:20:30.123456789", ""},
		"a DateTime's last with Z":        {"DateTime", "2106-02-07T06:28:15Z", ""},
		"after a DateTime with Z":         {"DateTime", "2106-02-07T06:28:16Z", "2106-02-07T06:28:16Z is not from 1970-01-01 00:00:00 to 2106-02-07 06:28:15 UTC, the times a DateTime holds"},
		"a DateTime's last by an offset":  {"DateTime", "2106-02-07 08:28:15+02:00", ""},
		"after a DateTime by an offset":   {"DateTime", "2106-02-07 06:28:15 -0030", "2106-02-07 06:28:15 -0030 is not from 1970-01-01 00:00:00 to 2106-02-07 06:28:15 UTC, the times a DateTime holds"},
		"a count":                         {"DateTime", "4294967295", ""},
		"a count after a DateTime":        {"DateTime", "4294967296", "4294967296 is not from 1970-01-01 00:00:00 to 2106-02-07 06:28:15 UTC, the times a DateTime holds"},
		"a count of milliseconds":         {"DateTime", "9999999999999", "9999999999999 is not from 1970-01-01 to 2106-02-07, the days a DateTime holds"},
		"digits alone":                    {"DateTime", "22000101000000", "22000101000000 is not from 1969-12-31 to 2106-02-07, the days a DateTime holds"},
		"a DateTime64's first":            {"DateTime64(3)", "0001-01-01", ""},
		"the year 0":                      {"DateTime64(3)", "0000-12-31", "0000-12-31 is not from 0001-01-01 to 9999-12-31, the days a DateTime64(3) holds"},
		"a DateTime64's last":             {"DateTime64(3)", "9999-12-31 23:59:59.999999999", ""},
		"a form left to the server":       {"DateTime", "Jan 5 2026", ""},
		"no date":                         {"DateTime", "soon", ""},
		"nothing":                         {"DateTime", "", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			refused := ""
			if err := held(tt.typeName).check(tt.text); err != nil {
				refused = err.Error()
			}
			if refused != tt.refused {
				t.Errorf("refused %q, want %q", refused, tt.refused)
			}
		})
	}
}

func BenchmarkDatesChecked(b *testing.B) {
	d := held("DateTime64(3)")
	for b.Loop() {
		if err := d.check("2026-01-05 10:20:30.123456"); err != nil {
			b.Fatal(err)
		}
	}
}
