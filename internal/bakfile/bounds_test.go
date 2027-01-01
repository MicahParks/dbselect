package bakfile

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
)

// pagesNamed is a store of one file whose first 4 GB its allocation maps say are all in use, and one table's. The backup
// has the extents those maps are on alone.
func pagesNamed(t *testing.T, unit uint64) (*pageStore, pageID) {
	t.Helper()
	const file = 1
	iam := pageID{file, 3}
	var held []byte
	put := func(extent uint32, fill func(at func(i int, kind byte) page)) {
		b := make([]byte, extentSize)
		fill(func(i int, kind byte) page {
			p := page(b[i*pageSize:][:pageSize])
			p[0], p[1] = 1, kind
			binary.LittleEndian.PutUint32(p[32:], extent*8+uint32(i))
			binary.LittleEndian.PutUint16(p[36:], file)
			binary.LittleEndian.PutUint16(p[22:], 2)
			binary.LittleEndian.PutUint16(p[pageSize-2:], pageHeader)
			binary.LittleEndian.PutUint16(p[pageSize-4:], 190)
			return p
		})
		held = append(held, b...)
	}
	states := func(p page) {
		for i := pageHeader + 4; i < pageHeader+4+pfsPages; i++ {
			p[i] = 0x40
		}
		binary.LittleEndian.PutUint16(p[22:], 1)
		binary.LittleEndian.PutUint16(p[pageSize-2:], pageHeader)
	}
	put(0, func(at func(int, byte) page) {
		states(at(1, pagePFS))
		at(2, pageGAM)
		m := at(3, pageIAM)
		binary.LittleEndian.PutUint16(m[6:], uint16(unit>>48))
		binary.LittleEndian.PutUint32(m[24:], uint32(unit>>16))
		binary.LittleEndian.PutUint16(m[pageHeader+44:], file)
		for i := 194; i < 194+bitmapSize; i++ {
			m[i] = 0xFF
		}
	})
	for i := uint32(1); i <= gamPages/pfsPages; i++ {
		put(i*pfsPages/8, func(at func(int, byte) page) { states(at(0, pagePFS)) })
	}
	s := newPageStore()
	if err := s.add(t.Context(), &part{reader: bytes.NewReader(held), size: int64(len(held))}, []span{{at: 0, size: int64(len(held))}}); err != nil {
		t.Fatal(err)
	}
	return s, iam
}

// TestPagesNotThere follows a map of 511,232 pages of a backup cut short that has 512.
func TestPagesNotThere(t *testing.T) {
	t.Parallel()
	const unit = 72057594040000000 &^ 0xffff
	s, iam := pagesNamed(t, unit)
	s.cut = true
	d := &Database{store: s}
	held := &partition{set: &rowset{index: 1, inRow: &allocUnit{id: unit, iam: iam, root: iam}}}
	pages, err := d.pagesOf(t.Context(), held)
	if err != nil {
		t.Fatal(err)
	}
	last := len(pages) - 1
	if last < 0 || last > 512 || s.has(pages[last]) {
		t.Fatalf("%d pages are kept", len(pages))
	}
	for _, id := range pages[:last] {
		if !s.has(id) {
			t.Fatalf("page %s is not there, and is not the last", id)
		}
	}
	if _, err := s.read(pages[last]); !errors.As(err, new(*CutError)) {
		t.Errorf("the first that is not there reads as %v", err)
	}
	if n := s.listed.Load(); n != int64(len(pages)) {
		t.Errorf("%d pages are counted, and %d kept", n, len(pages))
	}
	if err := s.list(1 << 20); !errors.As(err, new(*DamageError)) {
		t.Errorf("more pages than it has: %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := d.pagesOf(ctx, held); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

// TestLongXML reads values of few bytes whose text is a name of theirs over and over.
func TestLongXML(t *testing.T) {
	t.Parallel()
	number := func(n int) []byte { return binary.AppendUvarint(nil, uint64(n)) }
	value := func(name, times int, each, end []byte) []byte {
		b := append([]byte{0xDF, 0xFF, 1, 0xB0, 4, 0xF0}, number(name)...)
		b = append(b, bytes.Repeat([]byte{'a', 0}, name)...)
		b = append(b, 0xEF, 0, 0, 1)
		return append(append(append(b, 0xF8, 1), bytes.Repeat(each, times)...), end...)
	}
	for name, test := range map[string]struct {
		value []byte
		long  bool
	}{
		"attributes":    {value(20_000, 20_000, []byte{0xF6, 1}, []byte{0xF5, 0xF7}), true},
		"elements":      {value(20_000, 20_000, []byte{0xF8, 1, 0xF7}, []byte{0xF7}), true},
		"an honest one": {value(128, 20_000, []byte{0xF8, 1, 0xF7}, []byte{0xF7}), false},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := appendXML(nil, test.value)
			if test.long != errors.Is(err, errXMLSize) || !test.long && (err != nil || len(out) < 128*20_000) {
				t.Errorf("%d bytes of text, %v", len(out), err)
			}
		})
	}
}

// TestChainCanceled has a compressed backup's blocks not read on once nobody waits for them: there may be terabytes.
func TestChainCanceled(t *testing.T) {
	t.Parallel()
	f, err := openMedia(shopBackup)
	if err != nil {
		t.Fatal(err)
	}
	m, err := readMedia(t.Context(), f, nil)
	if err != nil || m.container == nil {
		t.Fatal("no compressed backup:", err)
	}
	// A read of the file would say that it is closed.
	if err := f.file.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, _, err := readChain(ctx, f, m.container, containerHeader, f.size); !errors.Is(err, context.Canceled) {
		t.Errorf("it ended with %v", err)
	}
}
