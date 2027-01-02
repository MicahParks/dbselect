package bakfile

import (
	"slices"
)

// SQL Server's own numbers of its types.
const (
	typeImage          = 34
	typeText           = 35
	typeGUID           = 36
	typeDate           = 40
	typeTime           = 41
	typeDatetime2      = 42
	typeDatetimeOffset = 43
	typeTinyint        = 48
	typeSmallint       = 52
	typeInt            = 56
	typeSmalldatetime  = 58
	typeReal           = 59
	typeMoney          = 60
	typeDatetime       = 61
	typeFloat          = 62
	typeVariant        = 98
	typeNtext          = 99
	typeBit            = 104
	typeDecimal        = 106
	typeNumeric        = 108
	typeSmallmoney     = 122
	typeBigint         = 127
	typeVarbinary      = 165
	typeVarchar        = 167
	typeBinary         = 173
	typeChar           = 175
	typeRowversion     = 189
	typeNvarchar       = 231
	typeNchar          = 239
	typeCLR            = 240
	typeXML            = 241
	typeJSON           = 244
	typeVector         = 255
)

// physical is a column as a table's rows hold it.
type physical struct {
	name string
	// id is the table's column, 0 for the number that tells rows of one key apart, and stored the column of the rows.
	id, stored       int32
	kind             byte
	length           int
	precision, scale int
	collation        int32
	status           uint32
	// offset is where the column's value begins in a row, or below zero which of the row's values of any length it is.
	offset, nullBit int
	bit             uint
	order           int
	// unpadded is a CHAR or a BINARY made with ANSI_PADDING off, which is read without the padding at its end.
	unpadded bool
	// added is what rows written before the column was have in it.
	added   raw
	noAdded string
}

func (c *physical) dropped() bool    { return c.status&2 != 0 }
func (c *physical) uniquifier() bool { return c.status&0x10 != 0 }
func (c *physical) sparse() bool     { return c.status&0x100 != 0 }

func (c *physical) setType(ti uint32) {
	c.kind = byte(ti)
	switch c.kind {
	case typeDecimal, typeNumeric:
		// The top bit is set where the rows hold it in a shorter form.
		c.precision, c.scale = int(ti>>8&0x7F), int(ti>>16&255)
	case typeTime, typeDatetime2, typeDatetimeOffset:
		c.scale = int(ti >> 8 & 255)
	default:
		c.length = int(ti >> 8 & 0xFFFF)
	}
}

func timeSize(scale int) int {
	switch {
	case scale <= 2:
		return 3
	case scale <= 4:
		return 4
	}
	return 5
}

func decimalSize(precision int) int {
	switch {
	case precision <= 9:
		return 5
	case precision <= 19:
		return 9
	case precision <= 28:
		return 13
	}
	return 17
}

// width is how many bytes a value of a type takes that always takes as many, and 0 for one of any length.
func width(kind byte, length, precision, scale int) int {
	switch kind {
	case typeTinyint, typeBit:
		return 1
	case typeSmallint:
		return 2
	case typeDate:
		return 3
	case typeInt, typeSmalldatetime, typeReal, typeSmallmoney:
		return 4
	case typeBigint, typeDatetime, typeFloat, typeMoney, typeRowversion:
		return 8
	case typeGUID:
		return 16
	case typeTime:
		return timeSize(scale)
	case typeDatetime2:
		return timeSize(scale) + 3
	case typeDatetimeOffset:
		return timeSize(scale) + 5
	case typeDecimal, typeNumeric:
		return decimalSize(precision)
	case typeBinary, typeChar, typeNchar:
		return length
	}
	return 0
}

func (c *physical) width() int { return width(c.kind, c.length, c.precision, c.scale) }

// layout is how the rows of one part of a table are held.
type layout struct {
	table   string
	columns []physical
	// packed is a table kept compressed, by its rows alone or by its pages too.
	packed bool
	sparse bool
	// widest is how many values of any length a row has at most, but for the sparse ones, and present which of the null
	// bits says each is there.
	present []int
}

