package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// License is what the app runs under: a license key, else a free license. The license package reads it and
// verifies the key; a key that verifies wins over Free.
type License struct {
	Key  string      `json:"key,omitempty"`
	Free FreeLicense `json:"free,omitempty"`
	// TrialStart is the Free Trial's first day, written when it is first chosen and never again.
	TrialStart Day `json:"trialStart,omitzero"`
}

// FreeLicense is a license that needs no key: PolyForm Noncommercial 1.0.0 or PolyForm Free Trial 1.0.0.
type FreeLicense string

const (
	Noncommercial FreeLicense = "noncommercial"
	FreeTrial     FreeLicense = "free-trial"
)

func (l License) validate() error {
	switch l.Free {
	case "", Noncommercial:
	case FreeTrial:
		if l.TrialStart.IsZero() {
			return fmt.Errorf("license.trialStart is required when license.free is %q", FreeTrial)
		}
	default:
		return fmt.Errorf("license.free %q is not %q or %q", l.Free, Noncommercial, FreeTrial)
	}
	return nil
}

// Day is a calendar day in UTC, written as 2006-01-02.
type Day time.Time

const dayLayout = time.DateOnly

// DayOf is the UTC day t falls on.
func DayOf(t time.Time) Day {
	y, m, d := t.UTC().Date()
	return Day(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

// Time is 00:00 UTC on the day.
func (d Day) Time() time.Time {
	return time.Time(d)
}

func (d Day) IsZero() bool {
	return d.Time().IsZero()
}

func (d Day) String() string {
	return d.Time().Format(dayLayout)
}

func (d Day) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

func (d *Day) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return errors.New(`must be a day written as "2026-11-19"`)
	}
	parsed, err := time.Parse(dayLayout, s)
	if err != nil {
		return fmt.Errorf("%q is not a day written as 2026-11-19", s)
	}
	*d = Day(parsed)
	return nil
}
