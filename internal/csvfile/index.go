package csvfile

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sort"
	"sync/atomic"

	"github.com/MicahParks/dbselect/internal/crash"
)

// mark is where a row begins, at the byte off, its number, and the label of the row before it.
type mark struct{ off, row, label int64 }

// index is what one read of the whole file finds: its rows' marks, so any row is found near one and any part of the
// file is read from a row's true beginning.
type index struct {
	marks []mark
	read  int64
	rows  int64
	done  bool
	err   error
	// kinds has a column for each field of the widest row, and seen says that one has a value.
	kinds                   []kinds
	seen                    []bool
	short, long, unreadable int64
	problems                problems
	// end is where the last row does, and label the last row's. ended says that a reader found what ends them.
	end, label int64
	ended      bool
	// names are the columns that rows named, in the order they were met, and columns their places. columns is never
	// changed, but replaced.
	names   []string
	columns map[string]int
	tallies [][tallies]int64
	found   [problemKinds]int64
	leftOut int64
	// again is how many times a guess at where a piece's rows begin was wrong.
	again int
}

// problems are the first rows of each kind.
type problems [problemKinds][]Problem

func (p *problems) add(problem Problem) {
	if list := &p[problem.Kind]; len(*list) < shownProblems {
		*list = append(*list, problem)
	}
}

// piece is what a worker finds in one piece of the file, its rows numbered from 0.
type piece struct {
	// first is where its first row begins, below zero where none does, and next where the row after its last does.
	first, next int64
	// end is where the rows do, where they end in the piece before the file does.
	end                     int64
	rows                    int64
	marks                   []mark
	kinds                   []kinds
	seen                    []bool
	short, long, unreadable int64
	problems                problems
	// names are the columns its rows named, and label its last row's.
	names   []string
	tallies [][tallies]int64
	found   [problemKinds]int64
	leftOut int64
	label   int64
	err     error
	// errRow is how many of its rows came before the one that err is of.
	errRow int64
}

// guess is how a worker tells where its piece's first row begins, before the pieces ahead of it are read.
type guess int

const (
	// byQuotes counts the quotes ahead of the piece: an odd count is a piece that begins inside a quoted field. A
	// quote that stands alone in a field breaks it.
	byQuotes guess = iota
	// byLines takes the first line break for a row's end, which a line break between quotes breaks.
	byLines
	// byNone waits for the piece ahead.
	byNone
	// byFormat asks the content.
	byFormat
)

// ErrUncounted is a RowReader's that has to know the numbers of the rows before the one it is at.
var ErrUncounted = errors.New("the rows before it are not counted")

// wrongGuesses is how many a way of guessing may make, less one for each run of right ones, before the next is taken.
const wrongGuesses = 6

// build reads the file to its end. Each piece is read with a guess at where its first row begins, and is kept only
// where that is exactly where the row before it ended: the result is that of one read from the start.
func (f *File) build(ctx context.Context) {
	defer close(f.indexed)
	err := f.runs(ctx)
	f.mu.Lock()
	x := &f.index
	x.done, x.err = err == nil, err
	if f.content == nil {
		x.end = f.end
	}
	if err == nil {
		x.read = f.stat.Size()
		if f.content != nil {
			x.read = f.end
		} else if odd := f.stat.Size() - f.end; odd > 0 && x.rows > 0 {
			// Half a UTF-16 character ends the file.
			x.unreadable++
			x.problems.add(Problem{Row: x.rows - 1, Kind: Unreadable})
		}
		f.cut()
	}
	close(f.grown)
	f.grown = make(chan struct{})
	f.mu.Unlock()
}

