package dumpfile

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"errors"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"
)

// xz's format is streams of blocks, each packed by itself, with a list of their lengths at the end. Its command line
// makes one block of a file, or from version 5.6 on many, which say how long they are: those are unpacked several at
// once. In a long one a read goes on from a point between two of its chunks.

const (
	xzMagic = "\xfd7zXZ\x00"
	// xzWhole is how long a block may be, packed or not, to be held whole.
	xzWhole = 64 << 20
)

var (
	errXZ       = errors.New("it is damaged")
	errXZHead   = errors.New("after its end: invalid header")
	errXZSum    = errors.New("invalid checksum")
	errXZFilter = errors.New("it is packed by a filter that dbSelect does not read")
	errXZWindow = errors.New("it asks for more memory than dbSelect gives")

	crcOfXZ = crc64.MakeTable(crc64.ECMA)
)

// xzSum is a block's check, by its number in the format.
type xzSum struct {
	kind  byte
	crc   uint64
	other hash.Hash
}

// size is how long it is in the file, which the format says of the kinds it has yet to name too.
func (s *xzSum) size() int {
	return []int{0, 4, 4, 4, 8, 8, 8, 16, 16, 16, 32, 32, 32, 64, 64, 64}[s.kind]
}

func (s *xzSum) add(text []byte) {
	switch s.kind {
	case 1:
		s.crc = uint64(crc32.Update(uint32(s.crc), crc32.IEEETable, text))
	case 4:
		s.crc = crc64.Update(s.crc, crcOfXZ, text)
	case 10:
		if s.other == nil {
			s.other = sha256.New()
		}
		_, _ = s.other.Write(text)
	}
}

// clone is one that goes on apart.
func (s *xzSum) clone() xzSum {
	out := *s
	if s.other != nil {
		held, err := s.other.(encoding.BinaryMarshaler).MarshalBinary()
		if out.other = sha256.New(); err == nil {
			err = out.other.(encoding.BinaryUnmarshaler).UnmarshalBinary(held)
		}
		if err != nil {
			panic(err)
		}
	}
	return out
}

// is reports that the sum is what the file has. One of a kind that is unknown is taken for right.
func (s *xzSum) is(b []byte) bool {
	switch s.kind {
	case 1:
		return binary.LittleEndian.Uint32(b) == uint32(s.crc)
	case 4:
		return binary.LittleEndian.Uint64(b) == s.crc
	case 10:
		s.add(nil)
		return bytes.Equal(b, s.other.Sum(nil))
	}
	return true
}

// xzList is the sum of the lengths of a stream's blocks so far, for the list at its end to be held against.
type xzList struct {
	count int64
	sum   uint32
}

func (l *xzList) add(packed, text int64) {
	l.count++
	l.sum = crc32.Update(l.sum, castagnoli, binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, uint64(packed)), uint64(text)))
}

// xzParts finds the blocks.
type xzParts struct {
	r  *bufio.Reader
	in *consumed
	m  *marker
	// kind is that of the stream's checks, within that a stream is being read, and begun that a block was.
	kind   byte
	within bool
	begun  bool
	list   xzList
}

// xzPoint is a point's before a block, and with one's reader before a chunk in it.
type xzPoint struct {
	kind   byte
	list   xzList
	inside *xzAlong
}

func newXZ(raw io.Reader, pt *point, m *marker) (*ahead, error) {
	x := &xzParts{in: &consumed{Reader: raw}, m: m}
	x.r = bufio.NewReaderSize(x.in, 128<<10)
	if pt == nil {
		return newAhead(x, nil, m), x.header()
	}
	s := pt.state.(xzPoint)
	x.in.n, x.kind, x.list, x.within = pt.in, s.kind, s.list, true
	a := newAhead(x, pt, m)
	if s.inside != nil {
		along := s.inside.clone()
		along.xzParts, along.place = x, pt.out
		along.z.text = append(make([]byte, 0, len(pt.window)+lzmaChunk), pt.window...)
		along.z.began = along.before
		along.at = len(along.z.text)
		a.parts, a.reading = []*part{{}}, along
	}
	return a, nil
}

func (x *xzParts) here() int64 { return x.in.n - int64(x.r.Buffered()) }

func (x *xzParts) take(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(x.r, b)
	return b, err
}

// header reads a stream's.
func (x *xzParts) header() error {
	b, err := x.take(12)
	if err != nil {
		return inside(err)
	}
	if string(b[:6]) != xzMagic || b[6] != 0 || b[7] > 15 || binary.LittleEndian.Uint32(b[8:]) != crc32.ChecksumIEEE(b[6:8]) {
		return errXZHead
	}
	x.kind, x.within, x.list = b[7], true, xzList{}
	return nil
}

