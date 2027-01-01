// Package accesstest writes Access databases, for tests to read. A file it writes has what a reader needs and no more:
// Access itself may refuse one.
package accesstest

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"iter"
	"maps"
	"math"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/MicahParks/dbselect/internal/accessfile"
)

// DB is a database to write.
type DB struct {
	Version       accessfile.Version
	Tables        []Table
	Relationships []accessfile.Relationship
	Queries       []Query
	Linked        []accessfile.Linked
	// Forms, Reports, Macros, and Modules are how many there are, with nothing in them.
	Forms, Reports, Macros, Modules int
	Encryption                      Encryption
	Password                        string
	// Workgroup gives the file an owner of a workgroup's own, and Users the rights Rights to each table.
	Workgroup bool
	Rights    int
}

// Table is a table of a DB, or one of Access's own where it is System.
type Table struct {
	Name           string
	Columns        []Column
	Indexes        []accessfile.Index
	Rows           [][]any
	Many           iter.Seq[[]any]
	Hidden, System bool
	// Props are the table's properties: a string, a bool, or an int.
	Props map[string]any
	// Declared, where it is not zero, is said to be how many rows there are.
	Declared int
}

// Column is a column of a Table. A cell is nil, a bool, an int, a float64, []byte, or a string: text, the digits of a
// Currency or a Decimal, a GUID, or a date as "2006-01-02 15:04:05".
type Column struct {
	Name             string
	Type             accessfile.Type
	Size             int
	Precision, Scale int
	Auto, Hyperlink  bool
	// Wide writes text as UTF-16 even where a byte a character would do.
	Wide       bool
	Calculated bool
	Props      map[string]any
	// Role is what a Complex column keeps apart: a cell is then []File, []Past, or []any of the type Of.
	Role accessfile.Role
	Of   accessfile.Type

	number  int
	complex int
	at, nth int
	varying bool
}

// File is an attached file, and Past what a text was from a time on.
type (
	File struct {
		Name, Kind string
		Data       []byte
		Packed     bool
	}
	Past struct{ Text, When string }
)

// Query is a saved query. Parts are rows of MSysQueries, and Flags the object's.
type Query struct {
	Name  string
	Flags int
	Parts []Part
}

type Part struct {
	Attribute, Flag          int
	Expression, Name1, Name2 any
}

// Select is a query of one table's columns.
func Select(name, table string, columns ...string) Query {
	q := Query{Name: name, Parts: []Part{{Attribute: 1, Flag: 1}, {Attribute: 3}, {Attribute: 5, Name1: table}}}
	for _, c := range columns {
		q.Parts = append(q.Parts, Part{Attribute: 6, Expression: c})
	}
	return q
}

type writer struct {
	file    *os.File
	jet3    bool
	version accessfile.Version
	size    int
	count   int
	seal    func(page []byte, number int)
	objects [][]any
	err     error
}

const engineStandard = "Standard Jet DB\x00"

// Write writes a file whole.
func Write(path string, db DB) (err error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if bad := file.Close(); err == nil {
			err = bad
		}
	}()
	w := &writer{file: file, version: db.Version, jet3: db.Version == accessfile.Access97, size: 4096, count: 3}
	if w.jet3 {
		w.size = 2048
	}
	first, err := w.first(&db)
	if err != nil {
		return err
	}
	if _, err := file.WriteAt(first, 0); err != nil {
		return err
	}
	w.put(1, make([]byte, w.size))
	w.database(&db)
	return w.err
}

func (w *writer) first(db *DB) ([]byte, error) {
	page := make([]byte, w.size)
	copy(page, []byte{0, 1, 0, 0})
	name := engineStandard
	if db.Version >= accessfile.Access2007 {
		name = "Standard ACE DB\x00"
	}
	copy(page[4:], name)
	page[0x14] = map[accessfile.Version]byte{
		accessfile.Access97: 0, accessfile.Access2000: 1, accessfile.Access2007: 2, accessfile.Access2010: 3, accessfile.Access2016: 5, accessfile.Access2019: 6,
	}[db.Version]
	binary.LittleEndian.PutUint16(page[60:], 1252)
	if !w.jet3 {
		binary.LittleEndian.PutUint64(page[114:], math.Float64bits(40000.5))
	}
	if err := w.encrypt(page, db); err != nil {
		return nil, err
	}
	n := len(mask)
	if w.jet3 {
		n = 126
	}
	for i := range n {
		page[24+i] ^= mask[i]
	}
	return page, nil
}

