package dumpfile

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/adler32"
	"hash/crc32"
	"io"

	"github.com/klauspost/compress/flate"
)

var (
	errGzipHeader = errors.New("invalid header")
	errGzipSum    = errors.New("invalid checksum")
)

// deflated reads gzip's format, one member after another, or the one stream of zlib's.
type deflated struct {
	r    *bufio.Reader
	in   *consumed
	zlib bool
	text io.ReadCloser
	// body is where the member's text begins in what is compressed, and out the place in the text.
	body, out int64
	// sum is of the member's text so far, and size its length.
	sum, size uint32
	m         *marker
	// at is where the member's text began in the whole text.
	at  int64
	err error
}

// deflatedState is what a reader needs to go on inside of a member. One with no body is at a member's start.
type deflatedState struct {
	body, at  int64
	bit       uint8
	sum, size uint32
	// summed is that the sum is known, which is once the text before the point is read.
	summed bool
}

// consumed counts what is read of a stream that began at a place.
type consumed struct {
	io.Reader
	n int64
}

func (c *consumed) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += int64(n)
	return n, err
}

func newDeflated(raw io.Reader, how packing, pt *point, m *marker) (*deflated, error) {
	z := &deflated{in: &consumed{Reader: raw}, zlib: how == zlibbed, m: m}
	z.r = bufio.NewReaderSize(z.in, 64<<10)
	if pt == nil {
		return z, z.member()
	}
	z.in.n, z.out = pt.in, pt.out
	s := pt.state.(*deflatedState)
	if s.body == 0 {
		return z, z.member()
	}
	z.body, z.at, z.sum, z.size = s.body, s.at, s.sum, s.size
	z.text = flate.NewReaderOpts(z.r, flate.WithEobCallback(z.passed), flate.WithResumeFrom(flate.InflateCheckpoint{
		UncompressedOffset: pt.out - s.at, CompressedOffset: pt.in - s.body, BitOffset: s.bit, Window: pt.window,
	}))
	return z, nil
}

// here is the place in what is compressed.
func (z *deflated) here() int64 { return z.in.n - int64(z.r.Buffered()) }

// passed is called as each block of a member ends, which may be before its text is asked for.
func (z *deflated) passed(at flate.InflateCheckpoint) {
	out := z.at + at.UncompressedOffset
	if at.Final || !z.m.wants(out, len(at.Window)) {
		return
	}
	z.m.mark(&point{
		out: out, in: z.body + at.CompressedOffset, window: append([]byte(nil), at.Window...),
		state: &deflatedState{body: z.body, at: z.at, bit: at.BitOffset},
	})
}

// member reads a member's header. It is io.EOF where there is none.
func (z *deflated) member() error {
	start := z.here()
	var err error
	if z.zlib {
		err = z.zlibHeader()
	} else {
		err = z.gzipHeader()
	}
	if err != nil {
		return err
	}
	if start > 0 && z.m.wants(z.out, 0) {
		z.m.mark(&point{out: z.out, in: start, state: &deflatedState{}})
	}
	z.body, z.at, z.sum, z.size = z.here(), z.out, 0, 0
	if z.zlib {
		z.sum = 1
	}
	z.text = flate.NewReaderOpts(z.r, flate.WithEobCallback(z.passed))
	return nil
}

func (z *deflated) zlibHeader() error {
	var h [2]byte
	if _, err := io.ReadFull(z.r, h[:]); err != nil {
		return err
	}
	if h[0]&15 != 8 || h[0]>>4 > 7 || binary.BigEndian.Uint16(h[:])%31 != 0 || h[1]&32 != 0 {
		return errGzipHeader
	}
	return nil
}

