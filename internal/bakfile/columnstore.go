package bakfile

import (
	"cmp"
	"context"
	"encoding/binary"
	"math"
	"math/bits"
	"slices"
	"sort"
	"sync"
)

// A columnstore keeps a table's rows in groups of up to a million, and in a group each column by itself: a segment,
// which is a value like any other of a table's long ones. Rows too few for a group are in tables of rows beside them,
// and the rows deleted from a group are listed in another.
const (
	ownerDeleted = 2
	ownerDelta   = 3

	groupMost = 1 << 20
	// columnsMost is how much the columns of a group may hold at once while its rows are read.
	columnsMost = 2 << 30
	wrappedBlob = 1 << 31

	groupInvisible  = 0
	groupOpen       = 1
	groupClosed     = 2
	groupCompressed = 3
	groupTombstone  = 4
)

// columnstore are the groups of a part of a table.
type columnstore struct {
	deleted *rowset
	groups  []*rowGroup
	// dictionaries are by the column of the rows and their number.
	dictionaries map[[2]int32]*columnBlob
}

type rowGroup struct {
	id       int32
	rows     int64
	segments map[int32]*columnSegment
	gone     []uint32
}

// columnBlob is where a segment or a dictionary is, and how many bytes it has.
type columnBlob struct {
	wrapped bool
	size    int64
	at      []byte
	// last is the last of the numbers a dictionary gives.
	last int64
}

type columnSegment struct {
	columnBlob
	encoding           int
	rows               int64
	nulls              bool
	null, base         int64
	magnitude          float64
	primary, secondary int32
}

// columnGroups is what the system tables say of every columnstore, read once, for the first that is.
type columnGroups struct {
	mu           sync.Mutex
	read         bool
	err          error
	groups       map[int64][]*rowGroup
	deltas       map[int64]bool
	dictionaries map[int64]map[[2]int32]*columnBlob
}

func (g *columnGroups) load(ctx context.Context, d *Database) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.read {
		return g.err
	}
	c := *d.catalog
	c.ctx = ctx
	err := g.fill(&c)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	g.read, g.err = true, err
	return err
}

