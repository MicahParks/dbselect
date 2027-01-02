package testdata

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// unique holds each unique key's rows apart, from each other and from those there.
func (t *Table) unique(ctx context.Context) error {
	for _, key := range t.facts.uniques {
		columns := make([]*Column, len(key))
		for i, name := range key {
			columns[i] = t.column(name)
		}
		if slices.ContainsFunc(columns, func(c *Column) bool {
			return c == nil || c.Problem != nil || c.source == nil && c.DatabaseFills == "" && !c.made.skip
		}) {
			continue
		}
		if err := t.hold(ctx, key, columns); err != nil {
			return err
		}
	}
	return nil
}

func (t *Table) hold(ctx context.Context, key []string, columns []*Column) error {
	apart := func(c *Column) bool {
		// What the database writes is its own, and NULL is like no other NULL.
		return c.made.apart || c.kept || c.made.skip || c.DatabaseFills != "" || c.Null == 100 && !t.oneNull
	}
	if slices.ContainsFunc(columns, apart) {
		return nil
	}
	need := t.base + t.Rows
	var links []*link
	var plain []*Column
	whole := true
	for _, c := range columns {
		if c.link == nil || !c.link.active {
			plain = append(plain, c)
			continue
		}
		if !slices.Contains(links, c.link) {
			links = append(links, c.link)
			whole = whole && !c.link.late && c.link.groups == nil && c.link.distinct(key)
		}
	}
	if len(plain) == 0 && len(links) == 1 && links[0].self && whole {
		links[0].chain = true
		return nil
	}
	for _, c := range plain {
		if c.position == nil {
			continue
		}
		for _, l := range links {
			if !l.self && !l.late && l.size() > 0 {
				if l.layout == nil {
					l.layout = rounds{order: shuffleOf(l.stream, l.size()), parents: l.size()}
				}
				c.position.link = l
				if len(l.held) == 0 {
					c.position.from = 1
				}
				return nil
			}
		}
	}
	// One column that never comes twice keeps the whole key apart.
	best := -1
	for i, c := range plain {
		if c.made.own != nil || c.made.values != nil && c.made.values.size() >= 4*need {
			best = i
		}
	}
	if best >= 0 {
		return t.keep(ctx, plain[best])
	}
	if len(plain) == 1 && len(links) == 0 && plain[0].made.values != nil {
		return t.keep(ctx, plain[0])
	}
	if len(plain) == 0 && len(links) == 2 {
		for i, l := range links {
			if first := links[1-i]; l.first == first && first.only != nil && first.groups == nil && first.part == nil && first.layout == nil &&
				l.distinct(key) && first.distinct(key) && !l.late && !first.late {
				return t.pair(ctx, key, columns, first, l)
			}
		}
	}
	size := uint64(1)
	for _, l := range links {
		whole = whole && !l.self && l.layout == nil && l.part == nil
		size = times(size, l.size())
	}
	for _, c := range plain {
		if c.made.values == nil {
			whole = false
			break
		}
		size = times(size, c.made.values.size())
	}
	if !whole {
		return t.retry(ctx, key, columns)
	}
	return t.product(ctx, key, columns, links, plain, size)
}

// keep gives a column a value for each row no other row has.
func (t *Table) keep(ctx context.Context, c *Column) error {
	k := &keeper{base: t.base}
	size := uint64(endless)
	switch {
	case c.made.own != nil:
		if c.made.values != nil {
			size = c.made.values.size()
		} else if c.most > 0 && c.most < 14 {
			size = 1
			for range max(c.most-2, 0) {
				size *= 10
			}
		}
		c.source = c.made.own(k)
	default:
		size = c.made.values.size()
		order := shuffleOf(streamOf(t.plan.recipe.Seed, t.Name, c.Name, "unique"), size)
		c.source = &picked{values: c.made.values, order: &order, keeper: k}
	}
	if c.kept = true; t.oneNull {
		c.Null = 0
	}
	if c.data.Tagged && c.link == nil {
		c.source = tagged{c.source}
	}
	f := folderOf(t.facts, []string{c.Name})
	var buf []byte
	p, err := t.settle(ctx, k, []string{c.Name}, size, func(row uint64) (uint64, bool) {
		buf, _ = c.source.write(buf[:0], row)
		return f.add(emptyHash, 0, buf), true
	})
	if err != nil || p == nil {
		return err
	}
	p.Message = "A unique " + c.Type + " made this way holds " + more(p.Most, "value") + ", and " + grouped(t.Rows) + " rows are asked for."
	c.Problem = p
	return nil
}

