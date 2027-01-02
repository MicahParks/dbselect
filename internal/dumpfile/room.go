package dumpfile

import "sync"

// mostPoints is how much memory the points of a dump may take, all its tables' together, and mostRooms those of every
// dump that is open. Past either, every second is let go of.
var (
	mostPoints int64 = 64 << 20
	mostRooms  int64 = 256 << 20
)

// rooms are those of the dumps that are open. One lock is over them all, as one's points may be let go of for
// another's: it is taken a few times for a page, and once for some MB of text.
var rooms struct {
	sync.Mutex
	held int64
	all  map[*room]bool
}

// room is the memory that the points of a dump share. All of it is under the lock of rooms.
type room struct {
	held    int64
	scale   int64
	streams []*points
	closed  bool
}

func newRoom() *room { return &room{scale: 1} }

// take counts what the points have come to hold, or have let go of.
func (m *room) take(n int64) {
	if m.closed {
		return
	}
	if rooms.all == nil {
		rooms.all = map[*room]bool{}
	}
	rooms.all[m] = true
	m.held += n
	rooms.held += n
}

// thin lets go of every second point until there is room for the rest.
func (m *room) thin() {
	for m.held > mostPoints && len(m.streams) > 0 {
		m.halve()
	}
	for rooms.held > mostRooms {
		var most *room
		for r := range rooms.all {
			if len(r.streams) > 0 && (most == nil || r.held > most.held) {
				most = r
			}
		}
		if most == nil {
			return
		}
		most.halve()
	}
}

func (m *room) halve() {
	m.scale *= 2
	held := int64(0)
	streams := m.streams[:0]
	for _, s := range m.streams {
		kept := s.list[:0]
		for i, pt := range s.list {
			if i%2 == 1 {
				kept = append(kept, pt)
				held += pt.cost()
			}
		}
		clear(s.list[len(kept):])
		if s.list = kept; len(kept) > 0 {
			streams = append(streams, s)
		}
	}
	clear(m.streams[len(streams):])
	m.streams = streams
	m.take(held - m.held)
}

// close lets go of every point, and keeps none from then on.
func (m *room) close() {
	rooms.Lock()
	defer rooms.Unlock()
	m.take(-m.held)
	for _, s := range m.streams {
		s.list = nil
	}
	m.streams, m.closed = nil, true
	delete(rooms.all, m)
}
