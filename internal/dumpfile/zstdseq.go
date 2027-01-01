package dumpfile

import (
	"encoding/binary"
	"math/bits"
	"slices"
)

// What a block of a zstd frame leaves to the blocks after it is its last three distances, and its tables of codes
// (RFC 8878, 3.1.1.3). They are read from it without its text, and told to another reader by a block made for that.

// The codes of a sequence, in the order that a block describes their tables in.
const (
	zstdLiterals = iota
	zstdOffset
	zstdMatch
)

// How the table of a code is given.
const (
	zstdOwnTable   = 0
	zstdOneCode    = 1
	zstdTableGiven = 2
	zstdSameTable  = 3
)

// zstdCode is how a code's table was given last, and as what.
type zstdCode struct {
	mode  byte
	given []byte
}

// zstdParts are those of a compressed block.
type zstdParts struct {
	// tree is that its literals bring a Huffman tree, literals how long that part is, and text what it unpacks to.
	tree           bool
	literals, text int
	count          int
	codes          [3]zstdCode
	rest           []byte
}

func zstdPartsOf(b []byte) (out zstdParts, ok bool) {
	if len(b) < 2 {
		return out, false
	}
	var first [8]byte
	copy(first[:], b)
	n := binary.LittleEndian.Uint64(first[:])
	kind, format := n&3, n>>2&3
	size, text, packed := uint64(0), uint64(0), uint64(0)
	if kind < 2 {
		switch format {
		case 0, 2:
			size, text = 1, n>>3&31
		case 1:
			size, text = 2, n>>4&0xFFF
		case 3:
			size, text = 3, n>>4&0xFFFFF
		}
		if packed = text; kind == 1 {
			packed = 1
		}
	} else {
		switch format {
		case 0, 1:
			size, text, packed = 3, n>>4&0x3FF, n>>14&0x3FF
		case 2:
			size, text, packed = 4, n>>4&0x3FFF, n>>18&0x3FFF
		case 3:
			size, text, packed = 5, n>>4&0x3FFFF, n>>22&0x3FFFF
		}
	}
	if size+packed >= uint64(len(b)) {
		return out, false
	}
	out.tree, out.literals, out.text = kind == 2, int(size+packed), int(text)
	b = b[out.literals:]
	head := 1
	switch c := int(b[0]); {
	case c == 0:
		return out, len(b) == 1
	case c < 128:
		out.count = c
	case c < 255 && len(b) > 1:
		out.count, head = (c-128)<<8+int(b[1]), 2
	case c == 255 && len(b) > 2:
		out.count, head = int(b[1])+int(b[2])<<8+0x7F00, 3
	}
	if out.count == 0 || len(b) < head+1 || b[head]&3 != 0 {
		return out, false
	}
	modes := b[head]
	b = b[head+1:]
	for i := range out.codes {
		mode, n := modes>>(6-2*i)&3, 0
		switch mode {
		case zstdOneCode:
			if n = 1; len(b) == 0 || int(b[0]) >= zstdCodes[i] {
				return out, false
			}
		case zstdTableGiven:
			if _, n, ok = readZstdShares(b, i); !ok {
				return out, false
			}
		}
		out.codes[i], b = zstdCode{mode, b[:n]}, b[n:]
	}
	out.rest = b
	return out, true
}

// zstdLeft is what the blocks so far leave to the next.
type zstdLeft struct {
	// offsets are the last distances, each zero where it is not known.
	offsets [3]int64
	codes   [3]zstdCode
	// tree is the place of the literals that brought the last Huffman tree, whose length and text follow. It is zero
	// where none did.
	tree           int64
	literals, text int
}

func (l *zstdLeft) clone() zstdLeft {
	out := *l
	for i := range out.codes {
		out.codes[i].given = slices.Clone(out.codes[i].given)
	}
	return out
}

