package bakfile

import (
	"cmp"
	"container/list"
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MicahParks/dbselect/internal/crash"
)

const (
	pageSize   = 8192
	pageHeader = 96
	extentSize = 8 * pageSize
	// gamPages is how many pages an allocation map tells of, and pfsPages how many a page of their states does.
	gamPages   = 511232
	pfsPages   = 8088
	bitmapSize = 7988
)

// The kinds of page.
const (
	pageData     = 1
	pageIndex    = 2
	pageTextMix  = 3
	pageTextTree = 4
	pageGAM      = 8
	pageIAM      = 10
	pagePFS      = 11
	pageBoot     = 13
	pageFile     = 15
	pagePad      = 101
	// pageBootAt is the page of the first file that describes the database.
	pageBootAt = 9
)

// pageID is a page's place in the database.
type pageID struct {
	file uint16
	page uint32
}

func (p pageID) String() string { return fmt.Sprintf("%d:%d", p.file, p.page) }

func (p pageID) zero() bool { return p == pageID{} }

func pageIDAt(b []byte, at int) pageID { return pageID{uint16(u16(b, at+4)), u32(b, at)} }

// page is a page's 8 KB.
type page []byte

func (p page) kind() byte       { return p[1] }
func (p page) level() byte      { return p[3] }
func (p page) next() pageID     { return pageIDAt(p, 16) }
func (p page) slots() int       { return u16(p, 22) }
func (p page) id() pageID       { return pageIDAt(p, 32) }
func (p page) lsn() LSN         { return lsnAt(p, 40) }
func (p page) unit() uint64     { return uint64(u16(p, 6))<<48 | uint64(u32(p, 24))<<16 }
func (p page) slot(i int) int   { return u16(p, pageSize-2-2*i) }
func (p page) slotArray() int   { return pageSize - 2*p.slots() }
func (p page) compressed() bool { return p[2]&0x80 != 0 }

// segment is a run of extents that stand one after another in a backup file.
type segment struct {
	part *part
	at   int64
	// count is how many extents it has, the last maybe not whole.
	count int64
	size  int64
}

const (
	// extentsRun is how many extents' places are kept together. A backup may have one of each run alone, so they are few.
	extentsRun = 64
	// keptMaps is how many pages of the allocation maps are kept: 64 MB of them, for some 500 GB of the database.
	keptMaps  = 8192
	placeBits = 40
	// cachedExtents is how many extents are kept as they were last read: 64 MB.
	cachedExtents = 1024
)

type runKey struct {
	file uint16
	run  uint32
}

// pageStore finds a database's pages in the files of its backup. Where one is there twice, the later copy is the page:
// a full backup writes again what changed while it ran, and a differential is laid over its full.
type pageStore struct {
	segments []segment
	// places are where each extent is: its segment and its place in it, and 0 for none.
	places map[runKey]*[extentsRun]int64
	// deks open the pages of a database that is encrypted, in a backup that is not a container: its key, and the one
	// before it where that is still in use. locked is why there is none, and marked the mark of the pages opened.
	deks   []*blockKey
	locked error
	marked atomic.Uint32
	// cut is a backup that ends early.
	cut bool
	// copies is how many pages the backup has, and listed how many the tables' lists of their own name.
	copies, listed atomic.Int64

	mu     sync.Mutex
	cached map[int64]*list.Element
	order  list.List

	allocation sync.Mutex
	maps       map[pageID][]byte
}

type cachedExtent struct {
	place int64
	ready chan struct{}
	bytes []byte
	wrong [8]fault
	err   error
}

func newPageStore() *pageStore {
	return &pageStore{places: map[runKey]*[extentsRun]int64{}, cached: map[int64]*list.Element{}, maps: map[pageID][]byte{}}
}

// noPage is a page the backup has no copy of.
func (s *pageStore) noPage(id pageID) error {
	if s.cut {
		return &CutError{"the backup is cut short, and page " + id.String() + " of the database is past its end"}
	}
	return damaged("page %s of the database is in use, and is not in it", id)
}

