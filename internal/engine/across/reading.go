package across

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	zombiezen "zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

var (
	// heldMemory is what one statement may hold of its tables at once, and sqlMemory what SQLite may in this process.
	heldMemory = int64(1 << 30)
	sqlMemory  = int64(2 << 30)
	// replayed is the most of a scan that is kept in case the statement begins it again.
	replayed = int64(64 << 20)
	// unaskedRows is how many rows of a server's table a statement reads before the customer is asked.
	unaskedRows = int64(1_000_000)
)

// batchKeys is how many keys a server is asked for at once: every one takes a list of so many, and so many parameters.
const batchKeys = 500

// checkEvery is how many rows are handed over between two looks at the memory SQLite takes.
const checkEvery = 1 << 14

func errSQLMemory() error {
	return fmt.Errorf("the statement needs more than %d MB of memory to sort or group its rows: read fewer columns, or filter the rows first", sqlMemory>>20)
}

// LargeRead refuses a statement that would read more of a table than the customer was told of.
type LargeRead struct {
	Reads []*Read
	// Label is the table, and Rows how many rows it has about, negative where no one knows.
	Label string
	Rows  float64
	// FilterBy are columns of it that a condition on would have its server send fewer rows by.
	FilterBy []string
}

func (e *LargeRead) Error() string {
	if e.Rows >= 0 {
		return fmt.Sprintf("this reads about %s rows of %s: confirm it to run, or filter them first", grouped(int64(e.Rows)), e.Label)
	}
	return fmt.Sprintf("this reads more than %s rows of %s: confirm it to run, or filter them first", grouped(unaskedRows), e.Label)
}

// grouped writes a count with its thousands apart.
func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// reading is what one statement reads, on one connection to SQLite.
type reading struct {
	relations []*relation
	// confirmed reads however many rows there are.
	confirmed bool
	// plain reads each table whole and asks a server for no less: what the answers are tested against.
	plain bool
	// small is a table read whole for the first row looked up in it: one answer is quicker than several.
	small float64
	// unasked and most are unaskedRows and heldMemory.
	unasked, most int64

	// running are the reads beside the statement, which may outlive it while a server stops.
	running crash.WaitGroup

	ctx    context.Context
	failed error
	plans  []*plan
	// reads are what the statement asks for, one for each way it does, in the order it was seen to, and begun how many
	// times a plan's scan was.
	reads []*Read
	begun map[*plan]int
	// open are the cursors in the order they were opened.
	open     []*cursor
	holdings map[string]*holding
	lookups  map[*plan]*lookup
	// numbered are the relations whose rows SQLite tells apart by a number, which has to be the same in every scan.
	numbered map[*relation]*numbering
	// listed are the values of each list of literals in the statement.
	listed [][]value
	held   atomic.Int64
	// counted are the rows that came of each relation.
	counted map[*relation]*atomic.Int64
	given   int64

	mu      sync.Mutex
	notices []string
}

// numbering gives a relation's rows their numbers.
type numbering struct {
	// key are the columns whose values name a row, none where it is numbered by its place among them all.
	key  []int
	ids  map[string]int64
	used []int
}

func newReading(relations []*relation) *reading {
	d := &reading{
		relations: relations, ctx: context.Background(), small: smallTable, unasked: unaskedRows, most: heldMemory, begun: map[*plan]int{}, holdings: map[string]*holding{}, lookups: map[*plan]*lookup{},
		numbered: map[*relation]*numbering{}, counted: map[*relation]*atomic.Int64{},
	}
	for _, r := range relations {
		d.counted[r] = &atomic.Int64{}
	}
	return d
}

var _ sqlite.Hosted = (*reading)(nil)

func (d *reading) Begin(ctx context.Context) { d.ctx, d.failed = ctx, nil }
func (d *reading) Failed() error             { return d.failed }
func (*reading) Again(error) bool            { return false }

// Ended looks at the files once more: a scan that is stopped, or whose rows are in memory, does not come to its end, where
// it would.
func (d *reading) Ended() error {
	d.misfitted()
	d.moved()
	for _, r := range d.relations {
		if of, ok := r.file.(filedb.Changing); ok {
			if err := of.Changed(); err != nil {
				return d.fail(r.source.failed(d.ctx, r.label, err))
			}
		}
	}
	return nil
}

// fail keeps the first reason the statement could not go on, which SQLite would tell in its own words.
func (d *reading) fail(err error) error {
	if d.failed == nil {
		d.failed = err
	}
	return err
}

// notice is said beside the statement's answer, once.
func (d *reading) notice(format string, args ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if said := fmt.Sprintf(format, args...); !slices.Contains(d.notices, said) {
		d.notices = append(d.notices, said)
	}
}

