package bakfile

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
)

const (
	// keptPages is how many of a table's pages are kept in the order of its key: some 64 GB of them.
	keptPages = 8 << 20
	// aheadMost is how many extents are read before they are come to.
	aheadMost = 32
)

// tablePages are the pages of a table's rows, in the order they are read, and which row each begins with as far as is
// known.
type tablePages struct {
	finding sync.Mutex
	found   bool
	err     error
	pages   []tablePage

	mu     sync.Mutex
	starts []int64
}

type tablePage struct {
	// id is the page, or in a columnstore's part its row group's place in it.
	id   pageID
	part uint16
}

// find lists the table's pages, by its own maps of them. Where it has a clustered index, they are in its order.
func (t *Table) find(ctx context.Context) ([]tablePage, error) {
	o := &t.order
	o.finding.Lock()
	defer o.finding.Unlock()
	if o.found {
		return o.pages, o.err
	}
	if len(t.partitions) > 1<<16 {
		return nil, damaged("it has more partitions than a table has")
	}
	var all []tablePage
	for i, p := range t.partitions {
		var pages []pageID
		var err error
		if p.columns != nil {
			if err = t.db.columnGroupsOf(ctx, t, p); err == nil {
				for group := range p.columns.groups {
					pages = append(pages, pageID{page: uint32(group)})
				}
			}
		} else if !p.delta {
			pages, err = t.db.pagesOf(ctx, p)
		} else if err = t.db.columnstores.load(ctx, t.db); err == nil && t.db.columnstores.deltas[p.set.id] {
			pages, err = t.db.pagesOf(ctx, p)
		}
		if err != nil {
			if ctx.Err() == nil {
				o.found, o.err = true, err
			}
			return nil, err
		}
		all = slices.Grow(all, len(pages))
		for _, id := range pages {
			all = append(all, tablePage{id, uint16(i)})
		}
	}
	o.found, o.pages, o.starts = true, all, []int64{0}
	return o.pages, nil
}