// add indexes the extents of a pass over the later ones before it.
func (s *pageStore) add(ctx context.Context, p *part, spans []span) error {
	for _, held := range spans {
		seg := segment{part: p, at: held.at, size: held.size, count: (held.size + extentSize - 1) / extentSize}
		if len(s.segments) == 1<<20 || seg.count >= 1<<placeBits {
			return damaged("it has more parts than a backup has")
		}
		s.segments = append(s.segments, seg)
		s.copies.Add(seg.size / pageSize)
		found := make([]runKeyed, seg.count)
		group, ctx := crash.WithContext(ctx)
		group.SetLimit(runtime.GOMAXPROCS(0))
		const share = 512
		for from := int64(0); from < seg.count; from += share {
			group.Go(func() (err error) {
				defer guard(&err, func() string { return "a page's header" })
				if err := ctx.Err(); err != nil {
					return err
				}
				return s.identify(seg, from, found[from:min(from+share, seg.count)])
			})
		}
		if err := group.Wait(); err != nil {
			return err
		}
		for i, f := range found {
			if !f.found {
				continue
			}
			run := s.places[f.runKey]
			if run == nil {
				run = new([extentsRun]int64)
				s.places[f.runKey] = run
			}
			run[f.at] = int64(len(s.segments))<<placeBits | int64(i)
		}
	}
	return nil
}

type runKeyed struct {
	runKey
	at    uint32
	found bool
}

// identify finds which extents a run of a segment is, each by the first of its pages that says what it is.
func (s *pageStore) identify(seg segment, from int64, found []runKeyed) error {
	block := 0
	chain, hints := seg.part.chain, seg.part.hints
	if chain != nil {
		block, _ = slices.BinarySearch(chain.logical, seg.at+from*extentSize)
	}
	head := make([]byte, pageHeader)
	for i := range found {
		at := seg.at + (from+int64(i))*extentSize
		for n := range int64(8) {
			if (from+int64(i))*extentSize+(n+1)*pageSize > seg.size {
				break
			}
			var id pageID
			var kind byte
			if chain != nil {
				for block < len(chain.logical) && chain.logical[block] < at+n*pageSize {
					block++
				}
			}
			if chain != nil && block < len(hints) && chain.logical[block] == at+n*pageSize {
				id, kind = pageID{hints[block].file, hints[block].page}, hints[block].kind
			} else {
				if _, err := seg.part.reader.ReadAt(head, at+n*pageSize); err != nil {
					return err
				}
				if head[0] == 1 {
					id, kind = page(head).id(), page(head).kind()
				}
			}
			if kind == 0 || kind == pagePad || id.file == 0 {
				continue
			}
			if int64(id.page%8) != n {
				return damaged("page %s stands where another should", id)
			}
			extent := id.page / 8
			found[i] = runKeyed{runKey{id.file, extent / extentsRun}, extent % extentsRun, true}
			break
		}
	}
	return nil
}

// has reports a page whose extent the backup has a copy of.
func (s *pageStore) has(id pageID) bool {
	run := s.places[runKey{id.file, id.page / 8 / extentsRun}]
	return run != nil && run[id.page/8%extentsRun] != 0
}

// list counts pages that a table's list keeps. Each is one table's, so there are no more than the backup has.
func (s *pageStore) list(pages int) error {
	if s.listed.Add(int64(pages)) > s.copies.Load()+1<<16 {
		s.listed.Add(-int64(pages))
		return damaged("its tables' maps name more pages than it has")
	}
	return nil
}

