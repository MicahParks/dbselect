package dumpfile

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"math/bits"
	"slices"

	"github.com/klauspost/compress/zstd"
)

// Zstandard's frames (RFC 8878) are chains of blocks, each after its length. A block goes on from what is before it in
// three ways: it repeats text as far back as a window, it may name one of the last three distances it was repeated
// from, and it may use tables of codes again. A point holds the three. A reader that goes on from one is given a frame
// made for it, whose first blocks leave it as it was at the point.

const (
	zstdMagic = 0xFD2FB528
	// skippable is the magic number of a frame to be passed over, in zstd's format and in LZ4's, but for its last
	// four bits.
	skippable = 0x184D2A5
	// zstdBlock is the most text a block holds, and the most its compressed form takes.
	zstdBlock = 128 << 10
)

// mostWindow is the longest window that points are kept with.
func mostWindow() int64 { return mostPoints / 8 }

type zstdReader struct {
	z  *zstd.Decoder
	in *consumed
	r  *bufio.Reader
	m  *marker
	// place is how much text was read, and drained that it is all the text of the blocks read.
	place   int64
	drained bool
	// own is room for a block and more, so that a read into it leaves nothing of one, and rest what of it is not
	// handed on.
	own, rest []byte

	zstdFormat
	// front is what a read from a point begins with, over how much of its text is not the stream's, and made that the
	// frame being read is the one made for it, whose checksum is left out.
	front *bytes.Reader
	over  int64
	made  bool

	// kept is the text before the place while a point is looked for, as a ring that wrote is how much was put in, and
	// began where the frame's text began.
	keeping bool
	kept    []byte
	wrote   int64
	began   int64
	// left is what the blocks read leave to the next, its distances only where a point may be near, and lost that one of
	// the frame's was not understood, after which it is not known.
	left zstdLeft
	near bool
	lost bool
}

// zstdState is a point's before a block. A point before a frame has none.
type zstdState struct {
	left          zstdLeft
	window, began int64
	sum           bool
}

func newZstd(raw io.Reader, pt *point, m *marker) (*zstdReader, error) {
	r := &zstdReader{in: &consumed{Reader: raw}, m: m, drained: true}
	r.r = bufio.NewReaderSize(r.in, 2*zstdBlock)
	if pt != nil {
		if s := pt.state.(*zstdState); s != nil {
			var literals []byte
			if pt.also > 0 {
				literals = make([]byte, s.left.literals)
				if _, err := io.ReadFull(raw, literals); err != nil {
					return nil, inside(err)
				}
			}
			if !r.goOn(pt, s, literals) {
				return nil, errPoint
			}
		}
		r.place, r.in.n = pt.out, pt.in
	}
	var err error
	r.z, err = zstd.NewReader(zstdInput{r}, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(maxWindow))
	return r, err
}

// goOn makes the frame that a read from a point begins with.
func (r *zstdReader) goOn(pt *point, s *zstdState, literals []byte) bool {
	most := int(min(s.window, zstdBlock))
	again, before, text, ok := s.left.again(literals, most)
	if !ok {
		return false
	}
	out := binary.LittleEndian.AppendUint32(nil, zstdMagic)
	out = append(out, 0, zstdWindow(s.window))
	block := func(kind, size int, content ...byte) {
		n := kind<<1 | size<<3
		out = append(append(out, byte(n), byte(n>>8), byte(n>>16)), content...)
	}
	far := max(slices.Max(before[:]), s.left.offsets[0])
	for left := int(far); left > 0; left -= most {
		block(zstdRLE, min(left, most), 0)
	}
	// A distance is set by repeating three bytes from that far back, of any text.
	for _, offset := range slices.Backward(before[:]) {
		// No literals, one sequence, and for each of its codes a table of that one alone. The code of the distance says
		// how many bits it has below the first, which ends the stream of bits.
		value := uint64(offset + 3)
		content := []byte{0, 1, zstdOneCode<<6 | zstdOneCode<<4 | zstdOneCode<<2, 0, byte(bits.Len64(value) - 1), 0}
		for ; value > 0; value >>= 8 {
			content = append(content, byte(value))
		}
		block(zstdPacked, len(content), content...)
	}
	block(zstdPacked, len(again), again...)
	for text := range slices.Chunk(pt.window, most) {
		block(zstdRaw, len(text), text...)
	}
	r.front, r.over, r.made = bytes.NewReader(out), far+9+int64(text+len(pt.window)), true
	r.step, r.window, r.sum, r.began, r.left = zstdBlocks, s.window, s.sum, s.began, s.left.clone()
	return true
}

