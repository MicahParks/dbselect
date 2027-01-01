package dbffile

import (
	"bytes"
	"encoding/binary"
	"io"
	"strconv"
)

// longestMemo bounds a memo that is held in memory.
const longestMemo = 64 << 20

// Memos is a memo file.
type Memos struct {
	file io.ReaderAt
	size int64
	// fox says that it is FoxPro's (.fpt), and block is how many bytes a memo's place counts by.
	fox   bool
	block int64
}

// OpenMemos reads a memo file's header. fox says that it is FoxPro's.
func OpenMemos(file io.ReaderAt, size int64, fox bool) (*Memos, error) {
	var head [24]byte
	if _, err := file.ReadAt(head[:], 0); err != nil && err != io.EOF {
		return nil, err
	}
	m := &Memos{file: file, size: size, fox: fox, block: 512}
	if fox {
		// FoxPro counts by one byte where it is told to by none.
		m.block = max(int64(binary.BigEndian.Uint16(head[6:])), 1)
	} else if n := int64(binary.LittleEndian.Uint16(head[20:])); n >= 512 && n%512 == 0 {
		m.block = n
	}
	return m, nil
}

// Budget is how much of the memo file one run of records may read: no two of them share a memo, so that is no more
// than it holds. A file made to have them share one can't have it read a million times.
func (m *Memos) Budget() int64 {
	if m == nil {
		return 0
	}
	return m.size
}

var binaryTypes = map[byte]bool{'G': true, 'P': true, 'W': true, 'B': true}

// append reads the memo whose place a field holds.
func (m *Memos) append(out, v []byte, f *Field, encoding *Encoding, budget *int64) ([]byte, State, int64) {
	var place int64
	if len(v) == 4 {
		place = int64(binary.LittleEndian.Uint32(v))
	} else if v = bytes.Trim(v, " \x00"); len(v) > 0 {
		n, err := strconv.ParseUint(string(v), 10, 40)
		if err != nil {
			return out, BadMemo, 0
		}
		place = int64(n)
	}
	if place == 0 {
		return out, Null, 0
	}
	if m == nil {
		return out, NoMemo, 0
	}
	at := place * m.block
	if at >= m.size {
		return out, BadMemo, 0
	}
	var head [8]byte
	n, err := m.file.ReadAt(head[:], at)
	if err != nil && err != io.EOF {
		return out, BadMemo, 0
	}
	var size int64
	text := !binaryTypes[f.Type]
	switch {
	case m.fox:
		size = int64(binary.BigEndian.Uint32(head[4:]))
		text = text && binary.BigEndian.Uint32(head[:]) == 1
		if at += 8; n < 8 {
			return out, BadMemo, 0
		}
	case n == 8 && head[0] == 0xFF && head[1] == 0xFF && head[2] == 0x08 && head[3] == 0:
		if size = int64(binary.LittleEndian.Uint32(head[4:])) - 8; size < 0 {
			return out, BadMemo, 0
		}
		at += 8
	default:
		if !text {
			return out, NotRead, 0
		}
		return m.ended(out, at, encoding, budget)
	}
	if size > m.size-at {
		return out, BadMemo, 0
	}
	if !text {
		return out, Bytes, size
	}
	if *budget -= size; size > longestMemo || *budget < 0 {
		return out, BadMemo, 0
	}
	memo := make([]byte, size)
	if _, err := m.file.ReadAt(memo, at); err != nil && err != io.EOF {
		return out, BadMemo, 0
	}
	return encoding.Append(out, memo), Given, 0
}

// ended reads a memo that ends at a mark, as dBASE III's do. What is read past the mark is another memo's, and not
// held against the budget.
func (m *Memos) ended(out []byte, at int64, encoding *Encoding, budget *int64) ([]byte, State, int64) {
	var memo []byte
	for step := int64(512); ; step = min(step*2, 1<<20) {
		n := min(step, m.size-at)
		if int64(len(memo)) > min(*budget, longestMemo) {
			// Many rows may point at bytes that no mark ends: what was read of them is spent.
			*budget -= int64(len(memo))
			return out, BadMemo, 0
		}
		from := len(memo)
		memo = append(memo, make([]byte, n)...)
		if _, err := m.file.ReadAt(memo[from:], at); err != nil && err != io.EOF {
			*budget -= int64(len(memo))
			return out, BadMemo, 0
		}
		at += n
		if i := bytes.IndexByte(memo[from:], 0x1A); i >= 0 {
			*budget -= int64(from + i)
			return encoding.Append(out, memo[:from+i]), Given, 0
		}
		if at == m.size {
			// The last memo may end with the file.
			*budget -= int64(len(memo))
			return encoding.Append(out, bytes.TrimRight(memo, "\x00")), Given, 0
		}
	}
}
