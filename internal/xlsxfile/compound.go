package xlsxfile

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"unicode/utf16"
)

// compound is a file of Microsoft's older container, which holds an encrypted workbook as a stream among others. Its
// streams are chains of sectors, and the small ones chains of small sectors inside a stream of their own.
type compound struct {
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
}

// extent is a run of bytes of a stream that are together in the file: from is their place in the stream, at in the
// file.
type extent struct{ from, at, length int64 }

const (
	// lastSector and up are no sector: the end of a chain, a free one, one of the table's own.
	lastSector = 0xFFFFFFFA
	// mostSectors bounds the table held in memory, which is of a file of 128 GB at 4096 bytes a sector.
	mostSectors = 32 << 20
	// mostEntries is far more than an encrypted workbook has.
	mostEntries = 4096
)

func openCompound(file io.ReaderAt, size int64) (*compound, error) {
	head := make([]byte, 512)
	if _, err := file.ReadAt(head, 0); err != nil {
		return nil, errCorrupt
	}
	u16 := func(at int) int64 { return int64(binary.LittleEndian.Uint16(head[at:])) }
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(head[at:]) }
	if u16(30) != 9 && u16(30) != 12 || u16(32) != 6 {
		return nil, errCorrupt
	}
	c := &compound{file: file, size: size, sector: 1 << u16(30), small: 1 << u16(32), cutoff: int64(u32(56))}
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
			return nil, errCorrupt
		}
		table, at = append(table, list[:len(list)-1]...), list[len(list)-1]
	}
	for _, at := range table {
		if at >= lastSector {
			continue
		}
		list, err := c.words(at)
		if err != nil || int64(len(c.next)) > size/c.sector+c.sector {
			return nil, errCorrupt
		}
		c.next = append(c.next, list...)
	}
	folder, err := c.chain(u32(48), c.next, -1)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, 128)
	for i := range int64(mostEntries) {
		if _, err := (extents{file, folder}).ReadAt(raw, i*128); err != nil {
			break
		}
		e := entry{kind: raw[66], first: binary.LittleEndian.Uint32(raw[116:]), size: int64(binary.LittleEndian.Uint64(raw[120:]))}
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
		return nil, errCorrupt
	}
	shorts, err := c.chain(u32(60), c.next, -1)
	if err != nil {
		return nil, err
	}
	for _, x := range shorts {
		list := make([]byte, x.length)
		if _, err := file.ReadAt(list, x.at); err != nil && err != io.EOF {
			return nil, errCorrupt
		}
		for i := 0; i+4 <= len(list); i += 4 {
			c.short = append(c.short, binary.LittleEndian.Uint32(list[i:]))
		}
	}
	return c, nil
}

// words are a sector's numbers.
func (c *compound) words(at uint32) ([]uint32, error) {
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
func (c *compound) chain(at uint32, next []uint32, length int64) ([]extent, error) {
	var out []extent
	total := int64(0)
	for seen := 0; at < lastSector && (length < 0 || total < length); seen++ {
		if int64(at) >= int64(len(next)) || seen > len(next) {
			return nil, errCorrupt
		}
		place := (int64(at) + 1) * c.sector
		if last := len(out) - 1; last >= 0 && out[last].at+out[last].length == place {
			out[last].length += c.sector
		} else {
			out = append(out, extent{from: total, at: place, length: c.sector})
		}
		total, at = total+c.sector, next[at]
	}
	if total < length {
		return nil, errCorrupt
	}
	return out, nil
}

// stream is where a stream is in the file, and its length.
func (c *compound) stream(name string) ([]extent, int64, error) {
	for _, e := range c.entries {
		if e.kind != 2 || e.name != name {
			continue
		}
		if e.size < 0 || e.size > c.size {
			return nil, 0, errCorrupt
		}
		if e.size >= c.cutoff {
			at, err := c.chain(e.first, c.next, e.size)
			return at, e.size, err
		}
		inside, err := c.chain(c.entries[0].first, c.next, -1)
		if err != nil {
			return nil, 0, err
		}
		var out []extent
		at := e.first
		for total := int64(0); total < e.size; total += c.small {
			if int64(at) >= int64(len(c.short)) {
				return nil, 0, errCorrupt
			}
			place, ok := (extents{at: inside}).place(int64(at) * c.small)
			if !ok {
				return nil, 0, errCorrupt
			}
			out = append(out, extent{from: total, at: place, length: c.small})
			at = c.short[at]
		}
		return out, e.size, nil
	}
	return nil, 0, errCorrupt
}

// extents are a stream's bytes, read from any place in it.
type extents struct {
	file io.ReaderAt
	at   []extent
}

// find is the extent a place is in.
func (x extents) find(off int64) int {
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

func (x extents) place(off int64) (int64, bool) {
	i := x.find(off)
	if off < 0 || i == len(x.at) {
		return 0, false
	}
	return x.at[i].at + off - x.at[i].from, true
}

func (x extents) ReadAt(p []byte, off int64) (n int, err error) {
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

// Compound is what a file of Microsoft's older container begins with.
var Compound = []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1")

// Encrypted reports whether a file is a workbook, or another of Office's, that a password opens. head is its start.
func Encrypted(file io.ReaderAt, size int64, head []byte) bool {
	if !bytes.HasPrefix(head, Compound) {
		return false
	}
	c, err := openCompound(file, size)
	if err != nil {
		return false
	}
	_, _, err = c.stream("EncryptedPackage")
	return err == nil
}
