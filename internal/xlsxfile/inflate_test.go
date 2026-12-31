package xlsxfile

import (
	"bytes"
	"compress/flate"
	"hash/crc32"
	"io"
	"math/rand/v2"
	"strconv"
	"testing"
)

func deflate(t testing.TB, text []byte, level int) []byte {
	var out bytes.Buffer
	w, err := flate.NewWriter(&out, level)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(text)
	_ = w.Close()
	return out.Bytes()
}

func sample(size int) []byte {
	rng := rand.New(rand.NewPCG(3, 4))
	var out []byte
	for i := 0; len(out) < size; i++ {
		switch {
		case i%5000 < 4900:
			out = append(out, `<c r="A`+strconv.Itoa(i)+`"><v>`+strconv.Itoa(rng.IntN(1e9))+`</v></c>`...)
		case i%2 == 0:
			for range 300 {
				out = append(out, byte(rng.Uint32()))
			}
		default:
			out = append(out, bytes.Repeat([]byte{'x'}, 5000)...)
		}
	}
	return out
}

func TestInflated(t *testing.T) {
	text := sample(9 << 20)
	for _, level := range []int{flate.HuffmanOnly, flate.NoCompression, flate.BestSpeed, flate.DefaultCompression, flate.BestCompression} {
		packed := deflate(t, text, level)
		z := newInflated(bytes.NewReader(packed), int64(len(packed)), int64(len(text)), int64(len(text)), 1)
		early := make([]byte, 1000)
		if _, err := z.ReadAt(early, 2000); err != nil || !bytes.Equal(early, text[2000:3000]) {
			t.Fatalf("level %d: read before it is ready: %v", level, err)
		}
		seen := 0
		if err := z.prepare(t.Context(), crc32.ChecksumIEEE(text), func(off int64, p []byte) {
			if int(off) != seen || !bytes.Equal(p, text[off:off+int64(len(p))]) {
				t.Fatalf("level %d: wrong at %d", level, off)
			}
			seen += len(p)
		}); err != nil {
			t.Fatalf("level %d: %v", level, err)
		}
		if len(z.points) < 5 {
			t.Errorf("level %d: %d points", level, len(z.points))
		}
		rng := rand.New(rand.NewPCG(5, uint64(level)))
		for range 300 {
			off := rng.IntN(len(text))
			p := make([]byte, 1+rng.IntN(200_000))
			n, err := z.ReadAt(p, int64(off))
			want := text[off:min(len(text), off+len(p))]
			if !bytes.Equal(p[:n], want) || n < len(p) && err != io.EOF || n == len(p) && err != nil {
				t.Fatalf("level %d: %d bytes at %d: %d, %v", level, len(p), off, n, err)
			}
		}
		if err := z.prepare(t.Context(), 1, nil); err != errCorrupt {
			t.Errorf("a wrong checksum: %v", err)
		}
		z.size--
		if err := z.prepare(t.Context(), crc32.ChecksumIEEE(text), nil); err != errCorrupt {
			t.Errorf("a wrong size: %v", err)
		}
	}
}

// FuzzInflate holds that what unpacks is what the standard library unpacks, and that what it refuses is refused.
func FuzzInflate(f *testing.F) {
	for level := -2; level < 10; level += 3 {
		f.Add(deflate(f, sample(3000), level))
	}
	f.Add([]byte{0x63, 0xc0, 0x0d, 0x00})
	f.Fuzz(func(t *testing.T, packed []byte) {
		want, wrong := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(packed)), 1<<22))
		if len(want) == 1<<22 {
			return
		}
		r := newInflater(bytes.NewReader(packed), int64(len(packed)))
		var got []byte
		var err error
		for err == nil {
			from := r.out
			err = r.more()
			got = append(got, r.buf[len(r.buf)-int(r.out-from):]...)
		}
		if (err == io.EOF) != (wrong == nil) {
			t.Fatalf("%x: %v, the standard library %v", packed, err, wrong)
		}
		if err == io.EOF && !bytes.Equal(got, want) {
			t.Fatalf("%x unpacks to %q, want %q", packed, got, want)
		}
	})
}

func BenchmarkInflate(b *testing.B) {
	text := sample(9 << 20)
	packed := deflate(b, text, flate.DefaultCompression)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		r := newInflater(bytes.NewReader(packed), int64(len(packed)))
		for r.more() == nil {
		}
	}
}

func BenchmarkStandard(b *testing.B) {
	text := sample(9 << 20)
	packed := deflate(b, text, flate.DefaultCompression)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		_, _ = io.Copy(io.Discard, flate.NewReader(bytes.NewReader(packed)))
	}
}
