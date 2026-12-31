package clickhouse

import "testing"

func TestMomentHolds(t *testing.T) {
	tests := map[string]struct {
		typ, text string
		digits    int
		refused   string
	}{
		"a DateTime's first":           {"DateTime", "1970-01-01 00:00:00", 6, ""},
		"a DateTime's last":            {"DateTime('Europe/Berlin')", "2106-02-07 06:28:15.9", 6, ""},
		"before a DateTime":            {"DateTime", "1969-12-31 23:59:59", 0, "1969-12-31 23:59:59 UTC is not from 1970-01-01 to 2106-02-07, the days a DateTime holds"},
		"after a DateTime":             {"DateTime", "2106-02-07 06:28:16", 0, "2106-02-07 06:28:16 UTC is not from 1970-01-01 to 2106-02-07, the days a DateTime holds"},
		"nanoseconds for a DateTime":   {"DateTime", "2200-01-01 00:00:00.000000001", 0, "2200-01-01 00:00:00.000000001 UTC is not from 1970-01-01 to 2106-02-07, the days a DateTime holds"},
		"a DateTime64's first":         {"DateTime64(3)", "1900-01-01 00:00:00", 6, ""},
		"a DateTime64's last":          {"DateTime64(3, 'UTC')", "2299-12-31 23:59:59.999999", 6, ""},
		"before a DateTime64":          {"DateTime64(3)", "0001-01-01 00:00:00", 0, "0001-01-01 00:00:00 UTC is not from 1900-01-01 to 2299-12-31, the days a DateTime64(3) holds"},
		"eight digits":                 {"DateTime64(8)", "2299-01-01 00:00:00", 8, ""},
		"nine digits' last":            {"DateTime64(9)", "2262-04-11 23:47:16.854775807", 9, ""},
		"after nine digits":            {"DateTime64(9)", "2262-04-11 23:47:17", 0, "2262-04-11 23:47:17 UTC is not from 1900-01-01 to 2262-04-11, the days a DateTime64(9) holds"},
		"nanoseconds for three digits": {"DateTime64(3)", "2026-01-31 10:20:30.123456789", 9, ""},
		"no time":                      {"DateTime", "soon", 0, "soon is no date and time"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			digits, err := moment(tt.typ).holds(tt.text)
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
