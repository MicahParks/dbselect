package clickhouse

import (
	"testing"
	"time"
)

func TestLater(t *testing.T) {
	for name, tt := range map[string]struct {
		zone string
		at   int64
		want bool
	}{
		"the first 01:30":               {"America/New_York", 1730611800, false},
		"the second 01:30":              {"America/New_York", 1730615400, true},
		"02:00 after it":                {"America/New_York", 1730617200, false},
		"03:30 as clocks go forward":    {"America/New_York", 1710055800, false},
		"half an hour of an island":     {"Australia/Lord_Howe", 1775314800, true},
		"an hour that UTC never shifts": {"UTC", 1730615400, false},
	} {
		t.Run(name, func(t *testing.T) {
			zone, err := time.LoadLocation(tt.zone)
			if err != nil {
				t.Fatal(err)
			}
			if got := later(time.Unix(tt.at, 0).In(zone)); got != tt.want {
				t.Errorf("%v: %v", time.Unix(tt.at, 0).In(zone), got)
			}
		})
	}
}
