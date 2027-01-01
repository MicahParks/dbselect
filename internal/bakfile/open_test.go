package bakfile

import (
	"slices"
	"testing"
	"time"
)

func TestLatest(t *testing.T) {
	at := func(hour, minute, second int) time.Time {
		return time.Date(2026, 11, 1, hour, minute, second, 0, time.UTC)
	}
	set := func(kind Kind, id, base byte, started, finished time.Time, block uint32) *backup {
		return &backup{Set: &Set{Kind: kind, id: GUID{id}, base: GUID{base}, Started: started, Finished: finished, last: LSN{File: 48, Block: block, Slot: 1}}}
	}
	for name, c := range map[string]struct {
		sets []*backup
		want byte
	}{
		"a differential in the second of its full": {want: 2, sets: []*backup{
			set(Full, 1, 0, at(2, 6, 14), at(2, 6, 14), 24224),
			set(Differential, 2, 1, at(2, 6, 14), at(2, 6, 14), 24408),
		}},
		"two full ones in a second": {want: 2, sets: []*backup{
			set(Full, 1, 0, at(2, 6, 14), at(2, 6, 14), 24224),
			set(Full, 2, 0, at(2, 6, 14), at(2, 6, 14), 24408),
		}},
		"a differential after the clock was set back": {want: 2, sets: []*backup{
			set(Full, 1, 0, at(1, 50, 0), at(1, 51, 0), 24224),
			set(Differential, 2, 1, at(1, 10, 0), at(1, 11, 0), 24408),
		}},
		"a full one after another's differential": {want: 3, sets: []*backup{
			set(Full, 1, 0, at(2, 0, 0), at(2, 1, 0), 24224),
			set(Differential, 2, 1, at(3, 0, 0), at(3, 1, 0), 24408),
			set(Full, 3, 0, at(4, 0, 0), at(4, 1, 0), 24600),
			set(Log, 4, 0, at(5, 0, 0), at(5, 1, 0), 24800),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			for range 2 {
				sets := slices.Clone(c.sets)
				slices.SortStableFunc(sets, earlier)
				if got, err := choose(sets, 0); err != nil || got.id != (GUID{c.want}) {
					t.Errorf("the latest is %v, want %d: %v", got, c.want, err)
				}
				slices.Reverse(c.sets)
			}
		})
	}
}