func (l *layout) prepare() error {
	for i := range l.columns {
		c := &l.columns[i]
		// Rows from before a sparse column was dropped still end in their sparse values.
		l.sparse = l.sparse || c.sparse()
		if c.dropped() || c.sparse() {
			continue
		}
		if c.offset >= 0 {
			if l.packed || c.width() == 0 || c.offset < 4 {
				return damaged("the column %s of %s has no place in its rows", c.name, l.table)
			}
			continue
		}
		at := -c.offset - 1
		if at >= 1<<15 {
			return damaged("the column %s of %s has no place in its rows", c.name, l.table)
		}
		for len(l.present) <= at {
			l.present = append(l.present, 0)
		}
		if !c.uniquifier() {
			l.present[at] = c.nullBit
		}
	}
	return nil
}

// raw is a value as an uncompressed row holds it.
type raw struct {
	state state
	b     []byte
}

type state uint8

const (
	null state = iota
	inline
	// away is a value that is not in its row, and b is what leads to it.
	away
)

// record reads a row of a page. It is used again for the next.
type record struct {
	values []raw
	arena  []byte
	joined []byte

	packed       []packedValue
	anchor       []packedValue
	hasAnchor    bool
	dictionary   []span16
	dictionaryAt []byte
}

type span16 struct{ from, to int }

func (r *record) reset(columns int) {
	if cap(r.values) < columns {
		r.values = make([]raw, columns)
	}
	r.values = r.values[:columns]
	clear(r.values)
	r.arena = r.arena[:0]
}

// room is n bytes that hold until the next row.
func (r *record) room(n int) []byte {
	if len(r.arena)+n > cap(r.arena) {
		r.arena = make([]byte, 0, max(2*cap(r.arena), n, 1024))
	}
	at := len(r.arena)
	r.arena = r.arena[:at+n]
	return r.arena[at : at+n : at+n]
}

// The kinds of record on a page.
const (
	recordRow       = 0
	recordForwarded = 1
	recordStub      = 2
	recordIndex     = 3
	recordBlob      = 4
)

// read reads the row at a place of a page into values, and is false where what is there is no row: one deleted and not
// yet cleared, or what a row that moved left behind.
func (r *record) read(l *layout, p page, at int) (bool, error) {
	end := p.slotArray()
	if at < pageHeader || at+2 > end {
		return false, damaged("a row of %s begins outside its page", l.table)
	}
	if l.packed {
		return r.readPacked(l, p[at:end])
	}
	return r.readPlain(l, p[at:end])
}

// standing is a row that is not compressed, and not one deleted or a pointer to where it is now. One deleted after it
// moved keeps its kind, and only its second byte says so.
func standing(b []byte) bool {
	kind := b[0] >> 1 & 7
	return kind == recordRow || kind == recordForwarded && b[1]&1 == 0
}

