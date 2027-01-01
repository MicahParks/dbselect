package clickhouse

import (
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
)

// TestUnwrapped reads back the years that the driver's 64 bits of nanoseconds do not hold.
func TestUnwrapped(t *testing.T) {
	for _, text := range []string{
		"0001-01-01 00:00:00", "1653-02-10 06:13:20", "1900-01-01 00:00:00", "1969-12-31 23:59:59", "1970-01-01 00:00:00",
		"2026-02-28 12:30:45", "2262-04-12 00:00:00", "2299-12-31 23:59:59", "9999-12-31 23:59:59",
	} {
		at, err := time.Parse(time.DateTime, text)
		if err != nil {
			t.Fatal(err)
		}
		for digits := range 10 {
			if digits == 8 && (at.Year() < 600 || at.Year() > 2262) || digits == 9 && (at.Year() < 1700 || at.Year() >= 2262) {
				continue
			}
			ticks := at.Unix()
			for range digits {
				ticks *= 10
			}
			if digits > 0 {
				ticks++
			}
			want := text
			if digits > 0 {
				want += "." + "000000000"[:digits-1] + "1"
			}
			typeName := "DateTime64(" + string(rune('0'+digits)) + ")"
			if got := datetime(proto.DateTime64(ticks).Time(proto.Precision(digits)).UTC(), typeName); got != want {
				t.Errorf("%s: %s, want %s", typeName, got, want)
			}
		}
	}
}
