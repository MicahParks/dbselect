package engine

import "testing"

func TestClockOf(t *testing.T) {
	for text, want := range map[string]Clock{
		"2026-12-31":                          {Before: "2026-12-31"},
		"2026-12-31Z":                         {Before: "2026-12-31Z", Zone: "Z"},
		"31 Dec 26":                           {Before: "31 Dec 26"},
		"2026-12-31T00:00:00.000Z":            {Before: "2026-12-31", Zone: "Z"},
		"2026-12-31 10:20:30.120-05:30":       {Before: "2026-12-31", Hours: true, Minutes: true, Seconds: true, Fraction: "12", Zone: "-05:30"},
		"2026-12-31 10:00+05":                 {Before: "2026-12-31", Hours: true, Zone: "+05"},
		"2026-12-31 10:00:00 America/Chicago": {Before: "2026-12-31", Hours: true, Zone: "America/Chicago"},
		"0044-03-15 10:00:00 BC":              {Before: "0044-03-15", Hours: true},
		"12/31/2026 12:00 AM":                 {Before: "12/31/2026"},
		"Dec 31 2026 12PM":                    {Before: "Dec 31 2026", Hours: true},
		"10:20 2026-12-31":                    {Hours: true, Minutes: true},
		"00:00:07":                            {Seconds: true},
		"noon":                                {Before: "noon"},
	} {
		if got := ClockOf(text); got != want {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
}

func TestPastScale(t *testing.T) {
	for _, tt := range []struct {
		text  string
		scale int
		want  bool
	}{
		{"1.50", 2, false}, {" 1.5 ", 2, false}, {"1e2", 2, false}, {"1.500", 1, false}, {"-.05", 2, false}, {"1.555", 2, true}, {"1e-3", 2, true},
		{"1200", -2, false}, {"1230", -2, true}, {"0", -2, false}, {"0.00", -2, false}, {"0", 0, false}, {"NaN", 0, false},
	} {
		if got := PastScale(tt.text, tt.scale); got != tt.want {
			t.Errorf("PastScale(%q, %d) = %v", tt.text, tt.scale, got)
		}
	}
}
