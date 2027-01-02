package csvfile

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/progress"
)

// each reads the rows between two marks in order.
func (f *File) each(b *buffer, from, to mark, fn func(r *Row) error) error {
	if err := f.read(b, from.off, to.off); err != nil {
		return err
	}
	return f.walk(b, from, to, fn)
}

// walk is each of a buffer that holds the bytes between the two.
func (f *File) walk(b *buffer, from, to mark, fn func(r *Row) error) error {
	b.mask(0)
	b.clean = b.plain() && utf8.Valid(b.raw)
	r := Row{b: b, Number: from.row}
	b.cells.Label, b.cells.Counted, b.cells.End = from.label, true, false
	for at := 0; at < len(b.view) && !b.cells.End; {
		next, _, err := b.next(at, true)
		if err != nil {
			return f.odd(err)
		}
		if !b.blank() {
			r.moved(from.off + int64(at)*int64(b.unit))
			if err := fn(&r); err != nil {
				return err
			}
			r.Number++
		}
		at = next
	}
	if r.Number != to.row {
		return f.odd(errMoved)
	}
	return nil
}

// moved readies the row for its values, once its Number is set.
func (r *Row) moved(offset int64) {
	r.Offset, r.scratch, r.Label = offset, r.scratch[:0], r.Number+1
	if r.b.foreign != nil {
		r.Label = r.b.cells.Label
	}
}

var errMoved = &ChangedError{How: "was changed"}

// odd is why a part of the file did not read as it did before: it changed.
func (f *File) odd(err error) error {
	if changed := f.unchanged(); changed != nil {
		return changed
	}
	return &ChangedError{Path: f.path, How: "was changed"}
}

