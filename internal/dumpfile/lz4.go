package dumpfile

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
)

const (
	lz4Magic = 0x184D2204
	// oldLZ4Magic begins a file of lz4 -l, whose first block holds the text's first line as it is.
	oldLZ4Magic = "\x02\x21\x4c\x18"
	// lz4Back is how far back a block may name what it repeats.
	lz4Back = 64 << 10
)

var errLZ4 = errors.New("a block is damaged")

// lz4Reader reads LZ4's frame format, frame after frame.
type lz4Reader struct {
	r   *bufio.Reader
	raw *consumed
	// out holds what the last block may name again, and then what is not read yet from at on.
	out    []byte
	at     int
	in     []byte
	framed bool
	// linked, sums, and total are the frame's: whether its blocks name what is before them, whether each has a
	// checksum, and whether the frame has.
	linked, sums, total bool
	longest             int
	sum                 xxh32
	err                 error
	// place is how much text was read, and m makes points of it.
	place int64
	m     *marker
}

// lz4State is a reader's between two blocks, or between two frames.
type lz4State struct {
	framed, linked, sums, total bool
	longest                     int
	sum                         xxh32
}

func newLZ4(raw io.Reader, pt *point, m *marker) *lz4Reader {
	z := &lz4Reader{raw: &consumed{Reader: raw}, m: m}
	z.r = bufio.NewReaderSize(z.raw, 64<<10)
	if pt != nil {
		s := pt.state.(*lz4State)
		z.framed, z.linked, z.sums, z.total, z.longest, z.sum = s.framed, s.linked, s.sums, s.total, s.longest, s.sum
		z.raw.n, z.place, z.out, z.at = pt.in, pt.out, append([]byte(nil), pt.window...), len(pt.window)
	}
	return z
}

// pass marks the place between two blocks, all of the text before which is read.
func (z *lz4Reader) pass() {
	window := z.out
	if !z.framed || !z.linked {
		window = nil
	}
	window = window[max(0, len(window)-lz4Back):]
	in := z.here()
	if in == 0 || !z.m.wants(z.place, len(window)) {
		return
	}
	z.m.mark(&point{out: z.place, in: in, window: append([]byte(nil), window...), state: &lz4State{z.framed, z.linked, z.sums, z.total, z.longest, z.sum}})
}

func (z *lz4Reader) Read(p []byte) (int, error) {
	for z.at == len(z.out) {
		if z.err != nil {
			return 0, z.err
		}
		z.pass()
		if z.err = z.block(); z.err != nil && z.at == len(z.out) {
			return 0, z.err
		}
	}
	n := copy(p, z.out[z.at:])
	z.at += n
	z.m.read(z.place, p[:n])
	z.place += int64(n)
	return n, nil
}

func (z *lz4Reader) here() int64 { return z.raw.n - int64(z.r.Buffered()) }

func (z *lz4Reader) Close() error { return nil }

func (z *lz4Reader) word() (uint32, error) {
	var b [4]byte
	_, err := io.ReadFull(z.r, b[:])
	return binary.LittleEndian.Uint32(b[:]), err
}

