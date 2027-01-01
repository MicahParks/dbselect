// Package compoundfile reads Microsoft's older container, in which an .xls workbook and an encrypted newer one are
// streams among others: [MS-CFB]. A stream is a chain of sectors, and a small one a chain of small sectors inside a
// stream of their own.
package compoundfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// Magic is what such a file begins with.
var Magic = []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1")

var (
	// ErrCorrupt is a file whose chains lead nowhere, or round.
	ErrCorrupt = errors.New("it is damaged: what it holds does not fit together")
	// ErrNone is a stream that a file does not have.
	ErrNone = errors.New("it has no such stream")
)

// File is an open container.
type File struct {
	file          io.ReaderAt
	size          int64
	sector, small int64
	// cutoff is the length below which a stream is a small one.
	cutoff      int64
	next, short []uint32
	entries     []entry
}

type entry struct {
	name  string
	kind  byte
	first uint32
	size  int64
	// left and right are the entries beside it in its folder, and child one of those inside it.
	left, right, child uint32
}

// extent is a run of bytes of a stream that are together in the file: from is their place in the stream, at in the
// file.
type extent struct{ from, at, length int64 }

const (
	// lastSector and up are no sector: the end of a chain, a free one, one of the table's own.
	lastSector = 0xFFFFFFFA
	// mostSectors bounds the table held in memory, which is of a file of 128 GB at 4096 bytes a sector.
	mostSectors = 32 << 20
	// mostEntries is far more than an Office file has.
	mostEntries = 64 << 10
	entrySize   = 128

	// streamKind is an entry's that is a stream, and no folder.
	streamKind = 2
)

// Open reads what a container holds.
func Open(file io.ReaderAt, size int64) (*File, error) {
	head := make([]byte, 512)
	if _, err := file.ReadAt(head, 0); err != nil {
		return nil, ErrCorrupt
	}
	u16 := func(at int) int64 { return int64(binary.LittleEndian.Uint16(head[at:])) }
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(head[at:]) }
	if u16(30) != 9 && u16(30) != 12 || u16(32) != 6 {
		return nil, ErrCorrupt
	}
	c := &File{file: file, size: size, sector: 1 << u16(30), small: 1 << u16(32), cutoff: int64(u32(56))}
	if size/c.sector > mostSectors {
		return nil, fmt.Errorf("it is larger than %d GB", int64(mostSectors)*c.sector>>30)
	}
	// The table of sectors is itself in sectors, whose list begins in the header.
	var table []uint32
	for i := range 109 {
		table = append(table, u32(76+4*i))
	}
	for at, seen := u32(68), int64(0); at < lastSector; seen++ {
		list, err := c.words(at)
		if err != nil || seen > size/c.sector {
			return nil, ErrCorrupt
		}
		table, at = append(table, list[:len(list)-1]...), list[len(list)-1]
	}
	for _, at := range table {
		if at >= lastSector {
			continue
		}
		list, err := c.words(at)
		if err != nil || int64(len(c.next)) > size/c.sector+c.sector {
			return nil, ErrCorrupt
		}
		c.next = append(c.next, list...)
	}
	if err := c.folder(u32(48)); err != nil {
		return nil, err
	}
	shorts, err := c.chain(u32(60), -1)
	if err != nil {
		return nil, err
	}
	for _, x := range shorts {
		list := make([]byte, x.length)
		if _, err := file.ReadAt(list, x.at); err != nil && err != io.EOF {
			return nil, ErrCorrupt
		}
		for i := 0; i+4 <= len(list); i += 4 {
			c.short = append(c.short, binary.LittleEndian.Uint32(list[i:]))
		}
	}
	return c, nil
}

// folder reads the entries of every folder, which are in one list.
func (c *File) folder(at uint32) error {
	list, err := c.chain(at, -1)
	if err != nil {
		return err
	}
	raw := make([]byte, entrySize)
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(raw[at:]) }
	for i := range int64(mostEntries) {
		if _, err := (&reader{c.file, list}).ReadAt(raw, i*entrySize); err != nil {
			break
		}
		e := entry{kind: raw[66], left: u32(68), right: u32(72), child: u32(76), first: u32(116), size: int64(binary.LittleEndian.Uint64(raw[120:]))}
		if c.sector == 512 {
			// The upper half of a length is not to be trusted here.
			e.size &= 0xFFFFFFFF
		}
		var name []uint16
		for j := 0; j < min(int(binary.LittleEndian.Uint16(raw[64:])), 64)-2; j += 2 {
			name = append(name, binary.LittleEndian.Uint16(raw[j:]))
		}
		e.name = string(utf16.Decode(name))
		c.entries = append(c.entries, e)
	}
	if len(c.entries) == 0 {
		return ErrCorrupt
	}
	return nil
}

