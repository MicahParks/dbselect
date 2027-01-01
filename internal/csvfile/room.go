package csvfile

import (
	"slices"
	"sync"
)

const (
	// roomSorts is how many of the files of a Room keep a sort at once.
	roomSorts = 4
	// leastRoom is the part of a Room that a sort or a compare is given however many are under way.
	leastRoom = 16
)

// Room is the memory that files read together, as a workbook's sheets are, have for their sorts and compares: one
// alone may take what a single file's would, and each beside it a part of what is left.
type Room struct {
	size int64

	mu   sync.Mutex
	left int64
	// sorting are the files that keep a sort, the one used last at the end.
	sorting []*File
}

// NewRoom is a Room of so many bytes, 512 MB where zero.
func NewRoom(size int64) *Room {
	if size == 0 {
		size = defaultMemory
	}
	return &Room{size: size, left: size}
}

// take is what a sort or a compare that would hold want bytes may hold, until it gives them back.
func (r *Room) take(want int64) (held int64, back func()) {
	if r == nil {
		return want, func() {}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	held = max(min(want, r.left*6/10), r.size/leastRoom)
	r.left -= held
	return held, sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.left += held
	})
}

// sorts has a file keep a sort, and the one that used its own longest ago give it up.
func (r *Room) sorts(f *File) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.sorting = append(slices.DeleteFunc(r.sorting, func(o *File) bool { return o == f }), f)
	var over []*File
	if n := len(r.sorting) - roomSorts; n > 0 {
		over = slices.Clone(r.sorting[:n])
		r.sorting = slices.Delete(r.sorting, 0, n)
	}
	r.mu.Unlock()
	for _, o := range over {
		o.queries.dropSorts()
	}
}

// leaves takes a file that is closed out.
func (r *Room) leaves(f *File) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sorting = slices.DeleteFunc(r.sorting, func(o *File) bool { return o == f })
}

// dropSorts gives up the sorts kept that no caller waits for.
func (q *queries) dropSorts() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.kept = slices.DeleteFunc(q.kept, func(k *query) bool {
		if !k.sorts || k.waiting > 0 {
			return false
		}
		k.stop()
		return true
	})
}
