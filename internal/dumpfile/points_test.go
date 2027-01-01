package dumpfile

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// closePoints has points kept so near each other that a short text has many.
func closePoints(t testing.TB) {
	every, windows, xzWindows, proof := pointEvery, windowsEvery, xzWindowsEvery, proofSize
	pointEvery, windowsEvery, xzWindowsEvery, proofSize = 1<<10, 0, 0, 100
	t.Cleanup(func() { pointEvery, windowsEvery, xzWindowsEvery, proofSize = every, windows, xzWindows, proof })
}

// rowsText is text as a dump has it: much of it alike, some of it not, and some of it one letter.
func rowsText(seed uint64, size int) []byte {
	rng := rand.New(rand.NewPCG(seed, 1))
	words := make([]string, 300)
	for i := range words {
		words[i] = fmt.Sprintf("%x", rng.Uint64()>>rng.IntN(56))
	}
	var out []byte
	for i := 0; len(out) < size; i++ {
		switch rng.IntN(200) {
		case 0:
			out = append(out, bytes.Repeat([]byte{byte(rng.Uint32())}, rng.IntN(70_000))...)
		case 1:
			for range rng.IntN(3000) {
				out = append(out, byte(rng.Uint32()))
			}
		default:
			out = fmt.Appendf(out, "%d\t%s\t%s\t%d\n", i, words[rng.IntN(len(words))], words[rng.IntN(9)], rng.IntN(1000))
		}
	}
	return out[:size]
}

// packings are ways to compress a text, each by a number of a test's own choice.
var packings = map[string]struct {
	how  packing
	pack func(t testing.TB, text []byte, n int) []byte
}{
	"gzip": {gzipped, func(t testing.TB, text []byte, n int) []byte {
		var b bytes.Buffer
		for _, part := range parts(text, n>>4) {
			w, err := gzip.NewWriterLevel(&b, n%16%12-2)
			if err != nil {
				t.Fatal(err)
			}
			if n>>8%2 == 1 {
				w.Name, w.Comment, w.Extra = "a.sql", "a dump", []byte{1, 2, 3}
			}
			for _, run := range parts(part, n>>6) {
				_, _ = w.Write(run)
				_ = w.Flush()
			}
			_ = w.Close()
		}
		// A tape's last block is filled up with zeros.
		return append(b.Bytes(), make([]byte, n>>9%2*700)...)
	}},
	"zlib": {zlibbed, func(t testing.TB, text []byte, n int) []byte {
		var b bytes.Buffer
		w, err := zlib.NewWriterLevel(&b, n%12-2)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(text)
		_ = w.Close()
		return b.Bytes()
	}},
	"zstd": {zstded, func(t testing.TB, text []byte, n int) []byte {
		var b bytes.Buffer
		for _, part := range parts(text, n>>6) {
			w, err := zstd.NewWriter(&b, zstd.WithEncoderLevel(zstd.EncoderLevel(1+n%4)), zstd.WithWindowSize(1<<(10+n>>2%8)), zstd.WithEncoderCRC(n>>5%2 == 0), zstd.WithEncoderConcurrency(1))
			if err != nil {
				t.Fatal(err)
			}
			if n>>10%2 == 1 {
				// As pzstd has it, each frame after one that says how long it is.
				whole := w.EncodeAll(part, nil)
				b.Write(binary.LittleEndian.AppendUint32([]byte{0x50, 0x2A, 0x4D, 0x18, 4, 0, 0, 0}, uint32(len(whole))))
				b.Write(whole)
				continue
			}
			for _, run := range parts(part, n>>8) {
				_, _ = w.Write(run)
				_ = w.Flush()
			}
			_ = w.Close()
		}
		return b.Bytes()
	}},
	"lz4": {lz4ed, func(t testing.TB, text []byte, n int) []byte {
		var b []byte
		for _, part := range parts(text, n>>2) {
			b = append(b, lz4Packed(part, n%2 == 0)...)
		}
		return b
	}},
}

// parts cuts a text into up to four.
func parts(text []byte, n int) [][]byte {
	n = n%4 + 1
	return slices.Collect(slices.Chunk(text, len(text)/n+1))
}