// words are a sector's numbers.
func (c *File) words(at uint32) ([]uint32, error) {
	raw := make([]byte, c.sector)
	if _, err := c.file.ReadAt(raw, (int64(at)+1)*c.sector); err != nil {
		return nil, err
	}
	out := make([]uint32, len(raw)/4)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(raw[4*i:])
	}
	return out, nil
}

// chain is where the sectors from one on are, to the chain's end, or to a length where one is given.
func (c *File) chain(at uint32, length int64) ([]extent, error) {
	var out []extent
	total := int64(0)
	// seen has a bit for each sector: one that comes twice is a ring.
	seen := make([]uint64, (len(c.next)+63)/64)
	for at < lastSector && (length < 0 || total < length) {
		if int64(at) >= int64(len(c.next)) || seen[at/64]&(1<<(at%64)) != 0 {
			return nil, ErrCorrupt
		}
		seen[at/64] |= 1 << (at % 64)
		place := (int64(at) + 1) * c.sector
		if last := len(out) - 1; last >= 0 && out[last].at+out[last].length == place {
			out[last].length += c.sector
		} else {
			out = append(out, extent{from: total, at: place, length: c.sector})
		}
		total, at = total+c.sector, c.next[at]
	}
	if total < length {
		return nil, ErrCorrupt
	}
	return out, nil
}

// Stream is where a stream is in its file.
type Stream struct {
	Size int64
	at   []extent
}

// Over is the stream, by a handle on its file.
func (s *Stream) Over(file io.ReaderAt) io.ReaderAt { return &reader{file, s.at} }

// Stream finds a stream of the outermost folder by its name, in any case of its letters. One inside another folder is
// another document's, put into this one.
func (c *File) Stream(name string) (*Stream, error) {
	root := &c.entries[0]
	seen := make([]bool, len(c.entries))
	beside := []uint32{root.child}
	for len(beside) > 0 {
		at := beside[len(beside)-1]
		if beside = beside[:len(beside)-1]; int64(at) >= int64(len(c.entries)) || seen[at] {
			continue
		}
		seen[at] = true
		e := &c.entries[at]
		if e.kind == streamKind && strings.EqualFold(e.name, name) {
			return c.stream(e)
		}
		beside = append(beside, e.left, e.right)
	}
	return nil, ErrNone
}

func (c *File) stream(e *entry) (*Stream, error) {
	if e.size < 0 || e.size > c.size {
		return nil, ErrCorrupt
	}
	if e.size >= c.cutoff {
		at, err := c.chain(e.first, e.size)
		return &Stream{Size: e.size, at: at}, err
	}
	inside, err := c.chain(c.entries[0].first, -1)
	if err != nil {
		return nil, err
	}
	out := &Stream{Size: e.size}
	at := e.first
	for total := int64(0); total < e.size; total += c.small {
		if int64(at) >= int64(len(c.short)) {
			return nil, ErrCorrupt
		}
		place, ok := (&reader{at: inside}).place(int64(at) * c.small)
		if !ok {
			return nil, ErrCorrupt
		}
		out.at = append(out.at, extent{from: total, at: place, length: c.small})
		at = c.short[at]
	}
	return out, nil
}

// reader reads a stream from any place in it.
type reader struct {
	file io.ReaderAt
	at   []extent
}

// find is the extent a place is in.
func (x *reader) find(off int64) int {
	low, high := 0, len(x.at)
	for low < high {
		if mid := (low + high) / 2; x.at[mid].from+x.at[mid].length <= off {
			low = mid + 1
		} else {
			high = mid
		}
	}
	return low
}

func (x *reader) place(off int64) (int64, bool) {
	i := x.find(off)
	if off < 0 || i == len(x.at) {
		return 0, false
	}
	return x.at[i].at + off - x.at[i].from, true
}

func (x *reader) ReadAt(p []byte, off int64) (n int, err error) {
	for i := x.find(off); n < len(p); i++ {
		if i == len(x.at) {
			return n, io.EOF
		}
		skip := off + int64(n) - x.at[i].from
		want := min(int64(len(p)-n), x.at[i].length-skip)
		got, err := x.file.ReadAt(p[n:n+int(want)], x.at[i].at+skip)
		n += got
		if int64(got) < want {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}
	}
	return n, nil
}
