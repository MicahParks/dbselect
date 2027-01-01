package datacompare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/MicahParks/dbselect/internal/engine"
)

// heldRows is how many rows that one side has more often than the other a compare of whole rows counts at once, less
// than 512 MB of them. Past it, both sides are read again for each share of the rows.
var heldRows = 8 << 20

var errTooMany = errors.New("the rows do not fit in the memory a compare may take")

// digest stands for a row: two rows of one are alike in every column.
type digest [16]byte

// canon appends a row's values as the target's columns keep them, so that two rows alike come to the same bytes.
// scratch is used again. It counts what the target keeps less of in rounded, where that is not nil.
func (t *Table) canon(row []byte, values [][]byte, fromSource bool, scratch *[]byte, rounded []uint64) []byte {
	for i, v := range values {
		c := t.column(i)
		pair := &c.pair
		if fromSource && pair.nothing(v) || pair.null(v) {
			row = append(row, 0)
			continue
		}
		conv := &pair.target
		if fromSource {
			conv = &pair.source
		}
		class := byte(1)
		out, less, ok := conv.convert((*scratch)[:0], v)
		if !ok {
			class, less, out = 2, false, append((*scratch)[:0], v...)
		}
		*scratch = out
		if less && fromSource && rounded != nil {
			rounded[i]++
		}
		if ok {
			out = c.normal(t.rules[i], out)
		}
		row = binary.LittleEndian.AppendUint64(append(row, class), uint64(len(out)))
		row = append(row, out...)
	}
	return row
}

// normal is a text without what a rule passes over.
func (c *Column) normal(r Rule, v []byte) []byte {
	text := c.pair.source.to.Kind == engine.KindText
	if c.Source.Tagged && c.Target.Tagged {
		text = len(v) > 0 && v[0] == 't'
	}
	if !text || !r.TrimSpace && !r.IgnoreCase {
		return v
	}
	var class []byte
	if c.Source.Tagged && c.Target.Tagged {
		class, v = v[:1:1], v[1:]
	}
	if r.TrimSpace {
		v = bytes.TrimSpace(v)
	}
	if r.IgnoreCase {
		v = bytes.ToLower(v)
	}
	return append(class, v...)
}

// every reads every row of a side in no order, those of a file with their places in it.
func (t *Table) every(ctx context.Context, from Side, reader engine.DataReader, source bool, fn func(r *row) error) error {
	if w, ok := reader.(engine.WrittenReader); ok && from.written() != nil {
		b := &batch{width: len(t.compared), numbers: []uint64{0}, malformed: []string{""}}
		r := &row{batch: b}
		return t.readWritten(ctx, w, func(of engine.WrittenRow) error {
			b.numbers[0], b.malformed[0], r.values = of.Number, of.Malformed, of.Values
			return fn(r)
		})
	}
	st, columns := t.read(from, source, nil, "")
	r := &row{batch: &batch{width: len(t.compared)}}
	return reader.ReadData(ctx, st, columns, func(values [][]byte) error {
		if !taken(columns, values) {
			return nil
		}
		r.values = values
		return fn(r)
	})
}

