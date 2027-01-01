package datacompare

import (
	"context"
	"encoding/binary"
	"math"
	"strconv"
	"sync"

	"github.com/MicahParks/dbselect/internal/engine"
)

// readWritten reads a file's rows as the target's columns sort them, those no key names before the others.
func (t *Table) readWritten(ctx context.Context, from engine.WrittenReader, row func(r engine.WrittenRow) error) error {
	columns := make([]string, len(t.compared))
	for i := range t.compared {
		columns[i] = t.column(i).Source.Name
	}
	sorted := t.sortedBy(true)
	key := func(out []byte, values [][]byte) []byte {
		return sorted(out, func(k int) []byte { return values[k] })
	}
	if t.Exported != nil {
		return t.readEdited(ctx, from, key, row)
	}
	return from.ReadWritten(ctx, t.Source.Name, t.SourceWhere, columns, key, row)
}

// sortedBy appends the bytes by which a side's rows sort as compareKeys compares their keys, those no key names before
// the others. value is the row's at a place in compared.
func (t *Table) sortedBy(source bool) func(out []byte, value func(k int) []byte) []byte {
	scratch := sync.Pool{New: func() any { return new([]byte) }}
	return func(out []byte, value func(k int) []byte) []byte {
		buf := scratch.Get().(*[]byte)
		defer scratch.Put(buf)
		start := len(out)
		out = append(out, 1)
		for _, k := range t.keys {
			c := t.column(k)
			conv := &c.key.target
			if source {
				conv = &c.key.source
			}
			var ok bool
			if v := value(k); !c.key.nothing(v) {
				*buf, _, ok = conv.convert((*buf)[:0], v)
			}
			if !ok {
				return append(out[:start], 0)
			}
			out = appendOrdered(out, c.Target.Type.Kind, *buf)
		}
		return out
	}
}

// appendOrdered appends a value of a key as convert writes it, so that keys compare by their bytes as compareKeys
// compares their values. None is the beginning of another.
func appendOrdered(out []byte, kind engine.DataKind, v []byte) []byte {
	switch kind {
	case engine.KindNumber:
		negative := v[0] == '-'
		if negative {
			v = v[1:]
		}
		start := len(out)
		whole := 0
		for whole < len(v) && v[whole] != '.' {
			whole++
		}
		out = binary.BigEndian.AppendUint32(append(out, 1), uint32(whole))
		out = append(append(out, v[:whole]...), v[min(whole+1, len(v)):]...)
		out = append(out, 0)
		if negative {
			for i := start; i < len(out); i++ {
				out[i] = ^out[i]
			}
			// The complement of the mark, past every other, is below a positive's here.
			out[start] = 0
		}
		return out
	case engine.KindFloat:
		f, _ := strconv.ParseFloat(string(v), 64)
		if math.IsNaN(f) {
			return append(out, 0xFF)
		}
		n := math.Float64bits(f)
		if n>>63 == 1 {
			n = ^n
		} else {
			n |= 1 << 63
		}
		return binary.BigEndian.AppendUint64(append(out, 0), n)
	}
	for _, c := range v {
		if out = append(out, c); c == 0 {
			out = append(out, 0xFF)
		}
	}
	return append(out, 0, 0)
}

// how is how the pair's files are compared with each other.
func (t *Table) how() engine.WrittenMatch {
	how := engine.WrittenMatch{Where: t.SourceWhere, TheirWhere: t.TargetWhere, Shown: ShownRows}
	for i, rule := range t.rules {
		c := t.column(i)
		how.Columns = append(how.Columns, engine.WrittenPair{
			Own: c.Source.Name, Other: c.Target.Name, Numbers: rule.Numbers, Dates: rule.Dates, IgnoreCase: rule.IgnoreCase, TrimSpace: rule.TrimSpace,
		})
	}
	if !t.whole {
		how.Key = t.keys
	}
	return how
}

// match compares two files by what their format finds, with no sort of either.
func (out *Result) match(ctx context.Context, r *TableResult, progress func(done float64)) error {
	t, how := r.Table, r.Table.how()
	var mu sync.Mutex
	found, err := out.Plan.Source.written().MatchWritten(ctx, t.Source.Name, out.Plan.Target.written(), t.Target.Name, how, func(done float64) {
		mu.Lock()
		defer mu.Unlock()
		progress(done)
	})
	if err != nil {
		return err
	}
	r.Same, r.Repeated = found.Same, found.Repeated
	r.Rounded = make([]uint64, len(t.compared))
	for kind, of := range [kinds]struct {
		count uint64
		rows  []engine.WrittenDifference
	}{Insert: {found.OnlyOwn, found.Own}, Update: {found.Different, found.Differ}, Delete: {found.OnlyOther, found.Other}} {
		r.found[kind].count = of.count
		for _, d := range of.rows {
			if out.bytes >= shownBytes {
				break
			}
			row := Row{Changed: d.Changed, Times: d.Times}
			binary.BigEndian.PutUint64(row.ID[8:], uint64(len(r.shown[kind])))
			row.ID[0] = byte(kind)
			if d.Own != nil {
				row.Number, row.Source = d.Own.Number, t.written(true, *d.Own)
			}
			if d.Other != nil {
				row.TargetNumber, row.Target = d.Other.Number, t.written(false, *d.Other)
			}
			out.keep(row.Source...)
			out.keep(row.Target...)
			r.shown[kind] = append(r.shown[kind], row)
		}
	}
	for _, repeat := range found.Repeats {
		if out.bytes >= shownBytes {
			break
		}
		kept := Repeat{SourceRows: repeat.OwnRows, TargetRows: repeat.OtherRows}
		for _, side := range []struct {
			source bool
			from   []engine.WrittenRow
			to     *[]RepeatedRow
		}{{true, repeat.Own, &kept.Source}, {false, repeat.Other, &kept.Target}} {
			for _, row := range side.from {
				values := t.written(side.source, row)
				out.keep(values...)
				*side.to = append(*side.to, RepeatedRow{Number: row.Number, Values: values})
			}
		}
		r.Repeats = append(r.Repeats, kept)
	}
	return nil
}

// written are a file's row's values as they are shown.
func (t *Table) written(source bool, r engine.WrittenRow) []Value {
	out := t.values(source, r.Values)
	for _, i := range r.Missing {
		out[i] = Value{Absent: true}
	}
	return out
}
