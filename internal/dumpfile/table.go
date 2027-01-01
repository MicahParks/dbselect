package dumpfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
)

// TableState is how much of a table's rows is read.
type TableState int

const (
	TableWhole TableState = iota
	TableReading
	TableNotReached
	// TableListed is an archive's, read when it is asked for.
	TableListed
	// TableCut is one the file ends in, and TableMissing one whose rows would come after that.
	TableCut
	TableMissing
	// TableNoRows is one the dump holds the structure of alone.
	TableNoRows
)

// CutError is a table that a dump cut short does not hold every row of.
type CutError struct {
	Table string
	Rows  int64
	// Missing is one none of whose rows are in the file.
	Missing bool
	// File is the one of a folder's or a tar's that its rows are in.
	File string
}

func (e *CutError) Error() string {
	switch {
	case e.File != "" && e.Missing:
		return fmt.Sprintf("the dump is cut short: it lacks %s, the file of the rows of %s", e.File, e.Table)
	case e.File != "":
		return fmt.Sprintf("the dump is cut short in %s, after row %d, where its file %s ends: its rows can be browsed, and nothing that needs every one of them is answered", e.Table, e.Rows, e.File)
	}
	if e.Missing {
		return fmt.Sprintf("the dump is cut short before the rows of %s", e.Table)
	}
	return fmt.Sprintf("the dump is cut short in %s, after row %d: its rows can be browsed, and nothing that needs every one of them is answered", e.Table, e.Rows)
}

// Table is a table of a dump. What is exported does not change once the table is listed, but for its key and its parts,
// which are read under the lock.
type Table struct {
	Database, Schema, Name string
	Columns                []Column
	PrimaryKey             []string
	Line                   int64
	// Partitioned is a PostgreSQL table whose rows are its Parts', and Inherits the tables one has rows for beside
	// its own.
	Partitioned bool
	Parts       []*Table
	Inherits    []string

	dump   *Dump
	place  int
	parent *Table
	// about is the table's comment, and notes its columns', by their places, which most dumps hold after the rows.
	about string
	notes map[int]string
	text  []string
	// foreign is one whose rows are on another server.
	foreign bool

	// What follows is under the dump's lock.

	// reached is a table whose rows the dump has a place for, started one of which some are read, settled one of which
	// all are, short one the file ends in, missing one it ends before, none one it holds no rows of, and finished one
	// that nothing more is read of.
	reached, started, settled, short, missing, none, finished bool
	err                                                       error
	odd                                                       int64
	stream                                                    stream
	extents                                                   []extent
	spacing                                                   int64
	count                                                     int64
	// longest is less than the longest row by the spacing at most.
	longest int64

	// lazy is an archive's: its rows are a stream of their own, read through once it is asked for. copied has the
	// rows of a COPY of the columns in copies, nil where it named none, and state is how they read.
	lazy, indexing, copied bool
	copies                 []string
	state                  *state
	// file is the one its rows are in, where that is not the dump's own, and member that file where it is there.
	file   string
	member *member
}

// empty is a table no dump holds rows for.
func (t *Table) empty() bool { return t.foreign || t.Partitioned && len(t.Parts) > 0 }

// takes is how many values each of a body's rows should have.
func (t *Table) takes(b *body) int {
	if b.columns != nil {
		return len(b.columns)
	}
	n := 0
	for _, c := range t.Columns {
		if !c.Generated || !b.copy {
			n++
		}
	}
	return n
}

// TableStatus is a table as far as it is read.
type TableStatus struct {
	*Table
	State TableState
	Rows  int64
	Err   error
	// File is the one of a folder's or a tar's that its rows are in.
	File string
	// Odd is how many of its rows have another number of values than it has columns.
	Odd int64
}