// zstdWindow is how a frame's header says a window of a size, or the next longer one it can say.
func zstdWindow(size int64) byte {
	for n := range 22 << 3 {
		if zstdWindowSize(byte(n)) >= size {
			return byte(n)
		}
	}
	return 0xff
}

func zstdWindowSize(b byte) int64 {
	base := int64(1) << (10 + b>>3)
	return base + base/8*int64(b&7)
}

func (r *zstdReader) Read(p []byte) (int, error) {
	if len(r.rest) == 0 {
		r.look()
		if len(p) > zstdBlock || !r.keeping && !r.m.wants(r.place, 0) {
			return r.read(p)
		}
		if r.own == nil {
			r.own = make([]byte, zstdBlock+1)
		}
		n, err := r.read(r.own)
		if r.rest = r.own[:n]; err != nil {
			// Only one that gave no text has an error.
			return 0, err
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func (r *zstdReader) read(p []byte) (int, error) {
	for {
		n, err := r.z.Read(p)
		r.drained = n < len(p)
		if err == io.EOF && (r.step != zstdFrame || r.skip > 0 || len(r.head) > 0) {
			// The decoder takes a frame that is cut in its first bytes for the end.
			err = io.ErrUnexpectedEOF
		}
		if r.over > 0 {
			skipped := min(int64(n), r.over)
			r.over -= skipped
			if n = copy(p, p[skipped:n]); n == 0 && err == nil {
				continue
			}
		}
		r.m.read(r.place, p[:n])
		r.place += int64(n)
		if r.keeping {
			r.keep(p[:n])
		}
		return n, err
	}
}

func (r *zstdReader) here() int64 { return r.in.n - int64(r.r.Buffered()) }

func (r *zstdReader) Close() error {
	r.z.Close()
	return nil
}

// keep holds on to the text that a point's window may be of.
func (r *zstdReader) keep(text []byte) {
	for len(text) > 0 {
		n := copy(r.kept[r.wrote%int64(len(r.kept)):], text)
		r.wrote += int64(n)
		text = text[n:]
	}
}

// last is the last of the kept text.
func (r *zstdReader) last(n int64) []byte {
	out := make([]byte, 0, n)
	size := int64(len(r.kept))
	from := (r.wrote - n) % size
	out = append(out, r.kept[from:min(size, from+n)]...)
	return append(out, r.kept[:n-int64(len(out))]...)
}

// look marks a point where the reader is, if one is wanted.
func (r *zstdReader) look() {
	if r.m == nil || !r.drained || r.over > 0 || len(r.head) > 0 || r.skip > 0 {
		return
	}
	switch {
	case r.step == zstdFrame:
		r.keeping, r.near, r.kept = false, false, nil
		if here := r.here(); here > 0 && r.m.wants(r.place, 0) {
			r.m.mark(&point{out: r.place, in: here, state: (*zstdState)(nil)})
		}
		return
	case r.step != zstdBlocks || r.lost || r.window <= 0 || r.window > mostWindow():
		return
	case !r.keeping:
		if !r.m.wants(r.place, int(r.window)) {
			return
		}
		r.keeping, r.kept, r.wrote = true, make([]byte, r.window), 0
	}
	window := min(r.window, r.place-r.began)
	r.near = r.wrote >= window-zstdBlock
	if r.wrote < window || slices.Contains(r.left.offsets[:], 0) || slices.Max(r.left.offsets[:]) > window {
		return
	}
	if _, _, _, ok := r.left.again(make([]byte, r.left.literals), int(min(r.window, zstdBlock))); !ok {
		return
	}
	r.m.mark(&point{
		out: r.place, in: r.here(), window: r.last(window), also: r.left.tree, alsoSize: int64(r.left.literals),
		state: &zstdState{left: r.left.clone(), window: r.window, began: r.began, sum: r.sum},
	})
	r.keeping, r.near, r.kept = false, false, nil
}

// pass takes note of a block, or of a frame's begin, that the decoder is about to read.
func (r *zstdReader) pass() {
	if r.m == nil || r.skip > 0 || len(r.head) > 0 {
		return
	}
	switch r.step {
	case zstdHeader:
		// All the text before is given, and the frames between have none. look may not have met the last one's end, which
		// the decoder goes on from by itself where its last block is empty.
		r.began, r.left = r.place, zstdLeft{offsets: [3]int64{1, 4, 8}}
		r.lost, r.keeping, r.near, r.kept = false, false, false, nil
	case zstdBlocks:
		head, err := r.r.Peek(3)
		if err != nil {
			r.lost = true
			return
		}
		if kind, size, _ := zstdBlockHead(head); kind == zstdPacked {
			at := r.here() + 3
			block, err := r.r.Peek(3 + size)
			if err != nil || !r.left.pass(block[3:], at, r.near) {
				r.lost = true
			}
		}
	}
}

// zstdFormat follows what is compressed, for what comes next in it.
type zstdFormat struct {
	step zstdStep
	// skip is how much is passed over before the step, and head what is read of it.
	skip int64
	head []byte
	// window is the frame's, and sum that a checksum ends it.
	window int64
	sum    bool
}

type zstdStep int

const (
	zstdFrame zstdStep = iota
	zstdSkipped
	zstdHeader
	zstdBlocks
	zstdSum
)

const (
	zstdRaw    = 0
	zstdRLE    = 1
	zstdPacked = 2
)

func zstdBlockHead(b []byte) (kind, size int, last bool) {
	n := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
	return n >> 1 & 3, n >> 3, n&1 == 1
}

// needs is how much is next, before which nothing is known of what follows.
func (f *zstdFormat) needs() int64 {
	if f.skip > 0 {
		return f.skip
	}
	n := 4
	switch f.step {
	case zstdBlocks:
		n = 3
	case zstdHeader:
		if n = 1; len(f.head) > 0 {
			n = zstdHeaderSize(f.head[0])
		}
	}
	return int64(n - len(f.head))
}

// zstdHeaderSize is how long a frame's header is, by its first byte.
func zstdHeaderSize(b byte) int {
	n := 1 + []int{0, 1, 2, 4}[b&3] + []int{0, 2, 4, 8}[b>>6]
	if b&0x20 == 0 {
		n++
	} else if b>>6 == 0 {
		n++
	}
	return n
}

// follow takes in what is read next, which is no more than what is needed.
func (f *zstdFormat) follow(b []byte) {
	if f.skip > 0 {
		f.skip -= int64(len(b))
		if f.skip > 0 {
			return
		}
	} else {
		f.head = append(f.head, b...)
		if f.needs() > 0 {
			return
		}
		f.take()
		f.head = f.head[:0]
	}
}

func (f *zstdFormat) take() {
	switch f.step {
	case zstdFrame:
		if f.step = zstdHeader; binary.LittleEndian.Uint32(f.head)>>4 == skippable {
			f.step = zstdSkipped
		}
	case zstdSkipped:
		f.step, f.skip = zstdFrame, int64(binary.LittleEndian.Uint32(f.head))
	case zstdHeader:
		b := f.head[0]
		f.step, f.sum = zstdBlocks, b&4 != 0
		if b&0x20 == 0 {
			f.window = zstdWindowSize(f.head[1])
			return
		}
		// A frame in one piece has the length of its text for a window.
		var size [8]byte
		n := copy(size[:], f.head[1+[]int{0, 1, 2, 4}[b&3]:])
		if f.window = int64(binary.LittleEndian.Uint64(size[:])); n == 2 {
			f.window += 256
		}
		if f.window < 0 {
			f.window = maxWindow + 1
		}
	case zstdBlocks:
		kind, size, last := zstdBlockHead(f.head)
		if f.skip = int64(size); kind == zstdRLE {
			f.skip = 1
		}
		if last {
			if f.step = zstdFrame; f.sum {
				f.step = zstdSum
			}
		}
	case zstdSum:
		f.step = zstdFrame
	}
}

// zstdInput is what the decoder is given.
type zstdInput struct{ *zstdReader }

func (z zstdInput) Read(p []byte) (int, error) {
	r := z.zstdReader
	if r.front != nil {
		n, _ := r.front.Read(p)
		if r.front.Len() == 0 {
			r.front = nil
		}
		return n, nil
	}
	if r.made && r.skip == 0 && len(r.head) == 0 && r.step != zstdBlocks {
		if r.made = false; r.step == zstdSum {
			if _, err := io.CopyN(io.Discard, r.r, 4); err != nil {
				return 0, inside(err)
			}
			r.step = zstdFrame
		}
	}
	r.pass()
	n, err := r.r.Read(p[:min(int64(len(p)), r.needs())])
	r.follow(p[:n])
	return n, err
}