// parallel hands every segment of the file to fn, on every core and in no order. worker is less than the workers.
func (f *File) parallel(ctx context.Context, fn func(ctx context.Context, worker, segment int, b *buffer) error) error {
	if err := f.Wait(ctx); err != nil {
		return err
	}
	if err := f.unchanged(); err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var next atomic.Int64
	wg := crash.WaitGroup{Stop: func() { stop(nil) }}
	count, done := len(f.segments)-1, progress.Of(ctx)
	for w := range min(f.options.Workers, count) {
		wg.Go(func() {
			b := f.newBuffer()
			for ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= count {
					return
				}
				done.Set(int64(i), int64(count))
				if err := fn(ctx, w, i, b); err != nil {
					stop(err)
					return
				}
				if cap(b.raw) > 4*pieceSize {
					b.raw, b.own, b.view = nil, nil, nil
				}
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return f.unchanged()
}

// block is a segment's rows, read ahead.
type block struct {
	buffer
	fields []field
	// values are the rows' where they are not CSV, and places the columns they are in: a row as wide as the widest would
	// take gigabytes where most have a few.
	values []Cell
	places []int
	rows   []blockRow
	err    error
}

type blockRow struct {
	number, label, offset int64
	from, to              int
}

// Rows reads a file's rows in its order.
type Rows struct {
	f     *File
	stop  context.CancelFunc
	wg    crash.WaitGroup
	ready []chan *block
	free  chan *block
	at    int
	block *block
	row   int
	skip  int64
	cur   Row
	err   error
}

// ahead is how many segments are read ahead of the row a caller is at.
const ahead = 6

// Rows reads the file's rows from one on, after it has been read to its end once. The caller closes it.
func (f *File) Rows(ctx context.Context, from int64) (*Rows, error) {
	if err := f.Wait(ctx); err != nil {
		return nil, err
	}
	if err := f.unchanged(); err != nil {
		return nil, err
	}
	first := max(0, sort.Search(len(f.segments), func(i int) bool { return f.segments[i].row > from })-1)
	return f.scan(ctx, f.segments[first:], from), nil
}

func (f *File) scan(ctx context.Context, segments []mark, from int64) *Rows {
	ctx, stop := context.WithCancel(ctx)
	r := &Rows{f: f, stop: stop, free: make(chan *block, ahead+1), skip: from}
	r.ready = make([]chan *block, len(segments)-1)
	for i := range r.ready {
		r.ready[i] = make(chan *block, 1)
	}
	for range min(ahead, len(r.ready)) {
		r.free <- &block{buffer: *f.newBuffer()}
	}
	var next atomic.Int64
	for range min(ahead, len(r.ready), f.options.Workers) {
		r.wg.Go(func() {
			for {
				var b *block
				select {
				case b = <-r.free:
				case <-ctx.Done():
					return
				}
				i := int(next.Add(1) - 1)
				if i >= len(r.ready) {
					return
				}
				b.load(f, segments[i], segments[i+1])
				r.ready[i] <- b
			}
		})
	}
	return r
}

func (b *block) load(f *File, from, to mark) {
	defer crash.Caught(&b.err)
	// The last row handed over left the buffer a slice of the block's fields.
	b.buffer.fields, b.fields, b.rows = nil, b.fields[:0], b.rows[:0]
	if b.foreign != nil {
		b.loadForeign(f, from, to)
		return
	}
	b.err = f.each(&b.buffer, from, to, func(r *Row) error {
		at := len(b.fields)
		b.fields = append(b.fields, b.buffer.fields...)
		b.rows = append(b.rows, blockRow{number: r.Number, label: r.Label, offset: r.Offset, from: at, to: len(b.fields)})
		return nil
	})
}

func (b *block) loadForeign(f *File, from, to mark) {
	c := &b.cells
	clear(b.values)
	b.values, b.places, c.Buf, c.keep = b.values[:0], b.places[:0], c.Buf[:0], true
	b.err = f.each(&b.buffer, from, to, func(r *Row) error {
		at := len(b.values)
		for _, i := range c.set {
			b.values = append(b.values, c.cells[i])
		}
		b.places = append(b.places, c.set...)
		b.rows = append(b.rows, blockRow{number: r.Number, label: r.Label, offset: r.Offset, from: at, to: len(b.values)})
		return nil
	})
}

// show puts a row's values into the buffer, in the place of the last one's.
func (b *block) show(row blockRow) {
	c := &b.cells
	c.reset()
	for i := row.from; i < row.to; i++ {
		c.Set(b.places[i], b.values[i])
	}
}

// Next moves to the next row. It is false after the last, and where the file could not be read on: Err says which.
func (r *Rows) Next(ctx context.Context) bool {
	for r.err == nil {
		if r.block == nil {
			if r.at == len(r.ready) {
				r.err = r.f.unchanged()
				return false
			}
			select {
			case r.block = <-r.ready[r.at]:
			case <-ctx.Done():
				r.err = ctx.Err()
				return false
			}
			r.at++
			r.row = 0
			if r.err = crash.Rethrown(r.block.err); r.err != nil {
				return false
			}
			r.cur.b = &r.block.buffer
		}
		if r.row == len(r.block.rows) {
			r.free <- r.block
			r.block = nil
			continue
		}
		row := r.block.rows[r.row]
		r.row++
		if row.number < r.skip {
			continue
		}
		r.cur.Number, r.cur.Label, r.cur.Offset, r.cur.scratch = row.number, row.label, row.offset, r.cur.scratch[:0]
		if r.cur.b.foreign != nil {
			r.block.show(row)
		} else {
			r.cur.b.fields = r.block.fields[row.from:row.to]
		}
		return true
	}
	return false
}

// Row is the row Next moved to.
func (r *Rows) Row() *Row { return &r.cur }

// Err is why Next was false, nil after the last row.
func (r *Rows) Err() error { return r.err }

// Close ends the read.
func (r *Rows) Close() {
	r.stop()
	r.wg.Wait()
}

// Page reads up to limit rows from one on, in the file's order, and hands fn each. It waits for the file to be read
// that far and no farther, so the first rows are there at once.
func (f *File) Page(ctx context.Context, from int64, limit int, fn func(r *Row) error) error {
	if err := f.unchanged(); err != nil {
		return err
	}
	if f.content != nil {
		var err error
		if limit, err = f.covered(ctx, from, limit); err != nil || limit == 0 {
			return err
		}
	}
	start, err := f.reach(ctx, from)
	if err != nil {
		return err
	}
	b := f.newBuffer()
	r := Row{b: b, Number: start.row}
	b.cells.Label, b.cells.Counted = start.label, true
	at, read := start.off, 0
	for left := limit; left > 0 && at < f.end && !b.cells.End; {
		// Read a piece at a time, more of it where one row is longer.
		size := min(int64(max(read*4, pieceSize/4)), f.end-at)
		if err := f.read(b, at, at+size); err != nil {
			return err
		}
		b.mask(0)
		b.clean = b.plain() && utf8.Valid(b.raw)
		last, i := at+size == f.end, 0
		for left > 0 && i < len(b.view) && !b.cells.End {
			next, ok, err := b.next(i, last)
			if err != nil {
				return &RowError{Row: r.Number + 1, Err: err}
			}
			if !ok {
				break
			}
			if !b.blank() {
				if r.Number >= from {
					r.moved(at + int64(i*b.unit))
					if err := fn(&r); err != nil {
						return err
					}
					left--
				}
				r.Number++
			}
			i = next
		}
		at += int64(i * b.unit)
		if read = 0; i == 0 {
			if read = int(size); size >= longestRow {
				return &RowError{Row: r.Number + 1, Err: errTooLong}
			}
		}
	}
	return f.unchanged()
}

// reach waits until the index holds a mark near a row, and returns it: the file's start for its first rows.
func (f *File) reach(ctx context.Context, row int64) (mark, error) {
	for {
		f.mu.Lock()
		x, grown := &f.index, f.grown
		found, rows, done, err := x.near(row), x.rows, x.done, x.err
		f.mu.Unlock()
		switch {
		case row < markEvery:
			return mark{off: f.start}, nil
		case row < rows:
			return found, nil
		case err != nil:
			return mark{}, err
		case done:
			return mark{off: x.end, row: rows}, nil
		}
		select {
		case <-grown:
		case <-ctx.Done():
			return mark{}, ctx.Err()
		}
	}
}

// At reads the rows that begin at offsets, each a Row's Offset, in that order, after the file has been read to its end
// once.
func (f *File) At(ctx context.Context, offsets []int64, fn func(i int, r *Row) error) error {
	if err := f.Wait(ctx); err != nil {
		return err
	}
	if err := f.unchanged(); err != nil {
		return err
	}
	b, marks := f.newBuffer(), f.index.marks
	for i, offset := range offsets {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The row's number is its place after the mark before it.
		n := sort.Search(len(marks), func(i int) bool { return marks[i].off > offset }) - 1
		if n < 0 {
			return fmt.Errorf("no row begins at %d", offset)
		}
		next := mark{off: f.index.end, row: f.index.rows}
		if n+1 < len(marks) {
			next = marks[n+1]
		}
		found := false
		err := f.each(b, marks[n], next, func(r *Row) error {
			if r.Offset != offset {
				return nil
			}
			found = true
			return fn(i, r)
		})
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("no row begins at %d", offset)
		}
	}
	return f.unchanged()
}