func (z *deflated) gzipHeader() error {
	var h [10]byte
	if n, err := io.ReadFull(z.r, h[:]); err != nil {
		if z.out > 0 && [10]byte{} == h && err == io.ErrUnexpectedEOF && n > 0 {
			err = io.EOF
		}
		return err
	}
	if z.out > 0 && h == [10]byte{} {
		return z.zeros()
	}
	if h[0] != 0x1f || h[1] != 0x8b || h[2] != 8 || h[3]>>5 != 0 {
		return errGzipHeader
	}
	sum := crc32.ChecksumIEEE(h[:])
	take := func(n int) ([]byte, error) {
		b := make([]byte, n)
		_, err := io.ReadFull(z.r, b)
		sum = crc32.Update(sum, crc32.IEEETable, b)
		return b, inside(err)
	}
	if h[3]&4 != 0 {
		n, err := take(2)
		if err == nil {
			_, err = take(int(binary.LittleEndian.Uint16(n)))
		}
		if err != nil {
			return err
		}
	}
	for _, flag := range []byte{8, 16} {
		// The name of the file, and a comment, each up to a zero.
		for n := 0; h[3]&flag != 0; n++ {
			b, err := take(1)
			if err != nil {
				return err
			}
			if b[0] == 0 {
				break
			}
			if n > 64<<10 {
				return errGzipHeader
			}
		}
	}
	if h[3]&2 != 0 {
		own := uint16(sum)
		if b, err := take(2); err != nil {
			return err
		} else if binary.LittleEndian.Uint16(b) != own {
			return errGzipHeader
		}
	}
	return nil
}

// zeros reads what fills a file up to the length of a tape's block, which gzip too passes over.
func (z *deflated) zeros() error {
	for {
		b, err := z.r.ReadByte()
		if err != nil {
			return err
		}
		if b != 0 {
			return errGzipHeader
		}
	}
}

func (z *deflated) Read(p []byte) (int, error) {
	for {
		if z.err != nil {
			return 0, z.err
		}
		n, err := z.text.Read(p)
		z.took(p[:n])
		if err != nil {
			if z.err = z.failed(err); n == 0 {
				continue
			}
		}
		return n, nil
	}
}

// took sums what is unpacked, and what is before a point apart, for the sum to go on from there.
func (z *deflated) took(text []byte) {
	rest := text
	if z.m != nil && z.m.next != nil && z.m.next.out >= z.out && z.m.next.out <= z.out+int64(len(text)) {
		if s := z.m.next.state.(*deflatedState); s.body > 0 && !s.summed {
			before := rest[:z.m.next.out-z.out]
			z.add(before)
			s.sum, s.size, s.summed = z.sum, z.size, true
			rest = rest[len(before):]
		}
	}
	z.add(rest)
	z.m.read(z.out, text)
	z.out += int64(len(text))
}

func (z *deflated) add(text []byte) {
	if z.size += uint32(len(text)); z.zlib {
		z.sum = adler(z.sum, text)
	} else {
		z.sum = crc32.Update(z.sum, crc32.IEEETable, text)
	}
}

// adler goes on with the sum of zlib's format.
func adler(sum uint32, text []byte) uint32 {
	h := adler32.New()
	if err := h.(interface{ UnmarshalBinary([]byte) error }).UnmarshalBinary(binary.BigEndian.AppendUint32([]byte("adl\x01"), sum)); err != nil {
		panic(err)
	}
	_, _ = h.Write(text)
	return h.Sum32()
}

// failed is what a member's end, or its error, is for the whole: nil where another member follows.
func (z *deflated) failed(err error) error {
	if err != io.EOF {
		return err
	}
	var b [8]byte
	tail := b[:]
	if z.zlib {
		tail = b[:4]
	}
	if _, err := io.ReadFull(z.r, tail); err != nil {
		return inside(err)
	}
	if z.zlib {
		if binary.BigEndian.Uint32(tail) != z.sum {
			return errGzipSum
		}
		return io.EOF
	}
	if binary.LittleEndian.Uint32(tail) != z.sum || binary.LittleEndian.Uint32(tail[4:]) != z.size {
		return errGzipSum
	}
	if err := z.member(); err != nil {
		if err != io.EOF && !errors.Is(err, io.ErrUnexpectedEOF) {
			err = fmt.Errorf("after its end: %w", err)
		}
		return err
	}
	return nil
}

func (z *deflated) Close() error { return nil }