// lz4Packed is a frame of blocks of 64 kB, each of which may repeat the text of the one before it.
func lz4Packed(text []byte, linked bool) []byte {
	header := []byte{0x60 | 0x04, 0x40}
	if linked {
		header[0] = 0x40 | 0x04
	}
	var sum xxh32
	sum.reset()
	sum.write(header)
	out := append(binary.LittleEndian.AppendUint32(nil, lz4Magic), header...)
	out = append(out, byte(sum.sum()>>8))
	long := func(b []byte, n int) []byte {
		for ; n >= 255; n -= 255 {
			b = append(b, 255)
		}
		return append(b, byte(n))
	}
	sequence := func(b, literals []byte, back, length int) []byte {
		token := min(len(literals), 15) << 4
		if back > 0 {
			token |= min(length-4, 15)
		}
		b = append(b, byte(token))
		if len(literals) >= 15 {
			b = long(b, len(literals)-15)
		}
		if b = append(b, literals...); back == 0 {
			return b
		}
		b = append(b, byte(back), byte(back>>8))
		if length-4 >= 15 {
			b = long(b, length-4-15)
		}
		return b
	}
	seen := map[uint32]int{}
	for start := 0; start < len(text); start += 1 << 16 {
		end := min(len(text), start+1<<16)
		if !linked {
			clear(seen)
		}
		var b []byte
		from := start
		for at := start; at+4 <= end-12; {
			key := binary.LittleEndian.Uint32(text[at:])
			was, ok := seen[key]
			seen[key] = at
			if !ok || at-was >= 1<<16 {
				at++
				continue
			}
			n := 4
			for at+n < end-5 && text[was+n] == text[at+n] {
				n++
			}
			b = sequence(b, text[from:at], at-was, n)
			at += n
			from = at
		}
		b = sequence(b, text[from:end], 0, 0)
		if len(b) < end-start {
			out = append(binary.LittleEndian.AppendUint32(out, uint32(len(b))), b...)
		} else {
			out = append(binary.LittleEndian.AppendUint32(out, uint32(end-start)|1<<31), text[start:end]...)
		}
	}
	out = binary.LittleEndian.AppendUint32(out, 0)
	sum.reset()
	sum.write(text)
	return binary.LittleEndian.AppendUint32(out, sum.sum())
}

func pointsOf(content []byte, how packing) *points {
	return newRoom().points(how, func(ctx *live, in int64) (io.ReadCloser, error) {
		return io.NopCloser(&until{ctx, bytes.NewReader(content[min(in, int64(len(content))):])}), nil
	})
}

// readOut reads by pieces of many lengths.
func readOut(r io.Reader, rng *rand.Rand) ([]byte, error) {
	var out []byte
	for {
		p := make([]byte, 1+rng.IntN(1<<(1+rng.IntN(18))))
		n, err := r.Read(p)
		if out = append(out, p[:n]...); err != nil {
			if err == io.EOF {
				err = nil
			}
			return out, err
		}
	}
}

