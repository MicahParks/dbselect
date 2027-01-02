package filedb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/progress"
)

// unasked is how long a run goes on that nobody waits for. A caller whose time ran out asks again at once.
var unasked = 20 * time.Second

// answer is what a run found of a table's rows.
type answer struct {
	rows  []*dbselectv1.Row
	count *dbselectv1.RowCount
	n     uint64
}

// runs are the reads of tables under way. A filter or a sort of a large file outlives the time one request has, so it
// goes on, and the request made again finds it where it is.
type runs struct {
	ctx     context.Context
	stop    context.CancelFunc
	running crash.WaitGroup
	mu      sync.Mutex
	all     []*reading
}

type reading struct {
	schema, table, key string
	share              *progress.Share
	done               chan struct{}
	stop               context.CancelFunc
	waiting            int
	// left counts the times nobody was waiting any more, by which a timer knows its own.
	left   int
	answer answer
	err    error
}

func (r *runs) init() { r.ctx, r.stop = context.WithCancel(context.Background()) }

func (r *runs) close() {
	r.stop()
	r.running.Wait()
}

// keyOf tells a request from every other.
func keyOf(what, condition string, filters []*dbselectv1.ColumnFilter, sort []*dbselectv1.SortKey, offset uint64, limit uint32) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d %d %q", what, offset, limit, condition)
	for _, f := range filters {
		fmt.Fprintf(&b, "\x00%q %d %q %q %q %q", f.GetColumn(), f.WhichMatch(), f.GetContains(), f.GetEquals(), f.GetIn().GetValues(), []string{
			f.GetNumberRange().GetMin(), f.GetNumberRange().GetMax(), f.GetDateRange().GetFrom(), f.GetDateRange().GetTo(), fmt.Sprint(f.GetIn().GetIncludeNull()),
		})
	}
	for _, s := range sort {
		fmt.Fprintf(&b, "\x01%q %v", s.GetColumn(), s.GetDescending())
	}
	return b.String()
}

// do answers a request by the run of its key, begun where there is none.
func (r *runs) do(ctx context.Context, t Table, key string, read func(ctx context.Context) (answer, error)) (answer, error) {
	schema, table := schemaOf(t), t.Name()
	r.mu.Lock()
	i := slices.IndexFunc(r.all, func(o *reading) bool { return o.schema == schema && o.table == table && o.key == key })
	var one *reading
	if i >= 0 {
		one = r.all[i]
	} else {
		running, stop := context.WithCancel(r.ctx)
		one = &reading{schema: schema, table: table, key: key, share: &progress.Share{}, done: make(chan struct{}), stop: stop}
		r.all = append(r.all, one)
		r.running.Go(func() {
			defer stop()
			defer close(one.done)
			defer crash.Reported(&one.err)
			one.answer, one.err = read(progress.With(running, one.share))
		})
	}
	one.waiting++
	r.mu.Unlock()

	var err error
	select {
	case <-one.done:
		err = one.err
	case <-ctx.Done():
		err = ctx.Err()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if one.waiting--; one.waiting > 0 {
		return one.answerOr(err)
	}
	if errors.Is(err, context.DeadlineExceeded) && !one.ended() {
		one.left++
		left := one.left
		time.AfterFunc(unasked, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if one.waiting == 0 && one.left == left {
				r.drop(one)
			}
		})
		return answer{}, err
	}
	r.drop(one)
	return one.answerOr(err)
}

// ended reports a run that is over.
func (o *reading) ended() bool {
	select {
	case <-o.done:
		return true
	default:
		return false
	}
}

func (o *reading) answerOr(err error) (answer, error) {
	if err != nil {
		return answer{}, err
	}
	return o.answer, nil
}

// drop stops a run and forgets it.
func (r *runs) drop(one *reading) {
	one.stop()
	r.all = slices.DeleteFunc(r.all, func(o *reading) bool { return o == one })
}

// RowsProgress is how much is done of the reads of a table's rows under way, of the one that is least far, from 0 to 1, and whether there is one.
func (d *DB) RowsProgress(schema, name string) (float64, bool) {
	d.runs.mu.Lock()
	defer d.runs.mu.Unlock()
	least, any := 1.0, false
	for _, o := range d.runs.all {
		if o.schema == schema && o.table == name && !o.ended() {
			least, any = min(least, o.share.Done()), true
		}
	}
	return least, any
}