// status is called under the lock.
func (t *Table) status() TableStatus {
	out := TableStatus{Table: t, Rows: t.count, Err: t.err, Odd: t.odd, File: t.file}
	switch {
	case t.missing:
		out.State = TableMissing
	case t.short:
		out.State = TableCut
	case t.settled:
		out.State = TableWhole
	case t.lazy && !t.indexing:
		if out.State = TableListed; t.member != nil && t.dump.state == Stopped {
			out.State = TableNotReached
		}
	case t.started || t.lazy:
		out.State = TableReading
	case t.none || t.foreign:
		out.State = TableNoRows
	default:
		out.State = TableNotReached
	}
	if (t.none || t.foreign) && !t.started {
		out.State = TableNoRows
	}
	for p := t.parent; p != nil && t.count == 0 && out.State == TableWhole; p = p.parent {
		if p.started {
			// Its rows were dumped as its parent's.
			out.State = TableNoRows
		}
	}
	if t.Partitioned && len(t.Parts) > 0 {
		// What is least of its parts is what is true of all its rows.
		order := []TableState{TableNoRows, TableWhole, TableListed, TableNotReached, TableReading, TableMissing, TableCut}
		if !t.started {
			out.State = TableNoRows
		}
		for _, part := range t.Parts {
			s := part.status()
			out.Rows += s.Rows
			out.Odd += s.Odd
			if out.Err == nil {
				out.Err = s.Err
			}
			if slices.Index(order, s.State) > slices.Index(order, out.State) {
				out.State = s.State
			}
		}
	}
	return out
}

// ready reports a table whose rows are all known. It is called under the lock.
func (t *Table) ready() (bool, error) {
	if t.member == nil || t.dump.state != Stopped {
		t.dump.index(t)
	}
	if t.err != nil {
		return false, t.err
	}
	switch {
	case t.short:
		return false, &CutError{Table: t.Name, Rows: t.count, File: t.file}
	case t.missing:
		return false, &CutError{Table: t.Name, Missing: true, File: t.file}
	}
	for _, part := range t.Parts {
		if ok, err := part.ready(); !ok || err != nil {
			return false, err
		}
	}
	if len(t.Parts) > 0 && !t.started || t.settled || t.none || t.finished || t.foreign {
		return true, nil
	}
	return false, t.stopped()
}

// stopped is ErrStopped for one that a stopped read had yet to come to.
func (t *Table) stopped() error {
	if t.dump.state == Stopped && (!t.lazy || t.member != nil) {
		return ErrStopped
	}
	return nil
}

// Ready returns once every row of the table is known, or with the reason they are not.
func (t *Table) Ready(ctx context.Context) error {
	return t.dump.wait(ctx, t.ready)
}

// Reached returns once a table has rows up to one, every one it has, or as many as it will: it reports whether those
// are all.
func (t *Table) Reached(ctx context.Context, rows int64) (n int64, all bool, err error) {
	err = t.dump.wait(ctx, func() (bool, error) {
		ok, err := t.ready()
		s := t.status()
		n, all = s.Rows, ok
		var cut *CutError
		switch {
		case errors.As(err, &cut):
			all = true
			return true, nil
		case errors.Is(err, ErrStopped):
			if n > 0 {
				return true, nil
			}
			return false, err
		case err != nil && n > 0 && !errors.As(err, new(*ChangedError)):
			// Those before the row that can't be read.
			all = true
			return true, nil
		}
		return ok || n >= rows, err
	})
	return n, all, err
}

// Definition is the statements that make the table, as the dump has them, its secrets hidden.
func (t *Table) Definition() string {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	out := ""
	for i, text := range t.text {
		if i > 0 {
			out += "\n\n"
		}
		out += text
	}
	return out
}

// Rows are a read of a table's rows from one on.
type Rows struct {
	table  *Table
	ctx    *live
	raw    io.ReadCloser
	reader *reader
	// extents are the table's as the read began, and at the one the read is in, of which left are to come.
	extents []extent
	at      int
	left    int64
	// next is the number of the row Next moves to, from 0.
	next int64
	// parts are the tables whose rows follow, and inner the read of the first.
	parts []*Table
	inner *Rows
	outer []int

	raws   []Value
	values []Value
	// mapped is where each of the body's values goes, for the statement that named them.
	mapped    []int
	mappedFor *body
	extra     []Value
	short     bool
	err       error
	closed    bool
}

