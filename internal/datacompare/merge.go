package datacompare

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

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

// row points values at the ith row's.
func (b *batch) row(i int, values [][]byte) {
	start := 0
	if at := i * b.width; at > 0 {
		if start = b.ends[at-1]; start < 0 {
			start = -1 - start
		}
	}
	for j := range values {
		end := b.ends[i*b.width+j]
		if end < 0 {
			values[j] = nil
			continue
		}
		if b.buf == nil {
			b.buf = []byte{}
		}
		values[j] = b.buf[start:end:end]
		start = end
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

// side reads one side's rows in the key's order.
type side struct {
	table  *Table
	source bool
	out    chan *batch
	free   chan *batch
	// err is the read's own error, set before out closes.
	err  error
	cur  *batch
	at   int
	row  [][]byte
	read uint64
	// key is the row's key as the target's columns keep it, last the row's before it.
	key, last [][]byte
	begun     bool
	ended     bool
}

func (t *Table) open(ctx context.Context, wg *sync.WaitGroup, from Side, reader engine.DataReader, source bool) *side {
	s := &side{
		table: t, source: source,
		out: make(chan *batch, ahead), free: make(chan *batch, ahead+2),
		row: make([][]byte, len(t.compared)),
		key: make([][]byte, len(t.keys)), last: make([][]byte, len(t.keys)),
	}
	st, columns := t.read(from, source, t.keys)
	take := func() *batch {
		select {
		case b := <-s.free:
			b.buf, b.ends = b.buf[:0], b.ends[:0]
			return b
		default:
			return &batch{width: len(columns)}
		}
	}
	wg.Go(func() {
		defer close(s.out)
		b := take()
		send := func() error {
			select {
			case s.out <- b:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		s.err = reader.ReadData(ctx, st, columns, func(values [][]byte) error {
			if !taken(columns, values) {
				return nil
			}
			b.add(values)
			if !b.full() {
				return nil
			}
			if err := send(); err != nil {
				return err
			}
			b = take()
			return nil
		})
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
	if s.ended {
		return false, nil
	}
	if s.cur == nil || s.at+1 >= s.cur.rows() {
		if s.cur != nil {
			select {
			case s.free <- s.cur:
			default:
			}
		}
		b, ok := <-s.out
		if !ok {
			s.ended, s.cur = true, nil
			if s.err != nil {
				return false, fmt.Errorf("the %s: %w", s.name(), s.err)
			}
			return false, nil
		}
		s.cur, s.at = b, -1
	}
	s.at++
	s.cur.row(s.at, s.row)
	s.read++
	return true, s.readKey()
}

func (s *side) readKey() error {
	s.key, s.last = s.last, s.key
	order := 0
	for i, k := range s.table.keys {
		c := s.table.column(k)
		value, conv := s.row[k], &c.key.target
		if s.source {
			conv = &c.key.source
		}
		if c.key.null(value) {
			return s.keyError("some rows are NULL there, and a NULL names no row")
		}
		var ok bool
		if s.key[i], _, ok = conv.convert(s.key[i][:0], value); !ok {
			return s.keyError(fmt.Sprintf("%q is not %s", cut(string(value), 80), names[c.Target.Type.Kind]))
		}
		if order == 0 && s.begun {
			order = c.compareKeys(s.last[i], s.key[i])
		}
	}
	switch {
	case !s.begun:
		s.begun = true
	case order == 0:
		return s.keyError(fmt.Sprintf("more than one row has %s, so the columns do not name one row", s.shown()))
	case order > 0:
		return s.keyError(fmt.Sprintf("the database does not sort %s where the other side would, so the two cannot be read side by side", s.shown()))
	}
	return nil
}

func (s *side) shown() string {
	values := make([]string, len(s.table.keys))
	for i, k := range s.table.keys {
		c := s.table.column(k).Target
		if s.source {
			c = s.table.column(k).Source
		}
		values[i] = showText(c, s.row[k], 80)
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
}

// merged is what a merge counted.
type merged struct {
	same uint64
	// rounded counts, for each column compared, the values the target's column keeps less of.
	rounded []uint64
	// source and target are the rows read.
	source, target uint64
}

// merge reads both sides of the pair to their end and hands on each row they do not share, in the key's order.
func (t *Table) merge(ctx context.Context, p *Plan, source, target engine.DataReader, progress func(source, target uint64), on func(d *diff) error) (merged, error) {
	m := merged{rounded: make([]uint64, len(t.compared))}
	// The readers are used again: both have let go of them before merge returns.
	ctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop()
	src := t.open(ctx, &wg, p.Source, source, true)
	dst := t.open(ctx, &wg, p.Target, target, false)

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
		d.source, d.target, d.changed = nil, nil, d.changed[:0]
		switch {
		case order < 0:
			d.kind, d.source = Insert, src.row
			for i := range t.compared {
				if t.column(i).pair.rounds(src.row[i], &a) {
					m.rounded[i]++
				}
			}
		case order > 0:
			d.kind, d.target = Delete, dst.row
		default:
			d.kind, d.source, d.target = Update, src.row, dst.row
			for i := range t.compared {
				same, rounded := t.column(i).pair.same(src.row[i], dst.row[i], &a, &b)
				if rounded {
					m.rounded[i]++
				}
				if !same {
					d.changed = append(d.changed, i)
				}
			}
		}
		if order == 0 && len(d.changed) == 0 {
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
	m.source, m.target = src.read, dst.read
	if progress != nil {
		progress(src.read, dst.read)
	}
	return m, nil
}
