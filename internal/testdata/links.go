package testdata

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/MicahParks/dbselect/internal/engine"
)

// link is a foreign key of a table, and the rows of its parent it may point at: those there, and those the fill adds,
// whose keys are made again from their rows' numbers.
type link struct {
	name string
	from *Table
	// to is the parent where the plan holds it, whether it fills it or not, and toFacts what is known of it.
	to          *Table
	toFacts     *tableFacts
	toName      string
	names, refs []string
	columns     []*Column
	active      bool
	self        bool
	// late is a key set once every table has its rows, and deferred one the database checks at the commit.
	late, deferred bool
	stream         uint64

	ready bool
	held  [][][]byte
	added uint64
	// layout counts the parent's rows out, part is a unique key's own order, and chain points each row at the last.
	layout layout
	part   func(row uint64) uint64
	chain  bool
	tries  map[uint64]uint64
	// only are the rows that also have one in the links that share a column, and groups are a link's own by what
	// the columns it shares hold.
	only   []uint64
	shared []int
	groups map[uint64][]uint64
	// first is the link whose columns this one shares, and nth a unique key's own order among a group.
	first *link
	nth   func(row uint64) uint64
}

func (t *Table) link() {
	for _, fk := range t.facts.data.ForeignKeys {
		l := &link{from: t, name: fk.Name, names: fk.Columns, refs: fk.RefColumns, toName: fk.RefTable}
		if l.name == "" {
			l.name = t.Name + "(" + fmt.Sprint(fk.Columns) + ")"
		}
		l.to, l.toFacts = t.plan.table(fk.RefSchema, fk.RefTable), t.plan.facts.table(fk.RefSchema, fk.RefTable)
		if l.toFacts == nil || len(l.refs) != len(l.names) {
			continue
		}
		l.self = l.to == t
		// By its columns, since SQL Server and Oracle make up another name for a key each time its table is made.
		l.stream = streamOf(append([]string{t.plan.recipe.Seed, t.Name, "link"}, l.names...)...)
		for _, name := range fk.Columns {
			if c := t.column(name); c != nil {
				l.columns = append(l.columns, c)
			}
		}
		if len(l.columns) != len(l.names) {
			continue
		}
		t.links = append(t.links, l)
		parent := Parent{ForeignKey: l.name, Schema: l.toFacts.schema, Table: l.toName, Columns: l.names}
		if l.to != nil {
			parent.Filled, parent.Held, parent.HeldEstimated = l.to.Filled, l.to.Held, l.to.HeldEstimated
		} else if l.toFacts.data.Rows > 0 {
			parent.Held, parent.HeldEstimated = uint64(l.toFacts.data.Rows), true
		}
		t.Parents = append(t.Parents, parent)
	}
	// The widest key fills its columns first, since a narrower one is often a part of it.
	slices.SortStableFunc(t.links, func(a, b *link) int { return len(b.names) - len(a.names) })
	for _, l := range t.links {
		for i, c := range l.columns {
			if c.keys = append(c.keys, l); c.link == nil {
				c.link, c.place, c.References = l, i, l.toName
			}
		}
	}
}

// read finds the rows a link may point at.
func (l *link) read(ctx context.Context) error {
	if l.ready {
		return nil
	}
	l.ready = true
	which := ParentsBoth
	for _, c := range l.columns {
		if c.Generator.Parents != 0 {
			which = c.Generator.Parents
			break
		}
	}
	if filled := l.to != nil && l.to.Filled; filled && which != ParentsHeld {
		l.added = l.to.Rows
	} else if !filled {
		which = ParentsHeld
	}
	if which == ParentsNew {
		return nil
	}
	var err error
	l.held, err = l.from.plan.look.keys(ctx, l.toFacts, l.refs, mostParents)
	return err
}

func (l *link) size() uint64 {
	if l.only != nil {
		return uint64(len(l.only))
	}
	return uint64(len(l.held)) + l.added
}

// distinct reports a link no two of whose rows are alike in the columns given.
func (l *link) distinct(columns []string) bool {
	var refs []string
	for i, name := range l.names {
		if slices.Contains(columns, name) {
			refs = append(refs, l.refs[i])
		}
	}
	return len(refs) == len(l.refs) || l.toFacts.uniqueIn(refs)
}

// pick is the parent a row points at: its place among the held and the added.
func (l *link) pick(row uint64) (uint64, bool) {
	i := row - l.from.base
	size := l.size()
	if l.self {
		if size = uint64(len(l.held)) + i; !l.late {
			size = min(size, uint64(len(l.held))+l.from.Rows)
		}
		switch {
		case l.chain || size == 0 && i > 0:
			return max(size, 1) - 1, size > 0
		case size == 0:
			return 0, false
		}
	}
	at := uint64(0)
	switch {
	case size == 0:
		return 0, false
	case l.part != nil:
		at = l.part(row)
	case l.layout != nil:
		at, _ = l.layout.find(i)
	case l.groups != nil:
		h := uint64(emptyHash)
		for _, k := range l.shared {
			v, ok := l.columns[k].value(nil, row)
			if !ok {
				return 0, false
			}
			h = hashed(h, v)
		}
		group := l.groups[h]
		if len(group) == 0 {
			return 0, false
		}
		if l.nth != nil {
			return group[l.nth(row)%uint64(len(group))], true
		}
		d := drawsOf(l.stream, row+l.tries[row]<<44)
		return group[d.below(uint64(len(group)))], true
	default:
		skew := slices.ContainsFunc(l.columns, func(c *Column) bool { return c.Generator.Spread == SpreadSkewed })
		d := drawsOf(l.stream, row+l.tries[row]<<44)
		at = d.pick(size, skew)
	}
	if l.only != nil {
		return l.only[at], true
	}
	return at, true
}

