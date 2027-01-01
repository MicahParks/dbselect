package files

import (
	"bytes"
	"cmp"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/progress"
	"github.com/MicahParks/dbselect/internal/sortkey"
)

var (
	// queryMemory is what one sort, or one column's values counted, holds at most.
	queryMemory int64 = 512 << 20
)

const (
	// keptQueries is how many queries' rows are kept, a bit or a number for each row.
	keptQueries = 4
	// aheadRows is how many of a sort's first rows are found at once, for the pages after the first.
	aheadRows = 10_000
	// nearRows is how far on the next row wanted may be, for the read to go on to it rather than begin again there.
	nearRows = 4096
)

// foundRows is what a query keeps: the rows of its filters, as a bit each, or the first of its sort, in order.
type foundRows struct {
	key string
	// bits are the filters' rows, and n how many.
	bits []uint64
	n    int64
	// order are the sort's first rows, all of them where it is n long.
	order []int64
}

func (t *dumpTable) place(column string) (int, error) {
	i := slices.IndexFunc(t.columns, func(c filedb.Column) bool { return c.Name == column })
	if i < 0 {
		return 0, fmt.Errorf("the table has no column %q", column)
	}
	return i, nil
}

type rowTest func(r *dumpfile.Rows) bool

// needle finds text in any case of its letters.
type needle struct {
	text  []byte
	plain bool
	room  []byte
}

func newNeedle(text string) *needle {
	n := &needle{text: bytes.ToLower([]byte(text)), plain: true}
	for _, c := range n.text {
		n.plain = n.plain && c < 0x80
	}
	return n
}

func (n *needle) in(b []byte) bool {
	if len(b) < len(n.text) && n.plain {
		return false
	}
	if !n.plain {
		return bytes.Contains(bytes.ToLower(b), n.text)
	}
	n.room = append(n.room[:0], b...)
	for i, c := range n.room {
		if c >= 'A' && c <= 'Z' {
			n.room[i] = c | 0x20
		}
	}
	return bytes.Contains(n.room, n.text)
}

func (t *dumpTable) number(i int) bool {
	switch t.kind(i) {
	case dumpfile.KindInteger, dumpfile.KindReal, dumpfile.KindDecimal:
		return true
	}
	return false
}

// tests are what a row passes to be one of a query's, and a key that tells the query from another.
func (t *dumpTable) tests(q filedb.Query) ([]rowTest, string, error) {
	var out []rowTest
	key := q.Condition
	for _, f := range q.Filters {
		column := -1
		if f.GetColumn() != "" {
			var err error
			if column, err = t.place(f.GetColumn()); err != nil {
				return nil, "", err
			}
		}
		if column < 0 && f.WhichMatch() != dbselectv1.ColumnFilter_Contains_case {
			return nil, "", errors.New("every column is searched for text alone")
		}
		value := func(r *dumpfile.Rows) []byte { return t.shown(column, r.Values()[column]) }
		switch f.WhichMatch() {
		case dbselectv1.ColumnFilter_Contains_case:
			if f.GetContains() == "" {
				continue
			}
			n := newNeedle(f.GetContains())
			if column >= 0 {
				out = append(out, func(r *dumpfile.Rows) bool { return n.in(value(r)) })
				break
			}
			out = append(out, func(r *dumpfile.Rows) bool {
				for i, v := range r.Values()[:len(t.columns)] {
					if v.Kind != dumpfile.Concealed && n.in(t.shown(i, v)) {
						return true
					}
				}
				return false
			})
		case dbselectv1.ColumnFilter_Equals_case:
			out = append(out, t.among(value, column, []string{f.GetEquals()}, false))
		case dbselectv1.ColumnFilter_In_case:
			out = append(out, t.among(value, column, f.GetIn().GetValues(), f.GetIn().GetIncludeNull()))
		case dbselectv1.ColumnFilter_NumberRange_case:
			least, most := f.GetNumberRange().GetMin(), f.GetNumberRange().GetMax()
			if least == "" && most == "" {
				continue
			}
			out = append(out, func(r *dumpfile.Rows) bool {
				v := value(r)
				return v != nil && (least == "" || sortkey.CompareNumbers(string(v), least) >= 0) && (most == "" || sortkey.CompareNumbers(string(v), most) <= 0)
			})
		case dbselectv1.ColumnFilter_DateRange_case:
			from, to := f.GetDateRange().GetFrom(), f.GetDateRange().GetTo()
			if from == "" && to == "" {
				continue
			}
			after := ""
			if day, err := time.Parse(time.DateOnly, to); err == nil {
				after = day.AddDate(0, 0, 1).Format(time.DateOnly)
			}
			first, last := sortkey.Time(nil, []byte(from)), sortkey.Time(nil, []byte(after))
			var room []byte
			out = append(out, func(r *dumpfile.Rows) bool {
				v := value(r)
				if v == nil {
					return false
				}
				room = sortkey.Time(room[:0], v)
				return (from == "" || bytes.Compare(room, first) >= 0) && (after == "" || bytes.Compare(room, last) < 0)
			})
		default:
			continue
		}
		b, err := proto.MarshalOptions{Deterministic: true}.Marshal(f)
		if err != nil {
			return nil, "", err
		}
		key += fmt.Sprintf("\x00%d %s", len(b), b)
	}
	if where := q.Where; where != nil {
		out = append(out, func(r *dumpfile.Rows) bool { return where.Has(r.Number() - 1) })
	}
	return out, key, nil
}

