package datacompare

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/MicahParks/dbselect/internal/engine"
)

// Whole is two tables compared as a whole, for a pair with no key to tell its rows apart by: they are the same when
// each holds every row as often as the other, whatever the order.
type Whole struct {
	Same bool
	// Source and Target are how many rows each side has.
	Source, Target uint64
	ReadAt         time.Time
}

// sum adds up the digests of a table's rows, so their order does not matter and no row is kept.
type sum struct {
	rows  uint64
	lanes [4]uint64
}

func (s *sum) add(digest [sha256.Size]byte) {
	s.rows++
	for i := range s.lanes {
		s.lanes[i] += binary.LittleEndian.Uint64(digest[8*i:])
	}
}

// CompareWhole compares the table at a place as a whole. It cannot say which rows differ, only whether any does.
func (p *Plan) CompareWhole(ctx context.Context, table int, progress func(source, target uint64)) (*Whole, error) {
	t := p.Tables[table]
	if len(t.compared) == 0 {
		return nil, specError("%s", t.Why)
	}
	source, target, err := p.readers(ctx, false)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	defer target.Close()
	out := &Whole{ReadAt: time.Now()}
	var sums [2]sum
	var lock sync.Mutex
	var read [2]uint64
	g, gctx := errgroup.WithContext(ctx)
	for n, reader := range []engine.DataReader{source, target} {
		g.Go(func() error {
			fromSource := n == 0
			side, name := p.Target, "target"
			if fromSource {
				side, name = p.Source, "source"
			}
			st, columns := t.read(side, fromSource, nil)
			var scratch, row []byte
			err := reader.ReadData(gctx, st, columns, func(values [][]byte) error {
				if !taken(columns, values) {
					return nil
				}
				row = row[:0]
				for i, v := range values {
					pair := &t.column(i).pair
					if pair.null(v) {
						row = append(row, 0)
						continue
					}
					conv := &pair.target
					if fromSource {
						conv = &pair.source
					}
					class := byte(1)
					var ok bool
					if scratch, _, ok = conv.convert(scratch[:0], v); !ok {
						class, scratch = 2, append(scratch[:0], v...)
					}
					row = binary.LittleEndian.AppendUint64(append(row, class), uint64(len(scratch)))
					row = append(row, scratch...)
				}
				sums[n].add(sha256.Sum256(row))
				if sums[n].rows%batchRows == 0 && progress != nil {
					lock.Lock()
					defer lock.Unlock()
					read[n] = sums[n].rows
					progress(read[0], read[1])
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("the %s: %w", name, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	out.Source, out.Target, out.Same = sums[0].rows, sums[1].rows, sums[0] == sums[1]
	return out, nil
}
