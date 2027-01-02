package csvfile

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/progress"
)

// KeyFunc appends to key the bytes a row sorts by, so that two rows compare as their keys do. No key may be the
// beginning of another.
type KeyFunc func(key []byte, r *Row) ([]byte, error)

const (
	// longestKey is how much of a text a sort tells apart by.
	longestKey = 4 << 10
	// buckets is how many ranges of keys a sort divides the rows into, and sampled how many rows it learns them from.
	buckets = 512
	sampled = 8192
	// entrySize is an entry's bytes in memory.
	entrySize = 32
	// carriedSize is about what a carried row takes beside its key and its bytes.
	carriedSize = 24
)

// entry is a row as it is sorted: the first 16 bytes of its key, where the rest of it is, and the byte it begins at.
type entry struct {
	a, b uint64
	// at is the entry's place in its batch's rest, the batch in the upper half; whole where the 16 bytes are the key.
	at  uint64
	off int64
}

const whole = math.MaxUint64

// batch is the entries of one segment. rest holds, for each, the length of its key's rest, that, and, where a sort
// carries the rows, the row's number, its length, and its bytes.
type batch struct {
	entries []entry
	rest    []byte
}

// bound is a key and the row after it that a range begins at.
type bound struct {
	key []byte
	off int64
}

func (x bound) compare(key []byte, off int64) int {
	if c := bytes.Compare(x.key, key); c != 0 {
		return c
	}
	return cmp.Compare(x.off, off)
}

// part is a range of keys that fits in memory: its rows' count, and the range's buckets.
type part struct {
	from, to int
	rows     int64
}

// sorted is a query's rows in order. No more than one part of them is held.
type sorted struct {
	total int64
	parts []part
	sorter

	mu     sync.Mutex
	loaded int
	// offsets are where the rows of the loaded part begin, in order.
	offsets []int64
}

// sorter reads the rows of a range of keys and puts them in order.
type sorter struct {
	f       *File
	key     KeyFunc
	filters []Filter
	bounds  []bound
	// carry keeps each row's bytes beside its key.
	carry bool
	limit int64
}

var errTooMuch = errors.New("the rows do not fit in the memory a sort may take")

// orderKey is the key of a query's order. A column of numbers sorts by them, and any other by its text.
func (f *File) orderKey(order []Order) KeyFunc {
	columns := f.Columns()
	return func(key []byte, r *Row) ([]byte, error) {
		for _, o := range order {
			from := len(key)
			v := r.Value(o.Column)
			numeric := o.Column < len(columns) && (columns[o.Column].Kind == Integer || columns[o.Column].Kind == Number)
			switch {
			case v == nil:
				key = append(key, 0)
			case numeric && len(v) > 0:
				key = appendNumeral(append(key, 1), v)
			default:
				key = AppendText(append(key, 2), v[:min(len(v), longestKey)])
			}
			if o.Descending {
				for i := from; i < len(key); i++ {
					key[i] = ^key[i]
				}
			}
		}
		return key, nil
	}
}

// AppendText appends text to a key: its bytes, and an end that sorts before any more of them.
func AppendText(key, text []byte) []byte {
	for {
		i := bytes.IndexByte(text, 0)
		if i < 0 {
			return append(append(key, text...), 0, 0)
		}
		key = append(append(key, text[:i]...), 0, 0xFF)
		text = text[i+1:]
	}
}

// AppendFloat appends a float to a key.
func AppendFloat(key []byte, f float64) []byte {
	if f == 0 {
		// -0 is 0.
		f = 0
	}
	n := math.Float64bits(f)
	if n>>63 == 1 {
		n = ^n
	} else {
		n |= 1 << 63
	}
	return binary.BigEndian.AppendUint64(key, n)
}

// appendNumeral appends the text of a number, past 2^53 with what a float of it leaves out.
func appendNumeral(key, v []byte) []byte {
	n, _ := number(string(v))
	key = AppendFloat(key, n.f)
	if math.Abs(n.f) >= 1<<53 {
		rest := int64(0)
		if n.whole {
			rest = n.i - int64(n.f)
		}
		key = binary.BigEndian.AppendUint32(key, uint32(rest+1<<20))
	}
	return key
}

func (f *File) sort(ctx context.Context, q Query) (*sorted, error) {
	if err := f.Wait(ctx); err != nil {
		return nil, err
	}
	limit, back := f.options.Room.take(f.options.Memory / 2)
	defer back()
	s := &sorted{sorter: sorter{f: f, key: f.orderKey(q.Order), filters: q.Filters, limit: limit}}
	var err error
	all := progress.Of(ctx)
	if s.parts, err = s.divide(progress.With(ctx, all.Part(0, 0.5))); err != nil {
		return nil, err
	}
	for _, p := range s.parts {
		s.total += p.rows
	}
	if len(s.parts) > 0 {
		return s, s.load(progress.With(ctx, all.Part(0.5, 1)), 0)
	}
	return s, nil
}