// number is for a relation whose rows a statement tells apart by a number.
func (d *reading) number(r *relation, used []int) {
	n := &numbering{ids: map[string]int64{}, used: used}
	if r.file != nil {
		n.key = []int{r.place()}
	}
	key := r.key
	if r.loose && r.unkeyed(d.ctx) {
		key = nil
	}
	for _, c := range key {
		// The digits of a number that SQLite may have no number for.
		digits := slices.IndexFunc(r.columns, func(o column) bool { return o.hidden && o.of == r.columns[c].of })
		if digits >= 0 {
			c = digits
		}
		n.key = append(n.key, c)
	}
	d.numbered[r] = n
}

// wanted are the columns a plan's rows are read with.
func (d *reading) wanted(p *plan) []int {
	out := slices.Clone(p.used)
	out = append(out, p.on...)
	if n := d.numbered[p.relation]; n != nil {
		out = append(out, n.key...)
		if len(n.key) == 0 {
			out = append(out, n.used...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// byPlace reports a relation read whole, its rows numbered by their places.
func (d *reading) byPlace(r *relation) bool {
	n := d.numbered[r]
	return n != nil && len(n.key) == 0
}

// hold counts memory a statement keeps, and refuses more than it may.
func (d *reading) hold(r *relation, bytes int64) error {
	if d.held.Add(bytes) <= d.most {
		return nil
	}
	return fmt.Errorf("the rows kept of %s and the other tables need more than %d MB of memory: filter them first, or read fewer of their columns", r.label, d.most>>20)
}

// tally counts what came of a plan's read, and ends one that is larger than the customer was told.
func (d *reading) tally(p *plan, read *Read) func(*batch) error {
	return func(b *batch) error {
		read.rows.Add(int64(b.rows()))
		read.bytes.Add(int64(len(b.data)))
		total := d.counted[p.relation].Add(int64(b.rows()))
		if total > d.unasked && !d.confirmed && !p.relation.local() {
			rows := p.relation.rows
			if rows < float64(total) {
				rows = -1
			}
			return &LargeRead{Label: p.relation.label, Rows: rows, FilterBy: p.relation.filterBy()}
		}
		return nil
	}
}

// query is a plan's with the values a scan is begun with.
func (d *reading) query(p *plan, later []value) query {
	q := query{columns: d.wanted(p), where: slices.Clone(p.where)}
	if d.byPlace(p.relation) {
		q.where = nil
		return q
	}
	for i, f := range p.later {
		if later == nil || later[i].kind == null {
			continue
		}
		if c, _ := p.relation.filter(f.column, f.op, later[i]); c != nil {
			q.where = append(q.where, c)
		}
	}
	return q
}

// identity tells a query's rows from another's.
func (r *relation) identity(d *reading, q query) string {
	at := slices.Index(d.relations, r)
	if r.file != nil {
		return fmt.Sprint(at, q.columns)
	}
	st, _, _ := r.statement(q, true)
	return fmt.Sprint(at, q.columns, st.SQL)
}

// load reads a query's rows into memory, or finds them there.
func (d *reading) load(p *plan, q query) (*holding, error) {
	id := p.relation.identity(d, q)
	h := d.holdings[id]
	if h != nil && h.whole {
		return h, nil
	}
	h = &holding{columns: q.columns}
	read := d.readBy(p, false)
	read.times.Add(1)
	tally := d.tally(p, read)
	s := p.relation.start(d.ctx, &d.running, q, tally)
	defer s.close()
	for {
		b, err := s.next()
		if err != nil {
			return nil, err
		}
		if b == nil {
			break
		}
		b.trim()
		if err := d.hold(p.relation, b.size()); err != nil {
			return nil, err
		}
		h.add(b)
	}
	h.whole = true
	read.ended.Store(true)
	d.holdings[id] = h
	return h, nil
}

// table is a relation as a virtual table.
type table struct {
	reading  *reading
	relation *relation
}

func (d *reading) connect(_ *zombiezen.Conn, o *zombiezen.VTableConnectOptions) (zombiezen.VTable, *zombiezen.VTableConfig, error) {
	if len(o.Args) != 1 {
		return nil, nil, errors.New("a table is named by its place")
	}
	i, err := strconv.Atoi(o.Args[0])
	if err != nil || i < 0 || i >= len(d.relations) {
		return nil, nil, fmt.Errorf("there is no table %q", o.Args[0])
	}
	r := d.relations[i]
	definition := "CREATE TABLE t ("
	for i := range r.columns {
		if i > 0 {
			definition += ", "
		}
		definition += r.columns[i].definition()
	}
	return &table{reading: d, relation: r}, &zombiezen.VTableConfig{Declaration: definition + ")"}, nil
}

func (*table) Disconnect() error { return nil }
func (*table) Destroy() error    { return nil }

func (t *table) Open() (zombiezen.VTableCursor, error) {
	c := &cursor{table: t}
	t.reading.open = append(t.reading.open, c)
	return c, nil
}

// cursor is one read of a relation by the statement, begun again for each row of one it is joined to.
type cursor struct {
	*table
	plan *plan
	rows rows
	// columns are those of a row, and row its values.
	columns []int
	row     []value
	// at is where the row is, and eof that there is none.
	at  ref
	eof bool
}

// rows are what a cursor goes through.
type rows interface {
	// next is the next row, without a batch where there is none.
	next() (ref, error)
	// rest shows the rows to come, without moving, until yield is false. It may show fewer than there are.
	rest(yield func(ref) bool)
	close()
}

func (c *cursor) Close() error {
	c.stop()
	c.reading.open = slices.DeleteFunc(c.reading.open, func(o *cursor) bool { return o == c })
	return nil
}

func (c *cursor) stop() {
	if c.rows != nil {
		c.rows.close()
		c.rows = nil
	}
}

func (c *cursor) Filter(id zombiezen.IndexID, args []zombiezen.Value) error {
	c.stop()
	d := c.reading
	if err := d.ctx.Err(); err != nil {
		return d.fail(err)
	}
	if id.Num < 0 || int(id.Num) >= len(d.plans) {
		return d.fail(fmt.Errorf("there is no plan %d", id.Num))
	}
	c.plan, c.eof = d.plans[id.Num], false
	values := make([]value, 0, len(args))
	for _, a := range args[len(c.plan.where):] {
		values = append(values, argument(a))
	}
	var err error
	if c.columns = d.wanted(c.plan); len(c.plan.on) > 0 {
		c.rows, err = d.lookup(c, values[len(c.plan.later):])
	} else {
		c.rows, err = d.scan(c.plan, values)
	}
	if err != nil {
		return d.fail(err)
	}
	if len(c.row) != len(c.columns) {
		c.row = make([]value, len(c.columns))
	}
	return c.Next()
}

func (c *cursor) Next() error {
	d := c.reading
	if d.given++; d.given%checkEvery == 0 && sqlite.MemoryUsed() > sqlMemory {
		return d.fail(errSQLMemory())
	}
	if c.rows == nil {
		c.eof = true
		return nil
	}
	at, err := c.rows.next()
	if err != nil {
		return d.fail(err)
	}
	if c.at = at; at.batch == nil {
		c.eof = true
		return nil
	}
	at.batch.row(at.row, c.row)
	return nil
}

func (c *cursor) EOF() bool { return c.eof }

// RowID is a number that the same row has in every scan of the statement: SQLite drops a row it has met by it where it
// reads a table twice for the two sides of an OR, and finds by it those a RIGHT JOIN has not matched.
func (c *cursor) RowID() (int64, error) {
	n := c.reading.numbered[c.relation]
	if n == nil {
		return 0, c.reading.fail(fmt.Errorf("the rows of %s have no numbers", c.relation.label))
	}
	if len(n.key) == 0 {
		return c.at.id + 1, nil
	}
	if c.relation.file != nil {
		return c.value(c.relation.place()).n, nil
	}
	var key batch
	for _, k := range n.key {
		v := c.value(k)
		if v.kind == refused {
			return 0, c.reading.fail(errors.New(string(v.text)))
		}
		key.add(v)
	}
	id, ok := n.ids[string(key.data)]
	if !ok {
		if err := c.reading.hold(c.relation, int64(len(key.data))+refBytes); err != nil {
			return 0, c.reading.fail(err)
		}
		id = int64(len(n.ids)) + 1
		n.ids[string(key.data)] = id
	}
	return id, nil
}

// value is the row's in a column that was read.
func (c *cursor) value(column int) value {
	if i := at(c.columns, column); i >= 0 {
		return c.row[i]
	}
	return refusedValue("the column %d of %s was not read", column, c.relation.label)
}

func (c *cursor) Column(i int, _ bool) (zombiezen.Value, error) {
	v := c.value(i)
	if v.kind == refused {
		return zombiezen.Value{}, c.reading.fail(errors.New(string(v.text)))
	}
	return v.given(), nil
}

// scan reads a plan's rows: from memory where they are there, and beside the statement else, kept as they come in case
// it begins the scan again.
func (d *reading) scan(p *plan, later []value) (rows, error) {
	d.ranged(p, later)
	q := d.query(p, later)
	id := p.relation.identity(d, q)
	h := d.holdings[id]
	if h == nil && !d.byPlace(p.relation) && !d.again(p, later) {
		h = &holding{columns: q.columns}
		d.holdings[id] = h
		d.begun[p]++
		read := d.readBy(p, false)
		read.times.Add(1)
		return &scanned{reading: d, plan: p, read: read, stream: p.relation.start(d.ctx, &d.running, q, d.tally(p, read)), held: h}, nil
	}
	if !d.byPlace(p.relation) && len(p.later) > 0 && (h == nil || !h.whole) {
		// Begun again with another value each time: every row is read once in place of some of them each time.
		q = d.query(p, nil)
	}
	h, err := d.load(p, q)
	if err != nil {
		return nil, err
	}
	return &replay{held: h}, nil
}

// again reports a plan whose values to come are new ones, and were others before.
func (d *reading) again(p *plan, later []value) bool {
	return len(later) > 0 && d.begun[p] > 0
}

// scanned are the rows of a read that runs.
type scanned struct {
	reading *reading
	plan    *plan
	read    *Read
	stream  *stream
	// held is kept while it is short enough, and nil after.
	held  *holding
	size  int64
	batch *batch
	row   int
	// queued are batches looked at ahead.
	queued []*batch
	ended  bool
}

func (s *scanned) take() (*batch, error) {
	if s.ended {
		return nil, nil
	}
	b, err := s.stream.next()
	if err != nil {
		return nil, err
	}
	if b == nil {
		s.ended = true
		if s.held != nil {
			s.held.whole = true
		}
		s.read.ended.Store(true)
		return nil, nil
	}
	if s.held != nil {
		if s.size += b.size(); s.size > replayed {
			s.reading.held.Add(-(s.size - b.size()))
			*s.held = holding{columns: s.held.columns}
			s.held = nil
		} else {
			s.reading.held.Add(b.size())
			s.held.add(b)
		}
	}
	return b, nil
}

func (s *scanned) next() (ref, error) {
	for {
		if s.batch != nil && s.row < s.batch.rows() {
			s.row++
			return ref{batch: s.batch, row: s.row - 1}, nil
		}
		if len(s.queued) > 0 {
			s.batch, s.row, s.queued = s.queued[0], 0, s.queued[1:]
			continue
		}
		b, err := s.take()
		if b == nil || err != nil {
			return ref{}, err
		}
		s.batch, s.row = b, 0
	}
}

func (s *scanned) rest(yield func(ref) bool) {
	each := func(b *batch, from int) bool {
		for i := from; i < b.rows(); i++ {
			if !yield(ref{batch: b, row: i}) {
				return false
			}
		}
		return true
	}
	if s.batch != nil && !each(s.batch, s.row) {
		return
	}
	for _, b := range s.queued {
		if !each(b, 0) {
			return
		}
	}
	for range 2 {
		b, err := s.take()
		if b == nil || err != nil {
			// The next that comes to it says what is wrong.
			return
		}
		if s.queued = append(s.queued, b); !each(b, 0) {
			return
		}
	}
}

func (s *scanned) close() {
	s.stream.close()
	if s.held != nil && !s.held.whole {
		s.reading.held.Add(-s.size)
		*s.held = holding{columns: s.held.columns}
	}
}

// replay goes through rows in memory.
type replay struct {
	held  *holding
	batch int
	row   int
}

func (r *replay) next() (ref, error) {
	for r.batch < len(r.held.batches) {
		if b := r.held.batches[r.batch]; r.row < b.rows() {
			r.row++
			return ref{batch: b, row: r.row - 1, id: r.held.starts[r.batch] + int64(r.row-1)}, nil
		}
		r.batch, r.row = r.batch+1, 0
	}
	return ref{}, nil
}

func (r *replay) rest(yield func(ref) bool) {
	ahead := *r
	for {
		at, _ := ahead.next()
		if at.batch == nil || !yield(at) {
			return
		}
	}
}

func (*replay) close() {}

// hashOf is two hashes of a list of keys, which no two lists share in practice.
func hashOf(keys []string) [2]uint64 {
	var out [2]uint64
	for i := range out {
		var h maphash.Hash
		h.SetSeed(seeds[i])
		for _, k := range keys {
			_, _ = h.WriteString(strconv.Itoa(len(k)))
			_ = h.WriteByte(' ')
			_, _ = h.WriteString(k)
		}
		out[i] = h.Sum64()
	}
	return out
}

var seeds = [2]maphash.Seed{maphash.MakeSeed(), maphash.MakeSeed()}