func (r *record) readPlain(l *layout, b []byte) (bool, error) {
	kind := b[0] >> 1 & 7
	if !standing(b) {
		return false, nil
	}
	r.reset(len(l.columns))
	fixed := u16(b, 2)
	at := fixed
	if fixed < 4 {
		return false, damaged("a row of %s has no beginning", l.table)
	}
	columns, bitmap := 0, []byte(nil)
	if b[0]&0x10 != 0 {
		columns = u16(b, at)
		at += 2
		bitmap = b[at : at+(columns+7)/8]
		at += len(bitmap)
	}
	many := 0
	if b[0]&0x20 != 0 {
		many = u16(b, at)
		at += 2
	}
	ends := b[at : at+2*many]
	at += 2 * many
	last := at
	for i := range many {
		end := u16(ends, 2*i) & 0x7FFF
		if end < last || end > len(b) {
			return false, damaged("a row of %s has values that end before they begin", l.table)
		}
		last = end
	}
	value := func(i int) raw { return valueAt(b, ends, i, at) }
	if kind == recordForwarded {
		// Its last value is where the row was before.
		if many == 0 {
			return false, damaged("a row of %s that moved does not say from where", l.table)
		}
		many--
	}
	var sparse []byte
	if l.sparse && many > 0 {
		if v := value(many - 1); v.state == away && len(v.b) >= 4 && u16(v.b, 0) == 5 {
			// A pointer of a TEXT value may begin alike, and is only one where its column says a value is there.
			own := many-1 < len(l.present) && l.present[many-1] > 0 && l.present[many-1] <= columns &&
				bitmap[(l.present[many-1]-1)/8]>>((l.present[many-1]-1)%8)&1 == 0
			if !own || sparseValues(v.b) {
				sparse = v.b
				many--
			}
		}
	}
	for i := range l.columns {
		c := &l.columns[i]
		out := &r.values[i]
		switch {
		case c.dropped():
		case c.sparse():
			if sparse != nil {
				if *out = sparseValue(sparse, int(c.stored)); out.state == inline && c.width() > 0 && len(out.b) != c.width() {
					return false, damaged("a value of %s.%s is %d bytes long", l.table, c.name, len(out.b))
				}
			}
		case bitmap != nil && c.nullBit > columns:
			if c.noAdded != "" {
				return false, unread("%s", c.noAdded)
			}
			*out = c.added
		case bitmap != nil && c.nullBit > 0 && bitmap[(c.nullBit-1)/8]>>((c.nullBit-1)%8)&1 != 0:
		case c.offset > 0:
			if c.offset+c.width() > fixed {
				return false, damaged("a row of %s ends before its column %s", l.table, c.name)
			}
			*out = raw{inline, b[c.offset : c.offset+c.width()]}
			if c.kind == typeBit {
				one := r.room(1)
				one[0] = out.b[0] >> c.bit & 1
				out.b = one
			}
		default:
			*out = raw{state: inline}
			if at := -c.offset - 1; at < many {
				*out = value(at)
			}
		}
		if c.unpadded && out.state == inline {
			out.b = unpadded(c.kind, out.b)
		}
	}
	return true, nil
}

// valueAt is the ith of the values of any length that stand in b one after another from a place on. ends say where each
// ends, and by their top bit that it is away.
func valueAt(b, ends []byte, i, from int) raw {
	if i > 0 {
		from = u16(ends, 2*i-2) & 0x7FFF
	}
	end := u16(ends, 2*i)
	if end&0x8000 != 0 {
		return raw{away, b[from : end&0x7FFF]}
	}
	return raw{inline, b[from:end]}
}

func unpadded(kind byte, b []byte) []byte {
	pad := byte(0)
	if kind == typeChar || kind == typeVarchar {
		pad = ' '
	}
	for len(b) > 1 && b[len(b)-1] == pad {
		b = b[:len(b)-1]
	}
	return b
}

// sparseValues reports bytes that are the values of a row's sparse columns to their last.
func sparseValues(b []byte) bool {
	n := u16(b, 2)
	last := 4 + 4*n
	if n == 0 || last > len(b) {
		return false
	}
	for i := range n {
		end := u16(b, 4+2*n+2*i) & 0x7FFF
		if end < last || i > 0 && u16(b, 4+2*i) <= u16(b, 2+2*i) {
			return false
		}
		last = end
	}
	return last == len(b)
}

// sparseValue finds a column among the values of a row's sparse ones.
func sparseValue(b []byte, column int) raw {
	n := u16(b, 2)
	ids, ends := b[4:4+2*n], b[4+2*n:4+4*n]
	for i := range n {
		if u16(ids, 2*i) == column {
			return valueAt(b, ends, i, 4+4*n)
		}
	}
	return raw{}
}

// The codes a compressed row has for its columns: none, an empty value, one to eight bytes, a longer value, a bit that
// is set, and an entry of the page's dictionary.
const (
	packedNull   = 0
	packedEmpty  = 1
	packedLong   = 10
	packedSet    = 11
	packedSymbol = 12
	packedShare  = 30
)

type packedValue struct {
	code byte
	away bool
	b    []byte
}

// packedCodes are the codes of a compressed record's columns, two to a byte, and the place of the values after them.
// shares is how many runs of columns follow the first, each of which has a byte before the short values and one before
// the long ones.
func packedCodes(b []byte) (codes []byte, columns, shares, at int) {
	at = 2
	if columns = int(b[1]); columns&0x80 != 0 {
		columns = columns&0x7F<<8 | int(b[2])
		at++
	}
	codes = b[at : at+(columns+1)/2]
	shares = max((columns+packedShare-1)/packedShare-1, 0)
	return codes, columns, shares, at + len(codes) + shares
}