// pass goes on over a block whose literals begin at a place. The distances are read where they are asked for.
func (l *zstdLeft) pass(b []byte, at int64, distances bool) bool {
	p, ok := zstdPartsOf(b)
	if !ok {
		return false
	}
	if p.tree {
		l.tree, l.literals, l.text = at, p.literals, p.text
	}
	if p.count == 0 {
		return true
	}
	for i, c := range p.codes {
		if c.mode != zstdSameTable {
			l.codes[i].mode, l.codes[i].given = c.mode, append(l.codes[i].given[:0], c.given...)
		}
	}
	if !distances || !l.move(&p) {
		l.offsets = [3]int64{}
	}
	return true
}

var (
	zstdExtra = [3][]uint8{
		zstdLiterals: append(make([]uint8, 16), 1, 1, 1, 1, 2, 2, 3, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16),
		zstdOffset:   nil,
		zstdMatch:    append(make([]uint8, 32), 1, 1, 1, 1, 2, 2, 3, 3, 4, 4, 5, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16),
	}

	// zstdCodes is how many codes each has, zstdMostLog the longest index of a table of theirs.
	zstdCodes   = [3]int{36, 32, 53}
	zstdMostLog = [3]int{9, 8, 9}

	zstdOwnTables = func() (out [3]*zstdTable) {
		for i, own := range [3]struct {
			log    int
			shares []int16
		}{
			{6, []int16{4, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 2, 2, 3, 2, 1, 1, 1, 1, 1, -1, -1, -1, -1}},
			{5, []int16{1, 1, 1, 1, 1, 1, 2, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, -1, -1, -1, -1, -1}},
			{6, []int16{
				1, 4, 3, 2, 2, 2, 2, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
				-1, -1, -1, -1, -1, -1, -1,
			}},
		} {
			s := zstdShares{log: own.log, count: len(own.shares)}
			copy(s.of[:], own.shares)
			out[i] = s.table()
		}
		return out
	}()
)

// zstdBase is the least length that a code stands for.
func zstdBase(which int, code uint8) int {
	n := 0
	if which == zstdMatch {
		n = 3
	}
	for _, extra := range zstdExtra[which][:code] {
		n += 1 << extra
	}
	return n
}

// tables are those of the codes, nil where one can't be read.
func (l *zstdLeft) tables() (out [3]*zstdTable, ok bool) {
	for i, c := range l.codes {
		switch c.mode {
		case zstdOwnTable:
			out[i] = zstdOwnTables[i]
		case zstdOneCode:
			out[i] = &zstdTable{cells: []zstdCell{{symbol: c.given[0]}}}
		default:
			s, _, ok := readZstdShares(c.given, i)
			if !ok {
				return out, false
			}
			if out[i] = s.table(); out[i] == nil {
				return out, false
			}
		}
	}
	return out, true
}

// move works out the distances after a block's sequences. It is false where those can't be read.
func (l *zstdLeft) move(p *zstdParts) bool {
	tables, ok := l.tables()
	if !ok {
		return false
	}
	in := newBackward(p.rest)
	literals := in.take(tables[zstdLiterals].log)
	offset := in.take(tables[zstdOffset].log)
	match := in.take(tables[zstdMatch].log)
	for n := range p.count {
		ll, of, ml := tables[zstdLiterals].cells[literals], tables[zstdOffset].cells[offset], tables[zstdMatch].cells[match]
		value := int64(1)<<of.symbol + int64(in.take(int(of.symbol)))
		in.take(int(zstdExtra[zstdMatch][ml.symbol]))
		in.take(int(zstdExtra[zstdLiterals][ll.symbol]))
		l.offsets = zstdMoved(l.offsets, value, ll.symbol == 0)
		if n < p.count-1 {
			literals = uint64(ll.base) + in.take(int(ll.bits))
			match = uint64(ml.base) + in.take(int(ml.bits))
			offset = uint64(of.base) + in.take(int(of.bits))
		}
		if in.left < 0 {
			return false
		}
	}
	return in.left == 0
}

