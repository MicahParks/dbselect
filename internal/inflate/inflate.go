// Package inflate reads a deflate stream (RFC 1951) from any place in what it unpacks to. compress/flate reads one from
// its start alone.
package inflate

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math/bits"
	"sort"
	"sync"
)

const (
	windowSize = 32 << 10
	// producedSize is how much is unpacked at a time past the window.
	producedSize = 64 << 10
	longestMatch = 258
)

// ErrCorrupt is a stream that does not unpack, or to another size or checksum than it is said to.
var ErrCorrupt = errors.New("it is damaged: what it holds does not unpack")

// Stream is a deflate stream, read from any place in what it unpacks to by the points kept of it.
type Stream struct {
	src io.ReaderAt
	// packed is how long it is in the file, and size what the file says it unpacks to.
	packed, size int64
	// every is how much is unpacked between two points, and idles how many readers are kept.
	every int64
	idles int

	mu     sync.Mutex
	points []point
	idle   []*inflater
}

// point is a place to unpack from.
type point struct {
	// out is the place in what is unpacked, and at the bit in the file it goes on from.
	out, at int64
	// header is the bit the block it is in begins at.
	header int64
	inBlock
	window []byte
}

// New is the stream that src is, packed bytes of it, which unpack to size. It keeps a point, of 32 KB, about every so
// many bytes of what Prepare unpacks, and as many readers as idles says, to go on from where they are.
func New(src io.ReaderAt, packed, size, every int64, idles int) *Stream {
	return &Stream{src: src, packed: packed, size: size, every: every, idles: idles, points: []point{{}}}
}

// Held is how many points and readers it keeps.
func (z *Stream) Held() (points, readers int) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.points), len(z.idle)
}