// pair counts through every two rows of two parents that agree on the column their keys share.
func (t *Table) pair(ctx context.Context, key []string, columns []*Column, first, second *link) error {
	size, before := second.pairs()
	k := &keeper{base: t.base}
	order := shuffleOf(streamOf(t.plan.recipe.Seed, t.Name, "key", strings.Join(key, ",")), size)
	find := func(row uint64) (at, nth uint64) {
		n := order.at(k.index(row) % max(size, 1))
		i := sort.Search(len(before), func(i int) bool { return before[i] > n }) - 1
		return uint64(i), n - before[i]
	}
	first.part = func(row uint64) uint64 { at, _ := find(row); return at }
	second.nth = func(row uint64) uint64 { _, nth := find(row); return nth }
	for _, c := range columns {
		c.Null = 0
	}
	p, err := t.settle(ctx, k, key, size, t.hashOf(key, columns))
	if err != nil || p == nil {
		return err
	}
	p.Message = first.toName + " and " + second.toName + " that share their " + second.names[second.shared[0]] + " give " + more(p.Most, "pair") + ", and " + grouped(t.Rows) + " rows are asked for."
	t.Problem = p
	return nil
}

// hashOf hashes what a row holds of a key, false where one of its columns is NULL.
func (t *Table) hashOf(key []string, columns []*Column) func(row uint64) (uint64, bool) {
	f := folderOf(t.facts, key)
	var buf []byte
	return func(row uint64) (uint64, bool) {
		h := uint64(emptyHash)
		for i, c := range columns {
			var ok bool
			if buf, ok = c.value(buf[:0], row); !ok {
				return 0, false
			}
			h = f.add(h, i, buf)
		}
		return h, true
	}
}

// product counts through every combination of what a key's parents and columns hold.
func (t *Table) product(ctx context.Context, key []string, columns []*Column, links []*link, plain []*Column, size uint64) error {
	k := &keeper{base: t.base}
	order := shuffleOf(streamOf(t.plan.recipe.Seed, t.Name, "key", strings.Join(key, ",")), size)
	stride := uint64(1)
	part := func(n uint64) func(row uint64) uint64 {
		by := stride
		stride *= max(n, 1)
		return func(row uint64) uint64 { return order.at(k.index(row)%order.n) / by % n }
	}
	for _, l := range links {
		l.part = part(l.size())
		for _, c := range l.columns {
			c.kept, c.Null = c.kept || len(columns) == 1, 0
		}
	}
	for _, c := range plain {
		c.source = &picked{values: c.made.values, part: part(c.made.values.size())}
		if c.data.Tagged {
			c.source = tagged{c.source}
		}
	}
	p, err := t.settle(ctx, k, key, size, t.hashOf(key, columns))
	if err != nil || p == nil {
		return err
	}
	var names []string
	for _, l := range links {
		names = append(names, l.toName)
	}
	for _, c := range plain {
		names = append(names, c.Name)
	}
	if len(names) == 1 {
		p.Message = strings.Join(key, ", ") + " is unique, and " + names[0] + " will hold " + grouped(size) + " rows, so " + t.Name + " takes " + more(p.Most, "") + "."
	} else {
		p.Message = strings.Join(names, " × ") + " gives " + more(p.Most, "pair") + ", and " + grouped(t.Rows) + " rows are asked for."
	}
	t.Problem = p
	return nil
}

// held are the key's values in the table, as hashes, and none where it has more rows than are read. Of more than the
// fill itself reads, the plan says so.
func (t *Table) held(ctx context.Context, key []string) ([]uint64, error) {
	there, read, err := t.plan.look.hashes(ctx, t.facts, key)
	if err == nil && !read && t.Held > mostKept {
		t.Notes = append(t.Notes, fmt.Sprintf("%s holds more than %s rows, so dbSelect does not look whether a new (%s) is there already. Where one is, the database refuses it and the fill ends.",
			t.Name, grouped(mostKept), strings.Join(key, ", ")))
	}
	return there, err
}

