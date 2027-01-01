package mysql

import (
	"database/sql"
	"testing"
	"time"
)

func TestEventWritten(t *testing.T) {
	s := func(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }
	// clock reads a local time and the hours it is ahead of UTC.
	clock := func(v string, ahead int) eventClock {
		local := clockTime(s(v))
		if local.IsZero() {
			return eventClock{}
		}
		return eventClock{local: local, utc: local.Add(-time.Duration(ahead) * time.Hour)}
	}
	const off = "2026-11-01T12:00:00"
	daily := event{status: "ENABLED", every: s("1"), unit: s("DAY"), starts: s("2026-01-01T02:00:00")}
	secondly := event{status: "ENABLED", every: s("1"), unit: s("SECOND"), starts: s("2026-01-01T02:00:00")}
	once := func(at string) event { return event{status: "ENABLED", at: s(at)} }
	disabled := daily
	disabled.status = "DISABLED"
	tests := map[string]struct {
		event                 event
		ran, changed, started eventClock
		off, now              eventClock
		want                  bool
	}{
		"its last run is written":                         {event: daily, ran: clock("2026-11-01T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0), want: true},
		"its last run is not":                             {event: daily, ran: clock("2026-10-31T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0)},
		"each second, and written in this one":            {event: secondly, ran: clock(off, 0), changed: clock("2026-01-01T00:00:00", 0), want: true},
		"each second, and due in this one":                {event: secondly, ran: clock("2026-11-01T11:59:59", 0), changed: clock("2026-01-01T00:00:00", 0)},
		"never ran, and is not due yet":                   {event: daily, changed: clock("2026-11-01T02:00:01", 0), want: true},
		"never ran, and was due as it was altered":        {event: daily, changed: clock("2026-11-01T02:00:00", 0)},
		"altered just now":                                {event: daily, ran: clock("2026-11-01T02:00:00", 0), changed: clock("2026-11-01T11:59:55", 0)},
		"altered just before, and waited for":             {event: daily, ran: clock("2026-11-01T02:00:00", 0), changed: clock("2026-11-01T11:59:55", 0), now: clock("2026-11-01T12:00:05", 0), want: true},
		"due just before, and waited for":                 {event: daily, ran: clock("2026-10-31T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0), now: clock("2026-11-01T12:00:10", 0)},
		"altered just now, and ran in that second":        {event: secondly, ran: clock(off, 0), changed: clock(off, 0), want: true},
		"altered just now, and ran since":                 {event: daily, ran: clock("2026-11-01T11:59:58", 0), changed: clock("2026-11-01T11:59:55", 0), want: true},
		"altered at a time unknown":                       {event: daily},
		"the server was down when it was due":             {event: daily, ran: clock("2026-10-01T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0), started: clock("2026-11-01T09:00:00", 0), want: true},
		"the server started before it was due":            {event: daily, ran: clock("2026-10-01T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0), started: clock("2026-11-01T01:00:00", 0)},
		"once, and ahead":                                 {event: once("2026-11-01T12:00:01"), changed: clock("2026-10-01T00:00:00", 0), want: true},
		"once, and due now":                               {event: once(off), changed: clock("2026-10-01T00:00:00", 0)},
		"once, overdue, and the server started since":     {event: once("2026-11-01T08:00:00"), changed: clock("2026-10-01T00:00:00", 0), started: clock("2026-11-01T09:00:00", 0)},
		"once, and it ran":                                {event: once("2026-11-01T08:00:00"), ran: clock("2026-11-01T08:00:00", 0), changed: clock("2026-10-01T00:00:00", 0), want: true},
		"was disabled long since":                         {event: disabled, changed: clock("2026-10-01T00:00:00", 0), want: true},
		"was disabled just now":                           {event: disabled, changed: clock("2026-11-01T11:59:59", 0)},
		"each second, as the clock is put back an hour":   {event: secondly, ran: clock("2026-11-01T01:59:59", 2), changed: clock("2026-01-01T00:00:00", 1), off: clock("2026-11-01T01:00:00", 1)},
		"its run read as the second of an hour had twice": {event: secondly, ran: clock("2026-11-01T01:59:59", 1), changed: clock("2026-01-01T00:00:00", 1), off: clock("2026-11-01T01:00:00", 1)},
		"a day, and the clock was put back since":         {event: daily, ran: clock("2026-11-01T02:00:00", 2), changed: clock("2026-01-01T00:00:00", 1), off: clock(off, 1), want: true},
		"an interval it cannot read":                      {event: event{status: "ENABLED", every: s("1"), unit: s("FORTNIGHT"), starts: daily.starts}, ran: clock("2026-11-01T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0)},
		"ended":                                           {event: event{status: "ENABLED", every: s("1"), unit: s("DAY"), starts: daily.starts, ends: s("2026-11-01T03:00:00")}, ran: clock("2026-11-01T02:00:00", 0), changed: clock("2026-01-01T00:00:00", 0), want: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.off.utc.IsZero() {
				tt.off = clock(off, 0)
			}
			if tt.now.utc.IsZero() {
				tt.now = tt.off
			}
			was := heldEvent{event: tt.event, ran: tt.ran, changed: tt.changed, started: tt.started, clock: tt.now}
			if got := was.written(was, tt.off); got != tt.want {
				t.Errorf("written = %v, want %v", got, tt.want)
			}
		})
	}
}