func hashed(h uint64, v []byte) uint64 {
	for _, c := range v {
		h = (h ^ uint64(c)) * 0x100000001b3
	}
	return (h ^ 0xff) * 0x100000001b3
}

// at is a column of the parent's row at a place.
func (l *link) at(buf []byte, place uint64, k int) ([]byte, bool) {
	from := l.toFacts.data.Columns[l.toFacts.column(l.refs[k])]
	to := l.columns[k].data
	start := len(buf)
	if to.Tagged && !from.Tagged {
		class := byte('t')
		if from.Type.Kind == engine.KindNumber {
			class = 'i'
		}
		buf = append(buf, class)
	}
	if place < uint64(len(l.held)) {
		v := l.held[place][k]
		if from.Tagged && !to.Tagged && len(v) > 0 {
			v = v[1:]
		}
		return append(buf, v...), true
	}
	c := l.to.column(l.refs[k])
	if c == nil || c.source == nil {
		return buf, false
	}
	buf, ok := c.value(buf, l.to.base+place-uint64(len(l.held)))
	if from.Tagged && !to.Tagged && len(buf) > start {
		buf = slices.Delete(buf, start, start+1)
	}
	return buf, ok
}

// linked writes one column of a link.
type linked struct {
	link *link
	k    int
}

func (l *linked) write(buf []byte, row uint64) ([]byte, bool) {
	place, ok := l.link.pick(row)
	if ok {
		return l.link.at(buf, place, l.k)
	}
	c := l.link.columns[l.k]
	if !l.link.self || c.Nullable {
		return buf, false
	}
	// The first row of a table whose key to itself is never NULL points at itself.
	return l.link.at(buf, uint64(len(l.link.held)), l.k)
}

// layout counts rows out among parents: find gives a row's parent and its place among that one's.
type layout interface {
	find(i uint64) (parent, nth uint64)
}

const laid = 64

// perParent gives each parent a number of rows of its own.
type perParent struct {
	stream, from, span uint64
	rows               uint64
	// sums are the rows before every laid-th parent.
	sums []uint64
}

func perParentOf(stream, from, to, parents uint64) *perParent {
	p := &perParent{stream: stream, from: from, span: to - from + 1}
	for i := range parents {
		if i%laid == 0 {
			p.sums = append(p.sums, p.rows)
		}
		p.rows += p.of(i)
	}
	return p
}

func (p *perParent) of(parent uint64) uint64 {
	d := drawsOf(p.stream, parent)
	return p.from + d.below(p.span)
}

func (p *perParent) find(i uint64) (parent, nth uint64) {
	block := sort.Search(len(p.sums), func(k int) bool { return p.sums[k] > i }) - 1
	parent = uint64(block) * laid
	for left := i - p.sums[block]; ; parent++ {
		n := p.of(parent)
		if left < n {
			return parent, left
		}
		left -= n
	}
}

// rounds gives every parent a row before any has a second.
type rounds struct {
	order   shuffle
	parents uint64
}

func (r rounds) find(i uint64) (parent, nth uint64) {
	return r.order.at(i % r.parents), i / r.parents
}

// order puts a parent before those that point at it, and breaks what goes round.
func (p *Plan) order() {
	var left []*Table
	for _, t := range p.Tables {
		if t.Filled {
			left = append(left, t)
		}
	}
	waits := func(t *Table) *link {
		for _, l := range t.links {
			if l.active && l.to != nil && !l.late && !l.deferred && !l.self && slices.Contains(left, l.to) {
				return l
			}
		}
		return nil
	}
	for _, t := range left {
		for _, l := range t.links {
			// A key to the table itself waits for the numbers the database gives.
			if l.self && l.active && slices.ContainsFunc(l.refs, func(name string) bool { return t.column(name).numbered }) {
				if !p.postpone(l) {
					t.refuse("%s points at itself by a key only the database numbers, and it can't be NULL.", t.Name)
				}
			}
		}
	}
	left = slices.DeleteFunc(left, func(t *Table) bool { return !t.Filled })
	for len(left) > 0 {
		free := slices.IndexFunc(left, func(t *Table) bool { return waits(t) == nil })
		if free >= 0 {
			p.Order = append(p.Order, left[free])
			left = slices.Delete(left, free, free+1)
			continue
		}
		var round []*link
		at := left[0]
		for {
			l := waits(at)
			if i := slices.IndexFunc(round, func(r *link) bool { return r.from == at }); i >= 0 {
				round = round[i:]
				break
			}
			round = append(round, l)
			at = l.to
		}
		if slices.ContainsFunc(round, p.postpone) {
			continue
		}
		known := !slices.ContainsFunc(round, func(l *link) bool {
			return slices.ContainsFunc(l.refs, func(name string) bool { return l.to.column(name).numbered })
		})
		i := slices.IndexFunc(round, func(l *link) bool {
			return known && p.facts.rules.Deferrable != nil && p.facts.rules.Deferrable(l.from.Name, l.name)
		})
		if i >= 0 {
			round[i].deferred, p.deferred = true, true
			continue
		}
		var names []string
		for _, l := range round {
			names = append(names, l.from.Name)
		}
		for _, l := range round {
			l.from.refuse("%s point at each other, no key among them can be NULL, and none waits for the commit.", quoted(names))
		}
		left = slices.DeleteFunc(left, func(t *Table) bool { return !t.Filled })
	}
}

