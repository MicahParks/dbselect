// Package csvfile reads CSV files of any size: it opens one at its first rows, counts and types it as it is read to
// its end on every core, and pages, filters, sorts, and compares it within a cap of memory. It writes nothing, to the
// file or to any other, and never maps the file into memory, where another program that cuts it short would end this
// one.
package csvfile

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"
)

const (
	// pieceSize is how much of the file a worker reads at once.
	pieceSize = 1 << 20
	// markEvery is how many rows are between two of the index's marks at most, and markBytes about how many bytes.
	markEvery = 128
	markBytes = 64 << 10
	// longestRow bounds a row, and so what a quote that is never closed can make one read.
	longestRow = 64 << 20
	// MaxColumns is the most columns a file is read with.
	MaxColumns = 2000
	// defaultMemory is what a sort or a compare holds at most where Options names nothing.
	defaultMemory = 512 << 20
	// shownProblems is how many rows of each kind of problem are listed.
	shownProblems = 500
)

var (
	// ErrUnclosed is in a RowError: the quoted value takes in the rest of the file.
	ErrUnclosed = errors.New("a quoted value is never closed")
	errClosed   = errors.New("the file was closed")
	errNotFile  = errors.New("it is not a file")
	// ErrEmpty is a file that holds no bytes, and ErrNotText one that is not text in any encoding found.
	ErrEmpty   = errors.New("it is empty")
	ErrNotText = errors.New("it does not read as text")
)

// ChangedError is a file that is not as it was when it was opened: nothing read from it since can be trusted.
type ChangedError struct {
	Path string
	// How is what happened to it, after its path.
	How string
}

func (e *ChangedError) Error() string { return e.Path + " " + e.How + " since it was opened" }

// RowError is a row that cannot be read, by its number from 1, the header not counted.
type RowError struct {
	Row int64
	Err error
}

func (e *RowError) Error() string { return fmt.Sprintf("row %d: %v", e.Row, e.Err) }
func (e *RowError) Unwrap() error { return e.Err }

// Options are how a file is opened.
type Options struct {
	Given Given
	// Workers is how many cores read at once, every one where zero.
	Workers int
	// Memory is the bytes a sort or a compare holds at most, however large the file, 512 MB where zero.
	Memory int64
	// Room is what the file shares that memory with other files by, nil for one read by itself.
	Room *Room
	// piece is pieceSize, but in a test that splits a small file.
	piece int64
}

// Column is a column of the file: as the file's start says while it is being read, then as all of it does.
type Column struct {
	Name string
	Kind Kind
}

// Stats is what is known of a file so far.
type Stats struct {
	// Size is the file's bytes, and Read how many of them have been read.
	Size, Read int64
	// Rows is how many rows have been read, all of them once Done.
	Rows int64
	Done bool
	// Err ended the read before the file did.
	Err error
	// Fields is how many fields the header has, or the first row where there is none. Short and Long are the rows
	// with fewer and with more, and Unreadable those with bytes the encoding cannot read.
	Fields                  int
	Short, Long, Unreadable int64
	// Found are the rows of each ProblemKind of a format's own, and LeftOut those that only count in the numbers.
	Found   [problemKinds]int64
	LeftOut int64
	// Problems lists the first of each kind, each in the file's order.
	Problems []Problem
}

// ProblemKind is how a row is not as the others are.
type ProblemKind int

const (
	// Long is more fields than the header has, Short fewer, and Unreadable bytes the encoding cannot read.
	Long ProblemKind = iota
	Short
	Unreadable
	// FormatProblem is the first of the kinds that a format gives a meaning of its own.
	FormatProblem
)

const problemKinds = FormatProblem + 8

// Problem is a row that is not as the others are. One that is so in two ways is two of them.
type Problem struct {
	// Row is its Row.Number, and Label its Row.Label.
	Row, Label int64
	Kind       ProblemKind
	Fields     int
	// Column is where a problem of a format's own is, below zero where it is the row's.
	Column int
}

