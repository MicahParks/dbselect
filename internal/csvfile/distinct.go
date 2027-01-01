package csvfile

import (
	"cmp"
	"context"
	"hash/maphash"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// ValueCount is a value of a column and how many rows have it.
type ValueCount struct {
	// Text is the value, and Null that the rows have none.
	Text string
	Null bool
	Rows int64
}

func (v ValueCount) compare(w ValueCount) int {
	switch c := cmp.Compare(w.Rows, v.Rows); {
	case c != 0:
		return c
	case v.Null != w.Null:
		if v.Null {
			return -1
		}
		return 1
	}
	return strings.Compare(v.Text, w.Text)
}

const (
	// countShards divides the values counted among locks, and flushed is how many a worker counts before it adds them.
	countShards = 64
	flushed     = 4096
	// countSize is what a value counted takes beside its text.
	countSize = 96
)

// Distinct is a column's commonest values, up to limit, and how many it has. The count of each is exact: where the
// values do not fit in memory at once, the file is read again for each share of them.
func (f *File) Distinct(ctx context.Context, column, limit int) (commonest []ValueCount, values int64, err error) {
	most, back := f.options.Room.take(f.options.Memory * 6 / 10)
	defer back()
	for passes := uint64(1); ; passes *= 4 {
		commonest, values, err = f.distinct(ctx, column, limit, passes, most)
		if err != errTooMuch {
			return commonest, values, err
		}
	}
}

func (f *File) distinct(ctx context.Context, column, limit int, passes uint64, most int64) ([]ValueCount, int64, error) {
	seed := maphash.MakeSeed()
	var all []ValueCount
	var values int64
	for pass := range passes {
		var shards [countShards]struct {
			sync.Mutex
			counts map[string]int64
		}
		var held, nulls atomic.Int64
		own := make([]map[string]int64, f.options.Workers)
		flush := func(counts map[string]int64) error {
			for v, n := range counts {
				s := &shards[maphash.String(seed, v)>>32%countShards]
				s.Lock()
				if s.counts == nil {
					s.counts = map[string]int64{}
				}
				was := len(s.counts)
				s.counts[v] += n
				if len(s.counts) > was {
					held.Add(int64(len(v)) + countSize)
				}
				s.Unlock()
			}
			clear(counts)
			if held.Load() > most {
				return errTooMuch
			}
			return nil
		}
		err := f.parallel(ctx, func(_ context.Context, worker, segment int, b *buffer) error {
			if own[worker] == nil {
				own[worker] = make(map[string]int64, flushed)
			}
			counts := own[worker]
			return f.each(b, f.segments[segment], f.segments[segment+1], func(r *Row) error {
				v := r.Value(column)
				if v == nil {
					if pass == 0 {
						nulls.Add(1)
					}
					return nil
				}
				if passes > 1 && maphash.Bytes(seed, v)%passes != pass {
					return nil
				}
				if counts[string(v)]++; len(counts) >= flushed {
					return flush(counts)
				}
				return nil
			})
		})
		for _, counts := range own {
			if err == nil {
				err = flush(counts)
			}
		}
		if err != nil {
			return nil, 0, err
		}
		if n := nulls.Load(); n > 0 {
			all = append(all, ValueCount{Null: true, Rows: n})
			values++
		}
		for i := range shards {
			values += int64(len(shards[i].counts))
			for v, n := range shards[i].counts {
				all = append(all, ValueCount{Text: v, Rows: n})
				if len(all) >= 2*limit+flushed {
					slices.SortFunc(all, ValueCount.compare)
					all = all[:limit]
				}
			}
		}
	}
	slices.SortFunc(all, ValueCount.compare)
	return all[:min(len(all), limit)], values, nil
}
