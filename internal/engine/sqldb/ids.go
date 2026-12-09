package sqldb

import "sync"

// IDs are the server's ids of what a database's connections hold, which its activity view marks as its own: the
// connections it holds open, or the statements they run. The zero value holds none.
type IDs[K comparable] struct {
	mu  sync.Mutex
	set map[K]struct{}
}

func (i *IDs[K]) Add(id K) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.set == nil {
		i.set = make(map[K]struct{})
	}
	i.set[id] = struct{}{}
}

func (i *IDs[K]) Remove(id K) {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.set, id)
}

func (i *IDs[K]) Has(id K) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	_, ok := i.set[id]
	return ok
}
