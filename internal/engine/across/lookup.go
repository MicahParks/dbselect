package across

import (
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	// someRows is a table that is soon read whole: after one value, or manyLookups of one value alone where an index
	// finds each. Any other is after mostScans, each of which the server reads the table for, or after mostLookups.
	someRows    = 200_000
	manyLookups = 50
	mostScans   = 10
	mostLookups = 1000
)

// slowScans is how long those scans may take together.
var slowScans = int64(5 * time.Second)

// lookup finds the rows of a plan by the values of its columns: a few hundred values at a time from the server where an
// index finds them there, and else among the table's rows in memory.
type lookup struct {
	reading *reading
	plan    *plan
	columns []int
	// keyAt are the places of the plan's columns among columns.
	keyAt []int
	rows  hashed
	// asked are the keys whose rows are all in rows, and size what both take.
	asked map[[2]uint64]bool
	size  int64
	// asks is how many times the server was asked, and alone how many of them were for one key.
	asks, alone int
	// spent is how long the server took over them.
	spent time.Duration
	// fetched are the rows that came last, which a lookup by them in another table looks ahead to.
	fetched *holding
	// whole is the table in memory, in place of asking.
	whole *holding
	// misfits are of the plan's columns.
	misfits []misfit
	// matched is that a value was found, or may have been.
	matched bool
}

func (d *reading) lookup(c *cursor, args []value) (rows, error) {
	found, err := d.find(c, args)
	if found != nil {
		d.lookups[c.plan].matched = true
	}
	return found, err
}

func (d *reading) find(c *cursor, args []value) (rows, error) {
	l := d.lookups[c.plan]
	if l == nil {
		l = &lookup{reading: d, plan: c.plan, columns: c.columns, asked: map[[2]uint64]bool{}}
		for _, on := range c.plan.on {
			l.keyAt = append(l.keyAt, at(c.columns, on))
		}
		d.lookups[c.plan] = l
	}
	l.fits(args)
	if slices.ContainsFunc(args, func(v value) bool { return v.kind == null }) {
		return nil, nil
	}
	if l.whole == nil {
		found, ok, err := l.ask(c, args)
		if ok || err != nil {
			return found, err
		}
		if err := l.load(); err != nil {
			return nil, err
		}
	}
	hash, none, ok := c.relation.nearHash(c.plan.on, func(i int) value { return args[i] }, true)
	switch {
	case none:
		return nil, nil
	case !ok:
		return &replay{held: l.whole}, nil
	}
	return l.found(hash), nil
}

// load reads the whole table, and finds its rows by the plan's columns from then on.
func (l *lookup) load() error {
	h, err := l.reading.load(l.plan, l.reading.query(l.plan, nil))
	if err != nil {
		return err
	}
	l.reading.held.Add(-l.size)
	l.whole, l.rows, l.asked, l.size = h, hashed{}, nil, 0
	if h.rows >= math.MaxUint32 {
		return fmt.Errorf("%s has too many rows to keep in memory: filter them first", l.plan.relation.label)
	}
	if err := l.reading.hold(l.plan.relation, h.rows*refBytes); err != nil {
		return err
	}
	l.rows.refs, l.rows.next = make([]ref, 0, h.rows), make([]uint32, 0, h.rows)
	for n, b := range h.batches {
		if err := l.reading.ctx.Err(); err != nil {
			return err
		}
		for i := range b.rows() {
			hash, none, _ := l.plan.relation.nearHash(l.plan.on, func(k int) value { return b.at(i, l.keyAt[k]) }, false)
			if !none {
				l.rows.add(hash, ref{batch: b, row: i, id: h.starts[n] + int64(i)})
			}
		}
	}
	return nil
}

// key is what the server is asked for to find the rows of some values, one for each column. none is that it has none.
func (l *lookup) key(args func(i int) value) (key []string, none, ok bool) {
	key = make([]string, len(l.plan.on))
	ok = true
	for i, c := range l.plan.on {
		v := args(i)
		if v.kind == null {
			return nil, true, true
		}
		k, no, can := l.plan.relation.keyText(c, v)
		if no {
			return nil, true, true
		}
		key[i], ok = k, ok && can
	}
	return key, false, ok
}

