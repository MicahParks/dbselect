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

func TestDatesChecked(t *testing.T) {
	tests := map[string]struct {
		typeName, text, refused string
	}{
		"a DateTime's last instant":       {"DateTime", "2106-02-07 06:28:15.9 +00:00", ""},
		"nine digits' last":               {"DateTime64(9)", "2262-04-11 23:47:16.854775807 +00:00", ""},
		"after nine digits":               {"DateTime64(9)", "2262-04-12 00:00:00 +00:00", "2262-04-12 00:00:00 +00:00 is not from 1677-09-21 to 2262-04-11, the days a DateTime64(9) holds"},
		"before nine digits":              {"DateTime64(9)", "1677-09-20 00:00:00 +00:00", "1677-09-20 00:00:00 +00:00 is not from 1677-09-21 to 2262-04-11, the days a DateTime64(9) holds"},
		"a month's name":                  {"DateTime", "Jan 5 2200", "Jan 5 2200 is not from 1969-12-31 to 2106-02-07, the days a DateTime holds"},
		"a time with no date":             {"DateTime", "10:20 PM", "10:20 PM is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"a time with no date for a Date":  {"Date", "10:20", "10:20 is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"a month alone":                   {"DateTime64(3)", "2026-01", "2026-01 is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"a day with no year":              {"DateTime", "5 Jan", "5 Jan is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"a number for a date":             {"DateTime", "1.5", "1.5 is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"a moment for a Date":             {"Date", "2026-01-05T10:20:30Z", "2026-01-05T10:20:30Z is a moment in a zone, and a Date holds a day alone"},
		"words after a date":              {"Date", "2026-01-05 or so", "2026-01-05 or so is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"the thirteenth hour of a half":   {"DateTime", "2026-01-05 13:20 PM", "2026-01-05 13:20 PM is no date and time"},
		"a dashed year of two digits":     {"DateTime", "26-01-05", "26-01-05 does not say which part is the year: write it with four digits"},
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
		"no date":                         {"DateTime", "soon", "soon is no date dbSelect reads: write it as 2026-01-31, or 2026-01-31 10:20:30"},
		"nothing":                         {"DateTime", "", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			refused := ""
			if _, err := held(tt.typeName).check(tt.text, false); err != nil {
				refused = err.Error()
			}
			if refused != tt.refused {
				t.Errorf("refused %q, want %q", refused, tt.refused)
			}
		})
	}
}

func TestSent(t *testing.T) {
	const instant = "toDateTime64(?, 6, 'UTC')"
	tests := map[string]struct {
		typeName, text, sent, place string
		cut                         bool
	}{
		"a day":                      {"Date", "2026-1-5", "2026-01-05", "", false},
		"a time of day for a Date":   {"Date", "2026-01-05 10:20", "2026-01-05", "", true},
		"midnight for a Date":        {"Date", "2026-01-05 00:00:00", "2026-01-05", "", false},
		"a day's end for a Date":     {"Date", "2026-01-05 24:00:00", "2026-01-05", "", true},
		"a word for a Date":          {"Date32", "Monday, January 5, 2026", "2026-01-05", "", false},
		"a word, the day first":      {"Date", "05-JAN-26", "2026-01-05", "", false},
		"a word, the year first":     {"Date", "2026-Jan-05", "2026-01-05", "", false},
		"a clock before the year":    {"DateTime", "Mon Jan  5 10:20:30 2026", "2026-01-05 10:20:30", "", false},
		"a mail's date":              {"DateTime", "Mon, 05 Jan 2026 10:20:30 GMT", "2026-01-05 10:20:30", instant, false},
		"a browser's date":           {"DateTime", "Jan 5, 2026, 10:20 PM", "2026-01-05 22:20:00", "", false},
		"noon and midnight":          {"DateTime", "1/5/2026 12:00:00 AM", "2026-05-01 00:00:00", "", false},
		"the month first":            {"DateTime", "01/15/2026", "2026-01-15 00:00:00", "", false},
		"two digits of a year":       {"DateTime", "15/01/99", "1999-01-15 00:00:00", "", false},
		"an offset":                  {"DateTime", "2026-01-05 10:20:30 +0230", "2026-01-05 07:50:30", instant, false},
		"an offset by name":          {"DateTime", "2026-01-05 10:20:30 GMT+2", "2026-01-05 08:20:30", instant, false},
		"a count":                    {"DateTime", "1767608430", "2026-01-05 10:20:30", instant, false},
		"digits a DateTime cuts":     {"DateTime", "2026-01-05 10:20:30.5", "2026-01-05 10:20:30", "", true},
		"no digits to cut":           {"DateTime", "2026-01-05 10:20:30.000", "2026-01-05 10:20:30", "", false},
		"digits a DateTime64 cuts":   {"DateTime64(3)", "2026-01-05 10:20:30.12345", "2026-01-05 10:20:30.123", "", true},
		"digits it keeps":            {"DateTime64(3)", "2026-01-05 10:20:30.12300", "2026-01-05 10:20:30.123", "", false},
		"a tenth digit":              {"DateTime64(9)", "2026-01-05 10:20:30.1234567891", "2026-01-05 10:20:30.123456789", "", true},
		"before 1970, cut downwards": {"DateTime64(0)", "1960-01-05 10:20:30.5", "1960-01-05 10:20:30", "", true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := held(tt.typeName).check(tt.text, false)
			if err != nil || got.text != tt.sent || got.place != tt.place || got.cut != tt.cut {
				t.Errorf("sent %q at %q, cut %t, %v", got.text, got.place, got.cut, err)
			}
		})
	}
}

// TestPartOrder refuses a column of dates written in two ways, where ClickHouse would read each day by itself.
func TestPartOrder(t *testing.T) {
	d := held("DateTime")
	for _, text := range []string{"03/03/2026", "2026-01-15", "01/02/2026", "15/01/2026"} {
		if _, err := d.check(text, false); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	const want = "01/15/2026 has the month first, and 01/02/2026 in the same column the day: write the year first, as in 2026-01-31"
	if _, err := d.check("01/15/2026", false); err == nil || err.Error() != want {
		t.Errorf("the month first: %v", err)
	}
}

func TestValuesChecked(t *testing.T) {
	tests := map[string]struct {
		typeName, text, sent string
		cut                  bool
		refused              string
	}{
		"an Int8's last":            {"Int8", "127", "127", false, ""},
		"past an Int8":              {"Int8", "300", "", false, "300 is not from -128 to 127, the numbers an Int8 holds"},
		"before an Int8":            {"Nullable(Int8)", "-129", "", false, "-129 is not from -128 to 127, the numbers an Int8 holds"},
		"a UInt8 below 0":           {"UInt8", "-1", "", false, "-1 is not from 0 to 255, the numbers a UInt8 holds"},
		"a UInt64's last":           {"UInt64", "18446744073709551615", "18446744073709551615", false, ""},
		"past a UInt64":             {"UInt64", "18446744073709551616", "", false, "18446744073709551616 is not from 0 to 18446744073709551615, the numbers a UInt64 holds"},
		"an Int128's first":         {"Int128", "-170141183460469231731687303715884105728", "-170141183460469231731687303715884105728", false, ""},
		"past an Int128":            {"Int128", "170141183460469231731687303715884105728", "", false, "170141183460469231731687303715884105728 is not from -170141183460469231731687303715884105728 to 170141183460469231731687303715884105727, the numbers an Int128 holds"},
		"no whole number":           {"Int8", "1.5", "1.5", false, ""},
		"a Decimal's digits":        {"Decimal(10, 2)", "1.2300", "1.2300", false, ""},
		"digits a Decimal cuts":     {"Decimal(10, 2)", "1.239", "1.239", true, ""},
		"a small Decimal":           {"Decimal64(2)", "1.2e-3", "1.2e-3", true, ""},
		"a Decimal of no decimals":  {"Decimal(10)", "0.5", "0.5", true, ""},
		"a Float32's digits":        {"Float32", "0.1", "0.1", false, ""},
		"digits a Float32 rounds":   {"Float32", "16777217", "16777217", true, ""},
		"a Float32's shortest text": {"Float32", "1.2345679", "1.2345679", false, ""},
		"past a Float32":            {"Float32", "1e39", "", false, "1e39 is past the largest number a Float32 holds"},
		"infinity as itself":        {"Float32", "-inf", "-inf", false, ""},
		"a Float64's 17 digits":     {"Float64", "0.30000000000000004", "0.30000000000000004", false, ""},
		"digits a Float64 rounds":   {"Float64", "9007199254740993", "9007199254740993", true, ""},
		"hours and minutes":         {"Time", "10:20", "", false, "10:20 does not say whether it is hours or minutes: write it as 10:20:00"},
		"a 75th minute":             {"Time64(3)", "10:75:30", "", false, "10:75:30 is no time"},
		"digits a Time64 cuts":      {"Time64(3)", "-10:20:30.1234", "-10:20:30.1234", true, ""},
		"numbers in an Array":       {"Array(UInt8)", "[1, 256]", "", false, "256 is not from 0 to 255, the numbers a UInt8 holds"},
		"a date in an Array":        {"Array(Date)", "['2026-01-05', '2200-01-01']", "", false, "2200-01-01 is not from 1970-01-01 to 2149-06-06, the days a Date holds"},
		"dates rewritten":           {"Array(Date)", "[ '5 Jan 2026' ,'2026-01-06 10:20']", "[ '2026-01-05' ,'2026-01-06']", true, ""},
		"a moment in an Array":      {"Array(DateTime)", "['2026-01-05 10:20:30 +02:00',1767608430]", "['2026-01-05 08:20:30Z',1767608430]", false, ""},
		"a date in a Map":           {"Map(String, Date)", "{'a, [':'2026-01-05','b':'1900-01-01'}", "", false, "1900-01-01 is not from 1970-01-01 to 2149-06-06, the days a Date holds"},
		"a Tuple's named parts":     {"Tuple(day Date, n Array(Nullable(Int8)))", "('2026-1-5', [1, NULL])", "('2026-01-05', [1, NULL])", false, ""},
		"a NULL in an Array":        {"Array(String)", "['a', NULL]", "", false, "a String takes no NULL, and ClickHouse would store its default"},
		"text with a quote":         {"Array(String)", `['it''s', 'a\'b,]']`, `['it''s', 'a\'b,]']`, false, ""},
		"nothing in an Array":       {"Array(Int8)", "[]", "[]", false, ""},
		"no value between commas":   {"Array(Int8)", "[,1]", "", false, "[,1] is not written as ClickHouse writes an Array(Int8)"},
		"an Array with no end":      {"Array(String)", "['a", "", false, "['a is not written as ClickHouse writes an Array(String)"},
		"an Array and more":         {"Array(Int8)", "[1] 2", "", false, "[1] 2 is not written as ClickHouse writes an Array(Int8)"},
		"a part too many":           {"Tuple(Int8)", "(1,2)", "", false, "(1,2) is not written as ClickHouse writes a Tuple(Int8)"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var asked found
			c := checkerOf(tt.typeName, &asked)
			for _, d := range asked.dates {
				*d = *held(d.typeName)
			}
			got, err := c.value(tt.text)
			refused := ""
			if err != nil {
				refused = err.Error()
			}
			if got.text != tt.sent || got.cut != tt.cut || refused != tt.refused {
				t.Errorf("sent %q, cut %t, refused %q", got.text, got.cut, refused)
			}
		})
	}
}

func BenchmarkDatesChecked(b *testing.B) {
	d := held("DateTime64(3)")
	for b.Loop() {
		if _, err := d.check("2026-01-05T10:20:30.123456Z", false); err != nil {
			b.Fatal(err)
		}
	}
}
