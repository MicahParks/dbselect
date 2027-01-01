package bakfile

import "slices"

// valueMost is the longest value read: past it, one value would be most of a computer's memory.
const valueMost = 512 << 20

const (
	fragmentSmall  = 0
	fragmentInner  = 2
	fragmentData   = 3
	fragmentLarge  = 5
	fragmentNull   = 8
	fragmentsMost  = 1 << 20
	fragmentsDepth = 16
)

// fragment is a place a value's bytes are at.
type fragment struct {
	page pageID
	slot int
}

// lob reads a value that is not in its row, from the fragments it is in.
type lob struct {
	store *pageStore
	what  string
	// units are the allocation units its fragments may be in.
	units [3]uint64
	seen  map[fragment]bool
	out   []byte
	null  bool
	// leaf takes the place of a piece instead of its bytes, where they are read later.
	leaf func(at fragment, size int64, last bool) error
}

// readAway reads what a row's pointer leads to, and is false for a NULL, which only the value itself may say.
func (s *pageStore) readAway(b []byte, units [3]uint64, what string) (out []byte, ok bool, err error) {
	l := &lob{store: s, what: what, units: units, seen: map[fragment]bool{}}
	defer guard(&err, func() string { return what })
	at := func(i int) fragment { return fragment{pageIDAt(b, i), u16(b, i+6)} }
	switch {
	case len(b) == 16:
		if err := l.root(at(8)); err != nil {
			return nil, false, err
		}
		return l.out, !l.null, nil
	case b[0] == 2 && len(b) == 24:
		size := int64(u32(b, 12))
		if err := l.room(size); err != nil {
			return nil, false, err
		}
		if err := l.node(at(16), size, 0, 1, false); err != nil {
			return nil, false, err
		}
		return l.out, true, nil
	case b[0] == 4 && len(b) >= 24 && len(b)%12 == 0:
		n := len(b)/12 - 1
		if err := l.room(int64(u32(b, 12*n))); err != nil {
			return nil, false, err
		}
		if err := l.links(b[12:], n, 12, int64(u32(b, 12*n)), int(b[2]), 1); err != nil {
			return nil, false, err
		}
		return l.out, true, nil
	case len(b) == 48 && u32(b, 0) == 3:
		return nil, false, unread("%s is FILESTREAM data, which the server keeps in files outside the database. Restore the backup to read it", what)
	}
	return nil, false, damaged("%s is held in a way there is not", what)
}

func (l *lob) room(size int64) error {
	if size > valueMost && l.leaf == nil {
		return unread("%s is %d MB long, more than dbSelect reads of one value", l.what, size>>20)
	}
	return nil
}

// record is a fragment, whose page must be its table's.
func (l *lob) record(at fragment) ([]byte, error) {
	if l.seen[at] || len(l.seen) == fragmentsMost {
		return nil, damaged("%s comes back to where it was", l.what)
	}
	l.seen[at] = true
	p, err := l.store.read(at.page)
	if err != nil {
		return nil, err
	}
	if p.kind() != pageTextMix && p.kind() != pageTextTree {
		return nil, damaged("%s is on page %s, which holds no such values", l.what, at.page)
	}
	if unit := p.unit(); unit == 0 || !slices.Contains(l.units[:], unit) {
		return nil, damaged("%s is on page %s, which is another table's", l.what, at.page)
	}
	if at.slot >= p.slots() || p.slot(at.slot) < pageHeader {
		return nil, damaged("%s is not where its row says, on page %s", l.what, at.page)
	}
	b := p[p.slot(at.slot):p.slotArray()]
	size := u16(b, 2)
	if b[0]>>1&7 != recordBlob || size < 14 {
		return nil, damaged("%s is not where its row says, on page %s", l.what, at.page)
	}
	return b[:size], nil
}

func (l *lob) root(at fragment) error {
	b, err := l.record(at)
	if err != nil {
		return err
	}
	switch u16(b, 12) {
	case fragmentNull:
		l.null = true
		return nil
	case fragmentSmall:
		l.out = append(l.out, b[20:20+u16(b, 14)]...)
		return nil
	case fragmentLarge:
		n := u16(b, 16)
		if n == 0 {
			return nil
		}
		size := int64(u32(b, 24+12*(n-1)))
		if err := l.room(size); err != nil {
			return err
		}
		return l.links(b[24:], n, 12, size, u16(b, 18), 1)
	}
	return damaged("%s begins with something else", l.what)
}

// links follows a node's links, each with how many bytes the value has up to its end.
func (l *lob) links(b []byte, n, step int, size int64, level, depth int) error {
	if depth > fragmentsDepth {
		return damaged("%s is in more pieces than a value is", l.what)
	}
	before := int64(0)
	for i := range n {
		link := b[i*step:]
		until := int64(u32(link, 0))
		pointer := 4
		if step == 16 {
			until, pointer = i64(link, 0), 8
		}
		if until <= before || until > size {
			return damaged("%s has pieces that do not follow each other", l.what)
		}
		if err := l.node(fragment{pageIDAt(link, pointer), u16(link, pointer+6)}, until-before, level, depth, i == n-1); err != nil {
			return err
		}
		before = until
	}
	if before != size {
		return damaged("%s is shorter than it says", l.what)
	}
	return nil
}

// node reads what a link of a node of a level names: a piece of the value, or a node of the level below. The last piece
// may hold more than is the value's, after an UPDATE made it shorter.
func (l *lob) node(at fragment, size int64, level, depth int, last bool) error {
	if level > 0 {
		b, err := l.record(at)
		if err != nil {
			return err
		}
		if kind := u16(b, 12); kind != fragmentInner || u16(b, 18) != level-1 {
			return damaged("%s has a piece of another kind than its place", l.what)
		}
		return l.links(b[20:], u16(b, 16), 16, size, level-1, depth+1)
	}
	if l.leaf != nil {
		return l.leaf(at, size, last)
	}
	b, err := l.piece(at, size, last)
	l.out = append(l.out, b...)
	return err
}

func (l *lob) piece(at fragment, size int64, last bool) ([]byte, error) {
	b, err := l.record(at)
	if err != nil {
		return nil, err
	}
	kind := u16(b, 12)
	b = b[14:]
	if kind != fragmentData || int64(len(b)) < size || int64(len(b)) > size && !last {
		return nil, damaged("%s has a piece of another length than its place", l.what)
	}
	return b[:size], nil
}
