package dumpfile

import (
	"bytes"
	"cmp"
	"compress/bzip2"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
)

// bzip2's format is blocks of up to 900 kB of text, each packed by itself and begun by a number of 48 bits, at any bit
// of the file. So each is unpacked as a file of its own, several at once, and a read begins at any of them.

const (
	bzip2Block = 0x314159265359
	bzip2End   = 0x177245385090
	// bzip2Most is more than a block of 900 kB takes, with the codes at their longest.
	bzip2Most = 4 << 20
)

var (
	errBzip2     = errors.New("it is damaged")
	errBzip2Head = errors.New("after its end: invalid header")
	errBzip2Sum  = errors.New("invalid checksum")
)

// bzip2Shifts says for each byte in which bits of the byte before it a number may begin, by its second whole byte.
var bzip2Shifts = func() (out [256]uint8) {
	for _, n := range []uint64{bzip2Block, bzip2End} {
		for shift := range 8 {
			out[byte(n>>(32+shift))] |= 1 << shift
		}
	}
	return out
}()

// bzip2Parts finds the blocks.
type bzip2Parts struct {
	r io.Reader
	// buf is what is read and not passed yet, from a place on.
	buf   []byte
	place int64
	ended error
	// bit is where the next block, or the stream's end, is from the start of buf.
	bit int
	bzip2State
}

// bzip2State is a point's: the bit of its first byte that the block begins at, the size of the stream's blocks as its
// header has it, and the sum of the blocks before.
type bzip2State struct {
	shift uint8
	level byte
	sum   uint32
}

func newBzip2(raw io.Reader, pt *point, m *marker) (*ahead, error) {
	b := &bzip2Parts{r: raw}
	if pt == nil {
		if err := b.header(); err != nil {
			return nil, inside(err)
		}
	} else {
		b.place, b.bzip2State = pt.in, pt.state.(bzip2State)
		b.bit = int(b.shift)
	}
	return newAhead(b, pt, m), nil
}

func (b *bzip2Parts) here() int64 { return b.place + int64(b.bit/8) }

// fill reads on until so many bytes are held.
func (b *bzip2Parts) fill(n int) error {
	for len(b.buf) < n && b.ended == nil {
		at := len(b.buf)
		b.buf = append(b.buf, make([]byte, max(n-at, 64<<10))...)
		got, err := io.ReadFull(b.r, b.buf[at:])
		if b.buf = b.buf[:at+got]; err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
		b.ended = err
	}
	if len(b.buf) < n {
		return inside(b.ended)
	}
	return nil
}

// header reads that of a stream, at a whole byte. It is io.EOF where nothing but zeros follows.
func (b *bzip2Parts) header() error {
	at := (b.bit + 7) / 8
	b.buf, b.place, b.bit = b.buf[at:], b.place+int64(at), 0
	for first := b.place == 0; ; {
		err := b.fill(4)
		if rest := bytes.TrimLeft(b.buf, "\x00"); !first && len(rest) == 0 && b.ended != nil {
			return b.ended
		} else if !first && len(rest) < len(b.buf) {
			if len(rest) > 0 {
				return errBzip2Head
			}
			b.place, b.buf = b.place+int64(len(b.buf)), nil
			continue
		}
		if err != nil {
			return err
		}
		if string(b.buf[:3]) != "BZh" || b.buf[3] < '1' || b.buf[3] > '9' {
			return errBzip2Head
		}
		b.level, b.sum, b.bit = b.buf[3], 0, 32
		return nil
	}
}

// number is the 48 bits at a bit, and the 32 after them.
func (b *bzip2Parts) number(bit int) (uint64, uint32, error) {
	if err := b.fill((bit + 87) / 8); err != nil {
		return 0, 0, err
	}
	// Those that begin at a whole byte end at one, which may be the file's last.
	var held [11]byte
	copy(held[:], b.buf[bit/8:])
	shift := bit % 8
	n := binary.BigEndian.Uint64(held[:]) << shift >> 16
	sum := binary.BigEndian.Uint64(held[3:]) << shift << 24 >> 32
	return n, uint32(sum), nil
}