func inside(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// frame reads a frame's header, and is io.EOF where the last has ended.
func (z *lz4Reader) frame() error {
	magic, err := z.word()
	if err != nil {
		return err
	}
	if magic>>4 == 0x184D2A5 {
		// A frame to be skipped, by its length.
		n, err := z.word()
		if err == nil {
			_, err = io.CopyN(io.Discard, z.r, int64(n))
		}
		return inside(err)
	}
	if magic != lz4Magic {
		return errors.New("a frame begins with something else")
	}
	header := make([]byte, 2, 16)
	if _, err := io.ReadFull(z.r, header); err != nil {
		return inside(err)
	}
	flags, size := header[0], header[1]>>4&7
	if flags>>6 != 1 || size < 4 {
		return errors.New("a frame of another version")
	}
	more := 1
	if flags&8 != 0 {
		more += 8
	}
	if flags&1 != 0 {
		more += 4
	}
	header = header[:2+more]
	if _, err := io.ReadFull(z.r, header[2:]); err != nil {
		return inside(err)
	}
	var sum xxh32
	sum.reset()
	sum.write(header[:len(header)-1])
	if byte(sum.sum()>>8) != header[len(header)-1] {
		return errors.New("a frame's header is damaged")
	}
	z.linked, z.sums, z.total = flags&0x20 == 0, flags&0x10 != 0, flags&4 != 0
	z.longest = 1 << (8 + 2*size)
	z.framed = true
	z.sum.reset()
	return nil
}

func (z *lz4Reader) block() error {
	if !z.framed {
		if err := z.frame(); err != nil || !z.framed {
			return err
		}
		z.out, z.at = z.out[:0], 0
	}
	n, err := z.word()
	if err != nil {
		return inside(err)
	}
	if n == 0 {
		z.framed = false
		if z.total {
			sum, err := z.word()
			if err != nil {
				return inside(err)
			}
			if sum != z.sum.sum() {
				return errors.New("the checksum is another")
			}
		}
		return nil
	}
	raw := n>>31 != 0
	if n &= 1<<31 - 1; int(n) > z.longest {
		return errLZ4
	}
	if cap(z.in) < int(n) {
		z.in = make([]byte, z.longest)
	}
	z.in = z.in[:n]
	if _, err := io.ReadFull(z.r, z.in); err != nil {
		return inside(err)
	}
	if z.sums {
		sum, err := z.word()
		if err != nil {
			return inside(err)
		}
		var own xxh32
		own.reset()
		own.write(z.in)
		if own.sum() != sum {
			return errLZ4
		}
	}
	back := 0
	if z.linked {
		back = min(len(z.out), lz4Back)
	}
	if cap(z.out) < lz4Back+z.longest {
		grown := make([]byte, back, lz4Back+z.longest)
		copy(grown, z.out[len(z.out)-back:])
		z.out = grown
	} else {
		copy(z.out[:back], z.out[len(z.out)-back:])
		z.out = z.out[:back]
	}
	z.at = back
	if raw {
		z.out = append(z.out, z.in...)
	} else if z.out, err = lz4Block(z.out, z.in, back+z.longest); err != nil {
		z.out = z.out[:back]
		return err
	}
	if z.total {
		z.sum.write(z.out[back:])
	}
	return nil
}

// lz4Block appends what a block holds to out, to a length of most at most.
func lz4Block(out, in []byte, most int) ([]byte, error) {
	long := func(n int) (int, bool) {
		for {
			if len(in) == 0 {
				return 0, false
			}
			b := in[0]
			in = in[1:]
			if n += int(b); b != 255 {
				return n, true
			}
			if n > most {
				return 0, false
			}
		}
	}
	for len(in) > 0 {
		token := in[0]
		in = in[1:]
		var ok bool
		literals := int(token >> 4)
		if literals == 15 {
			if literals, ok = long(literals); !ok {
				return out, errLZ4
			}
		}
		if literals > len(in) || len(out)+literals > most {
			return out, errLZ4
		}
		out = append(out, in[:literals]...)
		if in = in[literals:]; len(in) == 0 {
			return out, nil
		}
		if len(in) < 2 {
			return out, errLZ4
		}
		back := int(in[0]) | int(in[1])<<8
		in = in[2:]
		length := int(token & 15)
		if length == 15 {
			if length, ok = long(length); !ok {
				return out, errLZ4
			}
		}
		length += 4
		if back == 0 || back > len(out) || len(out)+length > most {
			return out, errLZ4
		}
		for length > 0 {
			// What is repeated may reach into itself.
			n := min(length, back)
			from := len(out) - back
			out = append(out, out[from:from+n]...)
			length -= n
		}
	}
	return out, nil
}

// xxh32 is the checksum LZ4's frames hold.
type xxh32 struct {
	v     [4]uint32
	held  [16]byte
	n     int
	total uint64
}

const (
	xx1 uint32 = 2654435761
	xx2 uint32 = 2246822519
	xx3 uint32 = 3266489917
	xx4 uint32 = 668265263
	xx5 uint32 = 374761393
)

func (x *xxh32) reset() {
	one, two := xx1, xx2
	*x = xxh32{v: [4]uint32{one + two, two, 0, -one}}
}

func (x *xxh32) round(b []byte) {
	for i := range x.v {
		x.v[i] = bits.RotateLeft32(x.v[i]+binary.LittleEndian.Uint32(b[i*4:])*xx2, 13) * xx1
	}
}

func (x *xxh32) write(b []byte) {
	x.total += uint64(len(b))
	if x.n > 0 {
		n := copy(x.held[x.n:], b)
		x.n += n
		b = b[n:]
		if x.n < 16 {
			return
		}
		x.round(x.held[:])
		x.n = 0
	}
	for ; len(b) >= 16; b = b[16:] {
		x.round(b)
	}
	x.n = copy(x.held[:], b)
}

func (x *xxh32) sum() uint32 {
	h := x.v[2] + xx5
	if x.total >= 16 {
		h = bits.RotateLeft32(x.v[0], 1) + bits.RotateLeft32(x.v[1], 7) + bits.RotateLeft32(x.v[2], 12) + bits.RotateLeft32(x.v[3], 18)
	}
	h += uint32(x.total)
	b := x.held[:x.n]
	for ; len(b) >= 4; b = b[4:] {
		h = bits.RotateLeft32(h+binary.LittleEndian.Uint32(b)*xx3, 17) * xx4
	}
	for _, c := range b {
		h = bits.RotateLeft32(h+uint32(c)*xx5, 11) * xx1
	}
	h = (h ^ h>>15) * xx2
	h = (h ^ h>>13) * xx3
	return h ^ h>>16
}
