package files

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// matchBatch is how many bytes of rows a side of a match reads ahead at a time, and repeatedRows how many rows of a
	// repeated key are listed.
	matchBatch   = 1 << 20
	matchAhead   = 2
	repeatedRows = 20
)

// typedSource is a file whose columns have types: a dump, or a backup.
type typedSource interface {
	engine.WrittenSource
	inSchema() string
	// writtenKinds are what the values of a table's columns are, KindNone where they are compared as they are written.
	writtenKinds(ctx context.Context, table string, columns []string) ([]engine.DataType, error)
}

var (
	_ typedSource = (*dumpSchema)(nil)
	_ typedSource = (*backupSchema)(nil)
)

func (d *dumpSchema) inSchema() string { return d.schema }

func (d *dumpSchema) writtenKinds(ctx context.Context, table string, columns []string) ([]engine.DataType, error) {
	s, release := d.open()
	defer release()
	t := s.written(d.schema, table)
	if t == nil {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, d.schema, table)
	}
	types := d.typesOf(s, d.schema)
	named, err := types.DataTable(ctx, d.schema, t.Table.Name)
	if err != nil {
		return nil, err
	}
	out := make([]engine.DataType, len(columns))
	for i, name := range columns {
		at, err := t.place(name)
		if err != nil {
			return nil, err
		}
		out[i] = writtenKind(named.Columns[at].Type)
	}
	return out, nil
}

// writtenKind is how a column's values are read to be compared, whatever its own type would keep of them.
func writtenKind(of engine.DataType) engine.DataType {
	switch of.Kind {
	case engine.KindOwn, engine.KindNone:
		return engine.DataType{}
	case engine.KindText:
		return engine.DataType{Kind: engine.KindText, Padded: of.Padded}
	case engine.KindTime, engine.KindTimestamp, engine.KindInstant:
		// Every digit is told apart.
		return engine.DataType{Kind: of.Kind, Fraction: 9}
	case engine.KindNumber:
		return engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}
	}
	return engine.DataType{Kind: of.Kind, Bits: of.Bits}
}

// matcher compares a table of a dump or a backup with one of any file, by reading both in the order of a key. The values
// of a column whose type a side says are compared as that type's, so 1.50 is 1.5.
type matcher struct {
	engine.WrittenMatch
	pairs []csvfile.Pair
	// reads are a pair's values in the one form of their type, nil where there is none.
	reads []*datacompare.Values
}

// matchedRow is a row read ahead, and the bytes it is sorted by.
type matchedRow struct {
	engine.WrittenRow
	key []byte
}

