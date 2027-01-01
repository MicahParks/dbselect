package accessfile

import (
	"container/list"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
)

const (
	// blockPages is how many pages are read together.
	blockPages = 16
	// cachedBytes is what the pages read last may take.
	cachedBytes = 32 << 20
)

// ChangedError is a file that is not as it was when it was opened: nothing read from it since can be trusted.
type ChangedError struct{ How string }

func (e *ChangedError) Error() string { return "the file " + e.How + " since it was opened" }

// pages are a file's, the last ones read kept.
type pages struct {
	path string
	file interface {
		io.ReaderAt
		io.Closer
	}
	info fs.FileInfo
	size int
	// count is how many whole pages there are.
	count uint32
	// decrypt makes a page plain in place, nil where they are.
	decrypt func(page []byte, number uint32) error

	mu     sync.Mutex
	blocks map[uint32]*list.Element
	recent *list.List
}

type block struct {
	number uint32
	once   sync.Once
	bytes  []byte
	err    error
}

func newPages(path string, file *os.File, info fs.FileInfo, size int) *pages {
	return &pages{path: path, file: file, info: info, size: size, count: uint32(min(info.Size()/int64(size), 1<<24)), blocks: map[uint32]*list.Element{}, recent: list.New()}
}

// page is one page's bytes, which nothing changes and which stay valid.
func (p *pages) page(number uint32) ([]byte, error) {
	if number >= p.count {
		return nil, damaged("it names page %d and has %d", number, p.count)
	}
	key := number / blockPages
	p.mu.Lock()
	e, ok := p.blocks[key]
	if ok {
		p.recent.MoveToFront(e)
	} else {
		e = p.recent.PushFront(&block{number: key})
		p.blocks[key] = e
		if p.recent.Len() > cachedBytes/(blockPages*p.size) {
			last := p.recent.Back()
			delete(p.blocks, last.Value.(*block).number)
			p.recent.Remove(last)
		}
	}
	p.mu.Unlock()
	b := e.Value.(*block)
	b.once.Do(func() { b.bytes, b.err = p.read(key) })
	if b.err != nil {
		return nil, b.err
	}
	at := int(number%blockPages) * p.size
	return b.bytes[at : at+p.size : at+p.size], nil
}

func (p *pages) read(key uint32) ([]byte, error) {
	first := key * blockPages
	n := min(p.count-first, blockPages)
	out := make([]byte, int(n)*p.size)
	if _, err := p.file.ReadAt(out, int64(first)*int64(p.size)); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &ChangedError{How: "was cut short"}
		}
		return nil, err
	}
	for i := range n {
		page := out[int(i)*p.size : int(i+1)*p.size]
		if first+i == 0 {
			unmask(page)
		} else if p.decrypt != nil {
			if err := p.decrypt(page, first+i); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// typed is a page that has to be of a kind.
func (p *pages) typed(number uint32, kind byte, what string) ([]byte, error) {
	page, err := p.page(number)
	if err != nil {
		return nil, err
	}
	if page[0] != kind {
		return nil, damaged("page %d is not %s", number, what)
	}
	return page, nil
}

// changed is a ChangedError where the file is no longer what was opened.
func (p *pages) changed() error {
	now, err := os.Stat(p.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &ChangedError{How: "was deleted"}
	case err != nil:
		return err
	case !os.SameFile(now, p.info):
		return &ChangedError{How: "was replaced"}
	case now.Size() != p.info.Size(), !now.ModTime().Equal(p.info.ModTime()):
		return &ChangedError{How: "was changed"}
	}
	return nil
}

// row is a row's bytes on a data page, with whether it is deleted or only says where the row went.
func (l *layout) row(page []byte, number int) (row []byte, gone, moved bool, err error) {
	if page[0] != pageData || number >= u16(page, l.rowsOnPage) || l.rowStart+2*number+2 > len(page) {
		return nil, false, false, damaged("it names a row that is not there")
	}
	start := u16(page, l.rowStart+2*number)
	end := len(page)
	if number > 0 {
		end = u16(page, l.rowStart+2*number-2) & rowPlace
	}
	gone, moved = start&rowDeleted != 0, start&rowMoved != 0
	if start &= rowPlace; start > end || end > len(page) {
		return nil, gone, moved, damaged("a row begins after its end")
	}
	return page[start:end:end], gone, moved, nil
}

const (
	rowPlace   = 0x1fff
	rowMoved   = 0x4000
	rowDeleted = 0x8000
)

func u16(b []byte, at int) int { return int(b[at]) | int(b[at+1])<<8 }

func u32(b []byte, at int) uint32 {
	return uint32(b[at]) | uint32(b[at+1])<<8 | uint32(b[at+2])<<16 | uint32(b[at+3])<<24
}

// rowAt is a row by its place, which is not moved from there.
func (f *File) rowAt(page uint32, row int) ([]byte, error) {
	p, err := f.pages.page(page)
	if err != nil {
		return nil, err
	}
	b, _, _, err := f.layout.row(p, row)
	return b, err
}

// usage is the pages a usage map names, in their order.
func (f *File) usage(page uint32, row int) ([]uint32, error) {
	b, err := f.rowAt(page, row)
	if err != nil {
		return nil, err
	}
	if len(b) < 1 {
		return nil, damaged("a list of pages is empty")
	}
	var out []uint32
	add := func(bits []byte, from uint32) error {
		for i, b := range bits {
			for bit := range 8 {
				if b&(1<<bit) == 0 {
					continue
				}
				n := from + uint32(i*8+bit)
				if n >= f.pages.count {
					return damaged("it names page %d and has %d", n, f.pages.count)
				}
				out = append(out, n)
			}
		}
		return nil
	}
	switch b[0] {
	case 0:
		if len(b) < 5 {
			return nil, damaged("a list of pages ends early")
		}
		return out, add(b[5:], u32(b, 1))
	case 1:
		each := uint32(f.pages.size-4) * 8
		seen := map[uint32]bool{}
		for i := range uint32(len(b)-1) / 4 {
			at := u32(b, int(1+i*4))
			if at == 0 {
				continue
			}
			if seen[at] {
				return nil, damaged("a list of pages repeats itself")
			}
			seen[at] = true
			list, err := f.pages.typed(at, pageUsage, "the list of pages it should be")
			if err != nil {
				return nil, err
			}
			if err := add(list[4:], i*each); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, damaged("a list of pages is of an unknown kind")
}

// forget drops the pages kept, the first of which are read again.
func (p *pages) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.blocks)
	p.recent.Init()
}
