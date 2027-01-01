package dumpfile

import (
	"encoding/binary"
	"slices"
)

// LZMA2 is what an xz file's blocks are packed by: chunks of up to 2 MB of text, each by LZMA in up to 64 kB, or as it
// is. A chunk goes on with the text before it, as far back as the dictionary is long, and with the odds of LZMA's bits
// as those before have left them, unless it says otherwise.

const (
	lzmaChunk  = 2 << 20
	lzmaStates = 12
	// lzmaOdds is how likely a bit is where nothing is known, of 2048.
	lzmaOdds = 1 << 10
)

type lzmaLengths struct {
	longer, longest uint16
	low, mid        [16][8]uint16
	high            [256]uint16
}

// lzmaState is what a chunk leaves to the next beside the text.
type lzmaState struct {
	lc, lp, pb uint8
	// bare is that the next chunk must set those, and empty that it must begin the dictionary.
	bare, empty bool
	state       uint8
	last        [4]uint32

	match, longRepeat                              [lzmaStates][16]uint16
	repeat, repeatFirst, repeatSecond, repeatThird [lzmaStates]uint16
	slots                                          [4][64]uint16
	far                                            [115]uint16
	align                                          [16]uint16
	lengths, repeatLengths                         lzmaLengths
	literals                                       [16][0x300]uint16
}

func evenOdds(odds []uint16) {
	for i := range odds {
		odds[i] = lzmaOdds
	}
}

func (l *lzmaLengths) reset() {
	l.longer, l.longest = lzmaOdds, lzmaOdds
	for i := range l.low {
		evenOdds(l.low[i][:])
		evenOdds(l.mid[i][:])
	}
	evenOdds(l.high[:])
}

func (s *lzmaState) reset() {
	s.state, s.last = 0, [4]uint32{}
	for i := range s.match {
		evenOdds(s.match[i][:])
		evenOdds(s.longRepeat[i][:])
	}
	for _, odds := range [][]uint16{s.repeat[:], s.repeatFirst[:], s.repeatSecond[:], s.repeatThird[:], s.far[:], s.align[:]} {
		evenOdds(odds)
	}
	for i := range s.slots {
		evenOdds(s.slots[i][:])
	}
	for i := range s.literals {
		evenOdds(s.literals[i][:])
	}
	s.lengths.reset()
	s.repeatLengths.reset()
}

// lzma2 unpacks chunks.
type lzma2 struct {
	lzmaState
	// text is what is unpacked, of which at least the dictionary's length is kept, and began how much was before it
	// since the dictionary's begin, below zero where that is in it.
	text  []byte
	began int64
	dict  int64
	in    lzmaBits
}

func newLZMA2(dict int64) *lzma2 {
	return &lzma2{lzmaState: lzmaState{bare: true, empty: true}, dict: dict}
}

// lzmaHead is a chunk's.
type lzmaHead struct {
	control byte
	// size is what it takes after its head, and text what it unpacks to.
	size, text int
	props      byte
}

// lzmaHeadSize is how long a chunk's head is, by its first byte, and zero for none.
func lzmaHeadSize(control byte) int {
	switch {
	case control == 0:
		return 1
	case control < 3:
		return 3
	case control < 0x80:
		return 0
	case control < 0xC0:
		return 5
	}
	return 6
}

func lzmaHeadOf(b []byte) lzmaHead {
	h := lzmaHead{control: b[0]}
	switch {
	case h.control == 0:
	case h.control < 0x80:
		h.size = int(binary.BigEndian.Uint16(b[1:])) + 1
		h.text = h.size
	default:
		h.text = int(h.control&0x1F)<<16 + int(binary.BigEndian.Uint16(b[1:])) + 1
		h.size = int(binary.BigEndian.Uint16(b[3:])) + 1
		if h.control >= 0xC0 {
			h.props = b[5]
		}
	}
	return h
}

