package csvfile

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"

	"github.com/MicahParks/dbselect/internal/infile"
)

// Content is a file whose rows are not CSV's: the bytes they are in, and what reads them. It is paged, filtered,
// sorted, and compared as a CSV file is.
type Content struct {
	// Bytes are what the rows are read from, the file's own or what it unpacks to, and hold the rows from Start on and
	// before End.
	Bytes      io.ReaderAt
	Start, End int64
	// Names are the columns, or none where each row names its own.
	Names []string
	// Kinds are the columns' where the format states them, and are otherwise what every value is.
	Kinds []Kind
	// Reader is a reader of rows for one goroutine.
	Reader func() RowReader
	// Begin is where the first row that begins at or after a place does, below zero where none does in raw. It may
	// guess: a wrong one costs time alone. Without it the file is first read by one goroutine.
	Begin func(raw []byte, from int, off int64) int
	// Number is the number of the row before the one at a place that Begin gave, where the format knows it ahead of
	// reading the rows before it. It may be nil.
	Number func(off int64) (number int64, ok bool)
	// Behind is how many bytes ahead of the place Begin looks at.
	Behind int64
	// Unended is what is wrong with a file whose rows no RowReader found the End of, nil where they need none.
	Unended error
	// Prepare readies Bytes for reads in any order, telling how many are ready. The first rows are read before it ends.
	Prepare func(ctx context.Context, ready func(n int64)) error
}

// RowReader reads rows one at a time.
type RowReader interface {
	// Read reads the row at a place in raw into r and returns where the next may begin. It is not ok where raw ends
	// before the row does; last says that raw ends the rows. A place that holds no more than what is between two rows
	// is r.None.
	Read(raw []byte, at int, last bool, r *Cells) (next int, ok bool, err error)
}

// Tally is what a value counts as, beside others of its column.
type Tally uint8

const tallies = 8

// Cell is a value as its format has it.
type Cell struct {
	// Text is the value, nil where there is none, and Note says why there is none where it is not that the file gives
	// none.
	Text []byte
	Note string
	// May are the kinds the value may be, none for text.
	May Kinds
	// Tally is what it counts as, zero nothing.
	Tally Tally
	// Style and Number are the reader's own to say more of the value by, once a page has it.
	Style  int
	Number float64
	// Shown is the value as the file itself shows it, empty where it says nothing of that.
	Shown []byte
	set   bool
}

// Kinds are the kinds a value may be.
type Kinds = kinds

// OfKinds are the kinds a value may be, of those named.
func OfKinds(all ...Kind) Kinds {
	var out Kinds
	for _, k := range all {
		out |= 1 << k
	}
	return out
}

// NumberKinds are the kinds of a number as a format that tells numbers from text has it: text where neither 18 digits
// nor a 64-bit float hold every digit of it.
func NumberKinds(v []byte) Kinds {
	if len(v) == 0 || len(v) > longest {
		return 0
	}
	if k := classifyNumber(v); k != 0 {
		return k
	}
	return kept(v)
}

// MomentKinds are the kinds of a text that may be a date.
func MomentKinds(v []byte) Kinds {
	if len(v) < 10 || len(v) > longest || v[4] != '-' {
		return 0
	}
	return classifyMoment(v)
}

// Cells are the row a RowReader reads.
type Cells struct {
	// None is a place that holds no row, and End what ends the rows, whatever follows it. LeftOut is a row that
	// counts in the numbers alone.
	None, End, LeftOut bool
	// Label is the row's number as the file has it: one more than the row before it has, unless a reader sets it with
	// Named. Counted says that the number given is one of the file's, not of the part that is read. A reader that has
	// to know returns ErrUncounted.
	Label          int64
	Named, Counted bool
	// Buf is for the reader's own use: a value may be in it, or in raw. A reader appends to it alone.
	Buf []byte
	// Problems are what is wrong with the row.
	Problems []CellProblem

	cells []Cell
	set   []int
	// columns are the places of the names rows have used, and found adds one.
	columns map[string]int
	found   []string
	// fixed adds no column, named says that rows name their own, and keep holds Buf from one row to the next.
	fixed, named, keep bool
}

// CellProblem is what is wrong with a row, at a column of it or below zero none.
type CellProblem struct {
	Kind   ProblemKind
	Column int
}

func (r *Cells) reset() {
	for _, i := range r.set {
		r.cells[i] = Cell{}
	}
	r.None, r.End, r.LeftOut, r.Named = false, false, false, false
	r.set, r.Problems = r.set[:0], r.Problems[:0]
	if !r.keep {
		r.Buf = r.Buf[:0]
	}
}