// wholeRows compares a pair by whole rows, each as often as it is there, and hands on each row that one side has more
// often than the other, once, with how many times more. It reads both sides to count, and once more for the rows that
// differ, which are not held between.
func (t *Table) wholeRows(ctx context.Context, p *Plan, source, target engine.DataReader, progress func(source, target uint64), aside *asides, on func(d *diff, times uint64) error) (merged, error) {
	var m merged
	var more [2]map[digest]uint64
	skipped := false
	for passes := uint64(1); ; passes *= 4 {
		m, more, skipped = merged{rounded: make([]uint64, len(t.compared))}, [2]map[digest]uint64{{}, {}}, false
		var err error
		for pass := range passes {
			counted, found, someSkipped, passErr := t.countRows(ctx, p, source, target, passes, pass, progress)
			if err = passErr; err != nil {
				break
			}
			skipped = skipped || someSkipped
			if pass == 0 {
				m.source, m.target = counted.source, counted.target
			}
			m.same += counted.same
			for i, n := range counted.rounded {
				m.rounded[i] += n
			}
			for side := range more {
				for d, n := range found[side] {
					more[side][d] = n
				}
			}
			if len(more[0])+len(more[1]) > 2*heldRows {
				return m, fmt.Errorf("more than %d rows differ: pick the columns that name one row, or compare fewer rows", 2*heldRows)
			}
		}
		if err == nil {
			break
		}
		if !errors.Is(err, errTooMany) {
			return m, err
		}
	}
	for n, side := range []struct {
		Side
		reader engine.DataReader
	}{{p.Source, source}, {p.Target, target}} {
		fromSource := n == 0
		if len(more[n]) == 0 && (!fromSource || !skipped) {
			continue
		}
		var scratch, text []byte
		d := &diff{}
		err := t.every(ctx, side.Side, side.reader, fromSource, func(r *row) error {
			if fromSource && p.Source.written() != nil {
				if s, not := t.unheld(r, &scratch); not {
					return aside.skip(s, r)
				}
			}
			text = t.canon(text[:0], r.values, fromSource, &scratch, nil)
			key := digestOf(text)
			times := more[n][key]
			if times == 0 {
				return nil
			}
			delete(more[n], key)
			if *d = (diff{kind: Delete, target: r.values}); fromSource {
				*d = diff{kind: Insert, source: r.values, number: r.number()}
			}
			return on(d, times)
		})
		if err != nil {
			return m, err
		}
		if len(more[n]) > 0 {
			return m, fmt.Errorf("the %s: its rows changed while they were read. Compare again", []string{"source", "target"}[n])
		}
	}
	return m, nil
}

func digestOf(row []byte) digest {
	sum := sha256.Sum256(row)
	return digest(sum[:16])
}

// countRows counts the rows whose digests are of a pass, and is the ones each side has more of, by how many more.
func (t *Table) countRows(ctx context.Context, p *Plan, source, target engine.DataReader, passes, pass uint64, progress func(source, target uint64)) (m merged, more [2]map[digest]uint64, skipped bool, err error) {
	m.rounded = make([]uint64, len(t.compared))
	var mu sync.Mutex
	// How many more of a row the source has than the target, below zero where the target has more.
	counts := map[digest]int64{}
	var read, held [2]uint64
	g, gctx := errgroup.WithContext(ctx)
	for n, side := range []struct {
		Side
		reader engine.DataReader
	}{{p.Source, source}, {p.Target, target}} {
		g.Go(func() (err error) {
			defer caught(&err)
			fromSource, by := n == 0, int64(1)
			if !fromSource {
				by = -1
			}
			var scratch, text []byte
			own := make([]digest, 0, batchRows)
			rows, kept := uint64(0), uint64(0)
			flush := func() error {
				mu.Lock()
				defer mu.Unlock()
				for _, d := range own {
					if left := counts[d] + by; left == 0 {
						delete(counts, d)
					} else {
						counts[d] = left
					}
				}
				own, read[n], held[n] = own[:0], rows, kept
				if progress != nil {
					progress(read[0], read[1])
				}
				if len(counts) > heldRows {
					return errTooMany
				}
				return nil
			}
			err = t.every(gctx, side.Side, side.reader, fromSource, func(r *row) error {
				rows++
				if fromSource && p.Source.written() != nil {
					if _, not := t.unheld(r, &scratch); not {
						skipped = true
						return nil
					}
				}
				rounded := m.rounded
				if !fromSource || pass != 0 {
					rounded = nil
				}
				text = t.canon(text[:0], r.values, fromSource, &scratch, rounded)
				d := digestOf(text)
				if passes > 1 && binary.LittleEndian.Uint64(d[:])%passes != pass {
					return nil
				}
				kept++
				if own = append(own, d); len(own) == batchRows {
					return flush()
				}
				return nil
			})
			if err == nil {
				err = flush()
			}
			if err != nil && !errors.Is(err, errTooMany) {
				return fmt.Errorf("the %s: %w", []string{"source", "target"}[n], err)
			}
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return m, more, false, errors.Join(rethrown(err), ctx.Err())
	}
	more = [2]map[digest]uint64{{}, {}}
	over := uint64(0)
	for d, n := range counts {
		if n > 0 {
			more[0][d] = uint64(n)
			over += uint64(n)
		} else {
			more[1][d] = uint64(-n)
		}
	}
	m.source, m.target, m.same = read[0], read[1], held[0]-over
	return m, more, skipped, nil
}
