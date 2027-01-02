package csvfile

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
)

// Pair is a column of one file compared with one of another, as they are written unless it says otherwise.
type Pair struct {
	A, B int
	// Numbers compares two numbers by their values, alike where they are no farther than it apart, and Dates two
	// dates or times the same. A nil one does not.
	Numbers *float64
	Dates   *time.Duration
	// FoldCase and TrimSpace pass over the case of letters and the white space at the ends.
	FoldCase, TrimSpace bool
}

// Comparison is how the rows of two files are compared.
type Comparison struct {
	Pairs []Pair
	// Key is the places in Pairs of the columns that name one row. Where it is empty, whole rows are compared, each
	// as often as it is there.
	Key []int
	// AFilters and BFilters are the rows of each that take part.
	AFilters, BFilters []Filter
	// Progress is called with the share of the work done, from any goroutine.
	Progress func(done float64)
	// Each is given every difference, and every repeated key with all of its rows, a share of the keys at a time. What
	// Compare returns then has the counts alone.
	Each func(found *Compared) error
}

// Difference is a row on one side alone, or one on each that differ. An offset is a Row's, and -1 on a side without.
type Difference struct {
	A, B int64
	// Times is how many such rows there are, above one only where whole rows are compared.
	Times int64
}

// Repeat is a key more than one row of a side has. Its rows are compared with nothing.
type Repeat struct {
	// A and B are the first of its rows on each side, and ARows and BRows how many there are.
	A, B         []int64
	ARows, BRows int64
}

// Compared is what a comparison found. The counts are exact; the lists hold the first of each in the order of the
// first file, or of the second for what is only there.
type Compared struct {
	ARows, BRows                  int64
	Same, Different, OnlyA, OnlyB int64
	RepeatedKeys                  int64
	Differences, InA, InB         []Difference
	Repeats                       []Repeat
	// whole keeps every one of them, not the first.
	whole bool
}

const (
	// listed is how many differences of a kind are kept, and listedRepeats how many repeated keys and rows of each.
	listed        = 1 << 20
	listedRepeats = 10000
	repeatRows    = 20
	// compareShards divides a pass's rows by their keys, each put in order by itself.
	compareShards = 256
)

// hashed is a row by its key and by the rest of it. The key's 128 bits are of two seeds made for this comparison
// alone, so no file can be written to make two keys look alike.
type hashed struct {
	key, key2, rest uint64
	off             int64
	// values is where the row's numbers and dates to compare within a distance begin in its shard's.
	values uint32
	side   uint32
}

const hashedSize = 40

type shard struct {
	rows   []hashed
	values []float64
}

// Compare compares the rows of two files, in any order, within the first one's cap of memory: it reads both once for
// each share of the keys that fits.
func Compare(ctx context.Context, a, b *File, how Comparison) (*Compared, error) {
	if len(how.Pairs) == 0 {
		return nil, errors.New("no column is compared")
	}
	near := 0
	for i, p := range how.Pairs {
		if p.Numbers != nil || p.Dates != nil {
			if len(how.Key) == 0 || slices.Contains(how.Key, i) {
				return nil, errors.New("a column that names a row is compared as it is written, not within a distance")
			}
			near++
		}
	}
	if err := errors.Join(a.Wait(ctx), b.Wait(ctx)); err != nil {
		return nil, err
	}
	rows := a.index.rows + b.index.rows
	// A third of the cap is rows, and the rest the room their lists grow into and the differences.
	held, back := a.options.Room.take(a.options.Memory / 3)
	defer back()
	fit := max(1, held/int64(hashedSize+8*near))
	passes := max(1, (rows+fit-1)/fit)
	c := &comparer{Comparison: how, passes: uint64(passes), near: near}
	for i := range c.seeds {
		c.seeds[i] = maphash.MakeSeed()
	}
	c.work = int64(passes) * (a.end + b.end)
	out := &Compared{}
	for pass := range uint64(passes) {
		if how.Each == nil {
			if err := c.pass(ctx, a, b, pass, out); err != nil {
				return nil, err
			}
			continue
		}
		found := &Compared{whole: true}
		if err := c.pass(ctx, a, b, pass, found); err != nil {
			return nil, err
		}
		if err := how.Each(found); err != nil {
			return nil, err
		}
		out.count(found)
	}
	if err := errors.Join(a.unchanged(), b.unchanged()); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Compared) count(of *Compared) {
	c.ARows, c.BRows = c.ARows+of.ARows, c.BRows+of.BRows
	c.Same, c.Different, c.OnlyA, c.OnlyB = c.Same+of.Same, c.Different+of.Different, c.OnlyA+of.OnlyA, c.OnlyB+of.OnlyB
	c.RepeatedKeys += of.RepeatedKeys
}