// weight is what a row takes in memory.
func (s *sorter) weight(key []byte, r *Row) int64 {
	n := int64(entrySize)
	if len(key) > 16 || s.carry {
		n += int64(len(key))
	}
	if s.carry {
		n += int64(len(r.raw())) + carriedSize
	}
	return n
}

// divide learns the keys' ranges from a sample of the rows, then weighs each range and joins neighbors into parts.
func (s *sorter) divide(ctx context.Context) ([]part, error) {
	f := s.f
	marks := f.index.marks
	step := max(1, len(marks)/sampled)
	var mu sync.Mutex
	var sample []bound
	var next atomic.Int64
	var wg crash.WaitGroup
	var failed error
	for range f.options.Workers {
		wg.Go(func() {
			b, m := f.newBuffer(), f.matcher(s.filters)
			var own []bound
			for ctx.Err() == nil {
				i := int(next.Add(1)-1) * step
				if i >= len(marks) {
					break
				}
				err := f.few(b, marks[i], max(2, 4*sampled/max(1, len(marks))), func(r *Row) error {
					if !m.match(r) {
						return nil
					}
					key, err := s.key(nil, r)
					own = append(own, bound{key: key, off: r.Offset})
					return err
				})
				if err != nil {
					mu.Lock()
					failed = err
					mu.Unlock()
					return
				}
			}
			mu.Lock()
			sample = append(sample, own...)
			mu.Unlock()
		})
	}
	wg.Wait()
	if err := errors.Join(failed, ctx.Err()); err != nil {
		return nil, err
	}
	slices.SortFunc(sample, func(a, b bound) int { return a.compare(b.key, b.off) })
	s.bounds = nil
	for i := 1; i < buckets; i++ {
		if at := i * len(sample) / buckets; at < len(sample) && (len(s.bounds) == 0 || s.bounds[len(s.bounds)-1].compare(sample[at].key, sample[at].off) < 0) {
			s.bounds = append(s.bounds, sample[at])
		}
	}

	type weighed struct{ rows, bytes int64 }
	workers := make([][]weighed, f.options.Workers)
	matchers := make([]*matcher, f.options.Workers)
	keys := make([][]byte, f.options.Workers)
	err := f.parallel(ctx, func(_ context.Context, worker, segment int, b *buffer) error {
		if workers[worker] == nil {
			workers[worker], matchers[worker] = make([]weighed, len(s.bounds)+1), f.matcher(s.filters)
		}
		_, err := f.matching(b, matchers[worker], segment, func(r *Row) error {
			key, err := s.key(keys[worker][:0], r)
			keys[worker] = key
			w := &workers[worker][s.bucket(key, r.Offset)]
			w.rows++
			w.bytes += s.weight(key, r)
			return err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	var parts []part
	held := int64(0)
	for i := range len(s.bounds) + 1 {
		var all weighed
		for _, w := range workers {
			if w != nil {
				all.rows += w[i].rows
				all.bytes += w[i].bytes
			}
		}
		if all.rows == 0 {
			continue
		}
		if len(parts) == 0 || held+all.bytes > s.limit {
			parts = append(parts, part{from: i})
			held = 0
		}
		p := &parts[len(parts)-1]
		p.to, p.rows, held = i+1, p.rows+all.rows, held+all.bytes
	}
	return parts, nil
}

// bucket is the range a key is in.
func (s *sorter) bucket(key []byte, off int64) int {
	return sort.Search(len(s.bounds), func(i int) bool { return s.bounds[i].compare(key, off) > 0 })
}

// few reads the first rows at a mark.
func (f *File) few(b *buffer, from mark, n int, fn func(r *Row) error) error {
	for size := int64(16 << 10); ; size *= 8 {
		to := min(from.off+size, f.end)
		if err := f.read(b, from.off, to); err != nil {
			return err
		}
		b.mask(0)
		b.clean = false
		r := Row{b: b, Number: from.row}
		b.cells.Label, b.cells.Counted, b.cells.End = from.label, true, false
		done := 0
		for at := 0; done < n && at < len(b.view) && !b.cells.End; {
			next, ok, err := b.next(at, to == f.end)
			if err != nil {
				return f.odd(err)
			}
			if !ok {
				break
			}
			if !b.blank() {
				r.moved(from.off + int64(at)*int64(b.unit))
				if err := fn(&r); err != nil {
					return err
				}
				done++
				r.Number++
			}
			at = next
		}
		if done > 0 || to == f.end || b.cells.End {
			return nil
		}
	}
}

// gather reads a part's rows, a batch a segment, each batch in order.
func (s *sorter) gather(ctx context.Context, p part) ([]batch, error) {
	f := s.f
	var low, high *bound
	if p.from > 0 {
		low = &s.bounds[p.from-1]
	}
	if p.to <= len(s.bounds) {
		high = &s.bounds[p.to-1]
	}
	batches := make([]batch, len(f.segments)-1)
	type state struct {
		m    *matcher
		key  []byte
		held batch
	}
	states := make([]*state, f.options.Workers)
	var held atomic.Int64
	err := f.parallel(ctx, func(_ context.Context, worker, segment int, b *buffer) error {
		if states[worker] == nil {
			states[worker] = &state{m: f.matcher(s.filters)}
		}
		w := states[worker]
		w.held.entries, w.held.rest = w.held.entries[:0], w.held.rest[:0]
		_, err := f.matching(b, w.m, segment, func(r *Row) error {
			key, err := s.key(w.key[:0], r)
			w.key = key
			if err != nil || low != nil && low.compare(key, r.Offset) > 0 || high != nil && high.compare(key, r.Offset) <= 0 {
				return err
			}
			e := entry{at: whole, off: r.Offset}
			var first [16]byte
			copy(first[:], key)
			e.a, e.b = binary.BigEndian.Uint64(first[:]), binary.BigEndian.Uint64(first[8:])
			if len(key) > len(first) || s.carry {
				e.at = uint64(segment)<<32 | uint64(len(w.held.rest))
				rest := key[min(len(key), len(first)):]
				w.held.rest = append(binary.AppendUvarint(w.held.rest, uint64(len(rest))), rest...)
			}
			if s.carry {
				raw := r.raw()
				w.held.rest = binary.AppendUvarint(binary.AppendUvarint(w.held.rest, uint64(r.Number)), uint64(r.Label))
				w.held.rest = append(binary.AppendUvarint(w.held.rest, uint64(len(raw))), raw...)
			}
			w.held.entries = append(w.held.entries, e)
			return nil
		})
		if err != nil || len(w.held.entries) == 0 {
			return err
		}
		if held.Add(int64(len(w.held.entries))*entrySize+int64(len(w.held.rest))) > s.limit*3/2 {
			return errTooMuch
		}
		batches[segment] = batch{entries: slices.Clone(w.held.entries), rest: slices.Clone(w.held.rest)}
		own := batches[segment : segment+1]
		slices.SortFunc(own[0].entries, func(x, y entry) int { return compareEntries(x, y, batches) })
		return nil
	})
	return batches, err
}

// rest is the key's bytes past the entry's own.
func (e entry) rest(batches []batch) (rest, after []byte) {
	if e.at == whole {
		return nil, nil
	}
	b := batches[e.at>>32].rest[e.at&math.MaxUint32:]
	n, size := binary.Uvarint(b)
	return b[size : size+int(n)], b[size+int(n):]
}

func compareEntries(x, y entry, batches []batch) int {
	switch {
	case x.a != y.a:
		return cmp.Compare(x.a, y.a)
	case x.b != y.b:
		return cmp.Compare(x.b, y.b)
	}
	if x.at != whole || y.at != whole {
		p, _ := x.rest(batches)
		q, _ := y.rest(batches)
		if c := bytes.Compare(p, q); c != 0 {
			return c
		}
	}
	return cmp.Compare(x.off, y.off)
}

// share is a range of the sorted entries, cut from every batch.
type share struct {
	entries []entry
	// from is how many entries come before it.
	from int
}

// shares divides sorted batches into runs of the whole order, each small enough to put in order by one worker, and
// hands each to fn, on every core. fn may keep nothing of it.
func (s *sorter) shares(ctx context.Context, batches []batch, fn func(ctx context.Context, i int, x share) error) (int, error) {
	total := 0
	for _, b := range batches {
		total += len(b.entries)
	}
	var sample []entry
	step := max(1, total/(64*s.f.options.Workers*4))
	for _, b := range batches {
		for i := step / 2; i < len(b.entries); i += step {
			sample = append(sample, b.entries[i])
		}
	}
	slices.SortFunc(sample, func(x, y entry) int { return compareEntries(x, y, batches) })
	count := min(len(sample)/64+1, s.f.options.Workers*4)
	cuts := make([][]int, count+1)
	starts := make([]int, count+1)
	for c := range cuts {
		cuts[c] = make([]int, len(batches))
	}
	for i, b := range batches {
		for c := 1; c < count; c++ {
			at := sample[c*len(sample)/count]
			cuts[c][i] = sort.Search(len(b.entries), func(j int) bool { return compareEntries(b.entries[j], at, batches) >= 0 })
		}
		cuts[count][i] = len(b.entries)
	}
	for c := range count {
		starts[c+1] = starts[c]
		for i := range batches {
			starts[c+1] += cuts[c+1][i] - cuts[c][i]
		}
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var next atomic.Int64
	var wg crash.WaitGroup
	for range min(s.f.options.Workers, count) {
		wg.Go(func() {
			var own []entry
			for ctx.Err() == nil {
				c := int(next.Add(1) - 1)
				if c >= count {
					return
				}
				own = own[:0]
				if n := starts[c+1] - starts[c]; cap(own) < n {
					own = make([]entry, 0, n)
				}
				for i, b := range batches {
					own = append(own, b.entries[cuts[c][i]:cuts[c+1][i]]...)
				}
				slices.SortFunc(own, func(x, y entry) int { return compareEntries(x, y, batches) })
				if err := fn(ctx, c, share{entries: own, from: starts[c]}); err != nil {
					stop(err)
				}
			}
		})
	}
	wg.Wait()
	return total, context.Cause(ctx)
}

// load reads and sorts a part in place of the one held.
func (s *sorted) load(ctx context.Context, i int) error {
	s.offsets, s.loaded = nil, -1
	batches, err := s.gather(ctx, s.parts[i])
	if err != nil {
		return err
	}
	offsets := make([]int64, s.parts[i].rows)
	total, err := s.shares(ctx, batches, func(_ context.Context, _ int, x share) error {
		if x.from+len(x.entries) > len(offsets) {
			return errMoved
		}
		for j, e := range x.entries {
			offsets[x.from+j] = e.off
		}
		return nil
	})
	if err == nil && total != len(offsets) {
		err = errMoved
	}
	if err != nil {
		return err
	}
	s.offsets, s.loaded = offsets, i
	return nil
}

// sortedPage reads a page of a sorted query.
func (f *File) sortedPage(ctx context.Context, s *sorted, from int64, limit int, fn func(r *Row) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := int64(0)
	for i, p := range s.parts {
		if limit <= 0 {
			return nil
		}
		if from >= before+p.rows {
			before += p.rows
			continue
		}
		if s.loaded != i {
			if err := s.load(ctx, i); err != nil {
				return err
			}
		}
		page := s.offsets[from-before:]
		page = page[:min(limit, len(page))]
		if err := f.At(ctx, page, func(_ int, r *Row) error { return fn(r) }); err != nil {
			return err
		}
		from, limit = from+int64(len(page)), limit-len(page)
		before += p.rows
	}
	return f.unchanged()
}

// Sorted hands fn every row a query's filters keep in the order of their keys, whatever the file's size: it reads
// the file once for each share of the keys that fits in memory.
func (f *File) Sorted(ctx context.Context, filters []Filter, key KeyFunc, fn func(r *Row) error) error {
	if err := f.Wait(ctx); err != nil {
		return err
	}
	limit, back := f.options.Room.take(f.options.Memory / 2)
	defer back()
	s := &sorter{f: f, key: key, filters: filters, carry: true, limit: limit}
	parts, err := s.divide(ctx)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if err := s.emit(ctx, p, fn); err != nil {
			return err
		}
	}
	return f.unchanged()
}

// emit hands fn a part's rows in order.
func (s *sorter) emit(ctx context.Context, p part, fn func(r *Row) error) error {
	batches, err := s.gather(ctx, p)
	if err != nil {
		return err
	}
	// The shares are put in order side by side and handed over one after another.
	turn := make([]chan struct{}, s.f.options.Workers*4+1)
	for i := range turn {
		turn[i] = make(chan struct{})
	}
	close(turn[0])
	var mu sync.Mutex
	var failed error
	b := s.f.newBuffer()
	r := Row{b: b}
	rows := int64(0)
	_, err = s.shares(ctx, batches, func(ctx context.Context, i int, x share) (err error) {
		select {
		case <-turn[i]:
		case <-ctx.Done():
			return ctx.Err()
		}
		defer close(turn[i+1])
		mu.Lock()
		defer mu.Unlock()
		if failed != nil {
			return failed
		}
		defer func() { failed = err }()
		for j, e := range x.entries {
			if j%4096 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			_, after := e.rest(batches)
			number, size := binary.Uvarint(after)
			after = after[size:]
			label, size := binary.Uvarint(after)
			after = after[size:]
			n, size := binary.Uvarint(after)
			b.raw = after[size : size+int(n)]
			b.mask(0)
			b.clean = false
			b.cells.Label, b.cells.Counted = int64(label)-1, true
			if _, _, err := b.next(0, true); err != nil {
				return err
			}
			r.Number = int64(number)
			r.moved(e.off)
			if err := fn(&r); err != nil {
				return err
			}
			rows++
		}
		return nil
	})
	if err == nil && rows != p.rows {
		err = errMoved
	}
	return err
}