// Rows reads the table's rows that are known now, from one on, the first being 0, in the order the file has them.
func (t *Table) Rows(ctx context.Context, from int64) (*Rows, error) {
	d := t.dump
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, errClosed
	}
	extents := slices.Clone(t.extents)
	i := sort.Search(len(extents), func(i int) bool { return extents[i].first > from }) - 1
	r := (*Rows)(nil)
	if from < t.count && i >= 0 {
		r = d.unpark(t, &extents[i], from)
	}
	if r != nil {
		r.ctx.Context = ctx
	} else {
		r = &Rows{table: t, ctx: &live{Context: ctx}, parts: slices.Clone(t.Parts), values: make([]Value, len(t.Columns)), next: from}
	}
	r.extents = extents
	own := t.count
	d.mu.Unlock()
	if from >= own {
		return r, r.part(from - own)
	}
	if i < 0 {
		return nil, errors.New("the table's rows have no place in the file")
	}
	if e := &extents[i]; r.reader != nil && r.next >= e.first {
		r.at, r.left = i, e.first+e.rows-r.next
	} else if err := r.jump(i); err != nil {
		err = r.wrong(err)
		r.end()
		return nil, err
	} else {
		r.next = e.first
	}
	return r.forward(from)
}

// forward reads on to a row.
func (r *Rows) forward(from int64) (*Rows, error) {
	for r.next < from {
		if _, err := r.step(); err != nil {
			err = r.wrong(err)
			r.end()
			return nil, err
		}
	}
	return r, nil
}

// wrong is an error of a read, or what has happened to the file, which explains it better.
func (r *Rows) wrong(err error) error {
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	if changed := r.table.changed(); changed != nil {
		return changed
	}
	if errors.Is(err, errUnfinished) || errors.Is(err, io.EOF) {
		return errors.New("the file no longer holds the rows that were found in it")
	}
	return err
}

// near is how far the next rows may be for the read to go on to them through what is between.
const near = 1 << 20

// reaches reports that going on from here to a place is no longer than beginning again for it.
func (r *Rows) reaches(at int64) bool {
	here := r.reader.offset()
	return here <= at && r.table.stream.base(at)-here < near
}

// jump moves to an extent's first row.
func (r *Rows) jump(i int) error {
	e, between := &r.extents[i], r.left == 0
	r.at, r.left = i, e.rows
	if r.reader != nil && between {
		here := r.reader.offset()
		if e.start >= here && e.start-here < near || r.reader.rowStart == e.start && r.reader.body != nil {
			return nil
		}
	}
	s := (*scanner)(nil)
	if r.reader != nil && !r.table.stream.seeks() && r.reaches(e.start) {
		s = r.reader.scanner
	} else {
		if r.raw != nil {
			_ = r.raw.Close()
			r.raw, r.reader = nil, nil
		}
		raw, base, err := r.table.stream.open(r.ctx, e.start)
		if err != nil {
			return err
		}
		r.raw = raw
		s = newScanner(raw, base, longestRow)
	}
	if !s.skipTo(e.start) {
		if err := s.failed(); err != nil {
			return err
		}
		return errUnfinished
	}
	r.reader = newReader(s, r.table.dump.sql, *e.state)
	if e.body != nil {
		b := *e.body
		r.reader.body = &b
		s.limit = longestRow
	}
	return nil
}

// step reads the table's next own row, as the file has it.
func (r *Rows) step() ([]byte, error) {
	for r.left == 0 {
		if r.at+1 >= len(r.extents) {
			return nil, errUnfinished
		}
		if err := r.jump(r.at + 1); err != nil {
			return nil, err
		}
	}
	for {
		if r.reader.body != nil {
			row, more, err := r.reader.row()
			if err != nil {
				return nil, err
			}
			if more {
				r.next++
				r.left--
				return row, nil
			}
		}
		it, err := r.reader.next()
		if err != nil {
			return nil, err
		}
		switch it.kind {
		case itemEnd:
			return nil, errUnfinished
		case itemRows:
			d := r.table.dump
			d.mu.Lock()
			t := d.table(it.name, &r.reader.state)
			d.mu.Unlock()
			if t != r.table && !r.table.lazy {
				if err := r.pass(); err != nil {
					return nil, err
				}
			}
		}
	}
}

// pass reads past rows of another table's.
func (r *Rows) pass() error {
	for {
		if _, more, err := r.reader.row(); err != nil && !errors.Is(err, errLongRow) {
			return err
		} else if !more {
			return nil
		}
	}
}