// xzNumber reads one that says by itself how long it is.
func xzNumber(r io.ByteReader) (uint64, error) {
	n := uint64(0)
	for shift := 0; shift < 63; shift += 7 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, inside(err)
		}
		if n |= uint64(b&0x7F) << shift; b < 0x80 {
			if b == 0 && shift > 0 {
				return 0, errXZ
			}
			return n, nil
		}
	}
	return 0, errXZ
}

func (x *xzParts) next() (*part, error) {
	for {
		if !x.within {
			if err := x.padding(); err != nil {
				return nil, err
			}
			if err := x.header(); err != nil {
				return nil, err
			}
		}
		in := x.here()
		first, err := x.r.ReadByte()
		if err != nil {
			return nil, inside(err)
		}
		if first != 0 {
			return x.block(in, first)
		}
		if err := x.end(); err != nil {
			return nil, err
		}
		x.within = false
	}
}

// padding reads the zeros between two streams, and is io.EOF where no other follows.
func (x *xzParts) padding() error {
	for n := 0; ; n++ {
		b, err := x.r.ReadByte()
		if err != nil {
			if err == io.EOF && n%4 != 0 {
				err = errXZHead
			}
			return err
		}
		if b != 0 {
			if n%4 != 0 {
				return errXZHead
			}
			return x.r.UnreadByte()
		}
	}
}

// summed is what is read by bytes, for its sum.
type summed struct {
	*bufio.Reader
	sum uint32
	n   int64
}

func (s *summed) ReadByte() (byte, error) {
	b, err := s.Reader.ReadByte()
	if err == nil {
		s.sum = crc32.Update(s.sum, crc32.IEEETable, []byte{b})
		s.n++
	}
	return b, err
}

// end reads the list of the blocks after its first byte, and what ends the stream.
func (x *xzParts) end() error {
	s := &summed{x.r, crc32.ChecksumIEEE([]byte{0}), 1}
	count, err := xzNumber(s)
	if err != nil {
		return err
	}
	if count != uint64(x.list.count) {
		return errXZ
	}
	var list xzList
	for range count {
		packed, err := xzNumber(s)
		if err != nil {
			return err
		}
		text, err := xzNumber(s)
		if err != nil {
			return err
		}
		list.add(int64(packed), int64(text))
	}
	for s.n%4 != 0 {
		if b, err := s.ReadByte(); err != nil || b != 0 {
			return errors.Join(inside(err), errXZ)
		}
	}
	if list != x.list {
		return errXZ
	}
	b, err := x.take(16)
	if err != nil {
		return inside(err)
	}
	if binary.LittleEndian.Uint32(b) != s.sum || binary.LittleEndian.Uint32(b[4:]) != crc32.ChecksumIEEE(b[8:14]) ||
		(int64(binary.LittleEndian.Uint32(b[8:]))+1)*4 != s.n+4 || b[12] != 0 || b[13] != x.kind || string(b[14:]) != "YZ" {
		return errXZ
	}
	return nil
}

// block reads a block's header after its first byte, and all of it where it says that it is not long.
func (x *xzParts) block(in int64, length byte) (*part, error) {
	size := (int(length) + 1) * 4
	head, err := x.take(size - 1)
	if err != nil {
		return nil, inside(err)
	}
	head = append([]byte{length}, head...)
	if binary.LittleEndian.Uint32(head[size-4:]) != crc32.ChecksumIEEE(head[:size-4]) {
		return nil, errXZSum
	}
	r, flags := bytes.NewReader(head[2:size-4]), head[1]
	if flags&0x3C != 0 {
		return nil, errXZ
	}
	packed, text := int64(-1), int64(-1)
	for _, known := range []struct {
		flag byte
		to   *int64
	}{{0x40, &packed}, {0x80, &text}} {
		if flags&known.flag != 0 {
			n, err := xzNumber(r)
			if err != nil {
				return nil, errXZ
			}
			*known.to = int64(n)
		}
	}
	filter, err := xzNumber(r)
	if err != nil || flags&3 != 0 || filter != 0x21 {
		return nil, errXZFilter
	}
	settings, _ := xzNumber(r)
	props, err := r.ReadByte()
	if settings != 1 || err != nil || props > 40 {
		return nil, errXZ
	}
	for r.Len() > 0 {
		if b, _ := r.ReadByte(); b != 0 {
			return nil, errXZ
		}
	}
	dict := int64(2|props&1) << (props/2 + 11)
	if text >= 0 {
		// More than the block is long is of no use to it.
		dict = min(dict, max(text, 1<<12))
	}
	if dict > maxWindow {
		return nil, errXZWindow
	}
	state := xzPoint{kind: x.kind, list: x.list}
	sum := xzSum{kind: x.kind}
	// The first is read by its chunks, for a page that is near its begin.
	first := !x.begun
	if x.begun = true; first || packed < 0 || text < 0 || packed > xzWhole || text > xzWhole {
		return &part{in: in, state: state, along: func(place int64) io.Reader {
			return &xzAlong{xzParts: x, z: newLZMA2(dict), sum: sum, place: place, head: int64(size), sizes: [2]int64{packed, text}}
		}}, nil
	}
	body, err := x.take(int((packed+3)&^3) + sum.size())
	if err != nil {
		return nil, inside(err)
	}
	x.list.add(int64(size)+packed+int64(sum.size()), text)
	return &part{in: in, state: state, size: packed + text, unpack: func(give func([]byte) error) error {
		z := newLZMA2(dict)
		rest := body[:packed]
		for {
			n := 0
			if len(rest) > 0 {
				n = lzmaHeadSize(rest[0])
			}
			if n == 0 || n > len(rest) {
				return errXZ
			}
			h := lzmaHeadOf(rest)
			if rest = rest[n:]; h.control == 0 {
				break
			}
			if z.text == nil {
				z.text = make([]byte, 0, min(text, packed*maxRatio))
			}
			if h.size > len(rest) || int64(len(z.text)+h.text) > text || !z.unpack(h, rest[:h.size]) {
				return errXZ
			}
			rest = rest[h.size:]
		}
		if !zeros(body[packed : len(body)-sum.size()]) {
			return errXZ
		}
		if sum.add(z.text); len(rest) > 0 || int64(len(z.text)) != text || !sum.is(body[len(body)-sum.size():]) {
			return errXZSum
		}
		if text == 0 {
			return nil
		}
		return give(z.text)
	}}, nil
}