// extent is the eight pages of an extent, as they are in the backup, and nil where it has none of them. The bytes are
// shared, and never written to.
func (s *pageStore) extent(file uint16, extent uint32) (*cachedExtent, error) {
	run := s.places[runKey{file, extent / extentsRun}]
	if run == nil || run[extent%extentsRun] == 0 {
		return nil, nil
	}
	place := run[extent%extentsRun]
	s.mu.Lock()
	if e, ok := s.cached[place]; ok {
		s.order.MoveToFront(e)
		s.mu.Unlock()
		held := e.Value.(*cachedExtent)
		<-held.ready
		return held, held.err
	}
	held := &cachedExtent{place: place, ready: make(chan struct{})}
	s.cached[place] = s.order.PushFront(held)
	if s.order.Len() > cachedExtents {
		last := s.order.Back()
		delete(s.cached, last.Value.(*cachedExtent).place)
		s.order.Remove(last)
	}
	s.mu.Unlock()
	held.err = s.load(held)
	close(held.ready)
	if held.err != nil {
		s.mu.Lock()
		if e, ok := s.cached[place]; ok && e.Value == held {
			delete(s.cached, place)
			s.order.Remove(e)
		}
		s.mu.Unlock()
	}
	return held, held.err
}

func (s *pageStore) load(held *cachedExtent) (err error) {
	// Whoever waits for the extent hears of it.
	defer crash.Reported(&err)
	place := held.place
	seg := s.segments[place>>placeBits-1]
	from := (place & (1<<placeBits - 1)) * extentSize
	b := make([]byte, min(extentSize, seg.size-from))
	if _, err := seg.part.reader.ReadAt(b, seg.at+from); err != nil {
		return err
	}
	held.bytes = b[:len(b)/pageSize*pageSize]
	for i := range len(held.bytes) / pageSize {
		held.wrong[i] = s.settle(held.bytes[i*pageSize:][:pageSize])
	}
	return nil
}

// read is a page of the database.
func (s *pageStore) read(id pageID) (page, error) {
	held, err := s.extent(id.file, id.page/8)
	if err != nil {
		return nil, err
	}
	if held == nil {
		return nil, s.noPage(id)
	}
	b, at := held.bytes, int(id.page%8)*pageSize
	if at+pageSize > len(b) || b[at] != 1 {
		return nil, s.noPage(id)
	}
	p := page(b[at : at+pageSize : at+pageSize])
	if p.id() != id {
		return nil, damaged("page %s says it is page %s", id, p.id())
	}
	if p.kind() == pagePad {
		return nil, s.noPage(id)
	}
	if f := held.wrong[id.page%8]; f != 0 {
		return nil, s.faulty(f, id)
	}
	if p.slots()*2+pageHeader > pageSize {
		return nil, damaged("page %s has more rows than a page holds", id)
	}
	return p, nil
}

// typed is a page of one kind.
func (s *pageStore) typed(id pageID, kind byte) (page, error) {
	p, err := s.read(id)
	if err == nil && p.kind() != kind {
		err = damaged("page %s is of kind %d, not %d", id, p.kind(), kind)
	}
	return p, err
}

// mapPage is the bitmap of an allocation map's page, kept: each is one of some hundreds of megabytes of the database.
func (s *pageStore) mapPage(id pageID, kind byte, size int) ([]byte, error) {
	s.allocation.Lock()
	b, ok := s.maps[id]
	s.allocation.Unlock()
	if ok {
		return b, nil
	}
	p, err := s.typed(id, kind)
	if err != nil {
		return nil, err
	}
	slot := 0
	if kind == pageGAM {
		slot = 1
	}
	at := p.slot(slot)
	if at < pageHeader || at+4+size > pageSize {
		return nil, damaged("the allocation map on page %s is not whole", id)
	}
	b = slices.Clone(p[at+4 : at+4+size])
	s.allocation.Lock()
	defer s.allocation.Unlock()
	if len(s.maps) >= keptMaps {
		clear(s.maps)
	}
	s.maps[id] = b
	return b, nil
}