func match(ctx context.Context, own engine.WrittenSource, table string, other engine.WrittenSource, theirs string, how engine.WrittenMatch, progress func(done float64)) (*engine.WrittenMatched, error) {
	if len(how.Columns) == 0 {
		return nil, errors.New("no column is compared")
	}
	m := &matcher{WrittenMatch: how, reads: make([]*datacompare.Values, len(how.Columns))}
	var columns [2][]string
	for i, p := range how.Columns {
		if (p.Numbers != nil || p.Dates != nil) && (len(how.Key) == 0 || slices.Contains(how.Key, i)) {
			return nil, errors.New("a column that names a row is compared as it is written, not within a distance")
		}
		m.pairs = append(m.pairs, csvfile.Pair{Numbers: p.Numbers, Dates: p.Dates, FoldCase: p.IgnoreCase, TrimSpace: p.TrimSpace})
		columns[0], columns[1] = append(columns[0], p.Own), append(columns[1], p.Other)
	}
	sides := []struct {
		db           engine.WrittenSource
		table, where string
	}{{own, table, how.Where}, {other, theirs, how.TheirWhere}}
	var kinds [2][]engine.DataType
	total := 0.0
	for i, side := range sides {
		t, err := side.db.DataTable(ctx, "", side.table)
		if d, ok := side.db.(typedSource); ok {
			if t, err = d.DataTable(ctx, d.inSchema(), side.table); err == nil {
				kinds[i], err = d.writtenKinds(ctx, side.table, columns[i])
			}
		}
		if err != nil {
			return nil, err
		}
		total += max(t.Rows, 0)
	}
	for i := range m.reads {
		m.reads[i] = readsOf(kinds, i)
	}

	ctx, stop := context.WithCancel(ctx)
	var wg crash.WaitGroup
	defer wg.Wait()
	defer stop()
	var streams [2]*matchStream
	for i, side := range sides {
		reader, err := side.db.DataReader(ctx, false)
		if err != nil {
			return nil, err
		}
		s := &matchStream{rows: make(chan []matchedRow, matchAhead)}
		streams[i] = s
		wg.Go(func() {
			defer reader.Close()
			defer close(s.rows)
			defer crash.Caught(&s.err)
			s.err = m.stream(ctx, reader.(engine.WrittenReader), side.table, side.where, columns[i], s.rows)
		})
	}
	out := &engine.WrittenMatched{}
	read := 0
	step := func(rows int) {
		if was := read; progress != nil && total > 0 {
			if read += rows; was/4096 != read/4096 {
				progress(min(float64(read)/total, 1))
			}
		}
	}
	for _, s := range streams {
		if err := s.next(); err != nil {
			return nil, err
		}
	}
	for streams[0].at != nil || streams[1].at != nil {
		order := 0
		switch {
		case streams[1].at == nil:
			order = -1
		case streams[0].at == nil:
			order = 1
		default:
			order = bytes.Compare(streams[0].at.key, streams[1].at.key)
		}
		var found [2]alike
		for i, s := range streams {
			if order <= 0 && i == 0 || order >= 0 && i == 1 {
				var err error
				if found[i], err = s.group(m.kept()); err != nil {
					return nil, err
				}
				step(found[i].rows)
			}
		}
		if err := m.judge(out, found[0], found[1]); err != nil {
			return nil, err
		}
	}
	return out, ctx.Err()
}

// readsOf is how a pair's values are read: by the type one side says, or both where they are alike.
func readsOf(kinds [2][]engine.DataType, i int) *datacompare.Values {
	var of engine.DataType
	switch a, b := kinds[0], kinds[1]; {
	case a == nil && b != nil:
		of = b[i]
	case b == nil && a != nil:
		of = a[i]
	case a != nil && a[i].Kind == b[i].Kind:
		of = a[i]
		of.Bits, of.Padded = min(a[i].Bits, b[i].Bits), a[i].Padded || b[i].Padded
	}
	if of.Kind == engine.KindNone {
		return nil
	}
	return datacompare.ValuesOf(engine.DataType{Kind: engine.KindWritten}, of)
}

// form appends a value as it is compared.
func (m *matcher) form(out, v []byte, i int) []byte {
	if v == nil {
		return append(out, 0)
	}
	if m.reads[i] != nil {
		if kept, _, ok := m.reads[i].Kept(nil, v); ok {
			v = kept
		}
	}
	v = m.pairs[i].Normal(v)
	return append(binary.AppendUvarint(append(out, 1), uint64(len(v))), v...)
}

func (m *matcher) equal(a, b []byte, i int) bool {
	if p := m.pairs[i]; p.Numbers != nil || p.Dates != nil {
		return p.Equal(a, b)
	}
	return bytes.Equal(m.form(nil, a, i), m.form(nil, b, i))
}

// key appends the bytes of the columns that name a row, every column's where none do.
func (m *matcher) key(out []byte, values [][]byte) []byte {
	if len(m.Key) == 0 {
		for i, v := range values {
			out = m.form(out, v, i)
		}
		return out
	}
	for _, k := range m.Key {
		out = m.form(out, values[k], k)
	}
	return out
}

type matchStream struct {
	rows  chan []matchedRow
	err   error
	batch []matchedRow
	// at is the row the stream stands at, nil past the last.
	at *matchedRow
}

