package bakfile

import (
	"context"
	"encoding/binary"
	"io"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	// shopBackup is a small database that SQL Server 2022 backed up compressed: tables of each compression, and code.
	shopBackup = "../engine/files/testdata/shop.bak"
	// columnsBackup is one of columnstore tables, each beside another that holds the same rows.
	columnsBackup = "testdata/columns.bak"
)

// fuzzMost is far more than anything made from a few hundred kilobytes should take. What reads longer goes on for ever.
const fuzzMost = 20 * time.Second

// readAll reads a database's every value. What it holds may be an error, and may not be a panic or without end.
func readAll(ctx context.Context, d *Database) error {
	for _, table := range d.Tables {
		if table.Unread != "" {
			continue
		}
		rows, err := table.Scan(ctx, 0)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		for rows.Next(ctx) {
			for i := range table.Columns {
				_, _ = rows.Value(i)
			}
		}
		rows.Close()
	}
	return ctx.Err()
}

// edited is a part's bytes with some changed, by their place.
type edited struct {
	bytes   []byte
	changes map[int64]byte
	// told is a page whose checksum still tells that it was changed.
	told bool
}

func (e *edited) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(e.bytes)) {
		return 0, io.EOF
	}
	n := copy(p, e.bytes[off:])
	for at, b := range e.changes {
		if at >= off && at < off+int64(n) {
			p[at-off] = b
		}
	}
	// The checksums are put right, or nothing past them would see what was changed.
	for at := 0; !e.told && at+pageSize <= n; at += pageSize {
		if held := page(p[at : at+pageSize]); held[0] == 1 && u16(held, 4)&pageSummed != 0 {
			binary.LittleEndian.PutUint32(held[60:], held.sum())
		}
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// changesOf are the changes of a fuzzer's input to size bytes: where, in three bytes, and to what.
func changesOf(input []byte, size int64) map[int64]byte {
	out := map[int64]byte{}
	for ; len(input) >= 4 && len(out) < 64; input = input[4:] {
		out[(int64(input[0])|int64(input[1])<<8|int64(input[2])<<16)%size] = input[3]
	}
	return out
}

// openWhole opens a backup, with each part's bytes as they are once unpacked.
func openWhole(t testing.TB, path string) (*Database, map[*part][]byte) {
	d, err := Open(t.Context(), []string{path}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	whole := map[*part][]byte{}
	for _, s := range d.store.segments {
		b := make([]byte, s.part.size)
		if _, err := s.part.reader.ReadAt(b, 0); err != nil && err != io.EOF {
			t.Fatal(err)
		}
		whole[s.part] = b
	}
	return d, whole
}

// storeOf is a database's pages with each part read by another reader.
func storeOf(d *Database, reader func(*part) io.ReaderAt) *pageStore {
	store := newPageStore()
	store.places = maps.Clone(d.store.places)
	parts := map[*part]*part{}
	for _, s := range d.store.segments {
		if parts[s.part] == nil {
			own := *s.part
			own.reader = reader(s.part)
			parts[s.part] = &own
		}
		s.part = parts[s.part]
		store.segments = append(store.segments, s)
	}
	return store
}

func FuzzPages(f *testing.F) {
	shop, shopBytes := openWhole(f, shopBackup)
	columns, columnsBytes := openWhole(f, columnsBackup)
	// One change on each of many pages, in its header, its rows, and its slots.
	for _, d := range []*Database{shop, columns} {
		s := d.store.segments[0]
		for at := s.at; at < s.at+s.size; at += 40 * pageSize {
			for _, in := range []int64{1, 22, 38, 97, 100, 104, 8190} {
				place := at + in
				f.Add([]byte{byte(place), byte(place >> 8), byte(place >> 16), 0xFF}, d == columns)
			}
		}
	}
	f.Fuzz(func(t *testing.T, input []byte, columnar bool) {
		d, whole := shop, shopBytes
		if columnar {
			d, whole = columns, columnsBytes
		}
		store := storeOf(d, func(p *part) io.ReaderAt {
			return &edited{bytes: whole[p], changes: changesOf(input, p.size)}
		})
		ctx, stop := context.WithTimeout(t.Context(), fuzzMost)
		defer stop()
		changed, err := openDatabase(ctx, store)
		if err == nil {
			err = readAll(ctx, changed)
		}
		if ctx.Err() != nil {
			t.Fatal("it was still reading: ", err)
		}
	})
}

func FuzzFile(f *testing.F) {
	whole, err := os.ReadFile(shopBackup)
	if err != nil {
		f.Fatal(err)
	}
	for _, at := range []int{0, 8, 12, 0x200, 0x1000, 0x1400, 0x2000, 0x3000, 0x3210, len(whole) / 2, len(whole) - 600} {
		f.Add([]byte{byte(at), byte(at >> 8), byte(at >> 16), 0xFF}, uint32(0))
		f.Add([]byte{}, uint32(at))
	}
	path := filepath.Join(f.TempDir(), "fuzz.bak")
	f.Fuzz(func(t *testing.T, input []byte, cut uint32) {
		b := append([]byte{}, whole...)
		for at, to := range changesOf(input, int64(len(b))) {
			b[at] = to
		}
		if cut > 0 && int(cut) < len(b) {
			b = b[:cut]
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), fuzzMost)
		defer stop()
		d, err := Open(ctx, []string{path}, Options{})
		if err == nil {
			err = readAll(ctx, d)
			if err == nil && len(d.Tables) > 0 {
				_, err = d.Tables[0].Doubt(ctx)
			}
			d.Close()
		}
		if ctx.Err() != nil {
			t.Fatal("it was still reading: ", err)
		}
	})
}

func FuzzValue(f *testing.F) {
	for _, stored := range storedValues(f) {
		c := stored.of
		f.Add(c.kind, byte(c.scale), byte(c.precision), c.collation, stored.bytes)
	}
	f.Fuzz(func(t *testing.T, kind, scale, precision byte, collation int32, b []byte) {
		of := &physical{name: "v", kind: kind, scale: int(scale), precision: int(precision), collation: collation, unpadded: true}
		var err error
		func() {
			defer guard(&err, func() string { return "a value" })
			_, _, _ = appendValue(nil, of, b)
		}()
		func() {
			defer guard(&err, func() string { return "a text" })
			_, _ = expandUnicode(nil, b)
		}()
		func() {
			defer guard(&err, func() string { return "a block" })
			_ = unpackXpress(new(huffman), b, make([]byte, 1<<16), scale&1 == 0)
		}()
	})
}

func FuzzCertificate(f *testing.F) {
	f.Add([]byte{0x1E, 0xF1, 0xB5, 0xB0, 0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 16, 0, 0, 0, 0x94, 4, 0, 0}, []byte("password"))
	f.Fuzz(func(t *testing.T, key, password []byte) {
		var err error
		defer guard(&err, func() string { return "a key" })
		_, _ = readPrivateKey(key, password)
	})
}
