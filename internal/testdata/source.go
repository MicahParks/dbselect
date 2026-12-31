package testdata

import (
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// source makes a column's values, each by its row's number. It is false for a NULL.
type source interface {
	write(buf []byte, row uint64) ([]byte, bool)
}

// measured is a source of numbers, days, or seconds, which another column may come after.
type measured interface {
	measure(row uint64) (int64, bool)
}

// countable are values with a number each.
type countable interface {
	size() uint64
	nth(buf []byte, k uint64) []byte
}

// keeper gives each row of a unique key a number no other has.
type keeper struct {
	base, start uint64
	// moved are the rows whose own number made a value the table held, and free the numbers of every row where few are
	// left.
	moved map[uint64]uint64
	free  []uint64
	// trying gives try alone, while the numbers are looked for.
	trying bool
	try    uint64
}

func (k *keeper) index(row uint64) uint64 {
	i := row - k.base
	switch {
	case k.trying:
		return k.try
	case i < uint64(len(k.free)):
		return k.free[i]
	}
	if n, ok := k.moved[i]; ok {
		return n
	}
	return k.start + i
}

// picked are a countable's values: at random, by a keeper's numbers, or by what a product of several columns says.
type picked struct {
	values countable
	stream uint64
	skew   bool
	order  *shuffle
	keeper *keeper
	part   func(row uint64) uint64
}

func (p *picked) number(row uint64) uint64 {
	n := p.values.size()
	switch {
	case p.part != nil:
		return p.part(row)
	case p.keeper != nil:
		i := p.keeper.index(row)
		return i/p.order.n*p.order.n + p.order.at(i%p.order.n)
	}
	d := drawsOf(p.stream, row)
	return d.pick(n, p.skew)
}

func (p *picked) write(buf []byte, row uint64) ([]byte, bool) {
	return p.values.nth(buf, p.number(row)), true
}

func (p *picked) measure(row uint64) (int64, bool) {
	if r, ok := p.values.(ranged); ok {
		return r.at(p.number(row)), true
	}
	return 0, false
}

// ranged are whole numbers of a unit, step apart.
type ranged struct {
	from, step int64
	n          uint64
	show       func(buf []byte, n int64) []byte
}

func (r ranged) size() uint64                    { return r.n }
func (r ranged) at(k uint64) int64               { return r.from + int64(k)*r.step }
func (r ranged) nth(buf []byte, k uint64) []byte { return r.show(buf, r.at(k)) }

type listed []string

func (l listed) size() uint64                    { return uint64(len(l)) }
func (l listed) nth(buf []byte, k uint64) []byte { return append(buf, l[k]...) }

type patterned struct{ pattern }

func (p patterned) size() uint64                    { return p.pattern.size }
func (p patterned) nth(buf []byte, k uint64) []byte { return p.pattern.write(buf, k) }

// numbered are phrases that go round again with a number after them once each was used.
type numbered struct {
	phraseSet
	most int
}

func (p numbered) size() uint64 {
	if p.most > 0 && p.longest()+len(p.joinNumber())+numberDigits > p.most {
		return p.phraseSet.size()
	}
	return endless
}

const numberDigits = 6

func (p numbered) joinNumber() string {
	if p.joint == "" {
		return " "
	}
	return p.joint
}

func (p numbered) nth(buf []byte, k uint64) []byte {
	n := p.phraseSet.size()
	if buf = p.phraseSet.nth(buf, k%n); k >= n {
		buf = append(buf, p.joinNumber()...)
		buf = strconv.AppendUint(buf, k/n+1, 10)
	}
	return buf
}

// weighted is a list whose values do not come up alike.
type weighted struct {
	values []string
	upTo   []uint64
	stream uint64
}

func (w *weighted) write(buf []byte, row uint64) ([]byte, bool) {
	d := drawsOf(w.stream, row)
	at := d.below(w.upTo[len(w.upTo)-1])
	i := 0
	for w.upTo[i] <= at {
		i++
	}
	return append(buf, w.values[i]...), true
}

// written is a value drawn a row at a time, cut to what its column holds.
type written struct {
	stream uint64
	most   int
	draw   func(buf []byte, d *draws, row uint64) []byte
}

func (w *written) write(buf []byte, row uint64) ([]byte, bool) {
	d := drawsOf(w.stream, row)
	start := len(buf)
	buf = w.draw(buf, &d, row)
	return cut(buf, start, w.most), true
}

// cut shortens what follows start to most characters, and no space ends it.
func cut(buf []byte, start, most int) []byte {
	if most > 0 && len(buf)-start > most {
		end, n := start, 0
		for end < len(buf) && n < most {
			_, size := utf8.DecodeRune(buf[end:])
			end, n = end+size, n+1
		}
		buf = buf[:end]
	}
	for len(buf) > start+1 && buf[len(buf)-1] == ' ' {
		buf = buf[:len(buf)-1]
	}
	return buf
}

type constant struct {
	text []byte
	null bool
}

func (c constant) write(buf []byte, _ uint64) ([]byte, bool) { return append(buf, c.text...), !c.null }

// tagged says a value is text, for a column of SQLite's with no type, which keeps each as it is given.
type tagged struct{ source }

func (t tagged) write(buf []byte, row uint64) ([]byte, bool) {
	return t.source.write(append(buf, 't'), row)
}

// personal is made of a row's names: an email, a username, a slug of its title.
type personal struct {
	stream  uint64
	follows []*Column
	keeper  *keeper
	count   *counter
	most    int
	joint   string
	// domained ends it as an email does.
	domained bool
}

// domainLength is the longest of domains with its @.
const domainLength = 12

func (p *personal) write(buf []byte, row uint64) ([]byte, bool) {
	d := drawsOf(p.stream, row)
	start := len(buf)
	for _, c := range p.follows {
		var ok bool
		at := len(buf)
		if at > start {
			buf = append(buf, p.joint...)
		}
		from := len(buf)
		if buf, ok = c.value(buf, row); !ok {
			buf = buf[:at]
			continue
		}
		if buf = slugged(buf, from, p.joint[0]); len(buf) == from {
			buf = buf[:at]
		}
	}
	if len(buf) == start {
		buf = append(append(append(buf, pickOf(&d, firstNames)...), p.joint...), pickOf(&d, lastNames)...)
		buf = slugged(buf, start, p.joint[0])
	}
	domain := d.below(uint64(len(domains)))
	number := d.below(100)
	room := p.most
	if p.domained && room > 0 {
		room -= domainLength
	}
	if p.count != nil {
		number = p.count.at(p.keeper.index(row))
		room -= digits(number) + 1
	}
	if p.most > 0 && len(buf)-start > max(room, 1) {
		buf = buf[:start+max(room, 1)]
		buf = []byte(strings.TrimRight(string(buf), "._-"))
	}
	if p.count != nil {
		if last := buf[len(buf)-1]; last >= '0' && last <= '9' {
			buf = append(buf, '-')
		}
		buf = strconv.AppendUint(buf, number, 10)
	}
	if p.domained {
		buf = append(append(buf, '@'), domains[domain]...)
	}
	return buf, true
}

// slugged keeps the letters and digits of what follows start, in lower case, with joint for the spaces and marks
// between them.
func slugged(buf []byte, start int, joint byte) []byte {
	out := buf[:start]
	gap := false
	for _, c := range buf[start:] {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			gap = gap || c == ' ' || c == '-' || c == '.' || c == '_'
			continue
		}
		if gap && len(out) > start {
			// Never longer than what was read: the gap was a character of its own.
			out = append(out, joint)
		}
		gap = false
		out = append(out, c)
	}
	return out
}

