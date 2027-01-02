package engine

import (
	"testing"
	"time"
)

func TestNextCron(t *testing.T) {
	const layout = "2006-01-02 15:04:05"
	tests := map[string]struct {
		schedule, now, want string
		bothDays            bool
	}{
		"every minute":                      {schedule: "* * * * *", now: "2026-12-31 23:59:30", want: "2027-01-01 00:00:00"},
		"this minute has begun":             {schedule: "30 2 * * *", now: "2026-03-04 02:30:00", want: "2026-03-05 02:30:00"},
		"a step":                            {schedule: "*/15 * * * *", now: "2026-03-04 02:16:00", want: "2026-03-04 02:30:00"},
		"a step from a value":               {schedule: "5/20 * * * *", now: "2026-03-04 02:26:00", want: "2026-03-04 02:45:00"},
		"a list, a range, and a step of it": {schedule: "0 1,9-17/4 * * *", now: "2026-03-04 09:00:00", want: "2026-03-04 13:00:00"},
		"names in capitals":                 {schedule: "0 0 * FEB Mon", now: "2026-03-04 00:00:00", want: "2027-02-01 00:00:00"},
		"Sunday is 7":                       {schedule: "0 0 * * 7", now: "2026-03-04 00:00:00", want: "2026-03-08 00:00:00"},
		"Sunday is 0":                       {schedule: "0 0 * * 0", now: "2026-03-04 00:00:00", want: "2026-03-08 00:00:00"},
		"either day":                        {schedule: "0 0 13 * 5", now: "2026-03-14 00:00:00", want: "2026-03-20 00:00:00"},
		"both days":                         {schedule: "0 0 13 * 5", now: "2026-03-14 00:00:00", want: "2026-11-13 00:00:00", bothDays: true},
		"the month's last day":              {schedule: "0 6 $ * *", now: "2028-02-03 00:00:00", want: "2028-02-29 06:00:00"},
		"a leap day":                        {schedule: "0 0 29 2 *", now: "2096-03-01 00:00:00", want: "2104-02-29 00:00:00"},
		"a word":                            {schedule: "@hourly", now: "2026-03-04 02:26:00", want: "2026-03-04 03:00:00"},
		"a day no month has":                {schedule: "0 0 31 2 *", now: "2026-03-04 00:00:00"},
		"seconds, which are another's":      {schedule: "30 seconds", now: "2026-03-04 00:00:00"},
		"a value out of range":              {schedule: "60 * * * *", now: "2026-03-04 00:00:00"},
		"a range backward":                  {schedule: "0 5-3 * * *", now: "2026-03-04 00:00:00"},
		"a step of none":                    {schedule: "*/0 * * * *", now: "2026-03-04 00:00:00"},
		"a step past any number":            {schedule: "0 0 1-5/9223372036854775807 * *", now: "2026-03-04 00:00:00", want: "2026-04-01 00:00:00"},
		"empty":                             {now: "2026-03-04 00:00:00"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			now, err := time.Parse(layout, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if next, ok := NextCron(tt.schedule, now, tt.bothDays); ok {
				got = next.Format(layout)
			}
			if got != tt.want {
				t.Errorf("%q after %s = %q, want %q", tt.schedule, tt.now, got, tt.want)
			}
		})
	}
}

func TestServerTime(t *testing.T) {
	if got := ServerTime(time.Time{}, "UTC", time.Time{}); got != nil {
		t.Errorf("no time = %v", got)
	}
	wall := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	if got := ServerTime(wall, "+05:30", time.Time{}); got.GetClock() != "2026-01-02T03:04:05" || got.GetZone() != "+05:30" || got.HasInstant() {
		t.Errorf("a clock's reading = %v", got)
	}
	if got := ServerTime(wall, "UTC", wall); !got.GetInstant().AsTime().Equal(wall) {
		t.Errorf("a moment = %v", got)
	}
}
