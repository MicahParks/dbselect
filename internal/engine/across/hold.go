package across

import (
	"encoding/binary"
	"hash/maphash"
	"math"
	"strings"
)

// holding is the rows of one query kept in memory, to be read again.
type holding struct {
	columns []int
	batches []*batch
	// starts are how many rows come before each batch.
	starts []int64
	rows   int64
	// whole is a holding of every row of the query.
	whole bool
}

func (h *holding) add(b *batch) {
	h.batches, h.starts = append(h.batches, b), append(h.starts, h.rows)
	h.rows += int64(b.rows())
}

// at is the place of a column among those read, or -1.
func at(columns []int, column int) int {
	for i, c := range columns {
		if c == column {
			return i
		}
	}
	return -1
}

// ref is where a row is, and the number it has in its holding.
type ref struct {
	batch *batch
	row   int
	id    int64
}

// refBytes is about what a row takes in a table of them.
const refBytes = 64

// hashed are rows by the values of some of their columns. Two rows may share a hash and not the values: SQLite compares
// each with what it looks for.
type hashed struct {
	first map[uint64]uint32
	next  []uint32
	refs  []ref
}

func (h *hashed) add(hash uint64, r ref) {
	if h.first == nil {
		h.first = map[uint64]uint32{}
	}
	h.refs, h.next = append(h.refs, r), append(h.next, h.first[hash])
	h.first[hash] = uint32(len(h.refs))
}

var seed = maphash.MakeSeed()

// near appends what two values SQLite may find equal have alike: a number and text that reads as it, two texts that
// the column's collation finds equal. exactly is false for a value that may be equal to one that has another.
func (c *column) near(out []byte, v value, wanted bool) (_ []byte, exactly bool) {
	f := v.float()
	switch v.kind {
	case integer:
		f = float64(v.n)
	case float:
		if wanted && c.declared == "TEXT" {
			// SQLite may compare the column with the number's text, of fewer digits than it has.
			return out, false
		}
	case text, blob:
		if v.kind == text && c.collation == byMoment {
			if m, ok := parseMoment(v.text); ok {
				kind := byte('m')
				if m.time {
					kind = 't'
				}
				out = append(out, kind, byte(m.end+1))
				return binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(out, uint64(m.day)), uint64(m.nanos)), true
			}
		}
		if v.kind == text && c.collation == byUUID {
			if id, ok := parseUUID(v.text); ok {
				return append(append(out, 'u'), id[:]...), true
			}
		}
		n, ok := readNumber(v.text)
		if !ok {
			b := v.text
			if c.collation == byNumber {
				b = []byte(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(string(b))), "+"))
				switch string(b) {
				case "infinity":
					b = []byte("inf")
				case "-infinity":
					b = []byte("-inf")
				}
			}
			return append(binary.AppendUvarint(append(out, 'x'), uint64(len(b))), b...), true
		}
		if f = n.float(); n.kind == integer {
			f = float64(n.n)
		}
	}
	if f == 0 {
		// -0 is 0.
		f = 0
	}
	return binary.LittleEndian.AppendUint64(append(out, 'n'), math.Float64bits(f)), true
}

// nearHash is the hash of the values a row is looked up by, each of a column. none is a row no lookup finds, since one
// of them is NULL or cannot be read.
func (r *relation) nearHash(on []int, values func(i int) value, wanted bool) (hash uint64, none, ok bool) {
	var room [128]byte
	out := room[:0]
	for i, c := range on {
		v := values(i)
		if v.kind == null || v.kind == refused {
			return 0, true, true
		}
		if out, ok = r.columns[c].near(out, v, wanted); !ok {
			return 0, false, false
		}
	}
	return maphash.Bytes(seed, out), false, true
}