// among finds a number by its value, and anything else by its text.
func (t *dumpTable) among(value func(r *dumpfile.Rows) []byte, column int, wanted []string, null bool) rowTest {
	set := map[string]bool{}
	numbers := t.number(column)
	key := func(v []byte) string {
		if numbers {
			return string(sortkey.Number(nil, v))
		}
		return string(v)
	}
	for _, v := range wanted {
		set[key([]byte(v))] = true
	}
	return func(r *dumpfile.Rows) bool {
		if v := value(r); v != nil {
			return set[key(v)]
		}
		return null
	}
}

func passes(r *dumpfile.Rows, tests []rowTest) bool {
	for _, test := range tests {
		if !test(r) {
			return false
		}
	}
	return true
}

// each hands on every row that passes, once all of the table's are known.
func (t *dumpTable) each(ctx context.Context, tests []rowTest, row func(r *dumpfile.Rows) error) error {
	if err := t.Ready(ctx); err != nil {
		return err
	}
	rows, err := t.Rows(ctx, 0)
	if err != nil {
		return err
	}
	defer rows.Close()
	n, all, done := int64(0), t.Count(), progress.Of(ctx)
	for rows.Next(ctx) {
		if n++; n%4096 == 0 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			done.Set(n, all)
		}
		if !passes(rows, tests) {
			continue
		}
		if err := row(rows); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if total := t.Count(); n != total {
		return fmt.Errorf("only %d of the %d rows were read", n, total)
	}
	return nil
}

func (t *dumpTable) kept(key string) *foundRows {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.found {
		if t.found[i].key == key {
			return &foundRows{key: key, bits: t.found[i].bits, n: t.found[i].n, order: t.found[i].order}
		}
	}
	return nil
}

func (t *dumpTable) keep(f *foundRows) *foundRows {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.found = append(slices.DeleteFunc(t.found, func(old foundRows) bool { return old.key == f.key }), *f)
	if len(t.found) > keptQueries {
		t.found = slices.Delete(t.found, 0, 1)
	}
	return f
}