// named is a full name made of the row's own, or of two of the lists'.
type named struct {
	follows []*Column
	stream  uint64
	most    int
}

func (n *named) write(buf []byte, row uint64) ([]byte, bool) {
	start := len(buf)
	for _, c := range n.follows {
		at := len(buf)
		if at > start {
			buf = append(buf, ' ')
		}
		var ok bool
		if buf, ok = c.value(buf, row); !ok {
			buf = buf[:at]
		}
	}
	if len(buf) == start {
		d := drawsOf(n.stream, row)
		buf = append(append(append(buf, pickOf(&d, firstNames)...), ' '), pickOf(&d, lastNames)...)
	}
	return cut(buf, start, n.most), true
}

// unit is what a column's measure counts.
type unit int

const (
	unitNumber unit = iota
	unitDay
	unitSecond
)

// later comes after another column of the row.
type later struct {
	other  *Column
	stream uint64
	unit   unit
	places int
	// most is the last day or number the column holds, and today the day most values end by.
	most, today int64
	nullable    bool
	show        func(buf []byte, n int64) []byte
}

const laterDays = 60

func (l *later) measure(row uint64) (int64, bool) {
	n, ok := l.other.measure(row)
	if !ok {
		if l.nullable {
			return 0, false
		}
		n = l.today
	} else {
		n = convertUnit(n, l.other, l.unit, l.places)
	}
	d := drawsOf(l.stream, row)
	span := int64(laterDays)
	switch l.unit {
	case unitNumber:
		span = max(n/2, 10)
	case unitSecond:
		span *= day
		fallthrough
	case unitDay:
		if left := l.today - n; left > 0 {
			span = min(span, left)
		} else {
			span = max(span/20, 1)
		}
	}
	return min(n+1+int64(d.skewed(uint64(span))), l.most), true
}