// zeros reports that what fills a block up to a length of four bytes is as the format has it.
func zeros(b []byte) bool { return len(bytes.Trim(b, "\x00")) == 0 }

// xzAlong reads a long block by its chunks.
type xzAlong struct {
	*xzParts
	z   *lzma2
	sum xzSum
	// at is where in the reader's text what is not handed on begins, and place where that is in the whole text.
	at    int
	place int64
	// head is how long the block's header is, packed and text what was read since, and sizes what the header says of
	// both, below zero where it does not.
	head, packed, text int64
	sizes              [2]int64
	// before is a point's: how much of the dictionary is before its window.
	before int64
}

// clone is a point's, without the text.
func (x *xzAlong) clone() *xzAlong {
	out := *x
	out.xzParts, out.sum = nil, x.sum.clone()
	out.z = &lzma2{lzmaState: x.z.lzmaState, dict: x.z.dict}
	return &out
}

func (x *xzAlong) Read(p []byte) (int, error) {
	for x.at == len(x.z.text) {
		if err := x.chunk(); err != nil {
			return 0, err
		}
	}
	n := copy(p, x.z.text[x.at:])
	x.m.read(x.place, p[:n])
	x.at += n
	x.place += int64(n)
	return n, nil
}

// chunk unpacks the next one, or reads the block's end, and is io.EOF then.
func (x *xzAlong) chunk() error {
	if window := min(x.z.began+int64(len(x.z.text)), x.z.dict); x.text > 0 && x.z.dict <= mostWindow() && x.m.wants(x.place, int(x.z.dict)) {
		inside := x.clone()
		inside.before = x.z.began + int64(len(x.z.text)) - window
		x.m.mark(&point{
			out: x.place, in: x.here(), window: bytes.Clone(x.z.text[int64(len(x.z.text))-window:]),
			state: xzPoint{kind: x.kind, list: x.list, inside: inside},
		})
	}
	first, err := x.r.Peek(1)
	if err != nil {
		return inside(err)
	}
	n := lzmaHeadSize(first[0])
	if n == 0 {
		return errXZ
	}
	b, err := x.take(n)
	if err != nil {
		return inside(err)
	}
	h := lzmaHeadOf(b)
	x.packed += int64(n + h.size)
	if h.control == 0 {
		return x.finish()
	}
	packed, err := x.r.Peek(h.size)
	if err != nil {
		return inside(err)
	}
	if x.z.trim(); !x.z.unpack(h, packed) {
		return errXZ
	}
	_, _ = x.r.Discard(h.size)
	x.at = len(x.z.text) - h.text
	x.text += int64(h.text)
	x.sum.add(x.z.text[x.at:])
	return nil
}

func (x *xzAlong) finish() error {
	for _, size := range [][2]int64{{x.sizes[0], x.packed}, {x.sizes[1], x.text}} {
		if size[0] >= 0 && size[0] != size[1] {
			return errXZ
		}
	}
	b, err := x.take(int(-x.packed&3) + x.sum.size())
	if err != nil {
		return inside(err)
	}
	if !zeros(b[:len(b)-x.sum.size()]) {
		return errXZ
	}
	if !x.sum.is(b[len(b)-x.sum.size():]) {
		return errXZSum
	}
	x.list.add(x.head+x.packed+int64(x.sum.size()), x.text)
	return io.EOF
}
