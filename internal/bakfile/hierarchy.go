package bakfile

import "strconv"

// hierarchyRange is how a run of a path's numbers is held: bits that are always so, x for each bit of the number, the
// highest first, and T for the last, which is 0 where a dot and another number of the level follow. The number is then
// held one higher than it is.
type hierarchyRange struct {
	least int64
	bits  string
}

// hierarchyRanges are every form there is. No two begin alike.
var hierarchyRanges = []hierarchyRange{
	{0, "01xxT"},
	{4, "100xxT"},
	{8, "101xxxT"},
	{16, "110xx0x1xxxT"},
	{80, "1110xxx0xxx0x1xxxT"},
	{1104, "11110xxxxx0xxx0x1xxxT"},
	{5200, "111110xxxxxxxxxxxxxxxxxxx0xxxxxx0xxx0x1xxxT"},
	{4294972496, "111111xxxxxxxxxxxxxx0xxxxxxxxxxxxxxxxxxxxx0xxxxxx0xxx0x1xxxT"},
	{-8, "00111xxxT"},
	{-72, "0010xx0x1xxxT"},
	{-4168, "000110xxxxx0xxx0x1xxxT"},
	{-4294971464, "000101xxxxxxxxxxxxxxxxxxx0xxxxxx0xxx0x1xxxT"},
	{-281479271682120, "000100xxxxxxxxxxxxxx0xxxxxxxxxxxxxxxxxxxxx0xxxxxx0xxx0x1xxxT"},
}

// hierarchyMost is the longest path there is, in bytes.
const hierarchyMost = 892

// appendHierarchy writes a HIERARCHYID as the server's ToString does, /1/2.5/, and is false for bytes that are none.
func appendHierarchy(out, b []byte) ([]byte, bool) {
	if len(b) > hierarchyMost {
		return out, false
	}
	out = append(out, '/')
	size := 8 * len(b)
	bit := func(at int) byte { return b[at/8] >> (7 - at%8) & 1 }
	within := false
	for at := 0; at < size; {
		if size-at < 8 && b[len(b)-1]&(1<<(size-at)-1) == 0 {
			// What is left of the last byte.
			break
		}
		v, n, last, ok := hierarchyNumber(bit, at, size)
		if !ok {
			return out, false
		}
		at += n
		if last {
			out = append(strconv.AppendInt(out, v, 10), '/')
		} else {
			out = append(strconv.AppendInt(out, v-1, 10), '.')
		}
		within = !last
	}
	return out, !within
}

// hierarchyNumber reads one number, how many bits it took, and whether it is its level's last.
func hierarchyNumber(bit func(at int) byte, at, size int) (v int64, n int, last, ok bool) {
next:
	for _, r := range hierarchyRanges {
		if at+len(r.bits) > size {
			continue
		}
		v, last = 0, false
		for i := range len(r.bits) {
			held := bit(at + i)
			switch r.bits[i] {
			case 'x':
				v = v<<1 | int64(held)
			case 'T':
				last = held == 1
			default:
				if held != r.bits[i]-'0' {
					continue next
				}
			}
		}
		return r.least + v, len(r.bits), last, true
	}
	return 0, 0, false, false
}