// filtered is the rows a query's filters keep.
func (t *dumpTable) filtered(ctx context.Context, q filedb.Query) (*foundRows, error) {
	tests, key, err := t.tests(q)
	if err != nil {
		return nil, err
	}
	if err := t.Ready(ctx); err != nil {
		return nil, err
	}
	if len(tests) == 0 {
		return &foundRows{n: t.Count()}, nil
	}
	if f := t.kept("where" + key); f != nil {
		return f, nil
	}
	f := &foundRows{key: "where" + key, bits: make([]uint64, t.Count()/64+1)}
	err = t.each(ctx, tests, func(r *dumpfile.Rows) error {
		at := r.Number() - 1
		f.bits[at/64] |= 1 << (at % 64)
		f.n++
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t.keep(f), nil
}

// page are the numbers of a page's rows, from 0.
func (f *foundRows) page(offset int64, limit int) []int64 {
	var out []int64
	for i, word := range f.bits {
		n := int64(bits.OnesCount64(word))
		if offset >= n {
			offset -= n
			continue
		}
		for ; word != 0; word &= word - 1 {
			if offset > 0 {
				offset--
				continue
			}
			if len(out) == limit {
				return out
			}
			out = append(out, int64(i)*64+int64(bits.TrailingZeros64(word)))
		}
	}
	return out
}

// sortKey is bytes that order as the row does under a sort. No value is before every other, as SQLite has it.
func (t *dumpTable) sortKey(out []byte, r *dumpfile.Rows, by []orderBy) []byte {
	for _, o := range by {
		from := len(out)
		v := r.Values()[o.column]
		text := t.shown(o.column, v)
		if text == nil {
			out = append(out, 0)
		} else {
			out = append(out, 1)
			switch kind := t.kind(o.column); {
			case t.number(o.column):
				out = sortkey.Number(out, text)
			case kind == dumpfile.KindDate || kind == dumpfile.KindTimestamp:
				out = sortkey.Time(out, text)
			default:
				out = sortkey.Text(out, text)
			}
		}
		if o.descending {
			sortkey.Invert(out[from:])
		}
	}
	return out
}

type orderBy struct {
	column     int
	descending bool
}

func (t *dumpTable) order(sort []*dbselectv1.SortKey) ([]orderBy, string, error) {
	var out []orderBy
	key := ""
	for _, s := range sort {
		i, err := t.place(s.GetColumn())
		if err != nil {
			return nil, "", err
		}
		out = append(out, orderBy{i, s.GetDescending()})
		key += fmt.Sprintf("\x01%d %v", i, s.GetDescending())
	}
	return out, key, nil
}

// firsts are the least of the rows met, the greatest of them on top.
type firsts []keyed

type keyed struct {
	key []byte
	row int64
}

func (k keyed) compare(o keyed) int {
	return cmp.Or(bytes.Compare(k.key, o.key), cmp.Compare(k.row, o.row))
}

func (f firsts) Len() int           { return len(f) }
func (f firsts) Less(i, j int) bool { return f[i].compare(f[j]) > 0 }
func (f firsts) Swap(i, j int)      { f[i], f[j] = f[j], f[i] }
func (f *firsts) Push(x any)        { *f = append(*f, x.(keyed)) }
func (f *firsts) Pop() any {
	last := (*f)[len(*f)-1]
	*f = (*f)[:len(*f)-1]
	return last
}

// sorted is a query's rows in order, as many of the first as a page needs.
func (t *dumpTable) sorted(ctx context.Context, q filedb.Query, upTo int64) (*foundRows, error) {
	by, sortKey, err := t.order(q.Sort)
	if err != nil {
		return nil, err
	}
	tests, key, err := t.tests(q)
	if err != nil {
		return nil, err
	}
	key = "order" + sortKey + key
	if f := t.kept(key); f != nil && (int64(len(f.order)) >= upTo || int64(len(f.order)) == f.n) {
		return f, nil
	}
	most := max(aheadRows, 2*upTo)
	f := &foundRows{key: key}
	var least firsts
	var held int64
	var room []byte
	err = t.each(ctx, tests, func(r *dumpfile.Rows) error {
		f.n++
		room = t.sortKey(room[:0], r, by)
		k := keyed{key: room, row: r.Number() - 1}
		if int64(len(least)) >= most {
			if k.compare(least[0]) >= 0 {
				return nil
			}
			held -= int64(len(least[0].key)) + 48
			k.key = append(least[0].key[:0], room...)
			least[0] = k
			heap.Fix(&least, 0)
		} else {
			k.key = bytes.Clone(room)
			heap.Push(&least, k)
		}
		if held += int64(len(k.key)) + 48; held > queryMemory {
			return fmt.Errorf("sorting that far into the table needs more than %d MB of memory: filter the rows first, or sort by shorter values", queryMemory>>20)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(least, keyed.compare)
	for _, k := range least {
		f.order = append(f.order, k.row)
	}
	return t.keep(f), nil
}

// fetch reads rows by their numbers, whatever the order of them, in one way through the file.
func (t *dumpTable) fetch(ctx context.Context, numbers []int64) ([]*dbselectv1.Row, error) {
	places := make([]int, len(numbers))
	for i := range places {
		places[i] = i
	}
	slices.SortFunc(places, func(a, b int) int { return cmp.Compare(numbers[a], numbers[b]) })
	out := make([]*dbselectv1.Row, len(numbers))
	var rows *dumpfile.Rows
	defer func() {
		if rows != nil {
			rows.Close()
		}
	}()
	for _, at := range places {
		want := numbers[at]
		if rows == nil || want-rows.Number() > nearRows {
			if rows != nil {
				rows.Close()
			}
			var err error
			if rows, err = t.Rows(ctx, want); err != nil {
				rows = nil
				return nil, err
			}
		}
		for rows.Number() <= want {
			if !rows.Next(ctx) {
				if err := rows.Err(); err != nil {
					return nil, err
				}
				return nil, errors.New("the file no longer holds the rows that were found in it")
			}
		}
		out[at] = t.row(rows)
	}
	return out, t.Changed()
}

func (t *dumpTable) Page(ctx context.Context, q filedb.Query, offset uint64, limit uint32) ([]*dbselectv1.Row, *dbselectv1.RowCount, error) {
	if len(q.Filters) == 0 && len(q.Sort) == 0 && q.Where == nil {
		return t.browse(ctx, int64(offset), int64(limit))
	}
	var numbers []int64
	var total int64
	if len(q.Sort) > 0 {
		f, err := t.sorted(ctx, q, int64(offset)+int64(limit))
		if err != nil {
			return nil, nil, err
		}
		total = f.n
		if n := int64(len(f.order)); int64(offset) < n {
			numbers = f.order[offset:min(n, int64(offset)+int64(limit))]
		}
	} else {
		f, err := t.filtered(ctx, q)
		if err != nil {
			return nil, nil, err
		}
		if total = f.n; f.bits == nil {
			return t.browse(ctx, int64(offset), int64(limit))
		}
		numbers = f.page(int64(offset), int(limit))
	}
	rows, err := t.fetch(ctx, numbers)
	if err != nil {
		return nil, nil, err
	}
	t.pad(rows)
	return rows, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(total)), Exact: proto.Bool(true)}.Build(), nil
}

// browse reads a page in the file's own order, which a table still being read, or cut short, has as far as it goes.
func (t *dumpTable) browse(ctx context.Context, offset, limit int64) ([]*dbselectv1.Row, *dbselectv1.RowCount, error) {
	n, all, err := t.Reached(ctx, offset+limit)
	if err != nil {
		return nil, nil, err
	}
	var out []*dbselectv1.Row
	if offset < n {
		rows, err := t.Rows(ctx, offset)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		for int64(len(out)) < min(limit, n-offset) && rows.Next(ctx) {
			out = append(out, t.row(rows))
		}
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
		if want := min(limit, n-offset); int64(len(out)) < want {
			return nil, nil, fmt.Errorf("only %d of the page's %d rows were read", len(out), want)
		}
	}
	if err := t.Changed(); err != nil {
		return nil, nil, err
	}
	t.pad(out)
	return out, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(n)), Exact: &all, Counting: proto.Bool(!all)}.Build(), nil
}

// pad gives each row as many cells as the longest has.
func (t *dumpTable) pad(rows []*dbselectv1.Row) {
	width := len(t.columns)
	for _, row := range rows {
		width = max(width, len(row.GetCells()))
	}
	for _, row := range rows {
		for len(row.GetCells()) < width {
			row.SetCells(append(row.GetCells(), dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()))
		}
	}
}

func (t *dumpTable) CountRows(ctx context.Context, q filedb.Query) (uint64, error) {
	f, err := t.filtered(ctx, q)
	if err != nil {
		return 0, err
	}
	return uint64(f.n), nil
}

func (t *dumpTable) Distinct(ctx context.Context, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	at, err := t.place(column)
	if err != nil {
		return nil, false, err
	}
	counts := map[string]*uint64{}
	var nulls uint64
	var held int64
	err = t.each(ctx, nil, func(r *dumpfile.Rows) error {
		v := t.shown(at, r.Values()[at])
		if v == nil {
			nulls++
			return nil
		}
		n := counts[string(v)]
		if n == nil {
			n = new(uint64)
			counts[string(v)] = n
			if held += int64(len(v)) + 64; held > queryMemory {
				return fmt.Errorf("%s has more different values than %d MB of memory holds", column, queryMemory>>20)
			}
		}
		*n++
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	type counted struct {
		text string
		null bool
		n    uint64
	}
	all := make([]counted, 0, len(counts)+1)
	if nulls > 0 {
		all = append(all, counted{null: true, n: nulls})
	}
	for text, n := range counts {
		all = append(all, counted{text: text, n: *n})
	}
	slices.SortFunc(all, func(a, b counted) int { return cmp.Or(cmp.Compare(b.n, a.n), strings.Compare(a.text, b.text)) })
	more := len(all) > int(limit)
	var out []*dbselectv1.DistinctValue
	for _, v := range all[:min(len(all), int(limit))] {
		cell := dbselectv1.Cell_builder{Text: &v.text}
		if v.null {
			cell = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}
		}
		out = append(out, dbselectv1.DistinctValue_builder{Value: cell.Build(), Count: &v.n}.Build())
	}
	return out, more, nil
}

// Each reads the whole table once, or for a sort once for each share of its rows that fits in memory.
func (t *dumpTable) Each(ctx context.Context, q filedb.Query, send func(rows []*dbselectv1.Row) error) error {
	tests, _, err := t.tests(q)
	if err != nil {
		return err
	}
	by, _, err := t.order(q.Sort)
	if err != nil {
		return err
	}
	batch := make([]*dbselectv1.Row, 0, eachBatch)
	add := func(row *dbselectv1.Row) error {
		if batch = append(batch, row); len(batch) < eachBatch {
			return nil
		}
		t.pad(batch)
		err := send(batch)
		batch = batch[:0]
		return err
	}
	if len(by) == 0 {
		err = t.each(ctx, tests, func(r *dumpfile.Rows) error { return add(t.row(r)) })
	} else {
		err = shares(ctx, t, tests, func(out []byte, r *dumpfile.Rows) []byte { return t.sortKey(out, r, by) }, t.row, func(row *dbselectv1.Row) int { return 4 * proto.Size(row) }, func(_ []byte, row *dbselectv1.Row) error { return add(row) })
	}
	if err != nil {
		return err
	}
	t.pad(batch)
	return send(batch)
}

// shares hands on a table's rows by the order of their keys, those of one key in the file's order. It holds as many of
// the least as fit in memory, and reads the table again for the next.
func shares[R any](ctx context.Context, t *dumpTable, tests []rowTest, key func(out []byte, r *dumpfile.Rows) []byte, take func(r *dumpfile.Rows) R, size func(row R) int, send func(key []byte, row R) error) error {
	type held struct {
		keyed
		row  R
		size int64
	}
	var last *keyed
	for {
		var least []held
		var memory int64
		var room []byte
		// bound is the first key left for the next share, once one is.
		var bound *keyed
		shrink := func() {
			slices.SortFunc(least, func(a, b held) int { return a.compare(b.keyed) })
			for memory > queryMemory/2 && len(least) > 1 {
				end := &least[len(least)-1]
				memory -= end.size
				bound = &keyed{key: end.key, row: end.keyed.row}
				*end = held{}
				least = least[:len(least)-1]
			}
		}
		err := t.each(ctx, tests, func(r *dumpfile.Rows) error {
			room = key(room[:0], r)
			k := keyed{key: room, row: r.Number()}
			if last != nil && k.compare(*last) <= 0 || bound != nil && k.compare(*bound) >= 0 {
				return nil
			}
			k.key = bytes.Clone(room)
			row := take(r)
			h := held{keyed: k, row: row, size: int64(size(row) + len(k.key) + 128)}
			least = append(least, h)
			if memory += h.size; memory > queryMemory {
				shrink()
			}
			return nil
		})
		if err != nil {
			return err
		}
		slices.SortFunc(least, func(a, b held) int { return a.compare(b.keyed) })
		for i := range least {
			if err := send(least[i].key, least[i].row); err != nil {
				return err
			}
		}
		if bound == nil {
			return nil
		}
		last = &keyed{key: least[len(least)-1].key, row: least[len(least)-1].keyed.row}
	}
}