// File is an open file. Any number of calls may read it at once.
type File struct {
	path   string
	file   *os.File
	stat   os.FileInfo
	layout Layout
	// detected is the layout with nothing given.
	detected Layout
	options  Options
	// start is where the first row begins, after the header, and end where the last one ends.
	start, end int64
	header     [][]byte
	fields     int
	// data is what the rows are read from, and content the format they are in where it is not CSV.
	data    io.ReaderAt
	content *Content

	stop    context.CancelCauseFunc
	running sync.WaitGroup
	indexed chan struct{}

	mu sync.Mutex
	// grown is closed, and made again, as the index grows.
	grown    chan struct{}
	index    index
	segments []mark

	queries queries
	lines   lineCounts
}

// Open opens a file by its path at its first rows and begins to read the rest behind it.
func Open(path string, o Options) (*File, error) {
	o.Workers = cmp.Or(o.Workers, runtime.GOMAXPROCS(0))
	o.Memory = cmp.Or(o.Memory, defaultMemory)
	o.piece = cmp.Or(o.piece, pieceSize)
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	f := &File{path: path, file: file, data: file, options: o, grown: make(chan struct{}), indexed: make(chan struct{})}
	if err := f.open(); err != nil {
		_ = file.Close()
		return nil, err
	}
	ctx, stop := context.WithCancelCause(context.Background())
	f.stop = stop
	f.queries.init(ctx)
	f.running.Go(func() { f.build(ctx) })
	return f, nil
}