// ask finds the rows of the values by asking the server, or returns that it is better not asked.
func (l *lookup) ask(c *cursor, args []value) (rows, bool, error) {
	r := l.plan.relation
	if r.file != nil || l.reading.byPlace(r) || r.rows >= 0 && r.rows <= l.reading.small {
		return nil, false, nil
	}
	key, none, ok := l.key(func(i int) value { return args[i] })
	switch {
	case none:
		return nil, true, nil
	case !ok:
		return nil, false, nil
	}
	hash := hashOf(key)
	if !l.asked[hash] {
		keys := l.ahead(c, key, args)
		if l.better(len(keys)) {
			return nil, false, nil
		}
		if l.asks++; len(keys) == 1 {
			l.alone++
		}
		if err := l.fetch(keys); err != nil {
			return nil, true, err
		}
	}
	return l.found(hash[0]), true, nil
}

// better reports that the table is better read whole than asked for the rows of so many keys more.
func (l *lookup) better(keys int) bool {
	rows := l.plan.relation.rows
	some := rows >= 0 && rows <= someRows
	if !l.plan.served {
		return some && l.asks+keys > 2 || l.asks >= mostScans || int64(l.spent) > slowScans
	}
	affordable := rows >= 0 && (rows <= float64(l.reading.unasked) || l.reading.confirmed)
	return some && l.alone >= manyLookups || l.alone >= mostLookups || affordable && l.asks > mostScans && float64(len(l.asked))*2 > rows
}

// fetch asks the server for the rows of some keys, and keeps them.
func (l *lookup) fetch(keys [][]string) error {
	d, r := l.reading, l.plan.relation
	if l.size > l.reading.most/2 {
		// What was looked up long ago is asked for again if it is wanted again.
		d.held.Add(-l.size)
		l.rows, l.asked, l.size = hashed{}, map[[2]uint64]bool{}, 0
	}
	wanted := make(map[[2]uint64]bool, len(keys))
	lists := make([][]string, len(l.plan.on))
	for _, key := range keys {
		wanted[hashOf(key)] = true
		for i, k := range key {
			if !slices.Contains(lists[i], k) {
				lists[i] = append(lists[i], k)
			}
		}
	}
	for i := range lists {
		lists[i] = padded(lists[i])
	}
	q := d.query(l.plan, nil)
	q.on, q.keys = l.plan.on, lists
	read := d.readBy(l.plan, true)
	read.times.Add(1)
	tally := d.tally(l.plan, read)
	fetched := &holding{columns: l.columns}
	start := time.Now()
	s := r.start(d.ctx, &d.running, q, tally)
	defer s.close()
	defer func() { l.spent += time.Since(start) }()
	for {
		b, err := s.next()
		if err != nil {
			return err
		}
		if b == nil {
			break
		}
		size := b.size() + int64(b.rows())*refBytes
		if err := d.hold(r, size); err != nil {
			return err
		}
		l.size += size
		fetched.add(b)
		for i := range b.rows() {
			// A server finds more than SQLite does, of keys asked for already or still to be: a row is one key's alone.
			key, none, ok := l.key(func(k int) value { return b.at(i, l.keyAt[k]) })
			if none || !ok {
				continue
			}
			if hash := hashOf(key); wanted[hash] {
				l.rows.add(hash[0], ref{batch: b, row: i})
			}
		}
	}
	for hash := range wanted {
		l.asked[hash] = true
	}
	l.size += int64(len(wanted)) * refBytes
	d.held.Add(int64(len(wanted)) * refBytes)
	l.fetched = fetched
	return nil
}

// padded repeats a list's last key up to one of a few lengths, so a server sees few statements that differ.
func padded(keys []string) []string {
	for _, n := range []int{1, 10, 50, 100, 250, batchKeys} {
		if len(keys) <= n {
			for len(keys) < n {
				keys = append(keys, keys[len(keys)-1])
			}
			return keys
		}
	}
	return keys
}