func (b *bzip2Parts) next() (*part, error) {
	for {
		n, sum, err := b.number(b.bit)
		if err != nil {
			return nil, err
		}
		switch n {
		case bzip2End:
			if sum != b.sum {
				return nil, errBzip2Sum
			}
			b.bit += 80
			if err := b.header(); err != nil {
				return nil, err
			}
			continue
		case bzip2Block:
		default:
			return nil, errBzip2
		}
		at := b.bit / 8
		b.buf, b.place, b.bit = b.buf[at:], b.place+int64(at), b.bit%8
		state := bzip2State{uint8(b.bit), b.level, b.sum}
		b.sum = bits.RotateLeft32(b.sum, 1) ^ sum
		end, err := b.find(b.bit + 80)
		if err != nil {
			return nil, err
		}
		alone := bzip2Alone(b.buf, b.bit, end, b.level, sum)
		p := &part{in: b.place, state: state, size: 6 << 20, unpack: func(give func([]byte) error) error {
			r := bzip2.NewReader(bytes.NewReader(alone))
			for {
				text := make([]byte, 256<<10)
				n, err := 0, error(nil)
				// io.ReadFull tells of a short read as the reader does of a block that is damaged.
				for more := 0; n < len(text) && err == nil; n += more {
					more, err = r.Read(text[n:])
				}
				if n > 0 {
					if err := give(text[:n]); err != nil {
						return err
					}
				}
				if err == io.EOF {
					return nil
				} else if err != nil {
					return errBzip2
				}
			}
		}}
		b.bit = end
		return p, nil
	}
}

// find is the bit from one on that the next block, or the stream's end, begins at.
func (b *bzip2Parts) find(bit int) (int, error) {
	var wrong error
	for at := bit / 8; at < bzip2Most; at++ {
		if at+32 > len(b.buf) && b.ended == nil {
			if err := b.fill(at + 256<<10); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
				return 0, err
			}
		}
		if at+10 > len(b.buf) {
			return 0, cmp.Or(wrong, inside(b.ended))
		}
		shifts := bzip2Shifts[b.buf[at+1]]
		for ; shifts != 0; shifts &= shifts - 1 {
			found := 8*at + bits.TrailingZeros8(shifts)
			if found < bit || (found+87)/8 > len(b.buf) {
				continue
			}
			switch n, sum, _ := b.number(found); n {
			case bzip2End:
				if sum == b.sum {
					return found, nil
				}
				wrong = errBzip2Sum
			case bzip2Block:
				// The bits of a block's text may be the same: what follows is a bit that is zero, and the number of a row
				// of the block.
				if found/8+15 > len(b.buf) {
					continue
				}
				after := binary.BigEndian.Uint32(b.buf[found/8+10:]) << (found % 8) >> 7
				if after <= uint32(b.level-'0')*100_000 {
					return found, nil
				}
			}
		}
	}
	return 0, errBzip2
}

// bzip2Alone is a file of one block, whose sum is the file's.
func bzip2Alone(buf []byte, from, to int, level byte, sum uint32) []byte {
	size := to - from
	out := append(make([]byte, 0, size/8+20), 'B', 'Z', 'h', level)
	at, shift := from/8, from%8
	for range size / 8 {
		out = append(out, buf[at]<<shift|byte(uint16(buf[at+1])>>(8-shift)))
		at++
	}
	// The last bits of it, the number of the end, and the sum.
	var tail [12]byte
	binary.BigEndian.PutUint64(tail[:], bzip2End<<16|uint64(sum>>16))
	binary.BigEndian.PutUint16(tail[8:], uint16(sum))
	rest := size % 8
	last := byte(0)
	if rest > 0 {
		last = (buf[at]<<shift | byte(uint16(buf[at+1])>>(8-shift))) &^ (0xff >> rest)
	}
	for _, c := range tail[:10] {
		out = append(out, last|c>>rest)
		last = byte(uint16(c) << (8 - rest))
	}
	if rest == 0 {
		return out
	}
	return append(out, last)
}