func (l *later) write(buf []byte, row uint64) ([]byte, bool) {
	n, ok := l.measure(row)
	if !ok {
		return buf, false
	}
	return l.show(buf, n), true
}

// convertUnit is a measure of column c in another unit, rounded up so that what comes after it does.
func convertUnit(n int64, c *Column, to unit, places int) int64 {
	switch from := c.unit(); {
	case from == unitDay && to == unitSecond:
		return n*day + day - 1
	case from == unitSecond && to == unitDay:
		return floorDiv(n, day)
	case from == unitNumber:
		for p := c.places; p < places; p++ {
			n *= 10
		}
		for p := c.places; p > places; p-- {
			n = floorDiv(n, 10) + 1
		}
	}
	return n
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// priced are amounts that end as prices do.
type priced struct {
	from, to int64
	stream   uint64
	places   int
	show     func(buf []byte, n int64) []byte
}

var priceEndings = [...]int64{99, 99, 95, 50, 49, 0, 0, 25}

func (p *priced) measure(row uint64) (int64, bool) {
	d := drawsOf(p.stream, row)
	unit := unitOf(p.places)
	low, high := floorDiv(p.from, unit), floorDiv(p.to, unit)
	n := (low + int64(d.skewed(uint64(high-low)+1))) * unit
	if p.places >= 2 {
		n += priceEndings[d.below(uint64(len(priceEndings)))] * (unit / 100)
	}
	return min(max(n, p.from), p.to), true
}

func (p *priced) write(buf []byte, row uint64) ([]byte, bool) {
	n, _ := p.measure(row)
	return p.show(buf, n), true
}

// position counts a row among those of its parent.
type position struct {
	link *link
	from int64
}

func (p *position) measure(row uint64) (int64, bool) {
	if p.link == nil {
		return p.from + int64(row), true
	}
	_, nth := p.link.layout.find(row - p.link.from.base)
	return p.from + int64(nth), true
}

func (p *position) write(buf []byte, row uint64) ([]byte, bool) {
	n, _ := p.measure(row)
	return strconv.AppendInt(buf, n, 10), true
}

func appendUUID(buf []byte, stream, n uint64) []byte {
	// The first half holds n itself, mixed, so no two are alike.
	a, b := mix(n+stream), mix(mix(n^stream)+golden)
	var raw [16]byte
	for i := range 8 {
		raw[i], raw[8+i] = byte(a>>(56-8*i)), byte(b>>(56-8*i))
	}
	// The bits the version and the variant take from the first half go where no other of its bits is.
	raw[9] = raw[6]&0xf0 | raw[9]&0x0f
	raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
	var text [36]byte
	hex.Encode(text[:8], raw[:4])
	hex.Encode(text[9:13], raw[4:6])
	hex.Encode(text[14:18], raw[6:8])
	hex.Encode(text[19:23], raw[8:10])
	hex.Encode(text[24:], raw[10:])
	text[8], text[13], text[18], text[23] = '-', '-', '-', '-'
	return append(buf, text[:]...)
}

// bounds are the least and the most a column of numbers holds, in units of places after the point.
func bounds(bits, digits, scale, places int, unsigned bool) (int64, int64) {
	const most = math.MaxInt64 / 16
	power := func(n int) int64 {
		out := int64(1)
		for range n {
			if out > most/10 {
				return most
			}
			out *= 10
		}
		return out
	}
	low, high := int64(-most), int64(most)
	switch {
	case bits > 0 && bits < 60:
		high = int64(1)<<(bits-1) - 1
		if unsigned {
			high = int64(1)<<bits - 1
		}
		low = -high - 1
		high, low = saturate(high, power(places), most), saturate(low, power(places), most)
	case digits > 0:
		high = power(max(digits-max(scale, 0), 0)+places) - 1
		low = -high
	}
	if unsigned {
		low = 0
	}
	return low, high
}

func saturate(n, by, most int64) int64 {
	switch {
	case n > most/by:
		return most
	case n < -most/by:
		return -most
	}
	return n * by
}