func packedCode(codes []byte, column int) byte { return codes[column/2] >> (4 * (column & 1)) & 15 }

// readValues reads the columns of a compressed record, whose kind is the caller's to have looked at.
func readValues(table string, b []byte, out []packedValue) ([]packedValue, error) {
	codes, n, shares, at := packedCodes(b)
	out = slices.Grow(out[:0], n)[:n]
	long := 0
	for i := range out {
		v := packedValue{code: packedCode(codes, i)}
		switch {
		case v.code >= 2 && v.code <= 9:
			v.b = b[at : at+int(v.code)-1]
			at += len(v.b)
		case v.code == packedSymbol:
			v.b = b[at : at+1]
			at++
		case v.code == packedLong:
			long++
		case v.code > packedSymbol:
			return nil, damaged("a compressed row of %s has a value of a kind there is not", table)
		}
		out[i] = v
	}
	if long == 0 {
		return out, nil
	}
	if b[0]&0x20 == 0 || u16(b, at+1) != long {
		return nil, damaged("a compressed row of %s does not have the values it says", table)
	}
	ends := b[at+3 : at+3+2*long]
	at += 3 + 2*long + shares
	from := 0
	for i, k := 0, 0; i < n; i++ {
		if out[i].code != packedLong {
			continue
		}
		end := u16(ends, 2*k)
		k++
		out[i].away = end&0x8000 != 0
		end &= 0x7FFF
		if end < from {
			return nil, damaged("a compressed row of %s has values that end before they begin", table)
		}
		out[i].b = b[at+from : at+end]
		from = end
	}
	return out, nil
}

// open reads what the compressed rows of a page have in common: the beginnings of their values, and those that repeat.
func (r *record) open(l *layout, p page) error {
	r.hasAnchor, r.dictionary = false, r.dictionary[:0]
	if !l.packed || !p.compressed() {
		return nil
	}
	b := p[pageHeader:p.slotArray()]
	flags := b[0]
	if flags&^6 != 0 {
		return damaged("a page of %s is compressed in a way there is not", l.table)
	}
	at, size := 5, u16(b, 3)
	from := size
	if flags&4 != 0 {
		at, from, size = 7, size, u16(b, 5)
	}
	if size < at || from < at || from > size {
		return damaged("a page of %s has no beginnings of its values", l.table)
	}
	b = b[:size]
	if flags&2 != 0 {
		var err error
		if r.anchor, err = readValues(l.table, b[at:from], r.anchor); err != nil {
			return err
		}
		r.hasAnchor = true
	}
	if flags&4 != 0 {
		b = b[from:]
		r.dictionaryAt = b
		n := u16(b, 0)
		last := 2 + 2*n
		for i := range n {
			end := u16(b, 2+2*i)
			if end < last || end > len(b) {
				return damaged("a page of %s has a dictionary that ends before it begins", l.table)
			}
			r.dictionary = append(r.dictionary, span16{last, end})
			last = end
		}
	}
	return nil
}

func (r *record) readPacked(l *layout, b []byte) (bool, error) {
	if b[0]&1 == 0 || b[0]&0xC0 != 0 {
		return false, damaged("a row of %s is not compressed, as its table is", l.table)
	}
	switch b[0] >> 2 & 7 {
	case 0, 4:
	case 1, 2, 3, 5:
		// Deleted, or a pointer to where the row is now.
		return false, nil
	default:
		return false, damaged("a compressed row of %s is of a kind there is not", l.table)
	}
	r.reset(len(l.columns))
	var err error
	if r.packed, err = readValues(l.table, b, r.packed); err != nil {
		return false, err
	}
	for i := range l.columns {
		c := &l.columns[i]
		if c.dropped() {
			continue
		}
		out := &r.values[i]
		at := -c.offset - 1
		if c.sparse() {
			return false, damaged("the compressed table %s has sparse columns", l.table)
		}
		if at >= len(r.packed) {
			if c.noAdded != "" {
				return false, unread("%s", c.noAdded)
			}
			*out = c.added
			continue
		}
		v := r.packed[at]
		if v.code == packedNull {
			continue
		}
		if v.away {
			*out = raw{away, v.b}
			continue
		}
		if err := r.restore(l, c, at, &v); err != nil {
			return false, err
		}
		b, err := r.unpack(l, c, v)
		if err != nil {
			return false, err
		}
		*out = raw{inline, b}
	}
	return true, nil
}