// zstdMoved are the last distances after a sequence of a value, which names one of them where it is below 4: another
// one where the sequence has no literals.
func zstdMoved(last [3]int64, value int64, bare bool) [3]int64 {
	if value > 3 {
		return [3]int64{value - 3, last[0], last[1]}
	}
	if bare {
		value++
	}
	switch value {
	case 2:
		return [3]int64{last[1], last[0], last[2]}
	case 3:
		return [3]int64{last[2], last[0], last[1]}
	case 4:
		return [3]int64{max(last[0]-1, 0), last[0], last[1]}
	}
	return last
}

// again is a block that leaves what the blocks so far do, after the distances before, and how much text it gives. It
// has literals, those that brought the tree, and one sequence. It is false where no block of at most that size does.
func (l *zstdLeft) again(literals []byte, most int) (block []byte, before [3]int64, text int, ok bool) {
	tables, ok := l.tables()
	if !ok || slices.Contains(l.offsets[:], 0) {
		return nil, before, 0, false
	}
	// The cell of each table that says the least. That of the distance is one whose sequence leads to those wanted.
	var at [3]int
	for _, i := range []int{zstdLiterals, zstdMatch} {
		for n, c := range tables[i].cells {
			if c.symbol < tables[i].cells[at[i]].symbol {
				at[i] = n
			}
		}
	}
	first := tables[zstdLiterals].cells[at[zstdLiterals]].symbol
	a, b, c := l.offsets[0], l.offsets[1], l.offsets[2]
	value := int64(0)
	for n, cell := range tables[zstdOffset].cells {
		switch {
		case int(cell.symbol) == bits.Len64(uint64(a+3))-1:
			value, before = a+3, [3]int64{b, c, 1}
		case cell.symbol == 0 && first > 0:
			value, before = 1, l.offsets
		case cell.symbol == 0:
			value, before = 1, [3]int64{b, a, c}
		case cell.symbol == 1 && first > 0:
			value, before = 2, [3]int64{b, a, c}
		case cell.symbol == 1:
			value, before = 2, [3]int64{b, c, a}
		default:
			continue
		}
		at[zstdOffset] = n
		break
	}
	if value == 0 {
		return nil, before, 0, false
	}
	run := zstdBase(zstdLiterals, first)
	if text = l.text; len(literals) == 0 {
		// Of one letter.
		text = run
		literals = []byte{1 | 3<<2 | byte(run<<4), byte(run >> 4), byte(run >> 12), 0}
	}
	if run > text {
		return nil, before, 0, false
	}
	block = append(slices.Clone(literals), 1, l.codes[0].mode<<6|l.codes[1].mode<<4|l.codes[2].mode<<2)
	for _, c := range l.codes {
		block = append(block, c.given...)
	}
	// The bits are read from the last to the first, which a bit of its own is before.
	match := tables[zstdMatch].cells[at[zstdMatch]].symbol
	size := bits.Len64(uint64(value)) - 1
	var w forward
	w.put(0, int(zstdExtra[zstdLiterals][first]))
	w.put(0, int(zstdExtra[zstdMatch][match]))
	w.put(uint64(value)&(1<<size-1), size)
	w.put(uint64(at[zstdMatch]), tables[zstdMatch].log)
	w.put(uint64(at[zstdOffset]), tables[zstdOffset].log)
	w.put(uint64(at[zstdLiterals]), tables[zstdLiterals].log)
	w.put(1, 1)
	block, text = append(block, w.b...), text+zstdBase(zstdMatch, match)
	return block, before, text, max(len(block), text) <= most
}

// zstdTable is that of a code by finite state entropy (RFC 8878, 4.1).
type zstdTable struct {
	log   int
	cells []zstdCell
}

type zstdCell struct {
	symbol, bits uint8
	base         uint16
}

