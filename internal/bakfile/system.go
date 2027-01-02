package bakfile

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// The five system tables that say where everything else is. Their rows are of a layout known beforehand, and all others
// are read by what these say of them.
const (
	unitAllocation = 7 << 16
	unitRowsets    = 5 << 16
	unitColumns    = 3 << 16
	unitObjects    = 1<<48 | 34<<16
	unitTypes      = 1<<48 | 41<<16
	engineColumn   = 0x08000000
	chainMost      = 1 << 24
)

// sysRow is a row of one of them: a place in it, and its one value of any length, which is a name.
type sysRow struct {
	b    []byte
	name []byte
}

type allocUnit struct {
	id     uint64
	kind   byte
	rowset int64
	first  pageID
	root   pageID
	iam    pageID
}

type rowset struct {
	id        int64
	owner     byte
	object    int32
	index     int32
	number    int32
	status    int32
	rows      int64
	packed    byte
	inRow     *allocUnit
	lob, over *allocUnit
}

type object struct {
	id, schema int32
	kind       string
	parent     int32
	name       string
	status     int32
	status2    int32
}

type declared struct {
	table                    int32
	id                       int32
	kind                     byte
	user                     int32
	length, precision, scale int
	collation                int32
	status                   int32
	name                     string
}

type catalog struct {
	ctx     context.Context
	store   *pageStore
	units   map[uint64]*allocUnit
	rowsets map[int64]*rowset
	// base are the rowsets of each table and index, by the table.
	base    map[int32][]*rowset
	objects map[int32]*object
	order   []int32
	stored  map[int64][]physical
	columns map[int32][]*declared
	system  map[string]*object
	schemas map[int32]string
	// reads are the units whose rows were read.
	reads *sync.Map
}

func (c *catalog) schema(id int32) string { return c.schemas[id] }

// eachRow calls with every row of a page.
func eachRow(p page, what string, call func(r sysRow) error) (err error) {
	defer guard(&err, func() string { return "the system table " + what })
	end := p.slotArray()
	for i := range p.slots() {
		at := p.slot(i)
		if at < pageHeader {
			continue
		}
		b := p[at:end]
		if kind := b[0] >> 1 & 7; kind != recordRow {
			continue
		}
		fixed := u16(b, 2)
		r := sysRow{b: b[:fixed]}
		if b[0]&0x20 != 0 {
			at := fixed + 2 + (u16(b, fixed)+7)/8
			many := u16(b, at)
			at += 2
			if from := at + 2*many; many > 0 {
				r.name = b[from : u16(b, at)&0x7FFF]
			}
		}
		if err := call(r); err != nil {
			return err
		}
	}
	return nil
}

// readBoot finds what the database is called and where its catalog begins, and reads the first of its tables.
func (c *catalog) readBoot(d *Database) (err error) {
	defer guard(&err, func() string { return "the page that describes the database" })
	p, err := c.store.typed(pageID{1, pageBootAt}, pageBoot)
	if err != nil {
		return err
	}
	b := p[p.slot(0):p.slotArray()]
	fixed := u16(b, 2)
	b = b[:fixed]
	d.version = u16(b, 4)
	size := min(u16(b, 308), 256)
	d.Name, d.Compatibility = wide(b[52:52+size]), int(b[314])
	d.collation, d.family = i32(b, 392), guidAt(b, 408)
	if d.version >= 904 && len(b) > 1752 && b[1752]&3 != 0 {
		d.versioned = true
	}
	if d.version < 869 || d.version > 1100 {
		return unread("the backup is of a database of version %d, and dbSelect reads those of SQL Server 2017 to 2025", d.version)
	}
	c.units = map[uint64]*allocUnit{}
	c.reads.Store(uint64(unitAllocation), true)
	seen := 0
	for at := pageIDAt(b, 516); !at.zero(); seen++ {
		if seen == chainMost {
			return damaged("the list of its tables has no end")
		}
		if err := c.ctx.Err(); err != nil {
			return err
		}
		p, err := c.store.typed(at, pageData)
		if err != nil {
			return err
		}
		err = eachRow(p, "sysallocunits", func(r sysRow) error {
			u := &allocUnit{id: u64(r.b, 4), kind: r.b[12], rowset: i64(r.b, 13), first: pageIDAt(r.b, 27), root: pageIDAt(r.b, 33), iam: pageIDAt(r.b, 39)}
			if c.units[u.id] != nil {
				return damaged("the list of its tables comes back to where it was")
			}
			c.units[u.id] = u
			return nil
		})
		if err != nil {
			return err
		}
		at = p.next()
	}
	return nil
}