var mask, _ = hex.DecodeString("b56f03626108c255eba96772433f009c7a9f90ff809a31c579baed30bcdfcc9d63d9e4c37b42fb8abc4e86fbec375d449cfac65e28e613b68a6054947b36f572" +
	"dfb177f41343cfafb1333461795b92b57c2a05f17c99011b98fd124f4a946c3e60265f95f8d089248567c61f2744d2eecf65edff07c746a178160cede92d62d4")

func (w *writer) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

func (w *writer) page() int {
	w.count++
	return w.count - 1
}

func (w *writer) put(number int, page []byte) {
	if w.seal != nil {
		page = bytes.Clone(page)
		w.seal(page, number)
	}
	if _, err := w.file.WriteAt(page, int64(number)*int64(w.size)); err != nil {
		w.fail(err)
	}
}

func (w *writer) text(s string) []byte {
	var out []byte
	if w.jet3 {
		for _, r := range s {
			if r > 0xff {
				w.fail(fmt.Errorf("%q is not in the code page", s))
			}
			out = append(out, byte(r))
		}
		return out
	}
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

func (w *writer) packed(s string) []byte {
	if w.jet3 || s == "" {
		return w.text(s)
	}
	out := []byte{0xff, 0xfe}
	for _, r := range s {
		if r == 0 || r > 0xff {
			return w.text(s)
		}
		out = append(out, byte(r))
	}
	if len(out) >= 2*len([]rune(s)) {
		return w.text(s)
	}
	return out
}

// heap is a run of data pages that rows are put on.
type heap struct {
	w       *writer
	owner   uint32
	pages   []int
	current []byte
	number  int
	rows    int
	end     int
}

func (h *heap) flush() {
	if h.current != nil {
		h.w.put(h.number, h.current)
	}
	h.current = nil
}

func (h *heap) head() (rows, starts int) {
	if h.w.jet3 {
		return 8, 10
	}
	return 12, 14
}

// add puts a row on a page, and returns where.
func (h *heap) add(row []byte) (number, at int) {
	countAt, starts := h.head()
	if h.current != nil && (h.end-len(row) < starts+2*(h.rows+1) || h.rows == 255) {
		h.flush()
	}
	if h.current == nil {
		h.current, h.number, h.rows, h.end = make([]byte, h.w.size), h.w.page(), 0, h.w.size
		h.current[0], h.current[1] = 1, 1
		binary.LittleEndian.PutUint32(h.current[4:], h.owner)
		h.pages = append(h.pages, h.number)
	}
	if h.end-len(row) < starts+2 {
		h.w.fail(fmt.Errorf("a row of %d bytes does not fit on a page", len(row)))
		return 0, 0
	}
	h.end -= len(row)
	copy(h.current[h.end:], row)
	binary.LittleEndian.PutUint16(h.current[starts+2*h.rows:], uint16(h.end))
	h.rows++
	binary.LittleEndian.PutUint16(h.current[countAt:], uint16(h.rows))
	return h.rows - 1, h.number
}

func place(number, page int) []byte {
	return []byte{byte(number), byte(page), byte(page >> 8), byte(page >> 16)}
}

// long puts a long value where it goes by its size, and returns what the row has of it.
func (w *writer) long(b []byte, lval *heap) []byte {
	head := binary.LittleEndian.AppendUint32(nil, uint32(len(b)))
	room := w.size - 32
	switch {
	case len(b) <= 64:
		head[3] |= 0x80
		return append(append(head, make([]byte, 8)...), b...)
	case len(b) <= room:
		head[3] |= 0x40
		number, page := lval.add(b)
		return append(append(head, place(number, page)...), 0, 0, 0, 0)
	}
	room -= 4
	parts := slices.Collect(slices.Chunk(b, room))
	next := make([]byte, 4)
	for _, part := range slices.Backward(parts) {
		number, page := lval.add(append(bytes.Clone(next), part...))
		next = place(number, page)
	}
	return append(append(head, next...), 0, 0, 0, 0)
}

func size(t accessfile.Type) int {
	switch t {
	case accessfile.Byte:
		return 1
	case accessfile.Integer:
		return 2
	case accessfile.Long, accessfile.Single, accessfile.Complex:
		return 4
	case accessfile.Currency, accessfile.Double, accessfile.DateTime, accessfile.BigInteger:
		return 8
	case accessfile.GUID:
		return 16
	case accessfile.Decimal:
		return 17
	case accessfile.DateTimeExtended:
		return 42
	}
	return 0
}

func whole(v any) int64 {
	switch v := v.(type) {
	case int:
		return int64(v)
	case int64:
		return v
	}
	panic(fmt.Sprintf("%T is not a whole number", v))
}

func scaled(s string, scale int) *big.Int {
	before, after, _ := strings.Cut(s, ".")
	n, ok := new(big.Int).SetString(before+(after + strings.Repeat("0", scale))[:scale], 10)
	if !ok {
		panic(s + " is not a number")
	}
	return n
}

func days(s string) float64 {
	layout := time.DateTime
	if !strings.Contains(s, " ") {
		layout = time.DateOnly
	}
	at, err := time.Parse(layout, s)
	if err != nil {
		panic(err)
	}
	zero := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
	n, part := float64(day.Unix()-zero.Unix())/86400, float64(at.Sub(day))/float64(24*time.Hour)
	if n < 0 {
		return n - part
	}
	return n + part
}

// value is a cell's bytes.
func (w *writer) value(c *Column, v any, lval *heap) []byte {
	le := binary.LittleEndian
	switch c.Type {
	case accessfile.Boolean:
		if v.(bool) {
			return []byte{1}
		}
		return []byte{0}
	case accessfile.Byte:
		return []byte{byte(whole(v))}
	case accessfile.Integer:
		return le.AppendUint16(nil, uint16(whole(v)))
	case accessfile.Long, accessfile.Complex:
		return le.AppendUint32(nil, uint32(whole(v)))
	case accessfile.BigInteger:
		return le.AppendUint64(nil, uint64(whole(v)))
	case accessfile.Currency:
		return le.AppendUint64(nil, uint64(scaled(v.(string), 4).Int64()))
	case accessfile.Single:
		return le.AppendUint32(nil, math.Float32bits(float32(v.(float64))))
	case accessfile.Double:
		return le.AppendUint64(nil, math.Float64bits(v.(float64)))
	case accessfile.DateTime:
		if n, ok := v.(float64); ok {
			return le.AppendUint64(nil, math.Float64bits(n))
		}
		return le.AppendUint64(nil, math.Float64bits(days(v.(string))))
	case accessfile.DateTimeExtended:
		at, err := time.Parse(time.DateTime, v.(string))
		if err != nil {
			panic(err)
		}
		day := at.Unix()/86400 + 719162
		if at.Unix()%86400 < 0 {
			day--
		}
		second := ((at.Unix() % 86400) + 86400) % 86400
		return append(fmt.Appendf(nil, "%019d:%012d%07d:7", day, second, at.Nanosecond()/100), 0)
	case accessfile.GUID:
		b, err := hex.DecodeString(strings.ReplaceAll(v.(string), "-", ""))
		if err != nil || len(b) != 16 {
			panic("not a GUID")
		}
		slices.Reverse(b[:4])
		slices.Reverse(b[4:6])
		slices.Reverse(b[6:8])
		return b
	case accessfile.Decimal:
		n := scaled(v.(string), c.Scale)
		b := make([]byte, 17)
		if n.Sign() < 0 {
			b[0] = 0x80
		}
		new(big.Int).Abs(n).FillBytes(b[1:])
		for i := 1; i < 17; i += 4 {
			slices.Reverse(b[i : i+4])
		}
		return b
	case accessfile.ShortText:
		if c.Wide {
			return w.text(v.(string))
		}
		return w.packed(v.(string))
	case accessfile.LongText:
		if c.Wide {
			return w.long(w.text(v.(string)), lval)
		}
		return w.long(w.packed(v.(string)), lval)
	case accessfile.OLE:
		return w.long(v.([]byte), lval)
	}
	return v.([]byte)
}

func (w *writer) row(columns []Column, cells []any, lval *heap) []byte {
	count := len(columns)
	fixed, nulls := []byte(nil), make([]byte, (count+7)/8)
	type varied struct {
		nth int
		b   []byte
	}
	var parts []varied
	for i := range columns {
		c := &columns[i]
		v := cells[i]
		if c.Type == accessfile.Boolean && !c.Calculated {
			if v != nil && v.(bool) {
				nulls[c.number/8] |= 1 << (c.number % 8)
			}
			continue
		}
		var b []byte
		if v != nil {
			nulls[c.number/8] |= 1 << (c.number % 8)
			plain := *c
			b = w.value(&plain, v, lval)
			if c.Calculated {
				b = append(append(append(make([]byte, 16), binary.LittleEndian.AppendUint32(nil, uint32(len(b)))...), b...), 0, 0, 0)
			}
		}
		if c.varying {
			parts = append(parts, varied{c.nth, b})
			continue
		}
		if need := c.at + size(c.Type); len(fixed) < need {
			fixed = append(fixed, make([]byte, need-len(fixed))...)
		}
		copy(fixed[c.at:], b)
	}
	var out []byte
	if w.jet3 {
		out = append(out, byte(count))
	} else {
		out = binary.LittleEndian.AppendUint16(out, uint16(count))
	}
	out = append(out, fixed...)
	slices.SortFunc(parts, func(a, b varied) int { return cmp.Compare(a.nth, b.nth) })
	places := []int{len(out)}
	for _, p := range parts {
		out = append(out, p.b...)
		places = append(places, len(out))
	}
	if !w.jet3 {
		for _, at := range slices.Backward(places) {
			out = binary.LittleEndian.AppendUint16(out, uint16(at))
		}
		return append(binary.LittleEndian.AppendUint16(out, uint16(len(parts))), nulls...)
	}
	if len(parts) > 0 {
		before := len(out)
		for _, at := range slices.Backward(places) {
			out = append(out, byte(at))
		}
		jumps := 0
		for (before+len(places)+jumps+1+len(nulls)-1)/256 > jumps {
			jumps++
		}
		turned := bytes.Repeat([]byte{0xff}, jumps)
		for j := range turned {
			if i := slices.IndexFunc(places, func(at int) bool { return at >= 256*(j+1) }); i >= 0 {
				turned[j] = byte(i)
			}
		}
		slices.Reverse(turned)
		out = append(append(out, turned...), byte(len(parts)))
	}
	return append(out, nulls...)
}

// usage is a list of pages, as a row that names them or names pages that do.
func (w *writer) usage(pages []int) []byte {
	if len(pages) == 0 || pages[len(pages)-1]-pages[0] < 512 {
		start := 0
		if len(pages) > 0 {
			start = pages[0]
		}
		out := append([]byte{0}, binary.LittleEndian.AppendUint32(nil, uint32(start))...)
		bits := make([]byte, 64)
		for _, p := range pages {
			bits[(p-start)/8] |= 1 << ((p - start) % 8)
		}
		return append(out, bits...)
	}
	out := append([]byte{1}, make([]byte, 17*4)...)
	each := (w.size - 4) * 8
	lists := map[int][]byte{}
	for _, p := range pages {
		if lists[p/each] == nil {
			lists[p/each] = make([]byte, w.size)
			lists[p/each][0], lists[p/each][1] = 5, 1
		}
		lists[p/each][4+p%each/8] |= 1 << (p % each % 8)
	}
	for _, i := range slices.Sorted(maps.Keys(lists)) {
		number := w.page()
		w.put(number, lists[i])
		binary.LittleEndian.PutUint32(out[1+4*i:], uint32(number))
	}
	return out
}

func varies(c *Column) bool {
	switch c.Type {
	case accessfile.Binary, accessfile.ShortText, accessfile.LongText, accessfile.OLE:
		return true
	}
	return c.Calculated
}

// table writes a table's pages, its definition on the page given.
func (w *writer) table(page int, t *Table) {
	columns := t.Columns
	at, nth := 0, 0
	for i := range columns {
		c := &columns[i]
		c.number = i
		if c.varying = varies(c); c.varying {
			c.nth = nth
			nth++
		} else {
			c.at = at
			at += size(c.Type)
		}
	}
	data, lval := &heap{w: w, owner: uint32(page)}, &heap{w: w, owner: binary.LittleEndian.Uint32([]byte("LVAL"))}
	rows := 0
	each := func(cells []any) {
		data.add(w.row(columns, cells, lval))
		rows++
	}
	for _, cells := range t.Rows {
		each(cells)
	}
	if t.Many != nil {
		for cells := range t.Many {
			each(cells)
		}
	}
	data.flush()
	lval.flush()
	maps := &heap{w: w, owner: 0}
	owned, ownedPage := maps.add(w.usage(data.pages))
	free, freePage := maps.add(w.usage(nil))
	maps.flush()
	if t.Declared != 0 {
		rows = t.Declared
	}
	w.define(page, t, rows, nth, place(owned, ownedPage), place(free, freePage))
}

func (w *writer) name(s string) []byte {
	b := w.text(s)
	if w.jet3 {
		return append([]byte{byte(len(b))}, b...)
	}
	return append(binary.LittleEndian.AppendUint16(nil, uint16(len(b))), b...)
}

func (w *writer) define(page int, t *Table, rows, varied int, owned, free []byte) {
	le := binary.LittleEndian
	u16 := func(out []byte, n int) []byte { return le.AppendUint16(out, uint16(n)) }
	u32 := func(out []byte, n int) []byte { return le.AppendUint32(out, uint32(n)) }
	kind, pad := byte('N'), 1
	if t.System {
		kind = 'S'
	}
	var b []byte
	if w.jet3 {
		b = append(u32(u32(make([]byte, 12), rows), 0), kind)
	} else {
		b = append(append(u32(u32(make([]byte, 16), rows), 0), make([]byte, 16)...), kind)
		pad = 4
	}
	b = u16(u16(u16(b, len(t.Columns)), varied), len(t.Columns))
	b = u32(u32(b, len(t.Indexes)), len(t.Indexes))
	b = append(append(b, owned...), free...)
	if w.jet3 && len(b) != 43 || !w.jet3 && len(b) != 63 {
		panic(len(b))
	}
	for range t.Indexes {
		b = append(b, make([]byte, map[bool]int{true: 8, false: 12}[w.jet3])...)
	}
	for i := range t.Columns {
		c := &t.Columns[i]
		flags, more := byte(2), byte(0)
		if !c.varying {
			flags |= 1
		}
		if c.Auto && c.Type == accessfile.GUID {
			flags |= 0x40
		} else if c.Auto {
			flags |= 4
		}
		if c.Hyperlink {
			flags |= 0x80
		}
		if !c.Wide && c.Type == accessfile.ShortText {
			more |= 1
		}
		if c.Calculated {
			more |= 0xc0
		}
		length := size(c.Type)
		switch c.Type {
		case accessfile.Boolean:
			length = 1
		case accessfile.Binary:
			length = cmp.Or(c.Size, 255)
		case accessfile.ShortText:
			if length = cmp.Or(c.Size, 255); !w.jet3 {
				length *= 2
			}
		}
		if c.Calculated {
			length += 23
		}
		sort := []byte{9, 4, 0, 0}
		if c.Type == accessfile.Decimal {
			sort = []byte{byte(c.Precision), byte(c.Scale), 0, 0}
		}
		if c.Type == accessfile.Complex {
			sort = u32(nil, c.complex)
		}
		if w.jet3 {
			b = append(b, byte(c.Type))
			b = u16(u16(u16(b, c.number), c.nth), c.number)
			b = append(u16(u16(u16(b, 0), 0x409), 1252), flags)
			b = u16(u16(b, c.at), length)
			continue
		}
		b = u32(append(b, byte(c.Type)), 1625)
		b = u16(u16(u16(b, c.number), c.nth), c.number)
		b = append(append(b, sort...), flags, more, 0, 0, 0, 0)
		b = u16(u16(b, c.at), length)
	}
	for i := range t.Columns {
		b = append(b, w.name(t.Columns[i].Name)...)
	}
	for _, i := range t.Indexes {
		b = append(b, make([]byte, pad-pad%4)...)
		for n := range 10 {
			if n >= len(i.Columns) {
				b = append(b, 0xff, 0xff, 0)
				continue
			}
			way := byte(1)
			if i.Columns[n].Descending {
				way = 0
			}
			b = append(u16(b, t.Columns[i.Columns[n].Column].number), way)
		}
		b = u32(append(b, free...), 0)
		flags := byte(0)
		for bit, is := range map[byte]bool{1: i.Unique || i.Primary, 2: i.IgnoresNulls, 8: i.Required || i.Primary} {
			if is {
				flags |= bit
			}
		}
		if !w.jet3 {
			b = append(b, 0, 0, 0, 0)
		}
		if b = append(b, flags); !w.jet3 {
			b = append(b, 0, 0, 0, 0, 0)
		}
	}
	for n, i := range t.Indexes {
		b = append(b, make([]byte, pad-pad%4)...)
		b = u32(u32(b, n), n)
		b = u32(u32(append(b, 0), -1), 0)
		kind := byte(0)
		if i.Primary {
			kind = 1
		} else if i.Relationship {
			kind = 2
		}
		b = append(append(b, 0, 0, kind), make([]byte, pad-pad%4)...)
	}
	for _, i := range t.Indexes {
		b = append(b, w.name(i.Name)...)
	}
	b = append(b, 0xff, 0xff)
	b[0], b[1] = 2, 1
	le.PutUint32(b[8:], uint32(len(b)-8))
	w.chain(page, b)
}

// chain writes a definition over as many pages as it takes.
func (w *writer) chain(page int, b []byte) {
	for {
		out := make([]byte, w.size)
		n := copy(out, b)
		if out[0], out[1] = 2, 1; n == len(b) {
			w.put(page, out)
			return
		}
		next := w.page()
		binary.LittleEndian.PutUint32(out[4:], uint32(next))
		w.put(page, out)
		page, b = next, append(make([]byte, 8), b[n:]...)
	}
}

// properties are the bytes of a table's own and its columns'.
func (w *writer) properties(t *Table) any {
	blocks := map[string]map[string]any{"": t.Props}
	order := []string{""}
	for _, c := range t.Columns {
		blocks[c.Name] = c.Props
		order = append(order, c.Name)
	}
	names := map[string]int{}
	var list []string
	for _, b := range blocks {
		for name := range b {
			if _, ok := names[name]; !ok {
				names[name] = 0
				list = append(list, name)
			}
		}
	}
	if len(list) == 0 {
		return nil
	}
	slices.Sort(list)
	le := binary.LittleEndian
	block := func(out []byte, kind int, b []byte) []byte {
		out = le.AppendUint32(out, uint32(len(b)+6))
		return append(le.AppendUint16(out, uint16(kind)), b...)
	}
	named := func(s string) []byte {
		b := w.text(s)
		return append(le.AppendUint16(nil, uint16(len(b))), b...)
	}
	out := []byte("MR2\x00")
	if w.jet3 {
		out = []byte("KKD\x00")
	}
	var all []byte
	for i, name := range list {
		names[name] = i
		all = append(all, named(name)...)
	}
	out = block(out, 0x80, all)
	for i, name := range order {
		props := blocks[name]
		if len(props) == 0 {
			continue
		}
		b := append(le.AppendUint32(nil, uint32(4+len(named(name)))), named(name)...)
		for _, key := range slices.Sorted(maps.Keys(props)) {
			kind, value := accessfile.LongText, []byte(nil)
			switch v := props[key].(type) {
			case bool:
				kind, value = accessfile.Boolean, []byte{0}
				if v {
					value[0] = 0xff
				}
			case int:
				kind, value = accessfile.Byte, []byte{byte(v)}
			case string:
				value = w.text(v)
			}
			b = append(le.AppendUint16(b, uint16(8+len(value))), 0, byte(kind))
			b = append(le.AppendUint16(le.AppendUint16(b, uint16(names[key])), uint16(len(value))), value...)
		}
		out = block(out, min(i, 1), b)
	}
	return out
}

const (
	root   = 0x0f000000
	folder = root + 1
	system = -0x80000000
	stamp  = "2020-02-29 12:34:56"
)

func (w *writer) object(id int, parent int, name string, kind, flags int, props any, link ...any) {
	row := []any{id, parent, name, kind, stamp, stamp, flags, nil, nil, nil, props}
	copy(row[7:], link)
	w.objects = append(w.objects, row)
}

func (w *writer) add(t Table) int {
	page := w.page()
	flags := 0
	if t.System {
		flags = system
	}
	if t.Hidden {
		flags |= 8
	}
	t.Columns = slices.Clone(t.Columns)
	w.table(page, &t)
	w.object(page, folder, t.Name, 1, flags, w.properties(&t))
	return page
}

func column(name string, t accessfile.Type) Column { return Column{Name: name, Type: t} }

func (w *writer) database(db *DB) {
	const (
		long, text, memo = accessfile.Long, accessfile.ShortText, accessfile.LongText
	)
	for i, name := range []string{"Tables", "Databases", "Relationships"} {
		w.object(folder+i, root, name, 3, system, nil)
	}
	w.object(2, folder, "MSysObjects", 1, system, nil)
	apart := &apart{w: w, kinds: map[string]int{}}
	for _, t := range db.Tables {
		apart.table(t)
	}
	if len(apart.rows) > 0 {
		w.add(Table{Name: "MSysComplexColumns", System: true, Rows: apart.rows, Columns: []Column{
			column("ColumnName", text), {Name: "ComplexID", Type: long, Auto: true}, column("ComplexTypeObjectID", long), column("ConceptualTableID", long), column("FlatTableID", long),
		}, Indexes: []accessfile.Index{{Name: "IdxID", Primary: true, Columns: []accessfile.IndexColumn{{Column: 1}}}}})
	}
	relations := Table{Name: "MSysRelationships", System: true, Columns: []Column{
		column("ccolumn", long), column("grbit", long), column("icolumn", long), column("szColumn", text), column("szObject", text), column("szReferencedColumn", text), column("szReferencedObject", text), column("szRelationship", text),
	}}
	for _, r := range db.Relationships {
		flags := 0
		for bit, is := range map[int]bool{1: r.OneToOne, 2: !r.Enforced, 0x100: r.CascadeUpdate, 0x1000: r.CascadeDelete, 0x2000: r.SetsNull} {
			if is {
				flags |= bit
			}
		}
		for i := range r.ToColumns {
			relations.Rows = append(relations.Rows, []any{len(r.ToColumns), flags, i, r.ToColumns[i], r.To, r.FromColumns[i], r.From, r.Name})
		}
	}
	w.add(relations)
	queries := Table{Name: "MSysQueries", System: true, Columns: []Column{
		column("Attribute", accessfile.Byte), column("Expression", memo), column("Flag", accessfile.Integer), column("LvExtra", long), column("Name1", text), column("Name2", text), column("ObjectId", long), column("Order", accessfile.Binary),
	}}
	for i, q := range db.Queries {
		id := -0x7ffffff0 + i
		w.object(id, folder, q.Name, 5, q.Flags, nil)
		for n, p := range q.Parts {
			queries.Rows = append(queries.Rows, []any{p.Attribute, p.Expression, p.Flag, nil, p.Name1, p.Name2, id, []byte{byte(n >> 8), byte(n)}})
		}
	}
	w.add(queries)
	for i, l := range db.Linked {
		kind := 6
		if l.ODBC {
			kind = 4
		}
		value := func(s string) any {
			if s == "" {
				return nil
			}
			return s
		}
		w.object(0x00f00000+i, folder, l.Name, kind, 0, nil, value(l.File), value(l.Connect), value(l.Table))
	}
	id := -0x7fff0000
	for _, o := range []struct{ n, kind int }{{db.Forms, -32768}, {db.Reports, -32764}, {db.Macros, -32766}, {db.Modules, -32761}} {
		for i := range o.n {
			w.object(id, root, "Object "+strconv.Itoa(-o.kind)+" "+strconv.Itoa(i), o.kind, 0, nil)
			id++
		}
	}
	catalog := Table{Name: "MSysObjects", System: true, Rows: w.objects, Columns: []Column{
		column("Id", long), column("ParentId", long), column("Name", text), column("Type", accessfile.Integer), column("DateCreate", accessfile.DateTime), column("DateUpdate", accessfile.DateTime),
		column("Flags", long), column("Database", memo), column("Connect", memo), column("ForeignName", text), column("LvProp", accessfile.OLE),
	}}
	if db.Workgroup {
		// Jet's names of the engine, of Users, and of a user of the workgroup's own.
		users, own := []byte{0x02, 0x01}, []byte("the owner of this shop")
		rights := Table{Name: "MSysACEs", System: true, Columns: []Column{column("ObjectId", long), {Name: "SID", Type: accessfile.Binary, Size: 255}, column("ACM", long)}}
		for _, o := range w.objects {
			rights.Rows = append(rights.Rows, []any{o[0], own, 0xfffff}, []any{o[0], users, db.Rights})
		}
		w.add(rights)
		catalog.Rows = w.objects
		for i := range catalog.Rows {
			catalog.Rows[i] = append(catalog.Rows[i], own)
		}
		catalog.Columns = append(catalog.Columns, Column{Name: "Owner", Type: accessfile.Binary, Size: 255})
	}
	w.table(2, &catalog)
}

// apart writes the values some columns keep apart from their table.
type apart struct {
	w     *writer
	kinds map[string]int
	rows  [][]any
	id    int
}

func (a *apart) table(t Table) {
	if !slices.ContainsFunc(t.Columns, func(c Column) bool { return c.Type == accessfile.Complex }) {
		a.w.add(t)
		return
	}
	t.Columns = slices.Clone(t.Columns)
	rows := make([][]any, len(t.Rows))
	for i, r := range t.Rows {
		rows[i] = slices.Clone(r)
	}
	t.Rows = rows
	var flats []Table
	first := len(a.rows)
	for i := range t.Columns {
		c := &t.Columns[i]
		if c.Type != accessfile.Complex {
			continue
		}
		kind, values := a.kind(c)
		flat := Table{Name: "f_" + strconv.Itoa(len(a.rows)) + "_" + c.Name, System: true, Columns: append(slices.Clone(values), column("_"+c.Name, accessfile.Long), Column{Name: "ID_" + c.Name, Type: accessfile.Long, Auto: true})}
		flat.Indexes = []accessfile.Index{{Name: "id", Primary: true, Columns: []accessfile.IndexColumn{{Column: len(values) + 1}}}}
		for n, row := range t.Rows {
			for _, cells := range apartCells(row[i]) {
				a.id++
				flat.Rows = append(flat.Rows, append(cells, n+1, a.id))
			}
			row[i] = n + 1
		}
		flats = append(flats, flat)
		c.complex = len(a.rows) + 1
		a.rows = append(a.rows, []any{c.Name, c.complex, kind, nil, nil})
	}
	page := a.w.add(t)
	for i, flat := range flats {
		a.rows[first+i][3], a.rows[first+i][4] = page, a.w.add(flat)
	}
}

func apartCells(v any) [][]any {
	var out [][]any
	switch v := v.(type) {
	case []File:
		for _, f := range v {
			b := append(binary.LittleEndian.AppendUint32(nil, 12), "\x02\x00\x00\x00.\x00\x00\x00"...)
			b = append(b, f.Data...)
			head := binary.LittleEndian.AppendUint32(nil, 0)
			if f.Packed {
				head[0] = 1
			}
			head = binary.LittleEndian.AppendUint32(head, uint32(len(b)))
			if f.Packed {
				var z bytes.Buffer
				to := zlib.NewWriter(&z)
				_, _ = to.Write(b)
				_ = to.Close()
				b = z.Bytes()
			}
			out = append(out, []any{append(head, b...), nil, f.Name, nil, f.Kind, nil})
		}
	case []Past:
		for _, p := range v {
			out = append(out, []any{p.Text, p.When})
		}
	case []any:
		for _, x := range v {
			out = append(out, []any{x})
		}
	}
	return out
}

// kind is the page of the table that says what a column's values are, and their columns.
func (a *apart) kind(c *Column) (int, []Column) {
	name, columns := "", []Column(nil)
	switch c.Role {
	case accessfile.Attachments:
		name, columns = "MSysComplexType_Attachment", []Column{
			column("FileData", accessfile.OLE), column("FileFlags", accessfile.Long), column("FileName", accessfile.ShortText), column("FileTimeStamp", accessfile.DateTime), column("FileType", accessfile.ShortText), column("FileURL", accessfile.LongText),
		}
	case accessfile.History:
		name, columns = "MSysComplexTypeVH_"+strconv.Itoa(len(a.rows)), []Column{column("Story", accessfile.LongText), column("Modified_F9B5E312-4155-4c59-9AAE-391C1B295827", accessfile.DateTime)}
	default:
		name, columns = "MSysComplexType_"+strings.ReplaceAll(c.Of.String(), " ", ""), []Column{{Name: "Value", Type: c.Of, Precision: c.Precision, Scale: c.Scale}}
	}
	if a.kinds[name] == 0 {
		a.kinds[name] = a.w.add(Table{Name: name, System: true, Columns: columns})
	}
	return a.kinds[name], columns
}
