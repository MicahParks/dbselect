package datacompare

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// batchRows and batchBytes bound the rows a side reads ahead in one batch, and ahead how many batches it does.
	batchRows  = 512
	batchBytes = 1 << 20
	ahead      = 3
)

// Kind is what a sync would do to the target's row.
type Kind int

const (
	Insert Kind = iota
	Update
	Delete
	kinds = 3
)

func (k Kind) String() string {
	return [kinds]string{"insert", "update", "delete"}[k]
}

// batch is rows read ahead, their values in one run of bytes.
type batch struct {
	width int
	buf   []byte
	// ends is where each value ends in buf, below zero for NULL.
	ends []int
	// numbers and malformed are a file's rows', a WrittenRow's.
	numbers   []uint64
	malformed []string
	edits     []*engine.RowEdit
}

func (b *batch) clear() {
	b.buf, b.ends, b.numbers, b.malformed, b.edits = b.buf[:0], b.ends[:0], b.numbers[:0], b.malformed[:0], b.edits[:0]
}

func (b *batch) add(values [][]byte) {
	for _, v := range values {
		if v == nil {
			b.ends = append(b.ends, -1-len(b.buf))
			continue
		}
		b.buf = append(b.buf, v...)
		b.ends = append(b.ends, len(b.buf))
	}
}

func (b *batch) rows() int { return len(b.ends) / b.width }

func (b *batch) full() bool { return b.rows() >= batchRows || len(b.buf) >= batchBytes }

// row points values at the ith row's, and beside at those after them.
func (b *batch) row(i int, values, beside [][]byte) {
	start := 0
	if at := i * b.width; at > 0 {
		if start = b.ends[at-1]; start < 0 {
			start = -1 - start
		}
	}
	for j := range b.width {
		value, end := []byte(nil), b.ends[i*b.width+j]
		if end >= 0 {
			if b.buf == nil {
				b.buf = []byte{}
			}
			value = b.buf[start:end:end]
			start = end
		}
		if j < len(values) {
			values[j] = value
		} else {
			beside[j-len(values)] = value
		}
	}
}

// KeyError is a pair whose key does not name one row on a side, or whose rows a side sorts in another order.
type KeyError struct {
	Columns []string
	// Side is "source" or "target".
	Side   string
	Reason string
}

func (e *KeyError) Error() string {
	return fmt.Sprintf("%s in the %s: %s", strings.Join(e.Columns, ", "), e.Side, e.Reason)
}

// row is one row of a side, its values in the batch it was read in.
type row struct {
	values [][]byte
	// beside are the target's values that are not compared, those of Table.beside and then of its later.
	beside [][]byte
	// key is the row's as the target's columns keep it.
	key [][]byte
	// again is a row whose key is the one before it's.
	again bool
	batch *batch
	at    int
}

// side reads one side's rows in the key's order.
type side struct {
	table  *Table
	source bool
	out    chan *batch
	free   chan *batch
	// err is the read's own error, set before out closes.
	err error
	// batch is what is read from, and at the place in it of the row read last.
	batch *batch
	at    int
	// row is the side's row, and ahead the one after it, whose batch is nil past the last.
	*row
	ahead *row
	begun bool
	read  uint64
	// repeats lets a key stand for several rows, and aside is given a row whose key names none.
	repeats bool
	aside   func(s Skip, r *row) error
	// fresh are the new rows of an edited file that have no key yet.
	fresh      []*freshRow
	freshBytes int
	// given are they by their values, to find one the table was given since.
	given map[string][]*freshRow
	// left are the places that a default fills in any of them.
	left []bool
}