// Known is how many rows there are once each of the table's pages was read, and false before that.
func (t *Table) Known() (int64, bool) {
	o := &t.order
	o.finding.Lock()
	found, pages := o.found && o.err == nil, len(o.pages)
	o.finding.Unlock()
	if !found {
		return 0, false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.starts[len(o.starts)-1], len(o.starts) == pages+1
}

// Lost is above zero where a backup cut short does not reach some of the table's pages.
func (t *Table) Lost(ctx context.Context) (int, error) {
	store := t.db.store
	if !store.cut || t.Unread != "" {
		return 0, nil
	}
	pages, err := t.find(ctx)
	if errors.As(err, new(*CutError)) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	var group groupReader
	for _, p := range pages {
		if of := t.partitions[p.part]; of.columns != nil {
			if err := group.open(t, of, of.columns.groups[p.id.page]); errors.As(err, new(*CutError)) {
				n++
			}
			continue
		}
		if !store.has(p.id) {
			n++
		}
	}
	return n, nil
}

// errUnordered ends the count of pages that are not there once there are too many for the key's order to be kept.
var errUnordered = errors.New("more pages than are kept in order")

// pagesOf lists the pages of a partition's rows, up to the first that the backup has no copy of: no row is read past it.
func (d *Database) pagesOf(ctx context.Context, p *partition) (pages []pageID, err error) {
	unit := p.set.inRow
	maps, err := d.store.pagesOf(unit.iam, unit.id)
	if err != nil {
		return nil, err
	}
	// kept are the pages counted as listed, lacking how many the backup has no copy of, and ends the list's length up to
	// the first of those.
	kept, lacking, ends := 0, 0, 0
	defer func() { d.store.listed.Add(int64(len(pages) - kept)) }()
	err = d.store.each(ctx, maps, func(id pageID) error {
		if !d.store.has(id) {
			if lacking++; lacking == 1 {
				pages = append(pages, id)
				ends = len(pages)
			}
			if len(pages)+lacking > keptPages+1 {
				return errUnordered
			}
			return nil
		}
		if err := d.store.list(1); err != nil {
			return err
		}
		pages, kept = append(pages, id), kept+1
		return nil
	})
	if err != nil && !errors.Is(err, errUnordered) {
		return nil, err
	}
	if ordered := d.ordered(ctx, p, pages, max(lacking-1, 0)); ordered != nil {
		pages = ordered
		if lacking > 0 {
			ends = slices.IndexFunc(ordered, func(id pageID) bool { return !d.store.has(id) }) + 1
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ends > 0 {
		return slices.Clone(pages[:ends]), nil
	}
	return pages, nil
}

// ordered is the pages in the order of the partition's key, nil where it has none. more is how many it has beside them,
// which the backup has no copy of.
func (d *Database) ordered(ctx context.Context, p *partition, pages []pageID, more int) []pageID {
	if p.set.index != 1 || len(pages)+more < 2 || len(pages)+more > keptPages {
		return nil
	}
	leaves, upper := d.keyOrder(ctx, p, len(pages)+more)
	if len(leaves)+len(upper) != len(pages)+more {
		return nil
	}
	// The order is only taken where the index names every page of the table once: a backup of a busy database may hold
	// the index as it was at another moment.
	left := make(map[pageID]struct{}, len(pages))
	for _, id := range pages {
		left[id] = struct{}{}
	}
	for _, list := range [][]pageID{leaves, upper} {
		for _, id := range list {
			if _, ok := left[id]; ok {
				delete(left, id)
			} else if more--; more < 0 || d.store.has(id) {
				return nil
			}
		}
	}
	if len(left) > 0 {
		return nil
	}
	return leaves
}

// keyOrder walks a clustered index from its root to the pages above those of its rows, which name them in order. It
// gives none where the index can't be followed.
func (d *Database) keyOrder(ctx context.Context, p *partition, most int) (leaves, upper []pageID) {
	level := []pageID{p.set.inRow.root}
	seen := map[pageID]bool{}
	for depth := 0; ; depth++ {
		if len(level) == 0 || depth > 16 {
			return nil, nil
		}
		first, err := d.store.read(level[0])
		if err != nil {
			return nil, nil
		}
		if first.kind() == pageData {
			return level, upper
		}
		var next []pageID
		for _, id := range level {
			if ctx.Err() != nil || len(next)+len(upper) > most || seen[id] {
				return nil, nil
			}
			seen[id] = true
			page, err := d.store.read(id)
			if err != nil || page.kind() != pageIndex || page.unit() != p.set.inRow.id || page.level() != first.level() {
				return nil, nil
			}
			var ok bool
			if next, ok = children(page, next); !ok {
				return nil, nil
			}
		}
		upper = append(upper, level...)
		level = next
	}
}

// children adds the pages an index page names, in its order.
func children(p page, out []pageID) (_ []pageID, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	end := p.slotArray()
	for i := range p.slots() {
		at := p.slot(i)
		if at < pageHeader || at >= end {
			return nil, false
		}
		b := p[at:end]
		if p[2]&0x80 != 0 {
			return nil, false
		}
		if b[0]&1 != 0 {
			// Compressed by rows: the page is its last value, of six bytes.
			values, err := readValues("", b, nil)
			if err != nil {
				return nil, false
			}
			found := false
			for k := len(values) - 1; k >= 0 && !found; k-- {
				if len(values[k].b) == 6 {
					out, found = append(out, pageIDAt(values[k].b, 0)), true
				}
			}
			if !found {
				return nil, false
			}
			continue
		}
		fixed := u16(p, 14)
		out = append(out, pageIDAt(b, fixed-6))
	}
	return out, true
}

// Rows are a scan's.
type Rows struct {
	table  *Table
	pages  []tablePage
	at     int
	page   page
	slot   int
	slots  int
	where  int
	opened bool
	read   bool
	seen   int64

	record record
	// group is the row group read, where a columnstore's is.
	group  *groupReader
	groups groupReader
	arena  []byte
	err    error
	ended  bool

	ahead, width int
	waiting      sync.WaitGroup
}

// Scan reads the table's rows from one on, the first being 0, in an order that is the same every time.
func (t *Table) Scan(ctx context.Context, from int64) (_ *Rows, err error) {
	if t.Unread != "" {
		return nil, unread("%s.%s can't be read: %s", t.Schema, t.Name, t.Unread)
	}
	if t.db.closed.Load() {
		return nil, errClosed
	}
	defer guard(&err, func() string { return "the table " + t.Schema + "." + t.Name })
	pages, err := t.find(ctx)
	if err != nil {
		return nil, t.named(err)
	}
	t.order.mu.Lock()
	at := sort.Search(len(t.order.starts), func(i int) bool { return t.order.starts[i] > from }) - 1
	left := from
	if at >= 0 {
		left -= t.order.starts[at]
	}
	t.order.mu.Unlock()
	r := &Rows{table: t, pages: pages, at: max(at, 0) - 1, width: 1}
	r.ahead = r.at
	for r.advance(ctx) {
		if n := r.count(); left >= n {
			left -= n
			r.note(n)
			continue
		}
		for ; left > 0; left-- {
			r.step()
		}
		break
	}
	if r.err != nil {
		return nil, r.err
	}
	return r, nil
}

func (t *Table) named(err error) error {
	var cut *CutError
	if errors.As(err, &cut) {
		return &CutError{t.Schema + "." + t.Name + " can't be read whole: " + cut.What}
	}
	return err
}

// advance moves to the next page that has rows, before its first.
func (r *Rows) advance(ctx context.Context) bool {
	for {
		r.at++
		r.page, r.group, r.slot, r.seen, r.opened = nil, nil, -1, 0, false
		if r.at >= len(r.pages) {
			// The file may have been written over as it was read.
			r.ended, r.err = true, r.table.db.Changed()
			return false
		}
		if r.err = ctx.Err(); r.err != nil {
			return false
		}
		if r.table.db.closed.Load() {
			r.err = errClosed
			return false
		}
		r.prefetch()
		of := r.pages[r.at]
		if part := r.table.partitions[of.part]; part.columns != nil {
			group := part.columns.groups[of.id.page]
			if err := r.groups.open(r.table, part, group); err != nil {
				r.err = r.table.named(err)
				return false
			}
			r.group, r.slots = &r.groups, int(group.rows)
			return true
		}
		p, err := r.table.db.store.read(of.id)
		if err != nil {
			r.err = r.table.named(err)
			return false
		}
		if unit := r.table.partitions[of.part].set.inRow.id; p.unit() != unit {
			r.err = damaged("page %s of %s.%s is another table's", of.id, r.table.Schema, r.table.Name)
			return false
		}
		if p.kind() == pageData {
			r.page, r.slots = p, p.slots()
			return true
		}
		if p.kind() != pageIndex {
			r.err = damaged("page %s of %s.%s holds no rows", of.id, r.table.Schema, r.table.Name)
			return false
		}
		r.note(0)
	}
}

// prefetch reads the extents of the pages that come next, more of them the longer the rows are read.
func (r *Rows) prefetch() {
	store := r.table.db.store
	r.ahead = max(r.ahead, r.at)
	last := pageID{}
	if r.ahead < len(r.pages) {
		last = r.pages[r.ahead].id
	}
	for started := 0; r.ahead+1 < len(r.pages) && r.ahead-r.at < 8*r.width && started < r.width; {
		r.ahead++
		if r.table.partitions[r.pages[r.ahead].part].columns != nil {
			continue
		}
		id := r.pages[r.ahead].id
		if id.file == last.file && id.page/8 == last.page/8 {
			continue
		}
		last = id
		started++
		r.waiting.Go(func() { _, _ = store.extent(id.file, id.page/8) })
	}
	if r.at&7 == 7 {
		r.width = min(2*r.width, aheadMost)
	}
}

// step moves to the page's next row, and is false after its last. What is deleted, or has moved, is no row.
func (r *Rows) step() bool {
	if r.group != nil {
		for r.slot++; r.slot < r.slots; r.slot++ {
			if !r.group.deleted(r.slot) {
				r.arena = r.arena[:0]
				r.seen++
				return true
			}
		}
		return false
	}
	packed := r.table.partitions[r.pages[r.at].part].layout.packed
	for r.slot++; r.slot < r.slots; r.slot++ {
		at := r.page.slot(r.slot)
		if at < pageHeader {
			continue
		}
		b := r.page[at]
		if packed {
			if kind := b >> 2 & 7; b&1 != 0 && kind != 0 && kind != 4 {
				continue
			}
		} else if kind := b >> 1 & 7; kind != recordRow && kind != recordForwarded {
			continue
		}
		r.where, r.read = at, false
		r.seen++
		return true
	}
	return false
}

func (r *Rows) count() int64 {
	if r.group != nil {
		return r.group.live
	}
	n := int64(0)
	for r.step() {
		n++
	}
	r.slot, r.seen = -1, 0
	return n
}

// note keeps how many rows the page read through had.
func (r *Rows) note(n int64) {
	o := &r.table.order
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.starts) == r.at+1 {
		o.starts = append(o.starts, o.starts[r.at]+n)
	}
}

// Next moves to the next row, and is false after the last and where the rows can't be read on, which Err says.
func (r *Rows) Next(ctx context.Context) (ok bool) {
	defer func() {
		if r.err != nil {
			ok = false
		}
	}()
	defer guard(&r.err, r.what)
	for r.err == nil && !r.ended {
		if r.page == nil && r.group == nil {
			r.advance(ctx)
			continue
		}
		if r.step() {
			return true
		}
		r.note(r.seen)
		r.advance(ctx)
	}
	return false
}

func (r *Rows) what() string {
	page := ""
	if r.group == nil && r.at >= 0 && r.at < len(r.pages) {
		page = " on page " + r.pages[r.at].id.String()
	}
	return "a row of " + r.table.Schema + "." + r.table.Name + page
}

// Value reads the row's value in a column, by its place in Columns. After an error, Next is false.
func (r *Rows) Value(column int) (v Value, err error) {
	if r.err != nil {
		return Value{Null: true}, r.err
	}
	defer func() {
		if err != nil {
			r.err, v = r.table.named(err), Value{Null: true}
			err = r.err
		}
	}()
	defer guard(&err, r.what)
	p := r.table.partitions[r.pages[r.at].part]
	if r.group != nil {
		v, r.arena, err = r.group.value(r.arena, column, r.slot)
		return v, err
	}
	if !r.read {
		if !r.opened {
			if err := r.record.open(p.layout, r.page); err != nil {
				return v, err
			}
			r.opened = true
		}
		ok, err := r.record.read(p.layout, r.page, r.where)
		if err != nil {
			return v, err
		}
		if !ok {
			return v, damaged("%s is none", r.what())
		}
		r.read, r.arena = true, r.arena[:0]
	}
	of := &p.layout.columns[p.at[column]]
	held := r.record.values[p.at[column]]
	b := held.b
	switch held.state {
	case null:
		return Value{Null: true}, nil
	case away:
		var ok bool
		b, ok, err = r.table.db.store.readAway(b, p.set.units(), "a value of "+r.table.Schema+"."+r.table.Name+"."+of.name)
		if err != nil {
			return v, err
		}
		if !ok {
			return Value{Null: true}, nil
		}
	}
	if p.long[column] {
		if b, err = r.table.db.store.longValue(b, p.set.units(), "a value of "+r.table.Schema+"."+r.table.Name+"."+of.name); err != nil {
			return v, err
		}
	}
	v, r.arena, err = appendValue(r.arena, of, b)
	return v, err
}

func (r *Rows) Err() error { return r.err }

func (r *Rows) Close() { r.waiting.Wait() }