// mapsOf are the two pages that say whether a page is in use: the map of its extent, and the one of its state.
func mapsOf(id pageID) (gam, pfs pageID) {
	return pageID{id.file, max(id.page/gamPages*gamPages, 2)}, pageID{id.file, max(id.page/pfsPages*pfsPages, 1)}
}

// live reports a page the database uses. A backup has more: what was once a table's, and is no longer.
func (s *pageStore) live(id pageID) (bool, error) {
	gam, pfs := mapsOf(id)
	b, err := s.mapPage(gam, pageGAM, bitmapSize)
	if err != nil {
		return false, err
	}
	if extent := id.page % gamPages / 8; b[extent/8]>>(extent%8)&1 != 0 {
		return false, nil
	}
	states, err := s.mapPage(pfs, pagePFS, pfsPages)
	if err != nil {
		return false, err
	}
	return states[id.page%pfsPages]&0x40 != 0, nil
}

// unitPages are the pages of an allocation unit, by its own maps: each the page it is on, by the first page it is of.
type unitPages struct {
	singles []pageID
	maps    []unitMap
}

type unitMap struct{ of, on pageID }

// pagesOf follows a unit's chain of maps. unit is the unit's id as its pages have it.
func (s *pageStore) pagesOf(first pageID, unit uint64) (out unitPages, err error) {
	defer guard(&err, func() string { return "a table's map of its pages" })
	seen := map[pageID]bool{}
	mapped := map[pageID]bool{}
	for at := first; !at.zero(); {
		if seen[at] {
			return out, damaged("a table's map of its pages comes back to page %s", at)
		}
		seen[at] = true
		if ok, err := s.live(at); err != nil {
			return out, err
		} else if !ok {
			return out, damaged("a table's map of its pages is on page %s, which the database does not use", at)
		}
		p, err := s.typed(at, pageIAM)
		if err != nil {
			return out, err
		}
		if p.unit() != unit || p.slots() < 2 {
			return out, damaged("the map on page %s is another table's", at)
		}
		head, bits := p.slot(0), p.slot(1)
		start := pageIDAt(p, head+40)
		if start.page%gamPages != 0 || start.file == 0 || mapped[start] {
			return out, damaged("the map on page %s is of no part of a file", at)
		}
		mapped[start] = true
		if len(seen) == 1 {
			for i := range 8 {
				if single := pageIDAt(p, head+46+6*i); !single.zero() {
					out.singles = append(out.singles, single)
				}
			}
		}
		if bits < pageHeader || bits+4+bitmapSize > pageSize {
			return out, damaged("the map on page %s is not whole", at)
		}
		out.maps = append(out.maps, unitMap{start, at})
		at = p.next()
	}
	slices.SortFunc(out.maps, func(a, b unitMap) int {
		return cmp.Or(cmp.Compare(a.of.file, b.of.file), cmp.Compare(a.of.page, b.of.page))
	})
	return out, nil
}

// reserved is a page the file keeps its own maps on, which are inside extents that are a table's.
func reserved(page uint32) bool {
	switch page % gamPages {
	case 0, 1, 6, 7:
		return true
	}
	return page < 8 || page%pfsPages == 0
}

// each calls with every page of a unit that is in use, by its place in the database.
func (s *pageStore) each(ctx context.Context, pages unitPages, call func(id pageID) error) error {
	visit := func(id pageID) error {
		if reserved(id.page) {
			return nil
		}
		ok, err := s.live(id)
		if err != nil || !ok {
			return err
		}
		return call(id)
	}
	for _, id := range pages.singles {
		if err := visit(id); err != nil {
			return err
		}
	}
	for _, m := range pages.maps {
		p, err := s.typed(m.on, pageIAM)
		if err != nil {
			return err
		}
		b := p[p.slot(1)+4:][:bitmapSize]
		for i := range uint32(gamPages / 8) {
			if i%4096 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if b[i/8]>>(i%8)&1 == 0 {
				continue
			}
			for n := range uint32(8) {
				if err := visit(pageID{m.of.file, m.of.page + i*8 + n}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