// Next moves to the next row. It is false after the last, and where the rows can't be read on: Err says which.
func (r *Rows) Next(ctx context.Context) bool {
	if r.err != nil || r.closed {
		return false
	}
	if r.inner != nil {
		return r.nextPart(ctx)
	}
	if r.at >= len(r.extents) || r.left == 0 && r.at == len(r.extents)-1 {
		r.end()
		if r.err = r.table.changed(); r.err != nil {
			return false
		}
		if r.err = r.part(0); r.err != nil || r.inner == nil {
			return false
		}
		return r.nextPart(ctx)
	}
	row, err := r.step()
	if err != nil {
		if errors.Is(err, errLongRow) {
			err = fmt.Errorf("row %d: %w", r.next+1, err)
		}
		r.err = r.wrong(err)
		return false
	}
	// Every so often, a file cut and grown again, which reads as rows all the same.
	if r.next%(1<<16) == 0 {
		if r.err = r.table.changed(); r.err != nil {
			return false
		}
	}
	r.split(row)
	return true
}

// split reads a row's values into the table's columns.
func (r *Rows) split(row []byte) {
	b := r.reader.body
	wide := r.reader.wide()
	if wide {
		row = r.reader.decode(row)
	}
	switch {
	case b.blank:
		r.raws = r.raws[:0]
	case b.copy:
		if r.raws = r.raws[:0]; len(row) > 0 || r.table.takes(b) > 0 {
			r.raws = splitCopy(row, r.raws)
		}
	default:
		r.raws = splitInsert(row, r.table.dump.sql, r.reader.escapes, r.raws[:0])
	}
	if r.mappedFor != b || !b.copy && b.columns == nil {
		r.mapped, r.mappedFor = r.table.places(b, len(r.raws), r.mapped[:0]), b
	}
	for i := range r.values {
		r.values[i] = Value{Kind: Absent}
	}
	r.extra = r.extra[:0]
	r.short = len(r.raws) < len(r.mapped)
	for i, v := range r.raws {
		// A binary column's bytes are no text, though MySQL writes them as it does text.
		binary := i < len(r.mapped) && r.mapped[i] >= 0 && r.table.Columns[r.mapped[i]].Kind == KindBytes
		if v.Kind == Text && !wide && !binary {
			v.Data = r.reader.decode(v.Data)
		}
		if i < len(r.mapped) && r.mapped[i] >= 0 {
			at := r.mapped[i]
			if r.table.Columns[at].hidden && v.Kind != Null {
				v = Value{Kind: Concealed, Data: []byte(Hidden)}
			}
			r.values[at] = v
		} else if i >= len(r.mapped) {
			if v.Kind != Null && slices.ContainsFunc(r.table.Columns, Column.Hidden) {
				v = Value{Kind: Concealed, Data: []byte(Hidden)}
			}
			r.extra = append(r.extra, v)
		}
	}
}

// places are the columns a body's values go to, in order: below zero where the table has none of the name.
func (t *Table) places(b *body, fields int, out []int) []int {
	if b.columns != nil {
		for _, name := range b.columns {
			out = append(out, slices.IndexFunc(t.Columns, func(c Column) bool { return c.Name == valid([]byte(name)) }))
		}
		return out
	}
	loaded := 0
	for _, c := range t.Columns {
		if !c.Generated {
			loaded++
		}
	}
	for i, c := range t.Columns {
		// A COPY leaves generated columns out, and an INSERT that names none has a place for each.
		if c.Generated && (b.copy || fields == loaded) {
			continue
		}
		out = append(out, i)
	}
	return out
}

// part begins the read of the parts' rows from one on.
func (r *Rows) part(from int64) error {
	for len(r.parts) > 0 {
		t := r.parts[0]
		r.parts = r.parts[1:]
		t.dump.mu.Lock()
		n := t.status().Rows
		t.dump.mu.Unlock()
		if from >= n {
			from -= n
			continue
		}
		inner, err := t.Rows(r.ctx, from)
		if err != nil {
			return err
		}
		r.inner = inner
		r.outer = r.outer[:0]
		for _, c := range t.Columns {
			r.outer = append(r.outer, slices.IndexFunc(r.table.Columns, func(o Column) bool { return o.Name == c.Name }))
		}
		return nil
	}
	return nil
}