// zstdShares is how much of a table each code has, below zero for less than one part.
type zstdShares struct {
	log, count int
	of         [53]int16
}

// table is nil where the shares fill none.
func (s *zstdShares) table() *zstdTable {
	size := 1 << s.log
	cells := make([]zstdCell, size)
	var next [53]int
	high := size - 1
	for symbol, n := range s.of[:s.count] {
		if next[symbol] = int(n); n < 0 {
			cells[high].symbol, next[symbol] = uint8(symbol), 1
			high--
		}
	}
	at := 0
	for symbol, n := range s.of[:s.count] {
		for range max(n, 0) {
			cells[at].symbol = uint8(symbol)
			for at = (at + size>>1 + size>>3 + 3) & (size - 1); at > high; {
				at = (at + size>>1 + size>>3 + 3) & (size - 1)
			}
		}
	}
	for i := range cells {
		c := &cells[i]
		n := next[c.symbol]
		next[c.symbol]++
		if n < 1 || n >= 2*size {
			return nil
		}
		c.bits = uint8(s.log - bits.Len(uint(n)) + 1)
		c.base = uint16(n<<c.bits - size)
	}
	if at != 0 {
		return nil
	}
	return &zstdTable{s.log, cells}
}

// readZstdShares reads the description of a table, and says how long it is.
func readZstdShares(b []byte, which int) (out zstdShares, size int, ok bool) {
	at := 0
	take := func(n int) int {
		var held uint32
		if i := at / 8; i+4 <= len(b) {
			held = binary.LittleEndian.Uint32(b[i:])
		} else {
			for n := i; n < len(b); n++ {
				held |= uint32(b[n]) << (8 * (n - i))
			}
		}
		v := int(held>>(at%8)) & (1<<n - 1)
		at += n
		return v
	}
	if out.log = take(4) + 5; out.log > zstdMostLog[which] {
		return out, 0, false
	}
	for left := 1 << out.log; left > 0; {
		if out.count >= zstdCodes[which] || at > 8*len(b) {
			return out, 0, false
		}
		// A number up to left+1 takes as many bits as that has, and the lowest of them one less.
		width := bits.Len(uint(left + 1))
		short := 1<<width - 1 - (left + 1)
		n := take(width - 1)
		if n >= short {
			if n |= take(1) << (width - 1); n >= 1<<(width-1) {
				n -= short
			}
		}
		n--
		out.of[out.count] = int16(n)
		out.count++
		if left -= max(n, -n); left < 0 {
			return out, 0, false
		}
		for more := 3; n == 0 && more == 3; {
			more = take(2)
			if out.count += more; out.count > zstdCodes[which] {
				return out, 0, false
			}
		}
	}
	size = (at + 7) / 8
	return out, size, size <= len(b)
}

// backward reads bits from a stream's end to its start.
type backward struct {
	b []byte
	// left is how many bits are left, below zero past the start.
	left int
}

func newBackward(b []byte) *backward {
	if len(b) == 0 || b[len(b)-1] == 0 {
		return &backward{left: -1}
	}
	return &backward{b: b, left: 8*len(b) - bits.LeadingZeros8(b[len(b)-1]) - 1}
}

func (r *backward) take(n int) uint64 {
	if r.left -= n; r.left < 0 || n == 0 {
		return 0
	}
	var held uint64
	if at := r.left / 8; at+8 <= len(r.b) {
		held = binary.LittleEndian.Uint64(r.b[at:])
	} else {
		var last [8]byte
		copy(last[:], r.b[at:])
		held = binary.LittleEndian.Uint64(last[:])
	}
	return held >> (r.left % 8) & (1<<n - 1)
}

// forward writes bits for a backward to read.
type forward struct {
	b []byte
	n int
}

func (w *forward) put(v uint64, n int) {
	for i := range n {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[w.n/8] |= byte(v>>i&1) << (w.n % 8)
		w.n++
	}
}
