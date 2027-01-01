package dumpfile

import (
	"context"
	"encoding/binary"
	"hash/crc64"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var ecma = crc64.MakeTable(crc64.ECMA)

// sumRows is a sum of a row's values, going on from another's.
func sumRows(sum uint64, r *Rows) uint64 {
	var head [5]byte
	for _, v := range append(r.Values()[:len(r.Values()):len(r.Values())], r.Extra()...) {
		head[0] = byte(v.Kind)
		binary.LittleEndian.PutUint32(head[1:], uint32(len(v.Data)))
		sum = crc64.Update(crc64.Update(sum, ecma, head[:]), ecma, v.Data)
	}
	return sum
}

// TestBigPages holds every page of every table of the dumps that DBSELECT_BIG_DUMPS names, a colon between two, read by
// itself and in any order, to the same rows of one read from the table's start.
func TestBigPages(t *testing.T) {
	paths := os.Getenv("DBSELECT_BIG_DUMPS")
	if paths == "" {
		t.Skip("DBSELECT_BIG_DUMPS is not set")
	}
	for path := range strings.SplitSeq(paths, ":") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			begun := time.Now()
			ended(t, d)
			if err := d.wait(t.Context(), func() (bool, error) { return d.state != Reading, nil }); err != nil {
				t.Fatal(err)
			}
			if s := d.Status(); s.State != Whole {
				t.Fatalf("the state is %d: %v", s.State, s.Err)
			}
			t.Logf("read in %v", time.Since(begun))
			for _, table := range d.Tables() {
				if !table.empty() {
					samePages(t, table, 1000)
				}
			}
			d.room.mu.Lock()
			t.Logf("its points hold %d MB, a %dth of them", d.room.held>>20, d.room.scale)
			d.room.mu.Unlock()
		})
	}
}

// samePages reads each page of a table by itself, and all of it at once.
func samePages(t *testing.T, table *Table, size int64) {
	t.Helper()
	if err := table.Ready(t.Context()); err != nil {
		t.Fatalf("%s: %v", table.Name, err)
	}
	begun := time.Now()
	rows, err := table.Rows(t.Context(), 0)
	if err != nil {
		t.Fatalf("%s: %v", table.Name, err)
	}
	var want []uint64
	whole := uint64(0)
	n := int64(0)
	for ; rows.Next(t.Context()); n++ {
		if n%size == 0 {
			want = append(want, 0)
		}
		want[len(want)-1] = sumRows(want[len(want)-1], rows)
		whole = sumRows(whole, rows)
	}
	if rows.Err() != nil || n != table.Status().Rows {
		t.Fatalf("%s: %d rows of %d: %v", table.Name, n, table.Status().Rows, rows.Err())
	}
	rows.Close()
	through := time.Since(begun)
	pages := make(chan int64)
	var all sync.WaitGroup
	for range 12 {
		all.Go(func() {
			for page := range pages {
				ctx, cancel := context.WithCancel(t.Context())
				rows, err := table.Rows(ctx, page*size)
				if err != nil {
					t.Errorf("%s from %d: %v", table.Name, page*size, err)
					cancel()
					continue
				}
				sum := uint64(0)
				for i := page * size; i < min(n, (page+1)*size); i++ {
					if !rows.Next(ctx) {
						t.Errorf("%s: row %d: %v", table.Name, i, rows.Err())
						break
					}
					sum = sumRows(sum, rows)
				}
				if sum != want[page] {
					t.Errorf("%s: the page from row %d has other rows", table.Name, page*size)
				}
				rows.Close()
				cancel()
			}
		})
	}
	begun = time.Now()
	for _, page := range rand.Perm(len(want)) {
		pages <- int64(page)
	}
	close(pages)
	all.Wait()
	t.Logf("%-10s %8d rows, sum %016x, through in %v, %d pages in %v", table.Name, n, whole, through, len(want), time.Since(begun))
}