// settle gives each row a number whose values the table does not hold. hash reads a row's by the keeper's numbers.
func (t *Table) settle(ctx context.Context, k *keeper, key []string, size uint64, hash func(row uint64) (uint64, bool)) (*Problem, error) {
	there, err := t.held(ctx, key)
	if err != nil {
		return nil, err
	}
	need := t.base + t.Rows
	if size >= 2*need {
		k.start = t.base
	}
	if len(there) == 0 {
		if size < t.Rows {
			return &Problem{Most: size}, nil
		}
		return nil, nil
	}
	number := func(n uint64) (uint64, bool) {
		k.trying, k.try = true, n
		h, ok := hash(t.base)
		k.trying = false
		return h, ok
	}
	rows := t.Rows
	if t.plan.look.kept == plannedKept {
		rows = min(rows, plannedKept)
	}
	if k.start == 0 {
		var free []uint64
		for n := uint64(0); n < size && uint64(len(free)) < rows; n++ {
			if h, ok := number(n); !ok || !holds(there, h) {
				free = append(free, n)
			}
		}
		if uint64(len(free)) < rows {
			return &Problem{Most: uint64(len(free))}, nil
		}
		k.free = free
		return nil, nil
	}
	next := k.start + t.Rows
	moved := map[uint64]uint64{}
	for i := range rows {
		h, ok := number(k.start + i)
		if !ok || !holds(there, h) {
			continue
		}
		for ; next < size; next++ {
			if h, ok := number(next); !ok || !holds(there, h) {
				break
			}
		}
		if next >= size {
			return &Problem{Most: i}, nil
		}
		moved[i] = next
		next++
	}
	k.moved = moved
	return nil, nil
}

const mostTries = 200

// retried draws a row's value again as often as its key asked.
type retried struct {
	source
	tries map[uint64]uint64
}

func (r *retried) write(buf []byte, row uint64) ([]byte, bool) {
	return r.source.write(buf, row+r.tries[row]<<44)
}

// retry draws the rows of a key again until none is like another, for a key no order can be told of.
func (t *Table) retry(ctx context.Context, key []string, columns []*Column) error {
	tries := map[uint64]uint64{}
	free := false
	for _, c := range columns {
		switch {
		case c.kept || c.link != nil && (c.link.part != nil || c.link.layout != nil || c.link.self || c.link.late):
		case c.link != nil && c.link.active:
			c.link.tries, free = tries, true
		default:
			switch c.source.(type) {
			case *picked, *weighted, *written, *priced, tagged:
				c.source, free = &retried{c.source, tries}, true
			}
		}
	}
	there, err := t.held(ctx, key)
	if err != nil {
		return err
	}
	rows := t.Rows
	if t.plan.look.kept == plannedKept {
		rows = min(rows, plannedKept)
	}
	if rows > mostKept {
		t.Problem = problem("dbSelect keeps at most %s rows of %s apart by (%s).", grouped(mostKept), t.Name, strings.Join(key, ", "))
		t.Problem.Most = mostKept
		return nil
	}
	hash := t.hashOf(key, columns)
	seen := make(map[uint64]struct{}, rows)
	for i := range rows {
		row := t.base + i
		for try := uint64(0); ; try++ {
			if try == mostTries || try > 0 && !free {
				t.Problem = problem("(%s) gives about %s more different rows, and %s are asked for.", strings.Join(key, ", "), grouped(i), grouped(t.Rows))
				t.Problem.Most = i
				return nil
			}
			if try > 0 {
				tries[row] = try
			}
			h, whole := hash(row)
			if !whole {
				break
			}
			if _, twice := seen[h]; !twice && !holds(there, h) {
				seen[h] = struct{}{}
				break
			}
		}
	}
	return nil
}

// more is how many more there may be of a thing.
func more(n uint64, one string) string {
	switch {
	case one != "" && n != 1:
		one = " " + one + "s"
	case one != "":
		one = " " + one
	}
	if n == 0 {
		return "no more" + one
	}
	return "at most " + grouped(n) + " more" + one
}

// grouped writes a count with a comma each three digits.
func grouped(n uint64) string {
	text := string(appendScaled(nil, int64(min(n, endless)), 0, false))
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}