type comparer struct {
	Comparison
	passes uint64
	near   int
	seeds  [3]maphash.Seed
	read   atomic.Int64
	work   int64
	// halves are each side's rows by worker and shard, whose memory the next pass uses again.
	halves [2][][compareShards]shard
}

func (c *comparer) pass(ctx context.Context, a, b *File, pass uint64, out *Compared) error {
	for side, f := range []*File{a, b} {
		if pass == 0 {
			c.halves[side] = make([][compareShards]shard, f.options.Workers)
		}
		workers, rows := c.halves[side], make([]int64, f.options.Workers)
		rowers := make([]*rower, f.options.Workers)
		filters := c.AFilters
		if side == 1 {
			filters = c.BFilters
		}
		err := f.parallel(ctx, func(_ context.Context, worker, segment int, b *buffer) error {
			if rowers[worker] == nil {
				rowers[worker] = &rower{comparer: c, side: side, m: f.matcher(filters)}
			}
			r := rowers[worker]
			n, err := f.matching(b, r.m, segment, func(row *Row) error {
				key, ok := r.key(row, pass)
				if !ok {
					return nil
				}
				s := &workers[worker][key.key>>56]
				key.values = uint32(len(s.values))
				key.rest, s.values = r.rest(row, s.values)
				key.off, key.side = row.Offset, uint32(side)
				s.rows = append(s.rows, key)
				return nil
			})
			rows[worker] += n
			if done := c.read.Add(f.segments[segment+1].off - f.segments[segment].off); c.Progress != nil {
				c.Progress(float64(done) / float64(c.work))
			}
			return err
		})
		if err != nil {
			return err
		}
		if pass == 0 {
			for _, n := range rows {
				if side == 0 {
					out.ARows += n
				} else {
					out.BRows += n
				}
			}
		}
	}
	var next atomic.Int64
	var mu sync.Mutex
	var wg crash.WaitGroup
	for range a.options.Workers {
		wg.Go(func() {
			own := &Compared{whole: out.whole}
			var all shard
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if i >= compareShards {
					break
				}
				all.rows, all.values = all.rows[:0], all.values[:0]
				for _, workers := range &c.halves {
					for w := range workers {
						s := &workers[w][i]
						base := uint32(len(all.values))
						for _, r := range s.rows {
							r.values += base
							all.rows = append(all.rows, r)
						}
						all.values = append(all.values, s.values...)
						s.rows, s.values = s.rows[:0], s.values[:0]
					}
				}
				c.match(&all, own)
			}
			mu.Lock()
			defer mu.Unlock()
			out.count(own)
			out.Differences, out.InA, out.InB = append(out.Differences, own.Differences...), append(out.InA, own.InA...), append(out.InB, own.InB...)
			out.Repeats = append(out.Repeats, own.Repeats...)
			out.trim(listed, listedRepeats)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	out.trim(0, 0)
	return nil
}

// trim puts each list in order and keeps the first of it, once it is that long.
func (c *Compared) trim(above, repeatsAbove int) {
	if c.whole && above > 0 {
		return
	}
	most := func(n, limit int) int {
		if c.whole {
			return n
		}
		return min(n, limit)
	}
	byA := func(x, y Difference) int { return cmp.Compare(x.A, y.A) }
	byB := func(x, y Difference) int { return cmp.Compare(x.B, y.B) }
	for _, l := range []struct {
		list *[]Difference
		by   func(x, y Difference) int
	}{{&c.Differences, byA}, {&c.InA, byA}, {&c.InB, byB}} {
		if len(*l.list) > above {
			slices.SortFunc(*l.list, l.by)
			*l.list = (*l.list)[:most(len(*l.list), listed)]
		}
	}
	if len(c.Repeats) > repeatsAbove {
		first := func(r Repeat) int64 {
			if len(r.A) > 0 {
				return r.A[0]
			}
			return math.MaxInt64/2 + r.B[0]
		}
		slices.SortFunc(c.Repeats, func(x, y Repeat) int { return cmp.Compare(first(x), first(y)) })
		c.Repeats = c.Repeats[:most(len(c.Repeats), listedRepeats)]
	}
}

// match compares the rows of a shard: all there are of each key in it.
func (c *comparer) match(s *shard, out *Compared) {
	slices.SortFunc(s.rows, func(x, y hashed) int {
		return cmp.Or(cmp.Compare(x.key, y.key), cmp.Compare(x.key2, y.key2), cmp.Compare(x.side, y.side), cmp.Compare(x.off, y.off))
	})
	for i := 0; i < len(s.rows); {
		j, split := i, 0
		for ; j < len(s.rows) && s.rows[j].key == s.rows[i].key && s.rows[j].key2 == s.rows[i].key2; j++ {
			if s.rows[j].side == 0 {
				split++
			}
		}
		left, right := s.rows[i:i+split], s.rows[i+split:j]
		i = j
		m, n := int64(len(left)), int64(len(right))
		switch {
		case len(c.Key) == 0:
			// A row there more often on one side is listed by the last of its places.
			out.Same += min(m, n)
			if m > n {
				out.OnlyA += m - n
				out.InA = append(out.InA, Difference{A: left[n].off, B: -1, Times: m - n})
			} else if n > m {
				out.OnlyB += n - m
				out.InB = append(out.InB, Difference{A: -1, B: right[m].off, Times: n - m})
			}
		case m > 1 || n > 1:
			out.RepeatedKeys++
			offsets := func(rows []hashed) []int64 {
				var o []int64
				if !out.whole {
					rows = rows[:min(len(rows), repeatRows)]
				}
				for _, r := range rows {
					o = append(o, r.off)
				}
				return o
			}
			out.Repeats = append(out.Repeats, Repeat{A: offsets(left), B: offsets(right), ARows: m, BRows: n})
		case n == 0:
			out.OnlyA++
			out.InA = append(out.InA, Difference{A: left[0].off, B: -1, Times: 1})
		case m == 0:
			out.OnlyB++
			out.InB = append(out.InB, Difference{A: -1, B: right[0].off, Times: 1})
		case left[0].rest == right[0].rest && c.close(s.values[left[0].values:], s.values[right[0].values:]):
			out.Same++
		default:
			out.Different++
			out.Differences = append(out.Differences, Difference{A: left[0].off, B: right[0].off, Times: 1})
		}
	}
}

// close compares what two rows hold to compare within a distance.
func (c *comparer) close(a, b []float64) bool {
	i := 0
	for _, p := range c.Pairs {
		switch {
		case p.Numbers != nil:
			if !within(a[i], b[i], *p.Numbers) {
				return false
			}
		case p.Dates != nil:
			if !within(a[i], b[i], p.Dates.Seconds()) {
				return false
			}
		default:
			continue
		}
		i++
	}
	return true
}

// within allows for a float's own error at the distance itself: 0.1 apart is 0.30000000000000004 less 0.2 too.
func within(a, b, distance float64) bool {
	return a == b || math.Abs(a-b) <= distance+math.Max(math.Abs(a), math.Abs(b))*1e-15 && distance > 0
}

// rower hashes one side's rows for one worker.
type rower struct {
	*comparer
	side    int
	m       *matcher
	scratch []byte
}

func (r *rower) column(p Pair) int {
	if r.side == 0 {
		return p.A
	}
	return p.B
}

func (r *rower) key(row *Row, pass uint64) (hashed, bool) {
	r.scratch = r.scratch[:0]
	if len(r.Key) == 0 {
		for _, p := range r.Pairs {
			r.scratch = r.append(r.scratch, p, row)
		}
	}
	for _, k := range r.Key {
		r.scratch = r.append(r.scratch, r.Pairs[k], row)
	}
	h := hashed{key: maphash.Bytes(r.seeds[0], r.scratch)}
	if r.passes > 1 && h.key%r.passes != pass {
		return h, false
	}
	h.key2 = maphash.Bytes(r.seeds[1], r.scratch)
	return h, true
}

func (r *rower) rest(row *Row, values []float64) (uint64, []float64) {
	if len(r.Key) == 0 {
		return 0, values
	}
	r.scratch = r.scratch[:0]
	for i, p := range r.Pairs {
		if slices.Contains(r.Key, i) {
			continue
		}
		if p.Numbers != nil || p.Dates != nil {
			n, ok := p.distance(row.Value(r.column(p)))
			if values = append(values, n); ok {
				r.scratch = append(r.scratch, 2)
				continue
			}
		}
		r.scratch = r.append(r.scratch, p, row)
	}
	return maphash.Bytes(r.seeds[2], r.scratch), values
}

// append appends a row's value of a pair. A field the row has not is another than one with no value.
func (r *rower) append(out []byte, p Pair, row *Row) []byte {
	i := r.column(p)
	if !row.Has(i) {
		return append(out, 3)
	}
	return p.append(out, row.Value(i))
}

// append appends a value so that no two rows of other values come to the same bytes.
func (p Pair) append(out, v []byte) []byte {
	if v == nil {
		return append(out, 0)
	}
	v = p.Normal(v)
	return append(binary.AppendUvarint(append(out, 1), uint64(len(v))), v...)
}

// Normal is a value without what the pair passes over.
func (p Pair) Normal(v []byte) []byte {
	if p.TrimSpace {
		v = bytes.TrimSpace(v)
	}
	if p.FoldCase {
		v = bytes.ToLower(v)
	}
	return v
}

// distance is a number or a date as what its distance to another is measured by.
func (p Pair) distance(v []byte) (float64, bool) {
	if len(v) == 0 {
		return 0, false
	}
	if p.Numbers != nil {
		n, ok := number(string(v))
		return n.f, ok
	}
	at, ok := Moment(string(v))
	return float64(at.UnixMicro()) / 1e6, ok
}

// Moment reads a date or a date and a time as a file writes one. One without an offset is taken as UTC.
func Moment(v string) (time.Time, bool) {
	if len(v) < 10 || classify([]byte(v)) == 0 || v[4] != '-' {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.DateOnly, "2006-01-02T15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04:05", time.DateTime,
		"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02 15:04:05.999999999 Z07:00", "2006-01-02 15:04:05.999999999Z07", "2006-01-02 15:04:05 UTC",
		"2006-01-02T15:04Z07:00", "2006-01-02 15:04Z07:00",
	} {
		if at, err := time.Parse(layout, v); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// Equal compares a value of each side as the pair does.
func (p Pair) Equal(a, b []byte) bool {
	if p.Numbers != nil || p.Dates != nil {
		x, okX := p.distance(a)
		y, okY := p.distance(b)
		if okX && okY {
			if p.Numbers != nil {
				return within(x, y, *p.Numbers)
			}
			return within(x, y, p.Dates.Seconds())
		}
		if okX != okY {
			return false
		}
	}
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return bytes.Equal(p.Normal(a), p.Normal(b))
}

// Pick reads the rows that begin at offsets, which may be in any order, as they come in the file. fn is given a row's
// place in offsets.
func (f *File) Pick(ctx context.Context, offsets []int64, fn func(i int, r *Row) error) error {
	if err := errors.Join(f.Wait(ctx), f.unchanged()); err != nil {
		return err
	}
	order := make([]int, len(offsets))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(x, y int) int { return cmp.Compare(offsets[x], offsets[y]) })
	b, marks := f.newBuffer(), f.index.marks
	for i := 0; i < len(order); {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, _ := slices.BinarySearchFunc(marks, offsets[order[i]]+1, func(m mark, off int64) int { return cmp.Compare(m.off, off) })
		next := mark{off: f.index.end, row: f.index.rows}
		if n < len(marks) {
			next = marks[n]
		}
		if n > 0 {
			err := f.each(b, marks[n-1], next, func(r *Row) error {
				for ; i < len(order) && offsets[order[i]] == r.Offset; i++ {
					if err := fn(order[i], r); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		if i < len(order) && (n == 0 || offsets[order[i]] < next.off) {
			return fmt.Errorf("no row begins at %d", offsets[order[i]])
		}
	}
	return f.unchanged()
}

func (c *Compared) String() string {
	return fmt.Sprintf("%d and %d rows: %d the same, %d different, %d only in the first, %d only in the second, %d keys repeated", c.ARows, c.BRows, c.Same, c.Different, c.OnlyA, c.OnlyB, c.RepeatedKeys)
}