func (m *matcher) stream(ctx context.Context, from engine.WrittenReader, table, where string, columns []string, rows chan<- []matchedRow) error {
	var batch []matchedRow
	size := 0
	send := func() error {
		select {
		case rows <- batch:
			batch, size = nil, 0
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	err := from.ReadWritten(ctx, table, where, columns, m.key, func(r engine.WrittenRow) error {
		kept := matchedRow{WrittenRow: r, key: m.key(nil, r.Values)}
		kept.Values, kept.Missing = engine.CloneValues(r.Values), slices.Clone(r.Missing)
		batch = append(batch, kept)
		size += 64 + 2*len(kept.key)
		for _, v := range r.Values {
			size += 24 + len(v)
		}
		if size < matchBatch {
			return nil
		}
		return send()
	})
	if err == nil && len(batch) > 0 {
		err = send()
	}
	return err
}

func (s *matchStream) next() error {
	if len(s.batch) == 0 {
		var ok bool
		if s.batch, ok = <-s.rows; !ok {
			s.at = nil
			return crash.Rethrown(s.err)
		}
	}
	s.at, s.batch = &s.batch[0], s.batch[1:]
	return nil
}

// alike are a side's rows of one key: how many there are, and the first of them.
type alike struct {
	rows int
	kept []engine.WrittenRow
}

// kept is how many rows of one key are held: every one where each is handed on.
func (m *matcher) kept() int {
	if m.Each != nil && len(m.Key) > 0 {
		return -1
	}
	return repeatedRows
}

func (s *matchStream) group(most int) (alike, error) {
	key := s.at.key
	var out alike
	for s.at != nil && bytes.Equal(s.at.key, key) {
		if out.rows++; most < 0 || len(out.kept) < most {
			out.kept = append(out.kept, s.at.WrittenRow)
		}
		if err := s.next(); err != nil {
			return out, err
		}
	}
	return out, nil
}

// judge says what the rows of one key are to each other.
func (m *matcher) judge(out *engine.WrittenMatched, a, b alike) error {
	add := func(list *[]engine.WrittenDifference, count *uint64, d engine.WrittenDifference) error {
		*count += d.Times
		if m.Each != nil {
			return m.Each(d)
		}
		if len(*list) < m.Shown {
			*list = append(*list, d)
		}
		return nil
	}
	switch {
	case len(m.Key) == 0:
		out.Same += uint64(min(a.rows, b.rows))
		if a.rows > b.rows {
			return add(&out.Own, &out.OnlyOwn, engine.WrittenDifference{Own: &a.kept[min(b.rows, len(a.kept)-1)], Times: uint64(a.rows - b.rows)})
		} else if b.rows > a.rows {
			return add(&out.Other, &out.OnlyOther, engine.WrittenDifference{Other: &b.kept[min(a.rows, len(b.kept)-1)], Times: uint64(b.rows - a.rows)})
		}
		return nil
	case a.rows > 1 || b.rows > 1:
		out.Repeated++
		if m.Each == nil {
			if len(out.Repeats) < m.Shown {
				out.Repeats = append(out.Repeats, engine.WrittenRepeat{Own: a.kept, Other: b.kept, OwnRows: uint64(a.rows), OtherRows: uint64(b.rows)})
			}
			return nil
		}
		for i := range a.kept {
			if err := m.Each(engine.WrittenDifference{Own: &a.kept[i], Times: 1, Repeated: true}); err != nil {
				return err
			}
		}
		for i := range b.kept {
			if err := m.Each(engine.WrittenDifference{Other: &b.kept[i], Times: 1, Repeated: true}); err != nil {
				return err
			}
		}
		return nil
	case b.rows == 0:
		return add(&out.Own, &out.OnlyOwn, engine.WrittenDifference{Own: &a.kept[0], Times: 1})
	case a.rows == 0:
		return add(&out.Other, &out.OnlyOther, engine.WrittenDifference{Other: &b.kept[0], Times: 1})
	}
	d := engine.WrittenDifference{Own: &a.kept[0], Other: &b.kept[0], Times: 1}
	for i := range m.Columns {
		if slices.Contains(d.Own.Missing, i) != slices.Contains(d.Other.Missing, i) || !m.equal(d.Own.Values[i], d.Other.Values[i], i) {
			d.Changed = append(d.Changed, i)
		}
	}
	if len(d.Changed) == 0 {
		out.Same++
		return nil
	}
	return add(&out.Differ, &out.Different, d)
}
