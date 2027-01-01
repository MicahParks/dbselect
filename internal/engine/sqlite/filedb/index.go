package filedb

import (
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"math"
	"strconv"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"
)

// indexMemory is what the rows a join looks up may take.
const indexMemory = 1 << 30

// index is a table's rows by their values in a column, with the columns a statement reads: what a join looks a row up
// in. It is one statement's, and in memory.
type index struct {
	seed   maphash.Seed
	column int
	// anyCase is an AnyCase column.
	anyCase bool
	// first is the last row of each hash, and next the one before each, from 1.
	first map[uint64]uint32
	next  []uint32
	// at is where each row is: its chunk in the upper half.
	at     []uint64
	chunks [][]byte
	size   int64
	// row is the row the lookup is at.
	row uint32
}

const chunkSize = 1 << 20

func (c *cursor) lookup(id zombiezen.IndexID, arg zombiezen.Value) error {
	if c.index == nil {
		column, used, _ := strings.Cut(id.String, " ")
		place, err := strconv.Atoi(column)
		if err != nil {
			return err
		}
		mask, err := strconv.ParseUint(used, 10, 64)
		if err != nil {
			return err
		}
		if c.index, err = c.build(place, mask); err != nil {
			return c.session.fail(failed(c.session.ctx, err))
		}
		c.found = make([]Value, len(c.columns))
	}
	var v Value
	switch arg.Type() {
	case zombiezen.TypeInteger:
		v = IntegerValue(arg.Int64())
	case zombiezen.TypeFloat:
		v = RealValue(arg.Float())
	case zombiezen.TypeBlob:
		v = BlobValue(arg.Blob())
	default:
		v = TextValue([]byte(arg.Text()))
	}
	c.index.row = c.index.first[c.index.hash(v)]
	c.match = 0
	return c.nextMatch()
}

// nextMatch moves to the next row of the value looked up.
func (c *cursor) nextMatch() error {
	x := c.index
	if c.match > 0 && x.row > 0 {
		x.row = x.next[x.row-1]
	}
	c.match++
	if x.row == 0 {
		c.eof = true
		return nil
	}
	at := x.at[x.row-1]
	b := x.chunks[at>>32][at&math.MaxUint32:]
	id, n := binary.Uvarint(b)
	c.row, b = int64(id), b[n:]
	clear(c.found)
	for {
		column, n := binary.Uvarint(b)
		b = b[n:]
		if column == 0 {
			return nil
		}
		v := Value{kind: kind(b[0])}
		b = b[1:]
		switch v.kind {
		case integer:
			v.whole, n = binary.Varint(b)
		case float:
			v.float, n = math.Float64frombits(binary.LittleEndian.Uint64(b)), 8
		default:
			length, size := binary.Uvarint(b)
			v.bytes, n = b[size:size+int(length)], size+int(length)
		}
		b = b[n:]
		c.found[column-1] = v
	}
}

func (c *cursor) build(column int, used uint64) (*index, error) {
	x := &index{seed: maphash.MakeSeed(), column: column, first: map[uint64]uint32{}, anyCase: c.columns[column].AnyCase}
	ctx := c.session.ctx
	rows, err := c.Scan(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lazy, _ := rows.(Lazy)
	var row []byte
	for n := int64(0); rows.Next(ctx); n++ {
		key := rows.Value(column)
		if lazy != nil && lazy.Failed() != nil {
			return nil, lazy.Failed()
		}
		if key.kind == null {
			// No value is equal to NULL.
			continue
		}
		row = binary.AppendUvarint(row[:0], uint64(n))
		for i := range c.columns {
			// The last bit stands for every column from its own on.
			if used&(1<<min(i, 63)) == 0 && i != column {
				continue
			}
			v := rows.Value(i)
			if lazy != nil && lazy.Failed() != nil {
				return nil, lazy.Failed()
			}
			if v.kind == null {
				continue
			}
			row = append(binary.AppendUvarint(row, uint64(i+1)), byte(v.kind))
			switch v.kind {
			case integer:
				row = binary.AppendVarint(row, v.whole)
			case float:
				row = binary.LittleEndian.AppendUint64(row, math.Float64bits(v.float))
			default:
				row = append(binary.AppendUvarint(row, uint64(len(v.bytes))), v.bytes...)
			}
		}
		row = append(row, 0)
		last := len(x.chunks) - 1
		if last < 0 || len(x.chunks[last])+len(row) > cap(x.chunks[last]) {
			x.chunks = append(x.chunks, make([]byte, 0, max(chunkSize, len(row))))
			last++
		}
		x.at = append(x.at, uint64(last)<<32|uint64(len(x.chunks[last])))
		x.chunks[last] = append(x.chunks[last], row...)
		h := x.hash(key)
		x.next = append(x.next, x.first[h])
		x.first[h] = uint32(len(x.next))
		// A row's place, its link, and its share of the map.
		if x.size += int64(len(row)) + 48; x.size > indexMemory || len(x.next) == math.MaxUint32 {
			return nil, fmt.Errorf("looking up %s by its column %s needs more than %d GB of memory: read fewer of its columns, or make it the first table of the join", c.Name(), c.columns[column].Name, indexMemory>>30)
		}
	}
	return x, rows.Err()
}

// hash is the same for any two values SQLite may find equal: a number and text that reads as it are.
func (x *index) hash(v Value) uint64 {
	f := v.float
	switch v.kind {
	case integer:
		f = float64(v.whole)
	case float:
	default:
		number := strings.Trim(string(v.bytes), " \t\n\v\f\r")
		n, err := strconv.ParseFloat(number, 64)
		if err != nil && !math.IsInf(n, 0) || strings.ContainsAny(number, "nNxX") {
			// Go reads "nan", "inf", and hexadecimal as numbers, and SQLite as text.
			if x.anyCase {
				return maphash.Bytes(x.seed, folded(v.bytes))
			}
			return maphash.Bytes(x.seed, v.bytes)
		}
		f = n
	}
	if f == 0 {
		// -0 is 0.
		f = 0
	}
	return maphash.Comparable(x.seed, f)
}