func (g *columnGroups) fill(c *catalog) error {
	g.groups, g.deltas, g.dictionaries = map[int64][]*rowGroup{}, map[int64]bool{}, map[int64]map[[2]int32]*columnBlob{}
	type groupKey struct {
		set int64
		id  int32
	}
	byID := map[groupKey]*rowGroup{}
	err := c.table("syscsrowgroups", func(r *systemRow) error {
		set, id := r.number("hobt_id"), int32(r.number("segment_id"))
		switch state := r.number("status") & 0xFF; state {
		case groupInvisible, groupTombstone:
		case groupOpen, groupClosed:
			g.deltas[r.number("ds_hobtid")] = true
		case groupCompressed:
			group := &rowGroup{id: id, rows: r.number("row_count"), segments: map[int32]*columnSegment{}}
			if group.rows < 0 || group.rows > groupMost || byID[groupKey{set, id}] != nil {
				return damaged("a columnstore's list of its row groups is wrong")
			}
			byID[groupKey{set, id}] = group
			g.groups[set] = append(g.groups[set], group)
		default:
			return unread("a columnstore has a row group in a state dbSelect does not know (%d)", state)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, groups := range g.groups {
		slices.SortFunc(groups, func(a, b *rowGroup) int { return cmp.Compare(a.id, b.id) })
	}
	blob := func(r *systemRow) columnBlob {
		return columnBlob{wrapped: uint32(r.number("version"))&wrappedBlob != 0, size: r.number("on_disk_size"), at: slices.Clone(r.bytes("data_ptr"))}
	}
	err = c.table("syscscolsegments", func(r *systemRow) error {
		group := byID[groupKey{r.number("hobt_id"), int32(r.number("segment_id"))}]
		if group == nil {
			return nil
		}
		s := &columnSegment{
			columnBlob: blob(r), encoding: int(r.number("encoding_type")), rows: r.number("row_count"), nulls: r.number("status")&1 != 0,
			null: r.number("null_value"), base: r.number("base_id"), primary: -1, secondary: -1,
		}
		if b := r.bytes("magnitude"); len(b) == 8 {
			s.magnitude = math.Float64frombits(u64(b, 0))
		}
		if b := r.bytes("primary_dictionary_id"); len(b) == 4 {
			s.primary = i32(b, 0)
		}
		if b := r.bytes("secondary_dictionary_id"); len(b) == 4 {
			s.secondary = i32(b, 0)
		}
		column := int32(r.number("column_id"))
		if group.segments[column] != nil {
			return damaged("a columnstore has a column twice in one row group")
		}
		group.segments[column] = s
		return nil
	})
	if err != nil {
		return err
	}
	return c.table("syscsdictionaries", func(r *systemRow) error {
		set := r.number("hobt_id")
		if g.dictionaries[set] == nil {
			g.dictionaries[set] = map[[2]int32]*columnBlob{}
		}
		d := blob(r)
		d.last = r.number("last_id")
		g.dictionaries[set][[2]int32{int32(r.number("column_id")), int32(r.number("dictionary_id"))}] = &d
		return nil
	})
}

// columnGroupsOf lists the row groups of a part of a table, with what was deleted from each.
func (d *Database) columnGroupsOf(ctx context.Context, t *Table, p *partition) error {
	if err := d.columnstores.load(ctx, d); err != nil {
		return err
	}
	of := p.columns
	of.groups, of.dictionaries = d.columnstores.groups[p.set.id], d.columnstores.dictionaries[p.set.id]
	if of.deleted == nil || of.deleted.inRow == nil {
		return nil
	}
	c := *d.catalog
	c.ctx = ctx
	what := "the list of what was deleted from " + t.Schema + "." + t.Name
	l := &layout{table: what, columns: slices.Clone(c.stored[of.deleted.id]), packed: of.deleted.packed != 0}
	if len(l.columns) != 2 || l.columns[0].kind != typeInt || l.columns[1].kind != typeInt {
		return damaged("%s has other columns than such a list has", what)
	}
	group, row := 0, 1
	if l.columns[0].stored > l.columns[1].stored {
		group, row = 1, 0
	}
	if err := l.prepare(); err != nil {
		return err
	}
	byID := map[int32]*rowGroup{}
	for _, g := range of.groups {
		g.gone = nil
		byID[g.id] = g
	}
	var record record
	return c.walk(of.deleted.inRow, func(p page) (err error) {
		defer guard(&err, func() string { return what })
		if err := record.open(l, p); err != nil {
			return err
		}
		for i := range p.slots() {
			at := p.slot(i)
			if at < pageHeader {
				continue
			}
			ok, err := record.read(l, p, at)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			var pair [2]uint32
			for i, column := range []int{group, row} {
				switch v := record.values[column]; {
				case v.state == null:
				case v.state != inline || len(v.b) != 4:
					return damaged("%s has a row that is none of such a list", what)
				default:
					pair[i] = u32(v.b, 0)
				}
			}
			g := byID[int32(pair[0])]
			if g == nil {
				// One of a group that was made anew without it.
				continue
			}
			if int64(pair[1]) >= g.rows {
				return damaged("%s has a row that is not in its row group", what)
			}
			g.gone = append(g.gone, pair[1])
		}
		return nil
	})
}

// source is a blob's bytes, read where they are wanted.
type source interface {
	size() int64
	// read is n bytes from a place, which hold until the next read.
	read(at int64, n int) ([]byte, error)
}

// storedBlob is a blob as its pages hold it.
type storedBlob struct {
	lob    *lob
	leaves []blobLeaf
	small  []byte
	total  int64
	held   int
	bytes  []byte
	joined []byte
}

type blobLeaf struct {
	from, until int64
	at          fragment
	last        bool
}

func (s *pageStore) openBlob(b *columnBlob, units [2]uint64, what string) (_ source, err error) {
	defer guard(&err, func() string { return what })
	if len(b.at) != 16 || b.size < 0 || b.size > math.MaxInt32 {
		return nil, damaged("%s is not where its table says", what)
	}
	out := &storedBlob{total: b.size, held: -1}
	out.lob = &lob{store: s, what: what, units: units, seen: map[fragment]bool{}}
	out.lob.leaf = func(at fragment, size int64, last bool) error {
		from := int64(0)
		if n := len(out.leaves); n > 0 {
			from = out.leaves[n-1].until
		}
		out.leaves = append(out.leaves, blobLeaf{from, from + size, at, last})
		return nil
	}
	if err := out.lob.root(fragment{pageIDAt(b.at, 8), u16(b.at, 14)}); err != nil {
		return nil, err
	}
	size := int64(0)
	if n := len(out.leaves); n > 0 {
		size = out.leaves[n-1].until
	} else {
		out.small = out.lob.out
		size = int64(len(out.small))
	}
	if size != b.size {
		return nil, damaged("%s is %d bytes long, and should be %d", what, size, b.size)
	}
	if !b.wrapped {
		return out, nil
	}
	return unwrap(out, what)
}

func (b *storedBlob) size() int64 { return b.total }

func (b *storedBlob) read(at int64, n int) ([]byte, error) {
	if at < 0 || n < 0 || at+int64(n) > b.total {
		return nil, damaged("%s ends before what it names", b.lob.what)
	}
	if b.leaves == nil {
		return b.small[at : at+int64(n)], nil
	}
	if n == 0 {
		return nil, nil
	}
	i := b.held
	if i < 0 || at < b.leaves[i].from || at >= b.leaves[i].until {
		i = sort.Search(len(b.leaves), func(i int) bool { return b.leaves[i].until > at })
	}
	bytes, err := b.leafBytes(i)
	if err != nil {
		return nil, err
	}
	from := at - b.leaves[i].from
	if from+int64(n) <= int64(len(bytes)) {
		return bytes[from : from+int64(n)], nil
	}
	out := append(b.joined[:0], bytes[from:]...)
	for len(out) < n {
		i++
		if bytes, err = b.leafBytes(i); err != nil {
			return nil, err
		}
		out = append(out, bytes[:min(len(bytes), n-len(out))]...)
	}
	b.joined = out
	return out, nil
}

func (b *storedBlob) leafBytes(i int) ([]byte, error) {
	if i == b.held {
		return b.bytes, nil
	}
	leaf := b.leaves[i]
	clear(b.lob.seen)
	held, err := b.lob.piece(leaf.at, leaf.until-leaf.from, leaf.last)
	if err != nil {
		return nil, err
	}
	b.held, b.bytes = i, held
	return held, nil
}

// lost is whether a backup cut short lacks a page of it.
func (b *storedBlob) lost() error {
	for _, leaf := range b.leaves {
		id := leaf.at.page
		if run := b.lob.store.places[runKey{id.file, id.page / 8 / extentsRun}]; run == nil || run[id.page/8%extentsRun] == 0 {
			return b.lob.store.noPage(id)
		}
	}
	return nil
}

const (
	frameMost  = 1 << 16
	framesMost = 1 << 20
)

// wrappedSource is a blob that is compressed once more, in frames.
type wrappedSource struct {
	in     *storedBlob
	what   string
	frames []frame
	total  int64
	kept   [2]struct {
		frame int
		bytes []byte
	}
	next    int
	huffman huffman
	joined  []byte
}

type frame struct {
	at, from     int64
	packed, size int
}

func unwrap(in *storedBlob, what string) (*wrappedSource, error) {
	out := &wrappedSource{in: in, what: what}
	b, err := in.read(0, 4)
	if err != nil {
		return nil, err
	}
	if u32(b, 0) != 0 {
		return nil, damaged("%s is not compressed as its table says", what)
	}
	for at := int64(4); at < in.total; {
		if b, err = in.read(at, 8); err != nil {
			return nil, err
		}
		f := frame{at: at + 8, from: out.total, size: int(u32(b, 0)), packed: int(u32(b, 4))}
		if f.size == 0 || f.size > frameMost || f.packed == 0 || f.packed > frameMost || int64(f.packed) > in.total-f.at || len(out.frames) == framesMost {
			return nil, damaged("%s has a piece that can't be of its length", what)
		}
		out.frames = append(out.frames, f)
		out.total += int64(f.size)
		at = f.at + int64(f.packed)
	}
	out.kept[0].frame, out.kept[1].frame = -1, -1
	return out, nil
}

func (w *wrappedSource) size() int64 { return w.total }

func (w *wrappedSource) read(at int64, n int) ([]byte, error) {
	if at < 0 || n < 0 || at+int64(n) > w.total {
		return nil, damaged("%s ends before what it names", w.what)
	}
	if n == 0 {
		return nil, nil
	}
	i := sort.Search(len(w.frames), func(i int) bool { return w.frames[i].from+int64(w.frames[i].size) > at })
	bytes, err := w.unpacked(i)
	if err != nil {
		return nil, err
	}
	from := int(at - w.frames[i].from)
	if from+n <= len(bytes) {
		return bytes[from : from+n], nil
	}
	out := append(w.joined[:0], bytes[from:]...)
	for len(out) < n {
		i++
		if bytes, err = w.unpacked(i); err != nil {
			return nil, err
		}
		out = append(out, bytes[:min(len(bytes), n-len(out))]...)
	}
	w.joined = out
	return out, nil
}

func (w *wrappedSource) unpacked(i int) ([]byte, error) {
	for k := range w.kept {
		if w.kept[k].frame == i {
			return w.kept[k].bytes, nil
		}
	}
	f := w.frames[i]
	in, err := w.in.read(f.at, f.packed)
	if err != nil {
		return nil, err
	}
	into := &w.kept[w.next]
	w.next ^= 1
	into.frame = -1
	into.bytes = slices.Grow(into.bytes[:0], f.size)[:f.size]
	if f.packed == f.size {
		copy(into.bytes, in)
	} else if err := unpackXpress(&w.huffman, in, into.bytes, false); err != nil {
		return nil, err
	}
	into.frame = i
	return into.bytes, nil
}

// readWrapped reads a long value of a column of a columnstore that is not among its column's others.
func (s *pageStore) readWrapped(at []byte, size int64, units [2]uint64, what string) ([]byte, error) {
	if size > valueMost {
		return nil, unread("%s is %d MB long, more than dbSelect reads of one value", what, size>>20)
	}
	held, ok, err := s.readAway(at, units, what)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, damaged("%s is nowhere", what)
	}
	if len(held) >= 4 && u32(held, 0) == 0 {
		in := &storedBlob{lob: &lob{store: s, what: what}, small: held, total: int64(len(held))}
		w, err := unwrap(in, what)
		if err == nil && w.total == size {
			out := make([]byte, 0, size)
			for i := range w.frames {
				b, err := w.unpacked(i)
				if err != nil {
					return nil, err
				}
				out = append(out, b...)
			}
			return out, nil
		}
		if int64(len(held)) != size {
			return nil, damaged("%s is of another length than its row says", what)
		}
	}
	if int64(len(held)) != size {
		return nil, damaged("%s is of another length than its row says", what)
	}
	return held, nil
}

// longValue reads a value of a type of any length, which says itself whether it is there or elsewhere.
func (s *pageStore) longValue(b []byte, units [2]uint64, what string) ([]byte, error) {
	switch {
	case len(b) >= 1 && b[0] == 0x21:
		return b[1:], nil
	case len(b) == 22 && b[0] == 0x11 && b[1] == 1:
		return s.readWrapped(b[6:22], int64(u32(b, 2)), units, what)
	}
	return nil, damaged("%s is held in a way there is not", what)
}

// columnRun is a run of a segment's rows, up to a row: of one value, or of values that follow each other from one on.
type columnRun struct {
	value int64
	until uint32
	each  bool
}

type columnRuns struct {
	runs []columnRun
	at   int
}

// find is the run a row is in, and its place in it.
func (r *columnRuns) find(row int) (*columnRun, int64) {
	from := uint32(0)
	if r.at > 0 {
		from = r.runs[r.at-1].until
	}
	if at := uint32(row); at < from || at >= r.runs[r.at].until {
		if r.at+1 < len(r.runs) && at >= r.runs[r.at].until && at < r.runs[r.at+1].until {
			r.at++
		} else {
			r.at = sort.Search(len(r.runs), func(i int) bool { return r.runs[i].until > at })
		}
		from = 0
		if r.at > 0 {
			from = r.runs[r.at-1].until
		}
	}
	return &r.runs[r.at], int64(row) - int64(from)
}

func (r *columnRuns) add(run columnRun, rows uint32, most int64) error {
	from := uint32(0)
	if n := len(r.runs); n > 0 {
		from = r.runs[n-1].until
	}
	if int64(from)+int64(rows) > most {
		return damaged("a column has more rows than its row group")
	}
	run.until = from + rows
	r.runs = append(r.runs, run)
	return nil
}

func (r *columnRuns) whole(rows int64) error {
	if n := len(r.runs); n == 0 && rows != 0 || n > 0 && int64(r.runs[n-1].until) != rows {
		return damaged("a column has fewer rows than its row group")
	}
	return nil
}

const (
	segmentHeader  = 48
	segmentNumbers = 3
	segmentValues  = 7
	wordsWindow    = 1 << 15
)

// numbered is a segment whose rows are numbers: a value itself, or its place in a dictionary.
type numbered struct {
	columnRuns
	in         source
	words      int64
	width, per int
	least      int64

	window     []byte
	first, end int64
}

func openNumbered(in source, wide bool, rows int64) (*numbered, error) {
	b, err := in.read(0, segmentHeader)
	if err != nil {
		return nil, err
	}
	if kind := u32(b, 16); kind != segmentNumbers {
		return nil, damaged("a column's segment is of kind %d, not %d", kind, segmentNumbers)
	}
	marks, units, words := int64(u32(b, 20)), int64(u32(b, 28)), int64(u32(b, 36))
	n := &numbered{in: in, width: u16(b, 34), least: i64(b, 40), words: segmentHeader + 8*(marks+units)}
	if n.words+8*words != in.size() {
		return nil, damaged("a column's segment is of another length than it says")
	}
	switch n.width {
	case 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 16, 21, 32, 64:
		n.per = 64 / n.width
	case 0:
	default:
		return nil, unread("a column's segment has numbers of %d bits, which dbSelect does not know", n.width)
	}
	most, step := words*int64(n.per), int64(8)
	if wide {
		step = 16
	}
	next := int64(0)
	for at := int64(segmentHeader) + 8*marks; at < n.words; at += step {
		if b, err = in.read(at, int(step)); err != nil {
			return nil, err
		}
		var run columnRun
		var count uint32
		if wide {
			run.value, count = i64(b, 0), u32(b, 8)
			switch u32(b, 12) {
			case 0:
			case 1:
				run.each, run.value = true, ^run.value
			default:
				if count > 0 {
					return nil, damaged("a column's segment has a run of no kind there is")
				}
			}
		} else {
			value := u32(b, 0)
			run.value, count = int64(value), u32(b, 4)
			if value>>31 != 0 {
				run.each, run.value = true, int64(^value)
			}
		}
		if count == 0 {
			continue
		}
		if run.each {
			if run.value != next || int64(count) > most-next {
				return nil, damaged("a column's segment has runs that do not follow each other")
			}
			next += int64(count)
		}
		if err := n.add(run, count, rows); err != nil {
			return nil, err
		}
	}
	return n, n.whole(rows)
}

func (n *numbered) number(row int) (int64, error) {
	run, in := n.find(row)
	if !run.each {
		return run.value, nil
	}
	at := run.value + in
	word := at / int64(n.per)
	if word < n.first || word >= n.end {
		size := min(wordsWindow, (n.in.size()-n.words)/8-word)
		b, err := n.in.read(n.words+8*word, int(8*size))
		if err != nil {
			return 0, err
		}
		n.window = append(n.window[:0], b...)
		n.first, n.end = word, word+size
	}
	v := binary.LittleEndian.Uint64(n.window[8*(word-n.first):])
	v >>= uint(at%int64(n.per)) * uint(n.width)
	if n.width < 64 {
		v &= 1<<n.width - 1
	}
	return n.least + int64(v), nil
}

const (
	valuesHeader = 34
	valuesPage   = 12
	valuesNull   = 0xFFFE
	valuesAny    = 0xFFFF
	valuesHalved = 0x10
)

// written is a segment that holds its values themselves, in pages.
type written struct {
	columnRuns
	in    source
	pages []writtenPage
	kept  [2]openPage
	next  int

	huffman huffman
}

type writtenPage struct {
	at    int64
	size  int
	first int64
	count int
}

type openPage struct {
	page int
	body []byte
	// each is how long every value is, or valuesAny.
	each, count int
	halved      bool
}

func openWritten(in source, rows int64) (*written, error) {
	b, err := in.read(0, valuesHeader)
	if err != nil {
		return nil, err
	}
	if kind := u32(b, 16); kind != segmentValues {
		return nil, damaged("a column's segment is of kind %d, not %d", kind, segmentValues)
	}
	marks, runs := int64(u32(b, 20)), int64(u32(b, 28))
	head := valuesHeader + 8*(marks+runs)
	if b, err = in.read(head, 24); err != nil {
		return nil, err
	}
	values, pages := int64(u32(b, 4)), int64(u32(b, 20))
	w := &written{in: in}
	w.kept[0].page, w.kept[1].page = -1, -1
	at := head + 24 + 4*pages
	if at > in.size() {
		return nil, damaged("a column's segment ends before its values")
	}
	total := int64(0)
	for i := range pages {
		if b, err = in.read(head+24+4*i, 4); err != nil {
			return nil, err
		}
		p := writtenPage{at: at, size: int(u32(b, 0)), first: total}
		if p.size < valuesPage || p.size > 2*frameMost {
			return nil, damaged("a column's segment has a page of %d bytes", p.size)
		}
		if b, err = in.read(at, valuesPage); err != nil {
			return nil, err
		}
		if p.count = int(u32(b, 8)); u32(b, 0) != 9 || p.count > frameMost {
			return nil, damaged("a column's segment has a page that holds no values")
		}
		total += int64(p.count)
		at += int64(p.size)
		w.pages = append(w.pages, p)
	}
	if at != in.size() || total != values {
		return nil, damaged("a column's segment is of another length than it says")
	}
	for i := range runs {
		if b, err = in.read(valuesHeader+8*(marks+i), 8); err != nil {
			return nil, err
		}
		value, count := u32(b, 0), u32(b, 4)
		if count == 0 {
			continue
		}
		kind, index, page := value>>30, int(value>>15&0x7FFF), int(value&0x7FFF)
		if kind != 1 && kind != 2 || page >= len(w.pages) || index >= w.pages[page].count {
			return nil, damaged("a column's segment has a run of values it does not hold")
		}
		run := columnRun{value: w.pages[page].first + int64(index), each: kind == 2}
		if run.each && int64(count) > values-run.value {
			return nil, damaged("a column's segment has a run of values it does not hold")
		}
		if err := w.add(run, count, rows); err != nil {
			return nil, err
		}
	}
	return w, w.whole(rows)
}

func (w *written) open(i int) (*openPage, error) {
	for k := range w.kept {
		if w.kept[k].page == i {
			return &w.kept[k], nil
		}
	}
	p := w.pages[i]
	b, err := w.in.read(p.at, p.size)
	if err != nil {
		return nil, err
	}
	out := &w.kept[w.next]
	w.next ^= 1
	out.page = -1
	how := b[4]
	out.halved, out.each, out.count = how&valuesHalved != 0, u16(b, 6), p.count
	body := b[valuesPage:]
	switch how &^ valuesHalved {
	case 0:
		out.body = append(out.body[:0], body...)
	case 1:
		if len(body) < 2 {
			return nil, damaged("a column's segment has a page that does not unpack")
		}
		size := u16(body, 0) + 1
		out.body = slices.Grow(out.body[:0], size)[:size]
		if err := unpackXpress(&w.huffman, body[2:], out.body, false); err != nil {
			return nil, err
		}
	default:
		return nil, unread("a column's segment has a page compressed in a way dbSelect does not know (%d)", how)
	}
	need := 2 * out.count
	if out.each != valuesAny {
		need = out.each * out.count
	}
	if need > len(out.body) {
		return nil, damaged("a column's segment has a page with fewer values than it says")
	}
	out.page = i
	return out, nil
}

// value is a row's, and halved is one held as a number twice its own.
func (w *written) value(row int) (b []byte, halved, ok bool, err error) {
	run, in := w.find(row)
	at := run.value
	if run.each {
		at += in
	}
	i := sort.Search(len(w.pages), func(i int) bool { return w.pages[i].first > at }) - 1
	p, err := w.open(i)
	if err != nil {
		return nil, false, false, err
	}
	k := int(at - w.pages[i].first)
	if p.each != valuesAny {
		return p.body[k*p.each : (k+1)*p.each], p.halved, true, nil
	}
	end := len(p.body) - 2*p.count
	place := func(k int) int { return u16(p.body, end+2*(p.count-1-k)) }
	from := place(k)
	if from == valuesNull {
		return nil, false, false, nil
	}
	until := end
	for next := k + 1; next < p.count; next++ {
		if v := place(next); v != valuesNull {
			until = v
			break
		}
	}
	if from > until || until > end {
		return nil, false, false, damaged("a column's segment has values that do not follow each other")
	}
	return p.body[from:until], p.halved, true, nil
}

const (
	dictionaryNumbers = 2
	dictionaryTexts   = 3
	dictionaryPlain   = 5
	dictionaryPacked  = 6
	dictionaryMost    = 256 << 20
)

// dictionary is the values that a column's numbers stand for.
type dictionary struct {
	last  int64
	b     []byte
	texts bool
	count int64
	// entry is how long a number is, and from where the entries or the places of the texts begin.
	entry int
	from  int64
	pages [][]byte
	codes []*huffman
	out   []byte
}

func openDictionary(in source, last int64) (*dictionary, error) {
	size := in.size()
	if size > dictionaryMost {
		return nil, unread("a column's dictionary is %d MB long, more than dbSelect reads", size>>20)
	}
	d := &dictionary{last: last, b: make([]byte, 0, size)}
	for at := int64(0); at < size; {
		b, err := in.read(at, int(min(frameMost, size-at)))
		if err != nil {
			return nil, err
		}
		d.b = append(d.b, b...)
		at += int64(len(b))
	}
	switch kind := u32(d.b, 4); kind {
	case dictionaryNumbers:
		d.entry, d.count, d.from = int(u32(d.b, 48)), int64(u32(d.b, 52)), 56
		if d.entry != 4 && d.entry != 8 || d.from+int64(d.entry)*d.count > size {
			return nil, damaged("a column's dictionary has fewer entries than it says")
		}
	case dictionaryTexts:
		d.texts, d.count, d.from = true, int64(u32(d.b, 0x40)), 0x50
		pages := int64(u32(d.b, 0x4C))
		sizes := d.from + 8*d.count
		at := sizes + 4*pages
		if at > size {
			return nil, damaged("a column's dictionary has fewer entries than it says")
		}
		for i := range pages {
			n := int64(u32(d.b[sizes+4*i:], 0))
			if n > size-at {
				return nil, damaged("a column's dictionary ends before its texts")
			}
			d.pages = append(d.pages, d.b[at:at+n:at+n])
			at += n
		}
		d.codes = make([]*huffman, len(d.pages))
	default:
		return nil, unread("a column's dictionary is of a kind dbSelect does not know (%d)", kind)
	}
	return d, nil
}

func (d *dictionary) number(i int64) int64 {
	b := d.b[d.from+i*int64(d.entry):]
	if d.entry == 4 {
		return int64(i32(b, 0))
	}
	return i64(b, 0)
}

// letters reads the letters of a packed page, each the shorter the more often it is there.
type letters struct {
	code *huffman
	b    []byte
	at   int
	end  int
}

func (l *letters) next() (byte, error) {
	word := l.at / 16 * 2
	var window uint32
	for i := range 4 {
		// Each two bytes are a number, of which the highest bit is first.
		if k := word + i ^ 1; k < len(l.b) {
			window |= uint32(l.b[k]) << (24 - 8*i)
		}
	}
	window <<= l.at % 16
	entry := l.code.fast[window>>(32-xpressFast)]
	if entry == 0 {
		entry = l.code.long(window >> (32 - xpressLongest))
	}
	if l.at += int(entry & 15); entry == 0 || entry>>4 > 255 || l.at > l.end {
		return 0, damaged("a column's dictionary has a text that does not unpack")
	}
	return byte(entry >> 4), nil
}

// text is an entry, which holds until the next.
func (d *dictionary) text(i int64) ([]byte, error) {
	where, on := int(u32(d.b[d.from+8*i:], 0)), int(u32(d.b[d.from+8*i:], 4))
	if on >= len(d.pages) {
		return nil, damaged("a column's dictionary names a page it does not have")
	}
	p := d.pages[on]
	switch kind := u32(p, 0); kind {
	case dictionaryPlain:
		b := p[24 : 24+int(u32(p, 20))]
		size, at := int(b[where]), where+1
		if size >= 0x80 {
			size, at = longSize(b[where], b[where+1]), where+2
		}
		return b[at : at+size], nil
	case dictionaryPacked:
		shape, size := u32(p, 12), int(u32(p, 24))
		if shape != 1 && shape != 2 || size > len(p)-160 {
			return nil, damaged("a column's dictionary has a page of no kind there is")
		}
		if d.codes[on] == nil {
			lengths := make([]byte, xpressTable)
			copy(lengths, p[29:29+128])
			code := new(huffman)
			if err := code.build(lengths); err != nil {
				return nil, err
			}
			d.codes[on] = code
		}
		l := &letters{code: d.codes[on], b: p[160 : 160+size], at: where, end: min(int(u32(p, 16)), 8*size)}
		first, err := l.next()
		if err != nil {
			return nil, err
		}
		length := int(first)
		if first >= 0x80 {
			second, err := l.next()
			if err != nil {
				return nil, err
			}
			length = longSize(first, second)
		}
		if shape == 1 && length%2 != 0 {
			return nil, damaged("a column's dictionary has a text that ends within a letter")
		}
		d.out = d.out[:0]
		for len(d.out) < length {
			b, err := l.next()
			if err != nil {
				return nil, err
			}
			d.out = append(d.out, b)
			if shape == 1 {
				// The letters of the page have their other byte in common.
				d.out = append(d.out, p[28])
			}
		}
		return d.out, nil
	default:
		return nil, damaged("a column's dictionary has a page of no kind there is (%d)", kind)
	}
}

func longSize(first, second byte) int {
	return int(first&0x7F) | int(second&0x80) | int(second&0x7F)<<8
}

// groupColumn reads one column of a row group.
type groupColumn struct {
	of                 *physical
	segment            *columnSegment
	numbers            *numbered
	values             *written
	primary, secondary *dictionary
	// long is a type of any length, whose values say where they are.
	long bool
	what string

	out [17]byte
}

func (c *groupColumn) held() int64 {
	n := int64(0)
	if c.numbers != nil {
		n += int64(len(c.numbers.runs))*16 + 8*wordsWindow
	}
	if c.values != nil {
		n += int64(len(c.values.runs))*16 + int64(len(c.values.pages))*32 + 2*frameMost
	}
	return n
}

// The ways a segment holds its values.
const (
	encodingNumber     = 1
	encodingDictionary = 2
	encodingText       = 3
	encodingWide       = 4
	encodingWritten    = 5
)

func (c *groupColumn) open(in source) (err error) {
	s := c.segment
	switch s.encoding {
	case encodingNumber, encodingDictionary, encodingText, encodingWide:
		c.numbers, err = openNumbered(in, s.encoding == encodingWide, s.rows)
	case encodingWritten:
		c.values, err = openWritten(in, s.rows)
	default:
		return unread("%s is held in a way dbSelect does not know (%d)", c.what, s.encoding)
	}
	if err != nil {
		return err
	}
	floating := c.of.kind == typeFloat || c.of.kind == typeReal
	if s.encoding == encodingNumber || s.encoding == encodingWide && !floating {
		if s.encoding == encodingWide && s.magnitude == 0 {
			s.magnitude = 1
		}
		if !(s.magnitude > 0) || math.IsInf(s.magnitude, 0) || !floating && (s.magnitude > 1e18 || s.magnitude != math.Floor(s.magnitude)) {
			return damaged("%s has a measure of %g", c.what, s.magnitude)
		}
	}
	dictionaries := 0
	for _, d := range []*dictionary{c.primary, c.secondary} {
		if d == nil {
			continue
		}
		dictionaries++
		if d.texts != (s.encoding == encodingText) || floating && d.entry != 8 {
			return damaged("%s has a dictionary of another type", c.what)
		}
	}
	if s.encoding == encodingDictionary || s.encoding == encodingText {
		if dictionaries == 0 {
			return damaged("%s has no dictionary", c.what)
		}
	}
	return nil
}

// entry finds the dictionary a number is of, and its place there. below is the first number that is an entry's.
func (c *groupColumn) entry(number, below int64) (*dictionary, int64, error) {
	d, at := c.secondary, number-below
	if c.primary != nil {
		if number <= c.primary.last {
			d = c.primary
		} else {
			at -= c.primary.last
		}
	}
	if d == nil || at < 0 || at >= d.count {
		return nil, 0, damaged("%s has a value that is not in its dictionary", c.what)
	}
	return d, at, nil
}

// value is a row's as a table of rows holds it, and false for a NULL.
func (c *groupColumn) value(row int) (_ []byte, ok bool, err error) {
	s := c.segment
	if c.values != nil {
		b, halved, ok, err := c.values.value(row)
		if err != nil || !ok || !halved {
			return b, ok, err
		}
		if c.of.kind != typeDecimal && c.of.kind != typeNumeric || len(b) != 8 || b[0]&1 != 0 {
			return nil, false, unread("%s is held in a way dbSelect does not know", c.what)
		}
		b, err = c.pack(i64(b, 0) / 2)
		return b, true, err
	}
	number, err := c.numbers.number(row)
	if err != nil {
		return nil, false, err
	}
	switch s.encoding {
	case encodingWide:
		if number += s.base; s.nulls && number == s.null {
			return nil, false, nil
		}
		if c.of.kind != typeFloat && c.of.kind != typeReal {
			if number, err = c.times(number); err != nil {
				return nil, false, err
			}
		}
	case encodingNumber:
		if s.nulls && number == s.null {
			return nil, false, nil
		}
		number += s.base
		if c.of.kind == typeFloat || c.of.kind == typeReal {
			number = int64(math.Float64bits(float64(number) / s.magnitude))
		} else if number, err = c.times(number); err != nil {
			return nil, false, err
		}
	case encodingDictionary:
		if s.nulls && number == s.null {
			return nil, false, nil
		}
		d, at, err := c.entry(number, 3)
		if err != nil {
			return nil, false, err
		}
		number = d.number(at)
	case encodingText:
		if s.nulls && number == s.null {
			return nil, false, nil
		}
		if number == 3 {
			return nil, true, nil
		}
		d, at, err := c.entry(number, 4)
		if err != nil {
			return nil, false, err
		}
		b, err := d.text(at)
		return b, true, err
	}
	b, err := c.pack(number)
	return b, true, err
}

func (c *groupColumn) times(number int64) (int64, error) {
	by := int64(c.segment.magnitude)
	if by == 1 {
		return number, nil
	}
	high, low := bits.Mul64(uint64(max(number, -number)), uint64(by))
	if high != 0 || low > math.MaxInt64 {
		return 0, damaged("%s has a value out of its type's range", c.what)
	}
	if number < 0 {
		return -int64(low), nil
	}
	return int64(low), nil
}

// pack writes a number as a row holds a value of the column's type.
func (c *groupColumn) pack(v int64) ([]byte, error) {
	size := c.of.width()
	put := func(at, n int, v uint64) {
		for i := range n {
			c.out[at+i] = byte(v >> (8 * i))
		}
	}
	fits := true
	switch c.of.kind {
	case typeBit:
		fits = v == 0 || v == 1
		c.out[0] = byte(v)
	case typeTinyint:
		fits = v >= 0 && v <= 255
		c.out[0] = byte(v)
	case typeSmallint, typeInt, typeSmallmoney:
		fits = v>>(8*size-1) == 0 || v>>(8*size-1) == -1
		put(0, size, uint64(v))
	case typeSmalldatetime:
		fits = v>>32 == 0 || v>>31 == -1
		put(0, size, uint64(v))
	case typeBigint, typeMoney, typeDatetime:
		put(0, size, uint64(v))
	case typeDecimal, typeNumeric:
		clear(c.out[:])
		c.out[0] = 1
		of := uint64(v)
		if v < 0 {
			c.out[0], of = 0, -uint64(v)
		}
		fits = size > 5 || of>>32 == 0
		put(1, min(size-1, 8), of)
	case typeFloat:
		put(0, 8, uint64(v))
	case typeReal:
		put(0, 4, uint64(math.Float32bits(float32(math.Float64frombits(uint64(v))))))
	case typeDate:
		fits = v>>24 == 0
		put(0, 3, uint64(v))
	case typeTime:
		fits = v >= 0 && v < 1<<40
		put(0, size, uint64(v)/tens(7-c.of.scale))
	case typeDatetime2:
		fits = v >= 0
		put(0, size-3, uint64(v)&(1<<40-1)/tens(7-c.of.scale))
		put(size-3, 3, uint64(v)>>40)
	case typeDatetimeOffset:
		if c.of.scale > 2 {
			return nil, unread("%s is held in a way dbSelect does not know", c.what)
		}
		put(0, 3, uint64(v)&(1<<24-1)/tens(2-c.of.scale))
		put(3, 3, uint64(v)>>24)
		put(6, 2, uint64(v)>>48)
	default:
		return nil, unread("%s is held in a way dbSelect does not know", c.what)
	}
	if !fits {
		return nil, damaged("%s has a value out of its type's range", c.what)
	}
	return c.out[:size], nil
}

func tens(n int) uint64 {
	out := uint64(1)
	for range n {
		out *= 10
	}
	return out
}

// groupReader reads the rows of one row group.
type groupReader struct {
	table   *Table
	part    *partition
	group   *rowGroup
	gone    []uint64
	live    int64
	columns []*groupColumn
	held    int64
	// dictionaries are kept from one row group to the next, which mostly has the same.
	dictionaries map[*columnBlob]*keptDictionary
	turn         int
}

type keptDictionary struct {
	*dictionary
	turn int
}

func (r *groupReader) open(t *Table, p *partition, g *rowGroup) error {
	if r.table != t || r.part != p {
		r.dictionaries = map[*columnBlob]*keptDictionary{}
	}
	r.table, r.part, r.group, r.live, r.held = t, p, g, g.rows, 0
	r.columns = make([]*groupColumn, len(p.at))
	r.turn++
	for at, d := range r.dictionaries {
		if d.turn < r.turn-1 {
			delete(r.dictionaries, at)
			continue
		}
		r.held += int64(len(d.b))
	}
	r.gone = slices.Grow(r.gone[:0], int(g.rows/64+1))[:g.rows/64+1]
	clear(r.gone)
	for _, row := range g.gone {
		if r.gone[row/64]>>(row%64)&1 == 0 {
			r.gone[row/64] |= 1 << (row % 64)
			r.live--
		}
	}
	if !t.db.store.cut {
		return nil
	}
	for column := range p.at {
		if err := r.reached(column); err != nil {
			return err
		}
	}
	return nil
}

func (r *groupReader) deleted(row int) bool { return r.gone[row/64]>>(row%64)&1 != 0 }

func (r *groupReader) what(column int) string {
	return "the column " + r.part.layout.columns[r.part.at[column]].name + " of " + r.table.Schema + "." + r.table.Name
}

func (r *groupReader) segment(column int) (*columnSegment, error) {
	s := r.group.segments[r.part.layout.columns[r.part.at[column]].stored]
	if s == nil {
		return nil, unread("%s has no values in one of the table's row groups", r.what(column))
	}
	if s.rows != r.group.rows {
		return nil, damaged("%s has %d rows in a row group of %d", r.what(column), s.rows, r.group.rows)
	}
	return s, nil
}

// reached is an error where a backup cut short lacks a page of the column.
func (r *groupReader) reached(column int) error {
	s, err := r.segment(column)
	if err != nil {
		return err
	}
	blobs := []*columnBlob{&s.columnBlob}
	for _, id := range []int32{s.primary, s.secondary} {
		if d := r.part.columns.dictionaries[[2]int32{r.part.layout.columns[r.part.at[column]].stored, id}]; d != nil && id >= 0 {
			blobs = append(blobs, d)
		}
	}
	for _, blob := range blobs {
		plain := *blob
		plain.wrapped = false
		in, err := r.table.db.store.openBlob(&plain, r.part.set.units(), r.what(column))
		if err != nil {
			return err
		}
		if err := in.(*storedBlob).lost(); err != nil {
			return err
		}
	}
	return nil
}

func (r *groupReader) dictionary(column int, id int32) (*dictionary, error) {
	if id < 0 {
		return nil, nil
	}
	of := r.part.columns.dictionaries[[2]int32{r.part.layout.columns[r.part.at[column]].stored, id}]
	if of == nil {
		return nil, damaged("%s has no dictionary %d", r.what(column), id)
	}
	if d := r.dictionaries[of]; d != nil {
		d.turn = r.turn
		return d.dictionary, nil
	}
	in, err := r.table.db.store.openBlob(of, r.part.set.units(), r.what(column))
	if err != nil {
		return nil, err
	}
	if err := r.hold(column, in.size()); err != nil {
		return nil, err
	}
	d, err := openDictionary(in, of.last)
	if err != nil {
		return nil, err
	}
	r.dictionaries[of] = &keptDictionary{d, r.turn}
	return d, nil
}

func (r *groupReader) hold(column int, bytes int64) error {
	if r.held += bytes; r.held > columnsMost {
		return unread("%s can't be read beside the table's other columns, which take %d GB of memory already: name fewer of them", r.what(column), columnsMost>>30)
	}
	return nil
}

func (r *groupReader) column(column int) (*groupColumn, error) {
	if c := r.columns[column]; c != nil {
		return c, nil
	}
	s, err := r.segment(column)
	if err != nil {
		return nil, err
	}
	c := &groupColumn{of: &r.part.layout.columns[r.part.at[column]], segment: s, what: r.what(column), long: r.part.long[column]}
	if s.encoding == encodingDictionary || s.encoding == encodingText {
		if c.primary, err = r.dictionary(column, s.primary); err != nil {
			return nil, err
		}
		if c.secondary, err = r.dictionary(column, s.secondary); err != nil {
			return nil, err
		}
	}
	in, err := r.table.db.store.openBlob(&s.columnBlob, r.part.set.units(), c.what)
	if err != nil {
		return nil, err
	}
	if err := c.open(in); err != nil {
		return nil, err
	}
	if err := r.hold(column, c.held()); err != nil {
		return nil, err
	}
	r.columns[column] = c
	return c, nil
}

func (r *groupReader) value(arena []byte, column, row int) (Value, []byte, error) {
	c, err := r.column(column)
	if err != nil {
		return Value{}, arena, err
	}
	b, ok, err := c.value(row)
	if err != nil {
		return Value{}, arena, err
	}
	if !ok {
		return Value{Null: true}, arena, nil
	}
	// An empty text is in no dictionary, nor does it say where it is.
	if c.long && b != nil {
		if b, err = r.table.db.store.longValue(b, r.part.set.units(), "a value of "+c.what); err != nil {
			return Value{}, arena, err
		}
	}
	return appendValue(arena, c.of, b)
}