// unpack adds a chunk's text to the text. It is false where the chunk is damaged.
func (z *lzma2) unpack(h lzmaHead, packed []byte) bool {
	if h.control == 1 || h.control >= 0xE0 {
		z.empty, z.bare = false, true
		z.began = -int64(len(z.text))
	}
	if z.empty {
		return false
	}
	at := len(z.text)
	if h.control < 0x80 {
		z.text = append(z.text, packed...)
		return true
	}
	switch {
	case h.control >= 0xC0:
		p := h.props
		if p >= 9*5*5 {
			return false
		}
		z.lc, z.lp, z.pb = p%9, p/9%5, p/45
		if z.lc+z.lp > 4 {
			return false
		}
		z.bare = false
		z.reset()
	case z.bare:
		return false
	case h.control >= 0xA0:
		z.reset()
	}
	z.text = slices.Grow(z.text, h.text)[:at+h.text]
	return z.in.begin(packed) && z.decode(at) && z.in.ended()
}

// trim lets go of text that is no longer repeated, once there is as much of it again.
func (z *lzma2) trim() {
	if most := int(z.dict); len(z.text) > 2*most+lzmaChunk {
		from := len(z.text) - most
		z.began += int64(from)
		z.text = z.text[:copy(z.text, z.text[from:])]
	}
}

// lzmaBits reads bits by their odds.
type lzmaBits struct {
	width, code uint32
	b           []byte
	at          int
}

func (r *lzmaBits) begin(b []byte) bool {
	if len(b) < 5 || b[0] != 0 {
		return false
	}
	*r = lzmaBits{width: 1<<32 - 1, code: binary.BigEndian.Uint32(b[1:]), b: b, at: 5}
	return true
}

func (r *lzmaBits) ended() bool {
	if r.width < 1<<24 {
		r.code = r.code<<8 | r.byte()
	}
	return r.at == len(r.b) && r.code == 0
}

// byte is the next, and zero past the end, which ended tells of.
func (r *lzmaBits) byte() uint32 {
	r.at++
	if r.at > len(r.b) {
		return 0
	}
	return uint32(r.b[r.at-1])
}

func (r *lzmaBits) bit(odds *uint16) uint32 {
	if r.width < 1<<24 {
		r.width, r.code = r.width<<8, r.code<<8|r.byte()
	}
	p := uint32(*odds)
	bound := r.width >> 11 * p
	if r.code < bound {
		r.width = bound
		*odds = uint16(p + (2048-p)>>5)
		return 0
	}
	r.width -= bound
	r.code -= bound
	*odds = uint16(p - p>>5)
	return 1
}

// tree reads the bits of a number from the highest on, after a one: as many as the odds are for.
func (r *lzmaBits) tree(odds []uint16) uint32 {
	width, code, b, at := r.width, r.code, r.b, r.at
	n := uint32(1)
	for n < uint32(len(odds)) {
		if width < 1<<24 {
			width, code = width<<8, code<<8
			if at < len(b) {
				code |= uint32(b[at])
			}
			at++
		}
		p := uint32(odds[n])
		bound := width >> 11 * p
		if code < bound {
			width = bound
			odds[n] = uint16(p + (2048-p)>>5)
			n <<= 1
		} else {
			width -= bound
			code -= bound
			odds[n] = uint16(p - p>>5)
			n = n<<1 | 1
		}
	}
	r.width, r.code, r.at = width, code, at
	return n
}

// back reads n bits of a number from the lowest on.
func (r *lzmaBits) back(odds []uint16, n int) uint32 {
	out, m := uint32(0), uint32(1)
	for i := range n {
		bit := r.bit(&odds[m])
		m = m<<1 | bit
		out |= bit << i
	}
	return out
}

// even reads n bits that are as likely one as zero.
func (r *lzmaBits) even(n int) uint32 {
	out := uint32(0)
	for range n {
		if r.width < 1<<24 {
			r.width, r.code = r.width<<8, r.code<<8|r.byte()
		}
		r.width >>= 1
		if out <<= 1; r.code >= r.width {
			r.code -= r.width
			out |= 1
		}
	}
	return out
}