func (r *Rows) nextPart(ctx context.Context) bool {
	for r.inner != nil {
		if r.inner.Next(ctx) {
			for i := range r.values {
				r.values[i] = Value{Kind: Absent}
			}
			for i, v := range r.inner.values {
				if r.outer[i] >= 0 {
					r.values[r.outer[i]] = v
				}
			}
			r.extra, r.short = r.inner.extra, r.inner.short
			r.next++
			return true
		}
		if r.err = r.inner.err; r.err != nil {
			return false
		}
		r.inner.Close()
		r.inner = nil
		if r.err = r.part(0); r.err != nil {
			return false
		}
	}
	return false
}

// Values are the row's, one for each of the table's columns, and Extra those it has beyond them. They hold until Next.
func (r *Rows) Values() []Value { return r.values }
func (r *Rows) Extra() []Value  { return r.extra }

// Short reports a row of fewer values than the statement it is in names, or than its table takes.
func (r *Rows) Short() bool { return r.short }

// Apart reports that rows far from each other are read by several reads at once in less time than by one, which is so
// where none of them begins at the file's start.
func (t *Table) Apart() bool {
	if t.stream != nil && !t.stream.seeks() && !t.stream.apart() {
		return false
	}
	return !slices.ContainsFunc(t.Parts, func(part *Table) bool { return !part.Apart() })
}

// Number is the row's place in the table, from 1.
func (r *Rows) Number() int64 { return r.next }

func (r *Rows) Err() error { return r.err }

// maxParked is how many reads of a stream that can't be entered in its middle are kept where they ended.
const maxParked = 3

// Close ends the read. One of a compressed stream is kept for the page after it.
func (r *Rows) Close() {
	if r.closed {
		return
	}
	if r.inner != nil {
		r.inner.Close()
		r.inner = nil
	}
	d := r.table.dump
	if r.err == nil && !r.ctx.cut && r.reader != nil && r.raw != nil && !r.table.stream.seeks() && r.left > 0 {
		d.mu.Lock()
		if !d.closed {
			r.ctx.Context = d.ctx
			d.parked = append(d.parked, r)
			var old *Rows
			if len(d.parked) > maxParked {
				old = d.parked[0]
				d.parked = slices.Delete(d.parked, 0, 1)
			}
			d.mu.Unlock()
			if old != nil {
				old.end()
			}
			return
		}
		d.mu.Unlock()
	}
	r.end()
}

func (r *Rows) end() {
	if r.raw != nil {
		_ = r.raw.Close()
		r.raw = nil
	}
	r.reader = nil
	r.closed = r.inner == nil && len(r.parts) == 0
}

// unpark is a kept read of the table that a row, in the extent e, is sooner reached from than by another read. It is
// called under the lock.
func (d *Dump) unpark(t *Table, e *extent, from int64) *Rows {
	best, at := int64(math.MinInt64), -1
	for i, r := range d.parked {
		if r.table == t && r.next <= from && r.next > best && r.reader.err == nil && (r.next >= e.first || r.reaches(e.start)) {
			best, at = r.next, i
		}
	}
	if at < 0 {
		return nil
	}
	r := d.parked[at]
	d.parked = slices.Delete(d.parked, at, at+1)
	return r
}

// Longest is about the bytes of its longest row, and 0 where none is long.
func (t *Table) Longest() int64 {
	t.dump.mu.Lock()
	out, parts := t.longest, slices.Clone(t.Parts)
	t.dump.mu.Unlock()
	for _, part := range parts {
		out = max(out, part.Longest())
	}
	return out
}

// Spans are rows from which the table is read in up to n parts at once, in less time than in one, the first being 0. It
// has that alone where one read is as fast.
func (t *Table) Spans(n int) []int64 {
	t.dump.mu.Lock()
	extents := slices.Clone(t.extents)
	at, parts := t.count, slices.Clone(t.Parts)
	t.dump.mu.Unlock()
	out := []int64{0}
	if len(extents) > 0 && t.stream.spans() {
		end := extents[len(extents)-1].start
		every := max((end-extents[0].start)/int64(n), near)
		last, base := extents[0].start, t.stream.base(extents[0].start)
		for _, e := range extents {
			if e.start-last < every {
				continue
			}
			if from := t.stream.base(e.start); from > base {
				out, last, base = append(out, e.first), e.start, from
			}
		}
	}
	for _, part := range parts {
		for _, from := range part.Spans(n) {
			if at+from > out[len(out)-1] {
				out = append(out, at+from)
			}
		}
		at += part.Status().Rows
	}
	return out
}