// ahead is key and those the statement will look up next, as far as can be told: the values to come of a column that
// has the value looked up now. A wrong guess reads rows no one asks for, and answers nothing wrong.
func (l *lookup) ahead(c *cursor, key []string, args []value) [][]string {
	most := batchKeys / len(key)
	keys := [][]string{key}
	seen := map[[2]uint64]bool{hashOf(key): true}
	// add takes a row's values for some of the columns, the others staying as they are. It is false once there are enough.
	add := func(values func(i int) (value, bool)) bool {
		next, none, ok := l.key(func(i int) value {
			if v, has := values(i); has {
				return v
			}
			return args[i]
		})
		if none || !ok {
			return true
		}
		if hash := hashOf(next); !seen[hash] && !l.asked[hash] {
			seen[hash] = true
			keys = append(keys, next)
		}
		return len(keys) < most
	}
	// from adds the keys of rows whose columns have the values looked up now.
	from := func(columns []int, now []value, rest func(func(ref) bool)) bool {
		feeds := make([]int, len(args))
		found := false
		for i, arg := range args {
			feeds[i] = slices.IndexFunc(now, func(v value) bool { return equalValues(v, arg) })
			found = found || feeds[i] >= 0
		}
		if !found {
			return false
		}
		row := make([]value, len(columns))
		rest(func(at ref) bool {
			at.batch.row(at.row, row)
			return add(func(i int) (value, bool) {
				if feeds[i] < 0 {
					return value{}, false
				}
				return row[feeds[i]], true
			})
		})
		return true
	}
	open := c.reading.open
	for i := len(open) - 1; i >= 0; i-- {
		o := open[i]
		if o == c || o.rows == nil || o.eof {
			continue
		}
		rest := o.rows.rest
		if m, ok := o.rows.(*matches); ok && m.lookup.fetched != nil {
			// The rows of the keys its own table is looked up by next are there already.
			rest = (&replay{held: m.lookup.fetched}).rest
		}
		if from(o.columns, o.row, rest) && len(keys) > 1 {
			return keys
		}
	}
	// A list in the statement, and then a subquery's rows, are gone through before the rows they look up.
	for _, list := range c.reading.listed {
		for i, arg := range args {
			if !slices.ContainsFunc(list, func(v value) bool { return equalValues(v, arg) }) {
				continue
			}
			for _, v := range list {
				if !add(func(k int) (value, bool) { return v, k == i }) {
					return keys
				}
			}
			return keys
		}
	}
	for _, h := range c.reading.holdings {
		if !h.whole || h.rows == 0 || h.rows > someRows/4 || l.alone > manyLookups {
			continue
		}
		row := make([]value, len(h.columns))
		var now []value
		(&replay{held: h}).rest(func(at ref) bool {
			at.batch.row(at.row, row)
			if slices.ContainsFunc(row, func(v value) bool { return equalValues(v, args[0]) }) {
				now = slices.Clone(row)
			}
			return now == nil
		})
		if now != nil && from(h.columns, now, (&replay{held: h}).rest) && len(keys) > 1 {
			return keys
		}
	}
	return keys
}

// equalValues reports the same value, a number in either of its classes.
func equalValues(a, b value) bool {
	if a.kind == null || a.kind == refused {
		return false
	}
	if a.kind == integer && b.kind == float {
		return float64(a.n) == b.float()
	}
	if a.kind == float && b.kind == integer {
		return a.float() == float64(b.n)
	}
	return a.same(b)
}

// matches are the rows of one hash.
type matches struct {
	lookup *lookup
	rows   *hashed
	at     uint32
}

func (l *lookup) found(hash uint64) rows {
	first := l.rows.first[hash]
	if first == 0 {
		return nil
	}
	return &matches{lookup: l, rows: &hashed{refs: l.rows.refs, next: l.rows.next}, at: first}
}

func (m *matches) next() (ref, error) {
	if m.at == 0 {
		return ref{}, nil
	}
	out := m.rows.refs[m.at-1]
	m.at = m.rows.next[m.at-1]
	return out, nil
}

func (m *matches) rest(yield func(ref) bool) {
	ahead := *m
	for {
		at, _ := ahead.next()
		if at.batch == nil || !yield(at) {
			return
		}
	}
}

func (*matches) close() {}