// restore puts back what a value shares with others of its page.
func (r *record) restore(l *layout, c *physical, at int, v *packedValue) error {
	var anchor *packedValue
	if r.hasAnchor && at < len(r.anchor) && r.anchor[at].code != packedNull {
		if anchor = &r.anchor[at]; anchor.away || anchor.code == packedSymbol || anchor.code == packedSet {
			return damaged("a page of %s has no beginning for its column %s", l.table, c.name)
		}
	}
	if v.code == packedSymbol {
		if int(v.b[0]) >= len(r.dictionary) {
			return damaged("a value of %s.%s is not in its page's dictionary", l.table, c.name)
		}
		entry := r.dictionary[v.b[0]]
		v.code, v.b = packedLong, r.dictionaryAt[entry.from:entry.to]
	} else if v.code == packedEmpty && anchor != nil {
		v.code, v.b = packedLong, anchor.b
		return nil
	}
	if anchor == nil || v.code == packedEmpty || v.code == packedSet {
		return nil
	}
	if len(v.b) == 0 {
		return damaged("a value of %s.%s does not say how it begins", l.table, c.name)
	}
	shared, skip := int(v.b[0]), 1
	if shared&0x80 != 0 {
		shared, skip = shared&0x7F<<8|int(v.b[1]), 2
	}
	if shared > len(anchor.b) {
		return damaged("a value of %s.%s begins with more than its page has", l.table, c.name)
	}
	whole := r.room(shared + len(v.b) - skip)
	copy(whole[copy(whole, anchor.b[:shared]):], v.b[skip:])
	v.b = whole
	return nil
}

// signed is a number as a compressed row holds it: its lowest bytes, the highest first, with the sign turned.
func signed(b []byte) int64 {
	if len(b) == 0 {
		return 0
	}
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	v ^= 1 << (8*len(b) - 1)
	return int64(v<<(64-8*len(b))) >> (64 - 8*len(b))
}

func (r *record) little(v uint64, n int) []byte {
	b := r.room(n)
	for i := range b {
		b[i] = byte(v >> (8 * i))
	}
	return b
}

