package mysql

import (
	"database/sql"
	"testing"
	"time"
)

func TestEventNext(t *testing.T) {
	s := func(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }
	tests := map[string]struct {
		at, every, unit, starts, ends, want string
	}{
		"once, ahead":                {at: "2026-03-05T00:00:00", want: "2026-03-05T00:00:00"},
		"once, past":                 {at: "2026-03-03T00:00:00"},
		"not started":                {every: "1", unit: "DAY", starts: "2026-04-01T02:00:00", want: "2026-04-01T02:00:00"},
		"a day":                      {every: "1", unit: "DAY", starts: "2026-01-01T02:00:00", want: "2026-03-05T02:00:00"},
		"due now, so after it":       {every: "12", unit: "HOUR", starts: "2026-01-01T00:00:00", want: "2026-03-05T00:00:00"},
		"weeks":                      {every: "2", unit: "WEEK", starts: "2026-02-25T00:00:00", want: "2026-03-11T00:00:00"},
		"a month without that day":   {every: "1", unit: "MONTH", starts: "2026-01-31T00:00:00", want: "2026-03-31T00:00:00"},
		"quarters":                   {every: "1", unit: "QUARTER", starts: "2025-11-30T00:00:00", want: "2026-05-30T00:00:00"},
		"a leap day's year":          {every: "1", unit: "YEAR", starts: "2024-02-29T00:00:00", want: "2027-02-28T00:00:00"},
		"hours and minutes":          {every: "'1:30'", unit: "HOUR_MINUTE", starts: "2026-03-04T11:00:00", want: "2026-03-04T12:30:00"},
		"minutes alone of the two":   {every: "'45'", unit: "HOUR_MINUTE", starts: "2026-03-04T11:30:00", want: "2026-03-04T12:15:00"},
		"days to seconds":            {every: "'1 0:0:10'", unit: "DAY_SECOND", starts: "2026-03-03T12:00:00", want: "2026-03-04T12:00:10"},
		"years and months":           {every: "'1-2'", unit: "YEAR_MONTH", starts: "2025-02-01T00:00:00", want: "2026-04-01T00:00:00"},
		"past its end":               {every: "1", unit: "DAY", starts: "2026-01-01T02:00:00", ends: "2026-03-05T00:00:00"},
		"an interval it cannot read": {every: "'a'", unit: "DAY", starts: "2026-01-01T02:00:00"},
		"a unit it does not know":    {every: "1", unit: "FORTNIGHT", starts: "2026-01-01T02:00:00"},
		"no interval at all":         {every: "0", unit: "DAY", starts: "2026-01-01T02:00:00"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := event{at: s(tt.at), every: s(tt.every), unit: s(tt.unit), starts: s(tt.starts), ends: s(tt.ends), now: s("2026-03-04T12:00:00")}
			var got string
			if next := e.next(); !next.IsZero() {
				got = next.Format(clockLayout)
			}
			if got != tt.want {
				t.Errorf("next = %q, want %q", got, tt.want)
			}
		})
	}
	if next := (event{}).next(); next != (time.Time{}) {
		t.Errorf("an event of an unknown zone runs next at %s", next)
	}
}

func TestAccountSQL(t *testing.T) {
	for account, want := range map[string]string{
		"root@localhost": "`root`@`localhost`",
		"a@b@%":          "`a@b`@`%`",
		"back`tick@%":    "`back``tick`@`%`",
		"role@":          "`role`",
	} {
		if got := accountSQL(account); got != want {
			t.Errorf("%s = %s, want %s", account, got, want)
		}
	}
}