// samePlaces reads a compressed stream from its start and from each point that the read leaves, which must come to the
// same text and end as it does.
func samePlaces(t testing.TB, content []byte, how packing, rng *rand.Rand) (text []byte, kept int, err error) {
	t.Helper()
	p := pointsOf(content, how)
	ctx := &live{Context: t.Context()}
	r, err := p.from(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	text, err = readOut(r, rng)
	_ = r.Close()
	for _, pt := range slices.Clone(p.list) {
		r, failed := p.from(ctx, pt)
		if failed != nil {
			t.Fatalf("the point at %d: %v", pt.out, failed)
		}
		got, failed := readOut(r, rng)
		_ = r.Close()
		want := text[min(pt.out, int64(len(text))):]
		if how == zstded && err != nil && bytes.HasPrefix(got, want) && (errors.Is(err, zstd.ErrCRCMismatch) || failed != nil && len(got) <= len(want)+zstdBlock) {
			// Only a read of all of a frame of zstd's knows that its sum is wrong, and keeps the last block for that.
			continue
		}
		if fmt.Sprint(failed) != fmt.Sprint(err) {
			t.Fatalf("from %d it ends with %v, from the start with %v", pt.out, failed, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("from %d it has other text", pt.out)
		}
	}
	return text, len(p.list), err
}

func TestPoints(t *testing.T) {
	closePoints(t)
	for name, c := range packings {
		t.Run(name, func(t *testing.T) {
			kept := 0
			for n := range 20 {
				rng := rand.New(rand.NewPCG(uint64(n), 2))
				text := rowsText(uint64(n), 300_000+rng.IntN(900_000))
				packed := c.pack(t, text, n*39)
				got, points, err := samePlaces(t, packed, c.how, rng)
				if err != nil || !bytes.Equal(got, text) {
					t.Fatalf("%d: %d bytes of %d: %v", n, len(got), len(text), err)
				}
				kept += points
				// Cut anywhere, a read from a point says so as one from the start does.
				cut := packed[:rng.IntN(len(packed))]
				if got, _, err = samePlaces(t, cut, c.how, rng); err == nil && len(got) == len(text) || !bytes.HasPrefix(text, got) {
					t.Fatalf("%d, cut: %d bytes of %d: %v", n, len(got), len(text), err)
				}
			}
			if kept < 150 {
				t.Errorf("only %d points were kept", kept)
			}
		})
	}
}

func FuzzPoints(f *testing.F) {
	closePoints(f)
	names := []string{"gzip", "zlib", "zstd", "lz4"}
	for i := range names {
		f.Add(uint64(i), uint16(7*i), uint8(i), uint32(0), uint8(0))
		f.Add(uint64(i), uint16(31*i), uint8(i), uint32(5000), uint8(77))
	}
	f.Fuzz(func(t *testing.T, seed uint64, n uint16, which uint8, at uint32, flip uint8) {
		c := packings[names[int(which)%len(names)]]
		rng := rand.New(rand.NewPCG(seed, 3))
		text := rowsText(seed, 1+rng.IntN(600_000))
		packed := c.pack(t, text, int(n))
		whole := flip == 0 && at == 0
		if flip == 0 {
			packed = packed[:len(packed)-int(at)%len(packed)]
		} else {
			packed[int(at)%len(packed)] ^= flip
		}
		got, _, err := samePlaces(t, packed, c.how, rng)
		if whole && (err != nil || !bytes.Equal(got, text)) {
			t.Fatalf("%d bytes of %d: %v", len(got), len(text), err)
		}
	})
}

// A point that the text can't be read from is let go of, and the text is read from before it.
func TestWrongPoint(t *testing.T) {
	closePoints(t)
	text := rowsText(1, 1<<20)
	for name, c := range packings {
		t.Run(name, func(t *testing.T) {
			p := pointsOf(c.pack(t, text, 2), c.how)
			ctx := &live{Context: t.Context()}
			r, err := p.from(ctx, nil)
			if err == nil {
				_, err = io.Copy(io.Discard, r)
			}
			if err != nil || len(p.list) < 3 {
				t.Fatalf("%d points: %v", len(p.list), err)
			}
			last := p.list[len(p.list)-1]
			last.sum++
			kept := len(p.list)
			r, base, err := p.open(ctx, last.out+50)
			if err != nil || base >= last.out || len(p.list) != kept-1 {
				t.Fatalf("it begins at %d of %d, with %d points: %v", base, last.out, len(p.list), err)
			}
			if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, text[base:]) {
				t.Errorf("from %d: %d bytes, %v", base, len(got), err)
			}
			for _, pt := range p.list {
				pt.sum++
			}
			if _, base, err := p.open(ctx, last.out); err != nil || len(p.list) > kept-triedPoints || base > last.out {
				t.Errorf("no point is right: from %d, %d points, %v", base, len(p.list), err)
			}
		})
	}
}

// frameOfZstd is a frame of zstd's that ends with an empty block, as one does that is flushed before its end.
func frameOfZstd(t testing.TB, text []byte, window int) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := zstd.NewWriter(&b, zstd.WithWindowSize(window), zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(text)
	if err := errors.Join(w.Flush(), w.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The decoder goes on from a frame's empty last block into the next frame by itself, whose window may be longer.
func TestPointsOverFrames(t *testing.T) {
	closePoints(t)
	rng := rand.New(rand.NewPCG(1, 7))
	for size := 1000; size < 8000; size += 250 {
		one, two := rowsText(uint64(size), size), rowsText(uint64(size)+1, 300_000)
		for i := range two[:200_000] {
			two[i] = byte(rng.Uint32())
		}
		packed := append(frameOfZstd(t, one, 1<<10), frameOfZstd(t, two, 1<<18)...)
		got, _, err := samePlaces(t, packed, zstded, rng)
		if err != nil || !bytes.Equal(got, append(one, two...)) {
			t.Fatalf("%d: %d bytes: %v", size, len(got), err)
		}
	}
}

// Text that packs to a two thousandth and less is read from a point as it is from the start, which what is before it
// allows for.
func TestPointsOfDenseText(t *testing.T) {
	free := freeUnpacked
	freeUnpacked = 1 << 20
	t.Cleanup(func() { freeUnpacked = free })
	rng := rand.New(rand.NewPCG(1, 8))
	text := make([]byte, 36<<20)
	for i := range text[:4<<20] {
		text[i] = byte(rng.Uint32())
	}
	got, kept, err := samePlaces(t, frameOfZstd(t, text, 1<<17), zstded, rng)
	if err != nil || !bytes.Equal(got, text) || kept < 5 {
		t.Fatalf("%d bytes, %d points: %v", len(got), kept, err)
	}
}

// The points of a dump take no more than they may, however long it is, and a page is as far from one everywhere.
func TestPointsRoom(t *testing.T) {
	closePoints(t)
	most := mostPoints
	mostPoints = 1 << 20
	t.Cleanup(func() { mostPoints = most })
	d := dumpOf(t, "a.sql.gz", []byte(gz(string(numbered(300_000)))))
	ended(t, d)
	table, room := d.Tables()[0], d.room
	if room.held > mostPoints || room.held < mostPoints/3 || room.scale < 4 {
		t.Errorf("the points hold %d of %d bytes, a %dth of them", room.held, mostPoints, room.scale)
	}
	for from := int64(299_000); from > 0; from -= 37_000 {
		pageOf(t, table, from, 500)
	}
	list, far := table.stream.(*whole).points.list, int64(0)
	for i, pt := range list[1:] {
		far = max(far, pt.out-list[i].out)
	}
	if len(list) < 8 || far > list[len(list)-1].out/int64(len(list))*4 {
		t.Errorf("%d points, two of them %d bytes apart", len(list), far)
	}
}

// A file that is cut or written again after it was read has no page, wherever its points were.
func TestPointsOfChanged(t *testing.T) {
	closePoints(t)
	content := numbered(60_000)
	for name, change := range map[string]func(path string) error{
		"cut": func(path string) error { return os.Truncate(path, 1000) },
		"another's rows": func(path string) error {
			return os.WriteFile(path, []byte(gz(strings.ReplaceAll(string(content), "v", "w"))), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.sql.gz")
			if err := os.WriteFile(path, []byte(gz(string(content))), 0o600); err != nil {
				t.Fatal(err)
			}
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			ended(t, d)
			pageOf(t, d.Tables()[0], 50_000, 10)
			if err := errors.Join(change(path), os.Chtimes(path, time.Time{}, time.Now().Add(time.Minute))); err != nil {
				t.Fatal(err)
			}
			for _, from := range []int64{0, 30_000, 50_010, 59_000} {
				rows, err := d.Tables()[0].Rows(t.Context(), from)
				if err == nil {
					for rows.Next(t.Context()) {
					}
					err = rows.Err()
					rows.Close()
				}
				if !errors.As(err, new(*ChangedError)) {
					t.Errorf("from %d: %v", from, err)
				}
			}
		})
	}
}

// What unpacks to a thousand times its size has as many points as any other text so long, and no more.
func TestPointsOfBomb(t *testing.T) {
	var b bytes.Buffer
	w, _ := flate.NewWriter(&b, 9)
	zeros := make([]byte, 1<<20)
	for range 512 {
		_, _ = w.Write(zeros)
		_ = w.Flush()
	}
	_ = w.Close()
	content := append([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 3}, b.Bytes()...)
	p := pointsOf(content, gzipped)
	heap(t, 64<<20, func() {
		r, err := p.from(&live{Context: context.Background()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := io.Copy(io.Discard, r); n != 512<<20 || !errors.Is(err, errUnfinished) {
			t.Errorf("%d bytes: %v", n, err)
		}
	})
	if n := len(p.list); n < 60 || n > 128 {
		t.Errorf("%d points", n)
	}
}