// runs reads the whole file, from each wrong guess on again.
func (f *File) runs(ctx context.Context) (err error) {
	defer crash.Reported(&err)
	pos, how, wrong, size := f.start, byQuotes, 0, f.options.piece
	switch {
	case f.content != nil:
		if how = byFormat; f.content.Begin == nil {
			how = byNone
		}
		if f.content.Prepare != nil {
			err = f.content.Prepare(ctx, func(n int64) {
				// Half of the work is the rows, which can be read once all of it is ready.
				f.mu.Lock()
				defer f.mu.Unlock()
				f.index.read = n / 2
			})
		}
	case f.layout.Quote == 0:
		how = byLines
	}
	for pos < f.end && err == nil {
		workers := f.options.Workers
		if how == byNone {
			workers = 1
		}
		from := pos
		if pos, err = f.run(ctx, pos, how, workers); errors.Is(err, ErrUncounted) && how == byFormat {
			err, how = nil, byNone
		} else if err == nil && pos < f.end && how != byNone {
			f.index.again++
			if wrong++; pos-from > 256*size {
				wrong = 1
			}
			if wrong > wrongGuesses {
				how, wrong = min(how+1, byNone), 0
			}
		}
	}
	if err == nil {
		err = f.unchanged()
	}
	if err == nil && f.content != nil && f.content.Unended != nil && !f.index.ended {
		err = &RowError{Row: f.index.rows + 1, Err: f.content.Unended}
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return err
}

// cut divides the file at its marks into the segments it is read in from then on.
func (f *File) cut() {
	f.segments = f.segments[:0]
	last := -f.options.piece
	for _, m := range f.index.marks {
		if m.off-last >= f.options.piece {
			f.segments = append(f.segments, m)
			last = m.off
		}
	}
	f.segments = append(f.segments, mark{off: f.index.end, row: f.index.rows})
}

// run reads the pieces from the row that begins at pos, on as many workers, until the file's end or the first wrong
// guess, and returns where the row after the last one kept begins.
func (f *File) run(ctx context.Context, pos int64, how guess, workers int) (int64, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	size, begin := f.options.piece, pos
	first := pos / size
	count := (f.end-1)/size - first + 1
	if how == byNone {
		count = 1
	}
	// even is what the quotes ahead of each piece come to, sent on by the worker of the piece before it.
	type slot struct {
		inside chan bool
		piece  chan *piece
	}
	slots := make([]slot, 2*workers+1)
	for i := range slots {
		slots[i] = slot{inside: make(chan bool, 1), piece: make(chan *piece, 1)}
	}
	at := func(i int64) *slot { return &slots[i%int64(len(slots))] }
	at(0).inside <- false
	// A worker takes a piece once the one a ring's length before it is stitched, so no slot holds two.
	free := make(chan struct{}, len(slots)-1)
	for range cap(free) {
		free <- struct{}{}
	}
	label := f.index.label
	var taken atomic.Int64
	wg := crash.WaitGroup{Stop: stop}
	defer wg.Wait()
	defer stop()
	for range int(min(int64(workers), count)) {
		wg.Go(func() {
			b := f.newBuffer()
			// Its pieces name their own columns.
			b.cells.fixed, b.cells.columns = !b.cells.named, nil
			for {
				select {
				case <-free:
				case <-ctx.Done():
					return
				}
				i := taken.Add(1) - 1
				if i >= count {
					return
				}
				b.cells.Label, b.cells.Counted = 0, false
				if i == 0 {
					b.cells.Label, b.cells.Counted = label, true
				}
				p := f.piece(ctx, b, i, first+i, begin, how, at(i).inside, at(i+1).inside)
				if f.content != nil {
					p.names, p.label = slices.Clone(b.cells.found), b.cells.counts()
				}
				at(i).piece <- p
			}
		})
	}
	for i := range count {
		var p *piece
		select {
		case p = <-at(i).piece:
		case <-ctx.Done():
			return pos, context.Cause(ctx)
		}
		end := min((first+i+1)*size, f.end)
		if pos < end {
			if p.first != pos {
				if p.err != nil && (errors.As(p.err, new(*ChangedError)) || errors.Is(p.err, ErrUncounted)) {
					return pos, p.err
				}
				return pos, nil
			}
			if p.err != nil {
				if f.content != nil && !errors.Is(p.err, ErrUncounted) && !errors.As(p.err, new(*ChangedError)) {
					// The rows before the one that can't be read are shown.
					if err := f.add(p, end); err != nil {
						return pos, err
					}
					return pos, &RowError{Row: f.index.rows + 1, Err: p.err}
				}
				if errors.Is(p.err, ErrUnclosed) || errors.Is(p.err, errTooLong) {
					p.err = &RowError{Row: f.index.rows + p.errRow + 1, Err: p.err}
				}
				return pos, p.err
			}
			if err := f.add(p, end); err != nil {
				return pos, err
			}
			pos = p.next
		} else if p.err != nil && errors.As(p.err, new(*ChangedError)) {
			return pos, p.err
		}
		free <- struct{}{}
	}
	return pos, nil
}

// add appends a piece to the index.
func (f *File) add(p *piece, read int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := &f.index
	for _, m := range p.marks {
		x.marks = append(x.marks, mark{off: m.off, row: x.rows + m.row, label: x.counted(m.label)})
	}
	if f.content != nil {
		if err := x.addForeign(p); err != nil {
			return err
		}
		x.leftOut += p.leftOut
		x.label, x.end = x.counted(p.label), min(p.next, f.end)
		if p.next >= f.end && p.end > 0 {
			x.end, x.ended = p.end, true
		}
		x.rows, x.read = x.rows+p.rows, f.end/2+read/2
		if f.content.Prepare == nil {
			x.read = read
		}
		close(f.grown)
		f.grown = make(chan struct{})
		return nil
	}
	if x.rows == 0 && x.read == 0 {
		// The whole file says what the columns are, not its start.
		x.kinds, x.seen = x.kinds[:f.fields], x.seen[:f.fields]
		for i := range x.kinds {
			x.kinds[i], x.seen[i] = allKinds, false
		}
	}
	for i, k := range p.kinds {
		if i == len(x.kinds) {
			x.kinds, x.seen = append(x.kinds, allKinds), append(x.seen, false)
		}
		if p.seen[i] {
			x.kinds[i], x.seen[i] = x.kinds[i]&k, true
		}
	}
	x.short, x.long, x.unreadable = x.short+p.short, x.long+p.long, x.unreadable+p.unreadable
	for _, list := range p.problems {
		for _, problem := range list {
			problem.Row += x.rows
			x.problems.add(problem)
		}
	}
	x.rows += p.rows
	x.read = read
	close(f.grown)
	f.grown = make(chan struct{})
	return nil
}

// tail is how much more is read at once of a row that goes on past its piece.
const tail = 64 << 10

// piece reads the rows that begin in a piece. The run's first piece begins at pos, a row's true beginning.
func (f *File) piece(ctx context.Context, b *buffer, i, place, pos int64, how guess, inside, after chan bool) *piece {
	p := &piece{first: -1}
	unit := int64(b.unit)
	start, end := place*f.options.piece, min((place+1)*f.options.piece, f.end)
	from := max(start-unit, f.start)
	if f.content != nil {
		from = max(start-max(1, f.content.Behind), f.start)
	}
	if i == 0 {
		from = pos
	}
	if from >= end {
		passOn(ctx, how, inside, after, 0)
		p.next = from
		return p
	}
	if p.err = f.read(b, from, end); p.err != nil {
		passOn(ctx, how, inside, after, 0)
		p.first = pos
		return p
	}
	if b.unit == 2 {
		b.mask(0)
	} else {
		b.view = b.raw
	}
	lead := int((start - from) / unit)
	if i == 0 {
		lead = 0
	}
	quotes := 0
	if how == byQuotes {
		quotes = bytes.Count(b.view[lead:], []byte{f.layout.Quote})
	}
	quotedAt, ok := passOn(ctx, how, inside, after, quotes)
	if !ok {
		return p
	}
	at := 0
	if i > 0 {
		if how == byFormat {
			at = f.content.Begin(b.raw, lead, from+int64(lead))
			if at >= 0 && f.content.Number != nil {
				if number, ok := f.content.Number(from + int64(at)); ok {
					b.cells.Label, b.cells.Counted = number, true
				}
			}
		} else {
			at = firstRow(b.view, lead, quotedAt, f.layout.Quote, how)
		}
		if at < 0 {
			return p
		}
	}
	if b.unit == 1 {
		b.mask(at)
	}
	p.first = from + int64(at)*unit
	b.clean = false
	limit := int((end - from) / unit)
	row := Row{b: b}
	label := b.cells.counts()
	clean := f.content == nil && b.unit == 1 && b.readable(b.raw[at:]) && b.multi == nil
	for sinceMark := int64(markEvery); at < limit; {
		last := from+int64(len(b.raw)) == f.end
		next, whole, err := b.next(at, last)
		if err != nil {
			p.err, p.errRow, p.next = err, p.rows, from+int64(at)*unit
			return p
		}
		if !whole {
			// The row goes on past what was read.
			more := max(min(tail, f.options.piece), int64(len(b.raw))-int64(at)*unit)
			if more > longestRow {
				p.err, p.errRow = errTooLong, p.rows
				if f.content != nil {
					p.err, p.next = errLongRow, from+int64(at)*unit
				}
				return p
			}
			had := len(b.raw)
			to := min(from+int64(had)+more, f.end)
			b.raw = slices.Grow(b.raw, int(to-from)-had)[:to-from]
			if p.err = f.readAt(b.raw[had:], from+int64(had)); p.err != nil {
				return p
			}
			if b.unit == 1 {
				b.view = b.raw
			}
			b.mask(at)
			clean = false
			continue
		}
		if b.cells.End {
			p.end, p.next = from+int64(next)*unit, f.end
			return p
		}
		if b.blank() {
			if b.cells.LeftOut {
				p.leftOut++
			}
			at, label = next, b.cells.counts()
			continue
		}
		off := from + int64(at)*unit
		if sinceMark >= markEvery || off-p.marks[len(p.marks)-1].off >= markBytes {
			p.marks = append(p.marks, mark{off: off, row: p.rows, label: label})
			sinceMark = 0
		}
		sinceMark++
		if f.content != nil {
			p.lookForeign(&row)
			label = b.cells.counts()
		} else {
			f.look(p, &row, clean)
		}
		p.rows++
		at = next
	}
	p.next = from + int64(at)*unit
	if cap(b.raw) > 4*pieceSize {
		b.raw, b.own, b.view = nil, nil, nil
	}
	return p
}

// passOn takes whether the piece begins between quotes and tells the next piece the same of it.
func passOn(ctx context.Context, how guess, inside, after chan bool, quotes int) (bool, bool) {
	if how != byQuotes {
		return false, true
	}
	select {
	case in := <-inside:
		after <- in != (quotes%2 == 1)
		return in, true
	case <-ctx.Done():
		return false, false
	}
}

// firstRow is where the first row at or after from begins in a view, below zero where none does. The view holds the
// character before from.
func firstRow(v []byte, from int, inside bool, quote byte, how guess) int {
	starts := func(i int) bool {
		return v[i-1] == '\n' || v[i-1] == '\r' && (i == len(v) || v[i] != '\n')
	}
	if from == 0 || !inside && starts(from) {
		return from
	}
	for i := from; i < len(v); i++ {
		switch c := v[i]; {
		case c == quote && how == byQuotes:
			inside = !inside
		case (c == '\n' || c == '\r') && !inside:
			if c == '\r' && i+1 < len(v) && v[i+1] == '\n' {
				i++
			}
			if i+1 == len(v) {
				// The row after it is the next piece's.
				return -1
			}
			return i + 1
		}
	}
	return -1
}

// look counts what a row is made of.
func (f *File) look(p *piece, r *Row, clean bool) {
	r.scratch = r.scratch[:0]
	n := len(r.b.fields)
	for len(p.kinds) < min(n, MaxColumns) {
		p.kinds, p.seen = append(p.kinds, allKinds), append(p.seen, false)
	}
	switch {
	case n < f.fields:
		p.short++
		p.problems.add(Problem{Row: p.rows, Kind: Short, Fields: n})
	case n > f.fields:
		p.long++
		p.problems.add(Problem{Row: p.rows, Kind: Long, Fields: n})
	}
	if !clean && !r.b.readable(r.raw()) {
		p.unreadable++
		p.problems.add(Problem{Row: p.rows, Kind: Unreadable, Fields: n})
	}
	for i, known := range p.kinds[:min(n, len(p.kinds))] {
		if known == 0 && p.seen[i] {
			continue
		}
		var v []byte
		if at := r.b.fields[i]; at.form&(doubled|trailed) == 0 && r.b.unit == 1 {
			v = r.b.raw[at.start:at.end]
		} else {
			v = r.Value(i)
		}
		if len(v) > 0 {
			p.kinds[i] &= classify(v)
			p.seen[i] = true
		}
	}
}

// near is the last mark at or before a row, and how many rows are between them. The index has reached the row.
func (x *index) near(row int64) mark {
	i := sort.Search(len(x.marks), func(i int) bool { return x.marks[i].row > row })
	if i == 0 {
		return mark{}
	}
	return x.marks[i-1]
}