// Prepare unpacks the whole once, keeping the places to go on from, and holds it to its size and checksum. seen is
// given all that is unpacked, a run at a time.
func (z *Stream) Prepare(ctx context.Context, sum uint32, seen func(off int64, p []byte)) error {
	r := newInflater(z.src, z.packed)
	last, crc := int64(0), crc32.NewIEEE()
	for {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		from := r.out
		err := r.more()
		if r.out > z.size {
			return ErrCorrupt
		}
		p := r.buf[len(r.buf)-int(r.out-from):]
		_, _ = crc.Write(p)
		if seen != nil {
			seen(from, p)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if r.out-last >= z.every {
			last = r.out
			z.mu.Lock()
			z.points = append(z.points, r.point())
			z.mu.Unlock()
		}
	}
	if r.out != z.size || sum != 0 && crc.Sum32() != sum {
		return ErrCorrupt
	}
	return nil
}

// ReadAt reads from what is unpacked.
func (z *Stream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= z.size {
		return 0, io.EOF
	}
	r, err := z.near(off)
	if err != nil {
		return 0, err
	}
	n := 0
	for n < len(p) {
		if have := r.from(off + int64(n)); len(have) > 0 {
			n += copy(p[n:], have)
			continue
		}
		if err = r.more(); err != nil && r.from(off+int64(n)) == nil {
			break
		}
	}
	if r.failed == nil {
		z.mu.Lock()
		if len(z.idle) == z.idles {
			z.idle = z.idle[1:]
		}
		z.idle = append(z.idle, r)
		z.mu.Unlock()
	}
	if n < len(p) {
		if err == nil {
			err = io.EOF
		}
		return n, err
	}
	return n, nil
}

// near is a reader at a place or short of it.
func (z *Stream) near(off int64) (*inflater, error) {
	z.mu.Lock()
	p := z.points[sort.Search(len(z.points), func(i int) bool { return z.points[i].out > off })-1]
	best := -1
	for i, r := range z.idle {
		if from := r.out - int64(len(r.buf)); from <= off && r.out >= p.out && (best < 0 || r.out > z.idle[best].out) {
			best = i
		}
	}
	if best >= 0 {
		r := z.idle[best]
		z.idle = append(z.idle[:best], z.idle[best+1:]...)
		z.mu.Unlock()
		return r, nil
	}
	z.mu.Unlock()
	r := newInflater(z.src, z.packed)
	return r, r.seek(p)
}

// inBlock is what is known of the block being read.
type inBlock struct {
	kind  blockKind
	final bool
	// left is what is left of a stored block.
	left int
}

type blockKind uint8

const (
	noBlock blockKind = iota
	storedBlock
	codedBlock
)

// inflater reads a deflate stream (RFC 1951).
type inflater struct {
	src    io.ReaderAt
	packed int64
	// in is what was read of the file from inAt on, and used how much of it is in held.
	in   []byte
	inAt int64
	used int
	held uint64
	have uint

	header int64
	inBlock
	literals, distances table

	// buf is what was unpacked last, up to out: the window, and what is new.
	buf    []byte
	out    int64
	failed error
}

func newInflater(src io.ReaderAt, packed int64) *inflater {
	return &inflater{src: src, packed: packed, in: make([]byte, 0, 64<<10), buf: make([]byte, 0, windowSize+producedSize+longestMatch)}
}

// from is what is held of the unpacked from a place on.
func (r *inflater) from(off int64) []byte {
	back := r.out - off
	if back <= 0 || back > int64(len(r.buf)) {
		return nil
	}
	return r.buf[int64(len(r.buf))-back:]
}

// at is the next bit's place in the file.
func (r *inflater) at() int64 { return (r.inAt+int64(r.used))*8 - int64(r.have) }

func (r *inflater) point() point {
	return point{out: r.out, at: r.at(), header: r.header, inBlock: r.inBlock, window: append([]byte(nil), r.buf[max(0, len(r.buf)-windowSize):]...)}
}

func (r *inflater) seek(p point) error {
	r.out, r.buf = p.out, append(r.buf[:0], p.window...)
	if p.kind == codedBlock {
		r.move(p.header)
		if err := r.begin(); err != nil {
			return err
		}
	}
	r.header, r.inBlock = p.header, p.inBlock
	r.move(p.at)
	return nil
}

func (r *inflater) move(bit int64) {
	r.in, r.inAt, r.used, r.held, r.have = r.in[:0], bit/8, 0, 0, 0
	if rest := uint(bit % 8); rest > 0 {
		r.fill()
		r.drop(min(rest, r.have))
	}
}

// fill holds 56 bits at least, but at the file's end.
func (r *inflater) fill() {
	if len(r.in)-r.used < 8 {
		r.load()
	}
	if len(r.in)-r.used >= 8 {
		r.held |= binary.LittleEndian.Uint64(r.in[r.used:]) << r.have
		n := (63 - r.have) >> 3
		r.used += int(n)
		r.have += n * 8
		return
	}
	for r.have <= 56 && r.used < len(r.in) {
		r.held |= uint64(r.in[r.used]) << r.have
		r.used++
		r.have += 8
	}
}

func (r *inflater) load() {
	rest := copy(r.in[:cap(r.in)], r.in[r.used:])
	r.inAt += int64(r.used)
	r.used = 0
	n := min(int64(cap(r.in)-rest), r.packed-r.inAt-int64(rest))
	if n <= 0 {
		r.in = r.in[:rest]
		return
	}
	got, err := r.src.ReadAt(r.in[rest:rest+int(n)], r.inAt+int64(rest))
	r.in = r.in[:rest+got]
	if err != nil && err != io.EOF {
		r.failed = err
	}
}

func (r *inflater) drop(n uint) {
	r.held >>= n
	r.have -= n
}

// take is the next n bits, up to 16.
func (r *inflater) take(n uint) (uint, error) {
	if r.have < n {
		if r.fill(); r.have < n {
			return 0, r.short()
		}
	}
	v := uint(r.held & (1<<n - 1))
	r.drop(n)
	return v, nil
}

func (r *inflater) short() error {
	if r.failed == nil {
		r.failed = ErrCorrupt
	}
	return r.failed
}

func (r *inflater) corrupt() error {
	r.failed = ErrCorrupt
	return r.failed
}

// more unpacks another run. It is io.EOF once there is no more, which may come with the last.
func (r *inflater) more() error {
	if r.failed != nil {
		return r.failed
	}
	if len(r.buf) > windowSize {
		r.buf = r.buf[:copy(r.buf, r.buf[len(r.buf)-windowSize:])]
	}
	was := len(r.buf)
	limit := was + producedSize
	defer func() { r.out += int64(len(r.buf) - was) }()
	for len(r.buf) < limit {
		switch r.kind {
		case noBlock:
			if r.final {
				return io.EOF
			}
			r.header = r.at()
			if err := r.begin(); err != nil {
				return err
			}
		case storedBlock:
			if err := r.stored(limit); err != nil {
				return err
			}
		case codedBlock:
			if err := r.coded(limit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *inflater) stored(limit int) error {
	for r.left > 0 && len(r.buf) < limit {
		if r.have > 0 {
			r.buf = append(r.buf, byte(r.held))
			r.drop(8)
			r.left--
			continue
		}
		r.held = 0
		if r.used == len(r.in) {
			if r.load(); len(r.in) == 0 {
				return r.short()
			}
		}
		n := min(r.left, limit-len(r.buf), len(r.in)-r.used)
		r.buf = append(r.buf, r.in[r.used:r.used+n]...)
		r.used += n
		r.left -= n
	}
	if r.left == 0 {
		r.kind = noBlock
	}
	return nil
}

var lengthOrder = [19]uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

// begin reads a block's header.
func (r *inflater) begin() error {
	h, err := r.take(3)
	if err != nil {
		return err
	}
	r.final = h&1 == 1
	switch h >> 1 {
	case 0:
		r.drop(r.have % 8)
		n, err := r.take(16)
		if err != nil {
			return err
		}
		not, err := r.take(16)
		if err != nil {
			return err
		}
		if n != ^not&0xFFFF {
			return r.corrupt()
		}
		r.kind, r.left = storedBlock, int(n)
		return nil
	case 1:
		var lengths [288]uint8
		for i := range lengths {
			switch {
			case i < 144:
				lengths[i] = 8
			case i < 256:
				lengths[i] = 9
			case i < 280:
				lengths[i] = 7
			default:
				lengths[i] = 8
			}
		}
		var far [32]uint8
		for i := range far {
			far[i] = 5
		}
		r.literals.build(lengths[:])
		r.distances.build(far[:])
		r.kind = codedBlock
		return nil
	case 2:
		return r.dynamic()
	}
	return r.corrupt()
}

func (r *inflater) dynamic() error {
	counts, err := r.take(14)
	if err != nil {
		return err
	}
	literals, distances, codes := int(counts&31)+257, int(counts>>5&31)+1, int(counts>>10)+4
	if literals > 286 || distances > 30 {
		return r.corrupt()
	}
	var lengths [286 + 30]uint8
	for i := range codes {
		n, err := r.take(3)
		if err != nil {
			return err
		}
		lengths[lengthOrder[i]] = uint8(n)
	}
	if !r.literals.build(lengths[:19]) {
		return r.corrupt()
	}
	clear(lengths[:19])
	for i := 0; i < literals+distances; {
		symbol, err := r.symbol(&r.literals)
		if err != nil {
			return err
		}
		if symbol < 16 {
			lengths[i] = uint8(symbol)
			i++
			continue
		}
		extra, least, value := [3]uint{2, 3, 7}[symbol-16], [3]int{3, 3, 11}[symbol-16], uint8(0)
		if symbol == 16 {
			if i == 0 {
				return r.corrupt()
			}
			value = lengths[i-1]
		}
		n, err := r.take(extra)
		if err != nil {
			return err
		}
		repeat := least + int(n)
		if i+repeat > literals+distances {
			return r.corrupt()
		}
		for range repeat {
			lengths[i] = value
			i++
		}
	}
	if lengths[256] == 0 || !r.literals.build(lengths[:literals]) || !r.distances.build(lengths[literals:literals+distances]) {
		return r.corrupt()
	}
	r.kind = codedBlock
	return nil
}

func (r *inflater) symbol(t *table) (uint, error) {
	if r.have < 15 {
		r.fill()
	}
	e := t.find(r.held)
	if n := uint(e & 15); n == 0 || n > r.have {
		return 0, r.short()
	}
	r.drop(uint(e & 15))
	return uint(e >> 4), nil
}

var (
	lengthBase  = [29]uint16{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
	lengthExtra = [29]uint8{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
)

func (r *inflater) coded(limit int) error {
	buf := r.buf
	for len(buf) < limit {
		if r.have < 48 {
			r.fill()
		}
		e := r.literals.find(r.held)
		n := uint(e & 15)
		if n == 0 || n > r.have {
			return r.short()
		}
		r.drop(n)
		symbol := e >> 4
		if symbol < 256 {
			buf = append(buf, byte(symbol))
			continue
		}
		if symbol == 256 {
			r.buf, r.kind = buf, noBlock
			return nil
		}
		symbol -= 257
		if symbol >= uint32(len(lengthBase)) {
			return r.corrupt()
		}
		extra := uint(lengthExtra[symbol])
		length := int(lengthBase[symbol]) + int(r.held&(1<<extra-1))
		if extra > r.have {
			return r.short()
		}
		r.drop(extra)
		if e = r.distances.find(r.held); e&15 == 0 || uint(e&15) > r.have {
			return r.short()
		}
		r.drop(uint(e & 15))
		code := uint(e >> 4)
		if code >= 30 {
			return r.corrupt()
		}
		distance := int(code) + 1
		if code >= 4 {
			extra := code/2 - 1
			if extra > r.have {
				if r.fill(); extra > r.have {
					return r.short()
				}
			}
			distance = int((2+code&1)<<extra) + int(r.held&(1<<extra-1)) + 1
			r.drop(extra)
		}
		if distance > len(buf) || distance > windowSize {
			return r.corrupt()
		}
		from := len(buf) - distance
		if distance >= length {
			buf = append(buf, buf[from:from+length]...)
			continue
		}
		for i := range length {
			buf = append(buf, buf[from+i])
		}
	}
	r.buf = buf
	return nil
}

// firstBits is how many bits a code is looked up by at first.
const firstBits = 10

// table finds a Huffman code's symbol. An entry is the code's length and, above it, its symbol. A longer code's first
// bits lead to a table of its own, whose place is above linked and the length of its index.
type table struct {
	first [1 << firstBits]uint32
	more  []uint32
}

const linked = 1 << 31

func (t *table) find(held uint64) uint32 {
	e := t.first[held&(1<<firstBits-1)]
	if e&linked != 0 {
		e = t.more[uint64(e&^linked>>4)+held>>firstBits&(1<<(e&15)-1)]
	}
	return e
}

// build makes the table of codes of some lengths. It is false where they are no code. One that leaves bits without a
// symbol is taken only where it has one symbol at most, as zlib does.
func (t *table) build(lengths []uint8) bool {
	var count [16]int
	for _, n := range lengths {
		count[n]++
	}
	count[0] = 0
	clear(t.first[:])
	t.more = t.more[:0]
	var next [16]int
	code, used, longest := 0, 0, 0
	for n := 1; n < 16; n++ {
		code <<= 1
		next[n] = code
		code += count[n]
		if code > 1<<n {
			return false
		}
		if count[n] > 0 {
			used, longest = used+count[n], n
		}
	}
	if used == 0 {
		return true
	}
	if code != 1<<15 && (used != 1 || longest != 1) {
		return false
	}
	for symbol, n := range lengths {
		if n == 0 {
			continue
		}
		reversed := int(bits.Reverse16(uint16(next[n])) >> (16 - n))
		next[n]++
		e := uint32(symbol)<<4 | uint32(n)
		if n <= firstBits {
			for i := reversed; i < 1<<firstBits; i += 1 << n {
				t.first[i] = e
			}
			continue
		}
		index := longest - firstBits
		start := reversed & (1<<firstBits - 1)
		link := t.first[start]
		if link == 0 {
			link = linked | uint32(len(t.more))<<4 | uint32(index)
			t.first[start] = link
			for range 1 << index {
				t.more = append(t.more, 0)
			}
		}
		at := int(link &^ linked >> 4)
		for i := reversed >> firstBits; i < 1<<index; i += 1 << (int(n) - firstBits) {
			t.more[at+i] = e
		}
	}
	return true
}