// unpack is a compressed row's value as an uncompressed one holds it.
func (r *record) unpack(l *layout, c *physical, v packedValue) ([]byte, error) {
	b := v.b
	wrong := func() ([]byte, error) {
		return nil, damaged("a value of %s.%s is %d bytes long", l.table, c.name, len(b))
	}
	if v.code == packedSet && c.kind != typeBit {
		return wrong()
	}
	if c.uniquifier() {
		if len(b) > 4 {
			return wrong()
		}
		return r.little(uint64(signed(b)), 4), nil
	}
	size := c.width()
	if size > 0 && len(b) > size && c.kind != typeDecimal && c.kind != typeNumeric && c.kind != typeNchar {
		return wrong()
	}
	padded := func(pad byte) []byte {
		if len(b) == size {
			return b
		}
		out := r.room(size)
		for i := copy(out, b); i < size; i++ {
			out[i] = pad
		}
		return out
	}
	// zeros are the bytes at the front that were left out.
	zeros := func() []byte {
		if len(b) == size {
			return b
		}
		out := r.room(size)
		clear(out[:size-len(b)])
		copy(out[size-len(b):], b)
		return out
	}
	switch c.kind {
	case typeBit:
		out := r.room(1)
		out[0] = 0
		if v.code == packedSet {
			out[0] = 1
		} else if v.code != packedEmpty {
			return wrong()
		}
		return out, nil
	case typeTinyint:
		return padded(0), nil
	case typeSmallint, typeInt, typeSmallmoney, typeBigint, typeMoney:
		return r.little(uint64(signed(b)), size), nil
	case typeDatetime:
		return r.little(uint64(signed(b)), 8), nil
	case typeSmalldatetime:
		switch len(b) {
		case 0, 4:
			return padded(0), nil
		case 2:
			// Midnight: the day alone.
			return zeros(), nil
		}
		return wrong()
	case typeReal, typeFloat, typeRowversion:
		return zeros(), nil
	case typeDate, typeTime, typeDatetime2, typeDatetimeOffset, typeGUID:
		if len(b) != 0 && len(b) != size {
			return wrong()
		}
		return padded(0), nil
	case typeDecimal, typeNumeric:
		out := r.room(size)
		return out, unpackDecimal(b, c.precision, c.scale, out)
	case typeChar, typeBinary:
		pad := byte(0)
		if c.kind == typeChar {
			pad = ' '
		}
		if c.unpadded {
			if len(b) == 0 {
				b, size = nil, 1
				return padded(pad), nil
			}
			return b, nil
		}
		return padded(pad), nil
	case typeNchar, typeNvarchar:
		if len(b)%2 != 0 {
			r.joined = r.joined[:0]
			var err error
			if r.joined, err = expandUnicode(r.joined, b); err != nil {
				return nil, err
			}
			b = r.room(len(r.joined))
			copy(b, r.joined)
		}
		if c.kind == typeNvarchar || len(b) == size {
			return b, nil
		}
		if len(b) > size {
			return wrong()
		}
		out := r.room(size)
		for i := copy(out, b); i+1 < size; i += 2 {
			out[i], out[i+1] = ' ', 0
		}
		return out, nil
	}
	return b, nil
}

// unpackDecimal turns a number of three digits to every ten bits into an uncompressed row's: a byte for the sign, and
// the number without its point.
func unpackDecimal(b []byte, precision, scale int, out []byte) error {
	clear(out)
	out[0] = 1
	if len(b) == 0 {
		return nil
	}
	if b[0]&0x80 == 0 {
		out[0] = 0
	}
	// Exponent is the power of ten of the first digit.
	exponent := int(b[0]&0x7F) - 64
	var high, low uint64
	times := func(n, plus uint64) bool {
		h1, l1 := mul64(low, n)
		h2, l2 := mul64(high, n)
		if h2 != 0 {
			return false
		}
		low = l1 + plus
		if low < l1 {
			h1++
		}
		high = l2 + h1
		return high >= l2
	}
	digits := exponent + 1 + scale
	bits, held := uint32(0), 0
	for i := 1; ; {
		for held < 10 && i < len(b) {
			bits, held = bits<<8|uint32(b[i]), held+8
			i++
		}
		if held == 0 {
			break
		}
		var group uint32
		if held >= 10 {
			group = bits >> (held - 10) & 1023
			held -= 10
		} else {
			group = bits << (10 - held) & 1023
			held = 0
		}
		if group > 999 {
			return damaged("a compressed number has a digit there is not")
		}
		for _, digit := range [3]uint32{group / 100, group / 10 % 10, group % 10} {
			if digits <= 0 {
				if digit != 0 {
					return damaged("a compressed number has more digits than its column")
				}
				continue
			}
			digits--
			if !times(10, uint64(digit)) {
				return damaged("a compressed number is larger than its column holds")
			}
		}
	}
	if digits > 40 {
		if high|low != 0 {
			return damaged("a compressed number is larger than its column holds")
		}
		digits = 0
	}
	for ; digits > 0; digits-- {
		if !times(10, 0) {
			return damaged("a compressed number is larger than its column holds")
		}
	}
	for i := 1; i < len(out); i++ {
		if i <= 8 {
			out[i] = byte(low >> (8 * (i - 1)))
		} else {
			out[i] = byte(high >> (8 * (i - 9)))
		}
	}
	if room := 8 * (len(out) - 1); room < 128 && (high != 0 && room <= 64 || room < 64 && low>>room != 0 || room > 64 && high>>(room-64) != 0) {
		return damaged("a compressed number is larger than its column holds")
	}
	return nil
}
