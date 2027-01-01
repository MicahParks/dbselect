package dbffile

import (
	"encoding/binary"
	"testing"
)

func TestMoment(t *testing.T) {
	tests := map[string]struct {
		day, clock uint32
		want       string
	}{
		"whole seconds":            {2460371, 48_939_000, "2024-03-01 13:35:39"},
		"a millisecond short":      {2460371, 48_938_999, "2024-03-01 13:35:39"},
		"a millisecond over":       {2460371, 48_939_001, "2024-03-01 13:35:39"},
		"a day's end, a bit short": {2460371, 86_399_999, "2024-03-02 00:00:00"},
		"half a second":            {2460371, 48_938_500, "2024-03-01 13:35:38.5"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			v := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, tt.day), tt.clock)
			if got, state, _ := moment(nil, v); string(got) != tt.want || state != Given {
				t.Errorf("%s, state %d", got, state)
			}
		})
	}
}