// walk calls with every page of rows of a unit.
func (c *catalog) walk(unit *allocUnit, call func(p page) error) error {
	c.reads.Store(unit.id, true)
	pages, err := c.store.pagesOf(unit.iam, unit.id)
	if err != nil {
		return err
	}
	return c.store.each(c.ctx, pages, func(id pageID) error {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		p, err := c.store.read(id)
		if err != nil {
			return err
		}
		if p.kind() != pageData {
			return nil
		}
		if p.unit() != unit.id {
			return damaged("page %s is another table's", id)
		}
		return call(p)
	})
}

func (c *catalog) fixed(unit uint64, what string, call func(r sysRow) error) error {
	u := c.units[unit]
	if u == nil {
		return damaged("it has no system table %s", what)
	}
	return c.walk(u, func(p page) error { return eachRow(p, what, call) })
}

func (c *catalog) readSystem() error {
	c.rowsets, c.base = map[int64]*rowset{}, map[int32][]*rowset{}
	err := c.fixed(unitRowsets, "sysrowsets", func(r sysRow) error {
		s := &rowset{
			id: i64(r.b, 4), owner: r.b[12], object: i32(r.b, 13), index: i32(r.b, 17), number: i32(r.b, 21), status: i32(r.b, 25),
			rows: i64(r.b, 31), packed: r.b[39],
		}
		if c.rowsets[s.id] != nil {
			return damaged("two of its tables have one number")
		}
		c.rowsets[s.id] = s
		c.base[s.object] = append(c.base[s.object], s)
		return nil
	})
	if err != nil {
		return err
	}
	for _, u := range c.units {
		s := c.rowsets[u.rowset]
		if s == nil {
			continue
		}
		into := map[byte]**allocUnit{1: &s.inRow, 2: &s.lob, 3: &s.over}[u.kind]
		if into == nil {
			continue
		}
		if *into != nil {
			return damaged("a table's pages are listed twice")
		}
		*into = u
	}
	for _, sets := range c.base {
		slices.SortFunc(sets, func(a, b *rowset) int { return int(a.number) - int(b.number) })
	}
	c.objects, c.system = map[int32]*object{}, map[string]*object{}
	err = c.fixed(unitObjects, "sysschobjs", func(r sysRow) error {
		o := &object{
			id: i32(r.b, 4), schema: i32(r.b, 8), status: i32(r.b, 13), kind: string(trimmed(r.b[17:19])), parent: i32(r.b, 19),
			status2: i32(r.b, 44), name: wide(r.name),
		}
		c.objects[o.id] = o
		c.order = append(c.order, o.id)
		if o.kind == "S" {
			c.system[o.name] = o
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.columns = map[int32][]*declared{}
	err = c.fixed(unitTypes, "syscolpars", func(r sysRow) error {
		if u16(r.b, 8) != 0 {
			// A parameter of a routine.
			return nil
		}
		d := &declared{
			table: i32(r.b, 4), id: i32(r.b, 10), kind: r.b[14], user: i32(r.b, 15), length: int(int16(u16(r.b, 19))),
			precision: int(r.b[21]), scale: int(r.b[22]), collation: i32(r.b, 23), status: i32(r.b, 27), name: wide(r.name),
		}
		c.columns[d.table] = append(c.columns[d.table], d)
		return nil
	})
	if err != nil {
		return err
	}
	for _, columns := range c.columns {
		slices.SortFunc(columns, func(a, b *declared) int { return int(a.id) - int(b.id) })
	}
	c.stored = map[int64][]physical{}
	return c.fixed(unitColumns, "sysrscols", func(r sysRow) error {
		s := i64(r.b, 4)
		p := physical{
			id: i32(r.b, 12), stored: i32(r.b, 16), collation: i32(r.b, 32), order: int(int16(u16(r.b, 36))), status: u32(r.b, 40),
			offset: int(int16(u16(r.b, 44))), nullBit: u16(r.b, 48), bit: uint(u16(r.b, 52)) & 7,
		}
		p.setType(u32(r.b, 28))
		if p.id >= engineColumn && !p.dropped() {
			// The engine's own, which it reads without a declaration.
			p.name = "an internal column"
		}
		c.stored[s] = append(c.stored[s], p)
		return nil
	})
}

func trimmed(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == ' ' {
		b = b[:len(b)-1]
	}
	return b
}

// systemRow is a row of any system table, by its columns' names.
type systemRow struct {
	layout *layout
	names  map[string]int
	values []raw
	store  *pageStore
	units  [3]uint64
	err    error
}

func (r *systemRow) bytes(name string) []byte {
	i, ok := r.names[name]
	if !ok {
		r.err = errors.Join(r.err, damaged("the system table %s has no column %s", r.layout.table, name))
		return nil
	}
	switch v := r.values[i]; v.state {
	case inline:
		return v.b
	case away:
		b, _, err := r.store.readAway(v.b, r.units, "a value of the system table "+r.layout.table)
		r.err = errors.Join(r.err, err)
		return b
	}
	return nil
}

func (r *systemRow) number(name string) int64 {
	b := r.bytes(name)
	var v uint64
	for i, c := range b[:min(len(b), 8)] {
		v |= uint64(c) << (8 * i)
	}
	if n := len(b); n > 1 && n < 8 {
		return int64(v<<(64-8*n)) >> (64 - 8*n)
	}
	return int64(v)
}

func (r *systemRow) text(name string) string { return wide(r.bytes(name)) }

// table reads a system table by what the catalog says of its columns.
func (c *catalog) table(name string, call func(r *systemRow) error) error {
	o := c.system[name]
	if o == nil {
		return damaged("it has no system table %s", name)
	}
	var set *rowset
	for _, s := range c.base[o.id] {
		if s.index <= 1 && s.owner <= 1 {
			set = s
		}
	}
	if set == nil || set.inRow == nil {
		return damaged("its system table %s has no rows", name)
	}
	l := &layout{table: name, columns: slices.Clone(c.stored[set.id]), packed: set.packed != 0}
	row := &systemRow{layout: l, names: map[string]int{}, store: c.store, units: set.units()}
	for i := range l.columns {
		for _, d := range c.columns[o.id] {
			if d.id == l.columns[i].id && !l.columns[i].dropped() {
				l.columns[i].name = d.name
				row.names[d.name] = i
			}
		}
	}
	return c.eachRecord(set.inRow, l, "the system table "+name, func(values []raw) error {
		row.values = values
		return errors.Join(call(row), row.err)
	})
}

// eachRecord calls with the values of every row of a unit, which hold until the next.
func (c *catalog) eachRecord(unit *allocUnit, l *layout, what string, call func(values []raw) error) error {
	if err := l.prepare(); err != nil {
		return err
	}
	var record record
	return c.walk(unit, func(p page) (err error) {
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
			if err := call(record.values); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *rowset) units() [3]uint64 {
	var out [3]uint64
	if s.lob != nil {
		out[0] = s.lob.id
	}
	if s.over != nil {
		out[1] = s.over.id
	}
	return out
}