func (t *Table) refuse(format string, args ...any) {
	t.Filled, t.Refusal = false, fmt.Sprintf(format, args...)
}

// postpone leaves a key NULL until every table has its rows, where it may be and a row can be found again.
func (p *Plan) postpone(l *link) bool {
	if len(l.from.facts.data.Key) == 0 || l.late {
		return false
	}
	for _, c := range l.columns {
		if !c.Nullable || c.Key || len(c.keys) > 1 || c.data.Fixed != "" {
			return false
		}
	}
	l.late = true
	p.late = append(p.late, l)
	return true
}

// share holds two keys that share a column to one value of it: the wider picks its parent, and the other a parent that
// agrees.
func (t *Table) share() error {
	filled := map[*Column]bool{}
	for i, l := range t.links {
		if !l.active || l.late || l.self || l.deferred {
			continue
		}
		var shared []int
		for k, c := range l.columns {
			if filled[c] {
				shared = append(shared, k)
			}
			filled[c] = true
		}
		if len(shared) == 0 || l.size() == 0 {
			continue
		}
		if len(shared) == len(l.columns) && t.implied(l) {
			continue
		}
		l.shared, l.groups = shared, map[uint64][]uint64{}
		size := l.size()
		step := size/mostParents + 1
		for at := uint64(0); at < size; at += step {
			if h, whole := l.sharing(l, at); whole {
				l.groups[h] = append(l.groups[h], at)
			}
		}
		// The first link that fills any of what is shared points only at rows this one can agree with.
		for _, first := range t.links[:i] {
			if first == l || !first.active || first.late || !t.covers(first, l, shared) {
				continue
			}
			var only []uint64
			all := first.size()
			step := all/mostParents + 1
			for n := uint64(0); n < all; n += step {
				at := n
				if first.only != nil {
					at = first.only[n]
				}
				if h, whole := l.sharing(first, at); whole && len(l.groups[h]) > 0 {
					only = append(only, at)
				}
			}
			if len(only) == 0 {
				l.columns[shared[0]].Problem = problem("%s and %s have no row that agrees on %s.", first.toName, l.toName, l.names[shared[0]])
			}
			first.only, l.first = only, first
			break
		}
	}
	return nil
}

// sharing hashes what the row at a place of a link's parent, l's own or the first's, holds of the columns l shares,
// false where one of them is NULL.
func (l *link) sharing(of *link, at uint64) (uint64, bool) {
	h, whole := uint64(emptyHash), true
	for _, k := range l.shared {
		there := k
		if of != l {
			there = slices.Index(of.columns, l.columns[k])
		}
		v, ok := of.at(nil, at, there)
		whole = whole && ok
		h = hashed(h, v)
	}
	return h, whole
}

// pairs are how many rows two links that share a column can make together, and before how many of them come before
// each row the first may point at.
func (l *link) pairs() (count uint64, before []uint64) {
	before = make([]uint64, len(l.first.only))
	for i, at := range l.first.only {
		before[i] = count
		h, _ := l.sharing(l.first, at)
		count += uint64(len(l.groups[h]))
	}
	return count, before
}

func (t *Table) covers(first, l *link, shared []int) bool {
	return !slices.ContainsFunc(shared, func(k int) bool { return l.columns[k].link != first })
}

// implied reports a key its columns' own parent holds too, to the same table.
func (t *Table) implied(l *link) bool {
	first := l.columns[0].link
	if !t.covers(first, l, places0(len(l.columns))) {
		return false
	}
	refs := make([]string, len(l.columns))
	for k, c := range l.columns {
		refs[k] = first.refs[c.place]
	}
	if first.toFacts == l.toFacts && slices.Equal(refs, l.refs) {
		return true
	}
	return slices.ContainsFunc(first.toFacts.data.ForeignKeys, func(fk engine.DataForeignKey) bool {
		return fk.RefTable == l.toFacts.name && (fk.RefSchema == l.toFacts.schema || fk.RefSchema == "") && slices.Equal(fk.Columns, refs) && slices.Equal(fk.RefColumns, l.refs)
	})
}

func places0(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
