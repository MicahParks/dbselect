package csvfile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/progress"
)

// Query is which of a file's rows are read, and in what order.
type Query struct {
	Filters []Filter
	// Order sorts them, and rows alike in it, or all where it is empty, are in the file's order.
	Order []Order
	// Key names the query among those kept, so its next page need not filter or sort again. Two of one key are the
	// same query. One without a key is not kept.
	Key string
}

// Order sorts by a column: no value first, then numbers by their size, then text by its bytes.
type Order struct {
	Column     int
	Descending bool
}

// keptQueries is how many queries' results are kept: what a filter or a sort found, not the rows.
const keptQueries = 4

// queries are the filters and sorts done or under way. One goes on for a while after its caller gives up, so that a
// caller whose time ran out finds it further on.
type queries struct {
	ctx  context.Context
	mu   sync.Mutex
	kept []*query
}

type query struct {
	key   string
	sorts bool
	done  chan struct{}
	stop  context.CancelFunc
	share *progress.Share
	// waiting is how many callers want it.
	waiting  int
	err      error
	filtered *filtered
	sorted   *sorted
}

func (q *queries) init(ctx context.Context) { q.ctx = ctx }

// find finds a query's rows, or waits for whoever is finding them.
func (f *File) find(ctx context.Context, q Query) (*query, error) {
	qs, sorts := &f.queries, len(q.Order) > 0
	if sorts {
		f.options.Room.sorts(f)
	}
	qs.mu.Lock()
	var found *query
	if q.Key != "" {
		if i := slices.IndexFunc(qs.kept, func(k *query) bool { return k.key == q.Key && k.sorts == sorts }); i >= 0 {
			found = qs.kept[i]
			qs.kept = append(slices.Delete(qs.kept, i, i+1), found)
		}
	}
	if found == nil {
		run, stop := context.WithCancel(qs.ctx)
		found = &query{key: q.Key, sorts: sorts, done: make(chan struct{}), stop: stop, share: &progress.Share{}}
		run = progress.With(run, found.share)
		// One sort is held at a time, since it may take all the memory there is for one.
		drop := slices.IndexFunc(qs.kept, func(k *query) bool { return sorts && k.sorts && k.waiting == 0 })
		if drop < 0 && len(qs.kept) >= keptQueries {
			drop = slices.IndexFunc(qs.kept, func(k *query) bool { return k.waiting == 0 })
		}
		if drop >= 0 {
			qs.kept[drop].stop()
			qs.kept = slices.Delete(qs.kept, drop, drop+1)
		}
		qs.kept = append(qs.kept, found)
		f.running.Go(func() {
			defer close(found.done)
			defer crash.Reported(&found.err)
			if sorts {
				found.sorted, found.err = f.sort(run, q)
			} else {
				found.filtered, found.err = f.filter(run, q.Filters)
			}
		})
	}
	found.waiting++
	qs.mu.Unlock()
	progress.Of(ctx).Follow(found.share)

	var err error
	select {
	case <-found.done:
		err = found.err
	case <-ctx.Done():
		err = ctx.Err()
	}
	qs.mu.Lock()
	defer qs.mu.Unlock()
	found.waiting--
	gone := q.Key == "" || err != nil && !errors.Is(err, context.DeadlineExceeded)
	if gone && found.waiting == 0 {
		if q.Key != "" || err != nil {
			found.stop()
		}
		qs.kept = slices.DeleteFunc(qs.kept, func(k *query) bool { return k == found })
	}
	return found, err
}

// Count is how many rows a query keeps.
func (f *File) Count(ctx context.Context, q Query) (int64, error) {
	if len(q.Filters) == 0 {
		if err := f.Wait(ctx); err != nil {
			return 0, err
		}
		return f.index.rows, f.unchanged()
	}
	q.Order = nil
	found, err := f.find(ctx, q)
	if err != nil {
		return 0, err
	}
	return found.filtered.total(), nil
}

// Each hands fn every row a query keeps, in its order. It holds no more of them than a sort may, and is far quicker
// than their pages where they are sorted.
func (f *File) Each(ctx context.Context, q Query, fn func(r *Row) error) error {
	if len(q.Order) > 0 {
		if err := f.Wait(ctx); err != nil {
			return err
		}
		return f.Sorted(ctx, q.Filters, f.orderKey(q.Order), fn)
	}
	rows, err := f.Rows(ctx, 0)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := f.matcher(q.Filters)
	for rows.Next(ctx) {
		if m.match(rows.Row()) {
			if err := fn(rows.Row()); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// Select reads up to limit of a query's rows from one on, and returns how many it keeps in all: -1 where it keeps
// every row and they are not all counted yet.
func (f *File) Select(ctx context.Context, q Query, from int64, limit int, fn func(r *Row) error) (int64, error) {
	for _, o := range q.Order {
		if o.Column < 0 || o.Column >= MaxColumns {
			return 0, fmt.Errorf("the file has no column %d to sort by", o.Column)
		}
	}
	if f.content != nil {
		fn = bounded(fn)
	}
	if len(q.Filters) == 0 && len(q.Order) == 0 {
		if err := f.Page(ctx, from, limit, fn); err != nil {
			return 0, err
		}
		if s := f.Stats(); s.Done {
			return s.Rows, nil
		}
		return -1, nil
	}
	found, err := f.find(ctx, q)
	if err != nil {
		return 0, err
	}
	if found.sorted != nil {
		return found.sorted.total, f.sortedPage(ctx, found.sorted, from, limit, fn)
	}
	k := found.filtered
	m, b := f.matcher(q.Filters), f.newBuffer()
	i := max(0, sort.Search(len(k.before), func(i int) bool { return k.before[i] > from })-1)
	for left := limit; left > 0 && i < len(k.before)-1; i++ {
		if k.before[i] == k.before[i+1] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		at := k.before[i]
		_, err := f.matching(b, m, i, func(r *Row) error {
			if at++; at <= from || left == 0 {
				return nil
			}
			left--
			return fn(r)
		})
		if err != nil {
			return 0, err
		}
	}
	return k.total(), f.unchanged()
}

// selectedBytes is what the values of one Select may take.
const selectedBytes = 256 << 20

var errSelected = fmt.Errorf("these rows hold more than %d MB: read fewer at a time", selectedBytes>>20)

// bounded holds the rows given to fn to selectedBytes. Values that rows share take no place in the file, so a small
// one could otherwise fill the memory.
func bounded(fn func(r *Row) error) func(r *Row) error {
	held := 0
	return func(r *Row) error {
		for _, i := range r.b.cells.set {
			held += len(r.b.cells.cells[i].Text)
		}
		if held > selectedBytes {
			return errSelected
		}
		return fn(r)
	}
}
