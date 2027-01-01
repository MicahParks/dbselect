package oracle

import (
	"slices"
	"testing"
	"time"

	oratypes "github.com/sijms/go-ora/v3/types"
)

func TestJulian(t *testing.T) {
	const century15, century16 = 115, 116
	plain, ahead, behind := []byte{7, 84, 212, 192}, []byte{0, 0, 0, 0, 25, 60}, []byte{0, 0, 0, 0, 15, 60}
	// Each is sent as its century, year, month, day, hour, minute, and second, then a fraction and an offset of five hours.
	tests := map[string]struct {
		sent, rest []byte
		want       string
	}{
		"a leap day's DATE":                   {[]byte{century15, 100, 2, 29, 2, 31, 11}, nil, "1500-02-29 01:30:10"},
		"a leap day's TIMESTAMP":              {[]byte{century15, 100, 2, 29, 2, 31, 11}, plain, "1500-02-29 01:30:10.123"},
		"the day before":                      {[]byte{century15, 100, 2, 28, 24, 31, 11}, nil, "1500-02-28 23:30:10"},
		"the day after":                       {[]byte{century15, 100, 3, 1, 1, 31, 11}, nil, "1500-03-01 00:30:10"},
		"a year both calendars have it in":    {[]byte{century16, 100, 2, 29, 2, 31, 11}, nil, "1600-02-29 01:30:10"},
		"a leap day in UTC too":               {[]byte{century15, 100, 2, 29, 2, 31, 11}, ahead, "1500-02-29 06:30:10 +05:00"},
		"a leap day, the day before in UTC":   {[]byte{century15, 100, 2, 28, 21, 31, 11}, ahead, "1500-02-29 01:30:10 +05:00"},
		"a leap day, the day after in UTC":    {[]byte{century15, 100, 3, 1, 2, 31, 11}, behind, "1500-02-29 20:30:10.0 -05:00"},
		"the day before a leap day in UTC":    {[]byte{century15, 100, 2, 29, 2, 31, 11}, behind, "1500-02-28 20:30:10.0 -05:00"},
		"the day after a leap day in UTC":     {[]byte{century15, 100, 2, 29, 24, 31, 11}, ahead, "1500-03-01 04:30:10 +05:00"},
		"two days before, the 28th in UTC":    {[]byte{century15, 100, 2, 28, 2, 31, 11}, behind, "1500-02-27 20:30:10.0 -05:00"},
		"two days after, 1 March in UTC":      {[]byte{century15, 100, 3, 1, 24, 31, 11}, ahead, "1500-03-02 04:30:10 +05:00"},
		"a zone's year both calendars have":   {[]byte{century16, 100, 2, 28, 21, 31, 11}, ahead, "1600-02-29 01:30:10 +05:00"},
		"a later year neither calendar leaps": {[]byte{117, 100, 2, 28, 21, 31, 11}, ahead, "1700-03-01 01:30:10 +05:00"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sent, typeName := slices.Concat(tt.sent, tt.rest), "DATE"
			var date oratypes.Date
			date.SetBytes(sent)
			switch len(tt.rest) {
			case 4:
				typeName = "TIMESTAMP"
			case 6:
				typeName = "TIMESTAMP WITH TIME ZONE"
			}
			v, err := date.Value()
			if err != nil {
				t.Fatal(err)
			}
			got, text := julian(v.(time.Time), sent).(string)
			if !text {
				got = formatTime(julian(v.(time.Time), sent).(time.Time), typeName)
			}
			if got != tt.want {
				t.Errorf("read as %s, want %s", got, tt.want)
			}
		})
	}
}
