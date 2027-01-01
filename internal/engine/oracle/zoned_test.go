package oracle

import (
	"testing"
	"time"
)

func TestZonedText(t *testing.T) {
	tests := map[string]struct {
		text, zone string
		// want is "" where the text is refused.
		want string
	}{
		"as the grid shows it":        {"2026-07-04 12:00:00.0 -05:00", "", "2026-07-04 12:00:00.0 -05:00"},
		"no fraction":                 {"2026-07-04 12:00:00 -05:00", "", "2026-07-04 12:00:00.0 -05:00"},
		"no space":                    {"2026-07-04 12:00:00-05:00", "", "2026-07-04 12:00:00.0 -05:00"},
		"a fraction and no space":     {"2026-07-04 12:00:00.5-05:00", "", "2026-07-04 12:00:00.5 -05:00"},
		"no seconds":                  {"2026-07-04 12:00 -05:00", "", "2026-07-04 12:00:00.0 -05:00"},
		"a day":                       {"2026-7-4 +05:30", "", "2026-07-04 00:00:00.0 +05:30"},
		"ISO 8601":                    {"2026-07-04T12:00:00.123456789Z", "", "2026-07-04 12:00:00.123456789 +00:00"},
		"an offset of hours":          {"2026-07-04 12:00:00+00", "", "2026-07-04 12:00:00.0 +00:00"},
		"an offset with no colon":     {"2026-07-04 12:00:00 -0330", "", "2026-07-04 12:00:00.0 -03:30"},
		"a region":                    {"2026-07-04 12:00:00 America/New_York", "", "2026-07-04 12:00:00.0 America/New_York"},
		"a region's abbreviation":     {"2026-11-01 01:30:00 America/New_York EDT", "", "2026-11-01 01:30:00.0 America/New_York EDT"},
		"a region of an offset":       {"2026-07-04 12:00:00 Etc/GMT-5", "", "2026-07-04 12:00:00.0 Etc/GMT-5"},
		"its own zone before another": {"2026-07-04 12:00:00 -05:00", utc, "2026-07-04 12:00:00.0 -05:00"},
		"no zone, in UTC":             {"2026-07-04 12:00:00", utc, "2026-07-04 12:00:00.0 +00:00"},
		"no zone":                     {"2026-07-04 12:00:00", "", ""},
		"a day's hyphen twice":        {"2026-07-04 -05", utc, "2026-07-04 00:00:00.0 -05:00"},
		"another order":               {"04/07/2026 12:00 +00:00", "", ""},
		"ten digits of a fraction":    {"2026-07-04 12:00:00.1234567891 +00:00", "", ""},
		"blank":                       {"", utc, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := zonedText(tt.text, tt.zone)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Errorf("%q is sent as %q, %v, want %q", tt.text, got, err, tt.want)
			}
			if err == nil {
				if again, err := zonedText(got, tt.zone); again != got || err != nil {
					t.Errorf("%q is sent again as %q, %v", got, again, err)
				}
			}
		})
	}
}

func TestFormatZoned(t *testing.T) {
	in := func(zone string) *time.Location {
		l, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	at := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	tests := map[string]struct {
		at   time.Time
		want string
	}{
		"the first of an hour twice": {at.In(in("America/New_York")), "2026-11-01 01:30:00 America/New_York EDT"},
		"the second":                 {at.Add(time.Hour).In(in("America/New_York")), "2026-11-01 01:30:00 America/New_York EST"},
		"the hour before":            {at.Add(-time.Hour).In(in("America/New_York")), "2026-11-01 00:30:00 America/New_York"},
		"the hour after":             {at.Add(2 * time.Hour).In(in("America/New_York")), "2026-11-01 02:30:00 America/New_York"},
		"a clock set forward":        {time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC).In(in("America/New_York")), "2026-03-08 03:30:00 America/New_York"},
		"half an hour twice":         {time.Date(2026, 4, 4, 14, 45, 0, 0, time.UTC).In(in("Australia/Lord_Howe")), "2026-04-05 01:45:00 Australia/Lord_Howe +11"},
		"an offset, a whole second":  {at.In(time.FixedZone("-05:00", -5*3600)), "2026-11-01 00:30:00.0 -05:00"},
		"an offset, a fraction":      {at.Add(time.Millisecond).In(time.FixedZone("-05:00", -5*3600)), "2026-11-01 00:30:00.001 -05:00"},
		"an offset ahead":            {at.In(time.FixedZone("+05:00", 5*3600)), "2026-11-01 10:30:00 +05:00"},
		"UTC":                        {at, "2026-11-01 05:30:00 +00:00"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := formatZoned(tt.at); got != tt.want {
				t.Errorf("shown as %s, want %s", got, tt.want)
			}
		})
	}
}