func (f *File) open() error {
	var err error
	if f.stat, err = f.file.Stat(); err != nil {
		return err
	}
	if !f.stat.Mode().IsRegular() {
		return errNotFile
	}
	size := f.stat.Size()
	head := make([]byte, min(size, sniffed))
	if _, err := f.file.ReadAt(head, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if size == 0 {
		return ErrEmpty
	}
	whole := int64(len(head)) == size
	if f.detected, _, err = detect(head, whole, Given{}); err != nil {
		return err
	}
	if f.options.Given.Encoding == nil && codecs[f.detected.Encoding].unit == 1 && bytes.IndexByte(head, 0) >= 0 {
		return ErrNotText
	}
	layout, mark, err := detect(head, whole, f.options.Given)
	if err != nil {
		return err
	}
	f.layout = layout
	unit := int64(codecs[layout.Encoding].unit)
	f.start = int64(mark)
	f.end = f.start + (size-f.start)/unit*unit
	if f.start >= f.end {
		return ErrEmpty
	}
	// The first row, which a header may make longer than the head.
	b := newBuffer(layout)
	for length := int64(sniffed); ; length *= 4 {
		if err := f.read(b, f.start, min(f.end, f.start+length)); err != nil {
			return err
		}
		b.mask(0)
		last := f.start+int64(len(b.raw)) == f.end
		at, read := 0, false
		for !read {
			next, ok, err := b.next(at, last)
			if errors.Is(err, ErrUnclosed) {
				return &RowError{Row: 1, Err: err}
			}
			if !ok {
				break
			}
			if b.blank() && next < len(b.view) {
				at = next
				continue
			}
			read = true
			if layout.Header {
				f.start += int64(next * b.unit)
			}
		}
		if read {
			break
		}
		if length >= longestRow {
			return &RowError{Row: 1, Err: errTooLong}
		}
	}
	f.fields = len(b.fields)
	if f.fields > MaxColumns {
		return fmt.Errorf("it has %d columns, more than the %d a file is read with: is its delimiter %q?", f.fields, MaxColumns, layout.Delimiter)
	}
	if layout.Header {
		row := Row{b: b}
		for i := range f.fields {
			f.header = append(f.header, append([]byte(nil), row.Value(i)...))
		}
	}
	// The columns as the start says, until the index knows.
	x := &f.index
	x.kinds, x.seen = make([]kinds, f.fields), make([]bool, f.fields)
	for i := range x.kinds {
		x.kinds[i] = allKinds
	}
	rows := firstRows(head[mark:], whole, layout, sniffedRows)
	if layout.Header && len(rows) > 0 {
		rows = rows[1:]
	}
	for _, row := range rows {
		for i, v := range row {
			if i == len(x.kinds) && i < MaxColumns {
				x.kinds, x.seen = append(x.kinds, allKinds), append(x.seen, false)
			}
			if i < len(x.kinds) && len(v) > 0 {
				x.kinds[i], x.seen[i] = x.kinds[i]&classify(v), true
			}
		}
	}
	return nil
}

var errTooLong = fmt.Errorf("it is longer than %d MB: a quote that opens it may never close", longestRow>>20)

// read fills b with the file's bytes between two places. Fewer than asked for is a file cut short.
func (f *File) read(b *buffer, from, to int64) error {
	n := int(to - from)
	if cap(b.raw) < n {
		b.raw = make([]byte, n+n/8)
	}
	b.raw = b.raw[:n]
	return f.readAt(b.raw, from)
}

func (f *File) readAt(p []byte, at int64) error {
	n, err := f.data.ReadAt(p, at)
	if n == len(p) {
		return nil
	}
	if changed := f.unchanged(); changed != nil {
		return changed
	}
	if errors.Is(err, os.ErrClosed) {
		return errClosed
	}
	if errors.Is(err, io.EOF) {
		return &ChangedError{Path: f.path, How: "was cut short"}
	}
	return err
}

// unchanged is an error where the file at the path is no longer the one opened, or is another size or age.
func (f *File) unchanged() error {
	now, err := os.Stat(f.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &ChangedError{Path: f.path, How: "was moved or deleted"}
	case err != nil:
		return err
	case !os.SameFile(now, f.stat):
		return &ChangedError{Path: f.path, How: "was replaced"}
	case now.Size() < f.stat.Size():
		return &ChangedError{Path: f.path, How: "was cut short"}
	case now.Size() != f.stat.Size() || !now.ModTime().Equal(f.stat.ModTime()):
		return &ChangedError{Path: f.path, How: "was changed"}
	}
	return nil
}

// Close lets go of the file and ends what reads it.
func (f *File) Close() error {
	f.stop(errClosed)
	f.running.Wait()
	f.options.Room.leaves(f)
	return f.file.Close()
}

// Path is the path the file was opened by.
func (f *File) Path() string { return f.path }

// Layout is how the file is read: what was given of it, and the rest as detected.
func (f *File) Layout() Layout { return f.layout }

// Detected is how the file would be read with nothing given.
func (f *File) Detected() Layout { return f.detected }

// Changed is a ChangedError where the file is not as it was when it was opened.
func (f *File) Changed() error { return f.unchanged() }

// Modified is when the file last changed.
func (f *File) Modified() time.Time { return f.stat.ModTime() }

// Columns are the columns of the file's widest row, named by the header where it reaches.
func (f *File) Columns() []Column {
	f.mu.Lock()
	defer f.mu.Unlock()
	header := f.header
	if f.content != nil {
		header = [][]byte{}
		for _, name := range slices.Concat(f.content.Names, f.index.names) {
			header = append(header, []byte(name))
		}
	}
	names := columnNames(header, len(f.index.kinds))
	out := make([]Column, len(names))
	for i, name := range names {
		out[i].Name = name
		if f.index.seen[i] {
			out[i].Kind = f.index.kinds[i].kind()
		}
		if f.content != nil && i < len(f.content.Kinds) {
			out[i].Kind = f.content.Kinds[i]
		}
	}
	return out
}

// Stats is how far the file has been read, and what was found.
func (f *File) Stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := &f.index
	fields, read := f.fields, x.read
	if f.content != nil {
		// What is read may be more than the file is long.
		fields, read = len(x.kinds), int64(float64(x.read)/float64(max(1, f.end))*float64(f.stat.Size()))
	}
	return Stats{
		Found: x.found, LeftOut: x.leftOut, Size: f.stat.Size(), Read: read, Rows: x.rows, Done: x.done, Err: x.err, Fields: fields,
		Short: x.short, Long: x.long, Unreadable: x.unreadable, Problems: slices.Concat(x.problems[:]...),
	}
}

// Wait returns once the file has been read to its end, or could not be.
func (f *File) Wait(ctx context.Context) error {
	select {
	case <-f.indexed:
		return f.index.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