// Column is the place of a column by its name, a new one where no row has used it yet.
func (r *Cells) Column(name []byte) int {
	if i, ok := r.columns[string(name)]; ok {
		return i
	}
	if r.fixed {
		return -1
	}
	if r.columns == nil {
		r.columns = map[string]int{}
	}
	i := len(r.found)
	r.columns[string(name)] = i
	r.found = append(r.found, string(name))
	return i
}

// Set gives the row a value. It reports false, and keeps the later of the two, where the row has one there.
func (r *Cells) Set(column int, c Cell) bool {
	if column < 0 {
		return true
	}
	for len(r.cells) <= column {
		r.cells = append(r.cells, Cell{})
	}
	c.set = true
	first := !r.cells[column].set
	if first {
		r.set = append(r.set, column)
	}
	r.cells[column] = c
	return first
}

// OpenContent opens a file whose rows are not CSV's, by what of makes of it. The file is closed with File, and by it
// where OpenContent fails.
func OpenContent(path string, of func(file *os.File, stat os.FileInfo) (Content, error), o Options) (*File, error) {
	o.Workers = cmp.Or(o.Workers, runtime.GOMAXPROCS(0))
	o.Memory = cmp.Or(o.Memory, defaultMemory)
	o.piece = cmp.Or(o.piece, pieceSize)
	file, stat, err := infile.Open(path)
	if err != nil {
		return nil, err
	}
	f := &File{path: path, file: file, stat: stat, options: o, grown: make(chan struct{}), indexed: make(chan struct{})}
	if f.stat.Size() == 0 {
		err = ErrEmpty
	}
	var content Content
	if err == nil {
		content, err = of(file, f.stat)
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	f.content, f.data, f.start, f.end = &content, content.Bytes, content.Start, content.End
	f.fields = len(content.Names)
	x := &f.index
	x.end, x.kinds, x.seen, x.tallies = f.end, make([]kinds, f.fields), make([]bool, f.fields), make([][tallies]int64, f.fields)
	for i := range x.kinds {
		x.kinds[i] = allKinds
	}
	ctx, stop := context.WithCancelCause(context.Background())
	f.stop = stop
	f.queries.init(ctx)
	f.running.Go(func() { f.build(ctx) })
	return f, nil
}

// newBuffer is a buffer for one goroutine. One for what is read before the index is done knows the columns found so
// far.
func (f *File) newBuffer() *buffer {
	if f.content == nil {
		b := newBuffer(f.layout)
		b.narrow = f.fields == 1
		return b
	}
	b := &buffer{decoder: decoder{codec: codec{unit: 1}}, foreign: f.content.Reader()}
	b.cells.fixed, b.cells.named = true, f.content.Names == nil
	if b.cells.named {
		f.mu.Lock()
		b.cells.columns = f.index.columns
		f.mu.Unlock()
	}
	return b
}

// readForeign is next of a file that is not CSV.
func (b *buffer) readForeign(at int, last bool) (after int, ok bool, err error) {
	r := &b.cells
	r.reset()
	was := r.Label
	r.Label++
	next, ok, err := b.foreign.Read(b.raw, at, last, r)
	if err != nil || !ok {
		r.Label = was
		return at, false, err
	}
	switch {
	case r.Named:
		r.Counted = true
	case r.None || r.End:
		r.Label = was
	}
	b.from, b.to = at, next
	return next, true, nil
}

var errColumns = fmt.Errorf("its rows name more than the %d columns a file is read with", MaxColumns)

// addForeign takes a piece's columns to the index's, by the names its rows gave them. The index is locked.
func (x *index) addForeign(p *piece) error {
	places := make([]int, len(p.kinds))
	for i := range places {
		places[i] = i
	}
	if len(p.names) > 0 {
		// A reader may hold the map there is.
		var columns map[string]int
		for i, name := range p.names {
			at, ok := x.columns[name]
			if columns != nil {
				at, ok = columns[name]
			}
			if !ok {
				if columns == nil {
					columns = make(map[string]int, len(x.columns)+1)
					for k, v := range x.columns {
						columns[k] = v
					}
				}
				at = len(x.names)
				columns[name] = at
				x.names = append(x.names, name)
			}
			places[i] = at
		}
		if columns != nil {
			x.columns = columns
		}
		if len(x.names) > MaxColumns {
			return errColumns
		}
	}
	for i, k := range p.kinds {
		at := places[i]
		for at >= len(x.kinds) {
			x.kinds, x.seen, x.tallies = append(x.kinds, allKinds), append(x.seen, false), append(x.tallies, [tallies]int64{})
		}
		if p.seen[i] {
			x.kinds[at], x.seen[at] = x.kinds[at]&k, true
		}
		for t, n := range p.tallies[i] {
			x.tallies[at][t] += n
		}
	}
	for kind, n := range p.found {
		x.found[kind] += n
	}
	for _, list := range p.problems {
		for _, problem := range list {
			problem.Row += x.rows
			if problem.Column >= 0 {
				problem.Column = places[problem.Column]
			}
			problem.Label = x.counted(problem.Label)
			x.problems.add(problem)
		}
	}
	return nil
}

// counted is a number of a piece's as the file counts them: one below zero was counted from the piece's start.
func (x *index) counted(label int64) int64 {
	if label < 0 {
		return x.label + ^label
	}
	return label
}

// counts is the label as a piece keeps it.
func (r *Cells) counts() int64 {
	if r.Counted {
		return r.Label
	}
	return ^r.Label
}

// lookForeign counts what a row is made of.
func (p *piece) lookForeign(r *Row) {
	c := &r.b.cells
	for len(p.kinds) < len(c.cells) {
		p.kinds, p.seen, p.tallies = append(p.kinds, allKinds), append(p.seen, false), append(p.tallies, [tallies]int64{})
	}
	for _, i := range c.set {
		cell := &c.cells[i]
		if cell.Text != nil {
			p.kinds[i] &= cell.May
			p.seen[i] = true
		}
		p.tallies[i][cell.Tally]++
	}
	for _, problem := range c.Problems {
		p.found[problem.Kind]++
		p.problems.add(Problem{Row: p.rows, Label: c.counts(), Kind: problem.Kind, Column: problem.Column})
	}
}

// covered is how many of up to limit rows from one on can be read now. It waits for the index where rows name their
// columns: the ones a row names are known once it has passed the row.
func (f *File) covered(ctx context.Context, from int64, limit int) (int, error) {
	for {
		f.mu.Lock()
		rows, done, err, grown := f.index.rows, f.index.done, f.index.err, f.grown
		f.mu.Unlock()
		switch {
		case rows >= from+int64(limit):
			return limit, nil
		case done, err != nil && (rows > from || from == 0):
			return int(max(rows-from, 0)), nil
		case err != nil:
			return 0, err
		case f.content.Names != nil && from+int64(limit) <= rows, f.content.Names != nil && from < markEvery:
			return limit, nil
		}
		select {
		case <-grown:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

var errLongRow = fmt.Errorf("it is longer than %d MB", longestRow>>20)

// Stopped is where the row that could not be read begins in the Content's Bytes, of a file that was not read to its
// end.
func (f *File) Stopped() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.index.end
}

// Tallies are how many of each column's values count as each Tally, so far.
func (f *File) Tallies() [][tallies]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.index.tallies)
}

// Label is the number of a row as the file has it, by its place, once the file has been read that far.
func (f *File) Label(ctx context.Context, row int64) (label int64, err error) {
	err = f.Page(ctx, row, 1, func(r *Row) error {
		label = r.Label
		return nil
	})
	return label, err
}

// Labelled is the place of the first row whose number is label or more, every row's count where none is, once the
// file has been read to its end.
func (f *File) Labelled(ctx context.Context, label int64) (int64, error) {
	if err := f.Wait(ctx); err != nil {
		return 0, err
	}
	marks := f.index.marks
	n, _ := slices.BinarySearchFunc(marks, label, func(m mark, label int64) int {
		if m.label < label {
			return -1
		}
		return 1
	})
	place := f.index.rows
	if n < len(marks) {
		place = marks[n].row
	}
	if n == 0 {
		return place, nil
	}
	next := mark{off: f.index.end, row: f.index.rows}
	if n < len(marks) {
		next = marks[n]
	}
	err := f.each(f.newBuffer(), marks[n-1], next, func(r *Row) error {
		if r.Label >= label && r.Number < place {
			place = r.Number
		}
		return nil
	})
	return place, err
}

// Clear takes back what was set of the row.
func (r *Cells) Clear() {
	for _, i := range r.set {
		r.cells[i] = Cell{}
	}
	r.set, r.Problems = r.set[:0], r.Problems[:0]
}