func (r *lzmaBits) length(l *lzmaLengths, at uint32) int {
	if r.bit(&l.longer) == 0 {
		return int(r.tree(l.low[at][:])) - 8 + 2
	}
	if r.bit(&l.longest) == 0 {
		return int(r.tree(l.mid[at][:])) - 8 + 10
	}
	return int(r.tree(l.high[:])) - 256 + 18
}

// decode fills the text from a place to its end.
func (z *lzma2) decode(pos int) bool {
	r, text := &z.in, z.text
	// Places count from the dictionary's begin.
	shift := uint32(z.began)
	places, lines := uint32(1)<<z.pb-1, uint32(1)<<z.lp-1
	lc := z.lc
	state := z.state
	last := z.last
	for pos < len(text) {
		at := uint32(pos) + shift
		place := at & places
		if r.bit(&z.match[state][place]) == 0 {
			before := byte(0)
			if z.began+int64(pos) > 0 {
				before = text[pos-1]
			}
			odds := z.literals[(at&lines)<<lc|uint32(before)>>(8-lc)][:]
			if state < 7 {
				text[pos] = byte(r.tree(odds[:0x100]))
			} else {
				if int64(last[0]) >= z.held(pos) {
					return false
				}
				text[pos] = r.unlike(odds, uint32(text[pos-int(last[0])-1]))
			}
			pos++
			switch {
			case state < 4:
				state = 0
			case state < 10:
				state -= 3
			default:
				state -= 6
			}
			continue
		}
		n := 0
		if r.bit(&z.repeat[state]) == 0 {
			last[3], last[2], last[1] = last[2], last[1], last[0]
			n = r.length(&z.lengths, place)
			slot := r.tree(z.slots[min(n-2, 3)][:]) - 64
			if last[0] = slot; slot >= 4 {
				low := int(slot>>1) - 1
				base := (2 | slot&1) << low
				if slot < 14 {
					last[0] = base + r.back(z.far[base-slot:], low)
				} else {
					last[0] = base + r.even(low-4)<<4
					last[0] += r.back(z.align[:], 4)
				}
			}
			if state < 7 {
				state = 7
			} else {
				state = 10
			}
		} else {
			if r.bit(&z.repeatFirst[state]) == 0 {
				if r.bit(&z.longRepeat[state][place]) == 0 {
					if state < 7 {
						state = 9
					} else {
						state = 11
					}
					n = 1
				}
			} else if r.bit(&z.repeatSecond[state]) == 0 {
				last[0], last[1] = last[1], last[0]
			} else if r.bit(&z.repeatThird[state]) == 0 {
				last[0], last[1], last[2] = last[2], last[0], last[1]
			} else {
				last[0], last[1], last[2], last[3] = last[3], last[0], last[1], last[2]
			}
			if n == 0 {
				n = r.length(&z.repeatLengths, place)
				if state < 7 {
					state = 8
				} else {
					state = 11
				}
			}
		}
		if int64(last[0]) >= z.held(pos) || n > len(text)-pos {
			return false
		}
		from, far := pos-int(last[0])-1, int(last[0])+1
		if far >= n {
			copy(text[pos:pos+n], text[from:from+n])
		} else {
			for i := range n {
				text[pos+i] = text[from+i]
			}
		}
		pos += n
	}
	z.state, z.last = state, last
	return true
}

// held is how far back a place's text may be repeated from.
func (z *lzma2) held(pos int) int64 { return min(z.began+int64(pos), z.dict) }

// unlike reads a byte that is likely to differ from another, which the text before would go on with.
func (r *lzmaBits) unlike(odds []uint16, other uint32) byte {
	n, same := uint32(1), uint32(0x100)
	for n < 0x100 {
		other <<= 1
		likely := other & same
		bit := r.bit(&odds[same+likely+n])
		n = n<<1 | bit
		if bit == 0 {
			same &^= likely
		} else {
			same &= likely
		}
	}
	return byte(n)
}