func (t *Table) open(ctx context.Context, wg *crash.WaitGroup, from Side, reader engine.DataReader, source bool) *side {
	n, width := len(t.compared), len(t.compared)
	if !source {
		width += len(t.beside) + len(t.later)
	}
	slot := func() *row {
		values := make([][]byte, width)
		return &row{values: values[:n:n], beside: values[n:], key: make([][]byte, len(t.keys))}
	}
	s := &side{
		table: t, source: source,
		out: make(chan *batch, ahead), free: make(chan *batch, ahead+3),
		row: slot(), ahead: slot(),
	}
	take := func() *batch {
		select {
		case b := <-s.free:
			b.clear()
			return b
		default:
			return &batch{width: width}
		}
	}
	wg.Go(func() {
		defer close(s.out)
		defer crash.Caught(&s.err)
		b := take()
		send := func() error {
			select {
			case s.out <- b:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		full := func() error {
			if !b.full() {
				return nil
			}
			if err := send(); err != nil {
				return err
			}
			b = take()
			return nil
		}
		if w, ok := reader.(engine.WrittenReader); ok {
			s.err = t.readWritten(ctx, w, func(r engine.WrittenRow) error {
				b.add(r.Values)
				b.numbers, b.malformed, b.edits = append(b.numbers, r.Number), append(b.malformed, r.Malformed), append(b.edits, r.Edit)
				return full()
			})
		} else {
			st, columns := t.read(from, source, t.keys, "")
			s.err = reader.ReadData(ctx, st, columns, func(values [][]byte) error {
				if !taken(columns, values) {
					return nil
				}
				b.add(values)
				return full()
			})
		}
		if s.err == nil && b.rows() > 0 {
			s.err = send()
		}
	})
	return s
}

// taken gives each value its column's As, and is false for a row one leaves out.
func taken(columns []engine.DataColumn, values [][]byte) bool {
	for i := range columns {
		if as := columns[i].As; as != nil {
			var ok bool
			if values[i], ok = as(values[i]); !ok {
				return false
			}
		}
	}
	return true
}

func (s *side) name() string {
	if s.source {
		return "source"
	}
	return "target"
}

// next moves to the side's next row, and is false after its last. A read that stopped early is an error, never an
// end.
func (s *side) next() (bool, error) {
	if !s.begun {
		if err := s.fetch(); err != nil {
			return false, err
		}
	}
	was := s.row.batch
	s.row, s.ahead = s.ahead, s.row
	s.begun = true
	if s.row.batch == nil {
		s.ahead.batch = nil
		return false, nil
	}
	s.release(was)
	s.read++
	return true, s.fetch()
}

// release lets a batch be used again once neither row is of it.
func (s *side) release(b *batch) {
	if b == nil || b == s.batch || b == s.row.batch {
		return
	}
	select {
	case s.free <- b:
	default:
	}
}

// fetch reads the row ahead.
func (s *side) fetch() error {
	for {
		if s.batch == nil || s.at+1 >= s.batch.rows() {
			b, ok := <-s.out
			was := s.batch
			s.batch, s.at = b, -1
			s.release(was)
			if !ok {
				s.ahead.batch = nil
				if s.err != nil {
					return fmt.Errorf("the %s: %w", s.name(), crash.Rethrown(s.err))
				}
				return nil
			}
		}
		s.at++
		s.ahead.batch, s.ahead.at = s.batch, s.at
		s.batch.row(s.at, s.ahead.values, s.ahead.beside)
		ok, err := s.readKey()
		if ok || err != nil {
			return err
		}
	}
}

// readKey reads the key of the row ahead, and is false for a row it has set aside.
func (s *side) readKey() (bool, error) {
	order := 0
	for i, k := range s.table.keys {
		c := s.table.column(k)
		value, conv := s.ahead.values[k], &c.key.target
		if s.source {
			conv = &c.key.source
		}
		if s.source && s.ahead.edit() != nil && c.key.nothing(value) {
			return false, s.keyless(k)
		}
		if c.key.null(value) || (s.source && c.key.nothing(value)) {
			if s.aside != nil {
				return false, s.aside(s.skip(k, "it has no value there, and the key names its row"), s.ahead)
			}
			return false, s.keyError("some rows are NULL there, and a NULL names no row")
		}
		var ok bool
		if s.ahead.key[i], _, ok = conv.convert(s.ahead.key[i][:0], value); !ok {
			if s.source && s.ahead.edit() != nil {
				return false, s.keyless(k)
			}
			if s.aside != nil {
				return false, s.aside(s.skip(k, "it is not "+names[c.Target.Type.Kind]), s.ahead)
			}
			return false, s.keyError(fmt.Sprintf("%q is not %s", cut(string(value), 80), names[c.Target.Type.Kind]))
		}
		if order == 0 && s.begun {
			order = c.compareKeys(s.key[i], s.ahead.key[i])
		}
	}
	s.ahead.again = s.begun && order == 0
	switch {
	case s.ahead.again && !s.repeats:
		return false, s.keyError(fmt.Sprintf("more than one row has %s, so the columns do not name one row", s.shown()))
	case order > 0:
		return false, s.keyError(fmt.Sprintf("the database does not sort %s where the other side would, so the two cannot be read side by side", s.shown()))
	}
	return true, nil
}

// skip is the row ahead with the value at place i that keeps it from being compared.
func (s *side) skip(i int, why string) Skip {
	r := s.ahead
	c := s.table.column(i)
	column, name := c.Target, c.Target.Name
	if s.source {
		column = c.Source
	}
	out := Skip{Number: r.number(), Column: name, Reason: why, Key: true}
	out.Value = s.table.value(column, r.values[i])
	return out
}

// number is the row's place in its file, zero in a database.
func (r *row) number() uint64 {
	if r.batch == nil || r.batch.numbers == nil {
		return 0
	}
	return r.batch.numbers[r.at]
}

func (r *row) malformed() string {
	if r.batch.malformed == nil {
		return ""
	}
	return r.batch.malformed[r.at]
}

func (s *side) shown() string {
	values := make([]string, len(s.table.keys))
	for i, k := range s.table.keys {
		c := s.table.column(k).Target
		if s.source {
			c = s.table.column(k).Source
		}
		values[i] = showText(c, s.ahead.values[k], 80)
	}
	return strings.Join(values, ", ")
}

func (s *side) keyError(reason string) error {
	columns := make([]string, len(s.table.keys))
	for i, k := range s.table.keys {
		c := s.table.column(k).Target
		if s.source {
			c = s.table.column(k).Source
		}
		columns[i] = c.Name
	}
	return &KeyError{Columns: columns, Side: s.name(), Reason: reason}
}

// diff is a row the sides do not share, its values the merge's own until the next.
type diff struct {
	kind Kind
	// source and target are the row's values on the sides that have it, a value a column compared.
	source, target [][]byte
	// changed are the places of the values that differ, in an Update.
	changed []int
	// number is the row's place in the source's file, zero where it has none.
	number uint64
	// formulas are the places of the values that differ which a formula of the file's computes.
	formulas []int
	// fresh is a row numbered here, which another of the same values is not.
	fresh bool
	// rekeyed is an Update of the key itself, whose values on the two sides the target's database takes for one.
	rekeyed bool
}

// merged is what a merge counted.
type merged struct {
	same uint64
	// rounded counts, for each column compared, the values the target's column keeps less of.
	rounded []uint64
	// source and target are the rows read.
	source, target uint64
	edits          Edits
}

// asides are given what a compare with a file compares with nothing.
type asides struct {
	skip   func(s Skip, r *row) error
	repeat func(r Repeat) error
	// again is given every row of a repeated key, where it is set, before repeat is given the key.
	again func(source bool, r *row) error
}

var ignored = &asides{skip: func(Skip, *row) error { return nil }, repeat: func(Repeat) error { return nil }}

// again reports a row after this one of the same key.
func (s *side) again() bool { return s.ahead.batch != nil && s.ahead.again }

// gather reads every row of the side's key, and lists the first.
func (s *side) gather(rows *[]RepeatedRow, each func(source bool, r *row) error) (n uint64, more bool, err error) {
	for {
		if each != nil {
			if err := each(s.source, s.row); err != nil {
				return n, false, err
			}
		}
		if n++; len(*rows) < repeatedRows {
			*rows = append(*rows, RepeatedRow{Number: s.number(), Values: s.table.values(s.source, s.values)})
		}
		again := s.again()
		if more, err = s.next(); err != nil || !again {
			return n, more, err
		}
	}
}

// unheld is why a file's row is not compared, and false where it is.
func (t *Table) unheld(r *row, scratch *[]byte) (Skip, bool) {
	if why := r.malformed(); why != "" {
		return Skip{Number: r.number(), Reason: why}, true
	}
	for i, v := range r.values {
		if c := t.column(i); !c.pair.holds(v, scratch) {
			return Skip{Number: r.number(), Column: c.Target.Name, Value: t.value(c.Source, v), Reason: "it is not " + names[c.Target.Type.Kind]}, true
		}
	}
	return Skip{}, false
}

// merge reads both sides of the pair to their end and hands on each row they do not share, in the key's order. Where
// the source is a file, a key more than one row has and a value the target cannot hold do not end it: aside is given
// them, and the target's rows of their keys are no difference.
func (t *Table) merge(ctx context.Context, p *Plan, source, target engine.DataReader, progress func(source, target uint64), aside *asides, on func(d *diff) error) (merged, error) {
	m := merged{rounded: make([]uint64, len(t.compared)), edits: Edits{ByExcel: make([]uint64, len(t.compared)), Moved: make([]uint64, len(t.compared))}}
	edited := t.Exported != nil
	high := &numbers{}
	// The readers are used again: both have let go of them before merge returns.
	ctx, stop := context.WithCancel(ctx)
	var wg crash.WaitGroup
	defer wg.Wait()
	defer stop()
	src := t.open(ctx, &wg, p.Source, source, true)
	dst := t.open(ctx, &wg, p.Target, target, false)
	file := p.Source.written() != nil
	if file {
		if aside == nil {
			aside = ignored
		}
		src.repeats, dst.repeats, src.aside = true, true, aside.skip
		if progress != nil {
			// The first row waits for the whole file to be sorted.
			progress(0, 0)
		}
	}

	var a, b []byte
	d := &diff{}
	more, err := src.next()
	if err != nil {
		return m, errors.Join(err, ctx.Err())
	}
	left, err := dst.next()
	if err != nil {
		return m, errors.Join(err, ctx.Err())
	}
	for more || left {
		if n := src.read + dst.read; progress != nil && n%batchRows < 2 {
			progress(src.read, dst.read)
		}
		if edited && len(src.fresh) > 0 {
			high.see(src, more)
			high.see(dst, left)
		}
		order := 0
		switch {
		case !left:
			order = -1
		case !more:
			order = 1
		default:
			for i, k := range t.keys {
				if order = t.column(k).compareKeys(src.key[i], dst.key[i]); order != 0 {
					break
				}
			}
		}
		if file && (order <= 0 && src.again() || order >= 0 && dst.again()) {
			var repeat Repeat
			if order <= 0 {
				if repeat.SourceRows, more, err = src.gather(&repeat.Source, aside.again); err != nil {
					return m, err
				}
			}
			if order >= 0 {
				if repeat.TargetRows, left, err = dst.gather(&repeat.Target, aside.again); err != nil {
					return m, err
				}
			}
			if err := aside.repeat(repeat); err != nil {
				return m, err
			}
			continue
		}
		if edited {
			var skip Skip
			var found verdict
			switch {
			case order > 0:
				m.edits.Beyond++
				if err := src.met(dst.row); err != nil {
					return m, err
				}
			case order < 0:
				found, skip = t.weigh(src.row, nil, nil, d, &m, &a, &b)
			default:
				found, skip = t.weigh(src.row, dst.values, dst.beside, d, &m, &a, &b)
			}
			switch found {
			case differs:
				err = on(d)
			case setAside:
				err = aside.skip(skip, src.row)
			}
			if err != nil {
				return m, err
			}
			if order <= 0 {
				if more, err = src.next(); err != nil {
					return m, err
				}
			}
			if order >= 0 {
				if left, err = dst.next(); err != nil {
					return m, err
				}
			}
			continue
		}
		if file && order <= 0 {
			skip, ok := t.unheld(src.row, &a)
			if !ok && order < 0 {
				skip, ok = t.rounded(src.row, nil)
			}
			if ok {
				if err := aside.skip(skip, src.row); err != nil {
					return m, err
				}
				if more, err = src.next(); err != nil {
					return m, err
				}
				if order == 0 {
					if left, err = dst.next(); err != nil {
						return m, err
					}
				}
				continue
			}
		}
		d.source, d.target, d.changed = nil, nil, d.changed[:0]
		set := false
		switch {
		case order < 0:
			d.kind, d.source, d.number = Insert, src.values, src.number()
			for i := range t.compared {
				if t.column(i).pair.rounds(src.values[i], &a) {
					m.rounded[i]++
				}
			}
		case order > 0:
			d.kind, d.target, d.number = Delete, dst.values, 0
		default:
			d.kind, d.source, d.target, d.number = Update, src.values, dst.values, src.number()
			for i := range t.compared {
				same, rounded := t.column(i).pair.same(src.values[i], dst.values[i], &a, &b)
				if !same && t.byExcel(i, src.values[i], dst.values[i]) {
					m.edits.ByExcel[i]++
					src.values[i] = asWritten(t.column(i).Target, dst.values[i])
					same, rounded = true, false
				}
				if rounded {
					m.rounded[i]++
				}
				if !same && !t.column(i).alike(t.rules[i], src.values[i], dst.values[i], &a, &b) {
					d.changed = append(d.changed, i)
				}
			}
			if len(d.changed) > 0 {
				skip, ok := t.rounded(src.row, d.changed)
				if ok {
					if err := aside.skip(skip, src.row); err != nil {
						return m, err
					}
				}
				set = ok
			}
		}
		if set {
			// It is no difference and not the same.
		} else if order == 0 && len(d.changed) == 0 {
			m.same++
		} else if err := on(d); err != nil {
			return m, err
		}
		if order <= 0 {
			if more, err = src.next(); err != nil {
				return m, err
			}
		}
		if order >= 0 {
			if left, err = dst.next(); err != nil {
				return m, err
			}
		}
	}
	if len(src.fresh) > 0 {
		counter, err := t.counter(ctx, p, target)
		if err != nil {
			return m, errors.Join(err, ctx.Err())
		}
		if err := t.number(src, high, counter, &m, aside, on, &a); err != nil {
			return m, err
		}
	}
	m.source, m.target = src.read, dst.read
	if progress != nil {
		progress(src.read, dst.read)
	}
	return m, nil
}
