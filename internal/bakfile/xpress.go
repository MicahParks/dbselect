package bakfile

const (
	xpressTable   = 256
	xpressSymbols = 512
	xpressChunk   = 64 << 10
	// xpressFast is how many bits a code is looked up by at once. A longer code, which is rare, is found by its length.
	xpressFast    = 11
	xpressLongest = 15
)

// huffman is a canonical code: fast holds symbol<<4 | length at every index a short code begins.
type huffman struct {
	fast    [1 << xpressFast]uint16
	first   [xpressLongest + 1]uint32
	count   [xpressLongest + 1]uint32
	at      [xpressLongest + 1]uint32
	symbols [xpressSymbols]uint16
}

func (h *huffman) build(lengths []byte) error {
	var byLength [xpressLongest + 1]uint32
	for _, b := range lengths[:xpressTable] {
		byLength[b&15]++
		byLength[b>>4]++
	}
	byLength[0] = 0
	room, code, at := uint32(0), uint32(0), uint32(0)
	for n := 1; n <= xpressLongest; n++ {
		room += byLength[n] << (xpressLongest - n)
		h.first[n], h.count[n], h.at[n] = code, 0, at
		at += byLength[n]
		code = (code + byLength[n]) << 1
	}
	if room == 0 || room > 1<<xpressLongest {
		return damaged("a compressed block has no code that can be read")
	}
	if room < 1<<xpressLongest {
		clear(h.fast[:])
	}
	for symbol := range xpressSymbols {
		n := int(lengths[symbol/2] >> (4 * (symbol & 1)) & 15)
		if n == 0 {
			continue
		}
		code := h.first[n] + h.count[n]
		h.symbols[h.at[n]+h.count[n]] = uint16(symbol)
		h.count[n]++
		from, span := code>>max(n-xpressFast, 0), 1
		entry := uint16(0)
		if n <= xpressFast {
			from, span, entry = code<<(xpressFast-n), 1<<(xpressFast-n), uint16(symbol<<4|n)
		}
		for i := range span {
			h.fast[int(from)+i] = entry
		}
	}
	return nil
}

// long finds a code longer than a lookup, from the 15 bits it begins, and is 0 where none does.
func (h *huffman) long(window uint32) uint16 {
	for n := xpressFast + 1; n <= xpressLongest; n++ {
		if code := window >> (xpressLongest - n); code >= h.first[n] && code-h.first[n] < h.count[n] {
			return h.symbols[h.at[n]+code-h.first[n]]<<4 | uint16(n)
		}
	}
	return 0
}

var errXpress = damaged("a compressed block does not unpack")

// unpackXpress fills out from a block of Microsoft's Xpress compression with Huffman codes (MS-XCA). A block names
// nothing before its own start. With start, out is only the first bytes of what the block holds.
func unpackXpress(h *huffman, in, out []byte, start bool) error {
	// spare is how many bits past the 16 a code may need the window holds.
	at, done, spare := 0, 0, 16
	word := func(i int) uint32 {
		if i+2 <= len(in) {
			return uint32(in[i]) | uint32(in[i+1])<<8
		}
		if i < len(in) {
			return uint32(in[i])
		}
		return 0
	}
	for done < len(out) {
		if len(in)-at < xpressTable {
			return errXpress
		}
		if err := h.build(in[at:]); err != nil {
			return err
		}
		at += xpressTable
		window := word(at)<<16 | word(at+2)
		at += 4
		spare = 16
		end := min(done+xpressChunk, len(out))
		for done < end {
			if at > len(in)+4 {
				return errXpress
			}
			entry := h.fast[window>>(32-xpressFast)]
			if entry == 0 {
				if entry = h.long(window >> (32 - xpressLongest)); entry == 0 {
					return errXpress
				}
			}
			n := int(entry & 15)
			symbol := int(entry >> 4)
			window <<= n
			if spare -= n; spare < 0 {
				window |= word(at) << -spare
				at += 2
				spare += 16
			}
			if symbol < 256 {
				out[done] = byte(symbol)
				done++
				continue
			}
			length, far := symbol&15, symbol>>4&15
			if length == 15 {
				if at >= len(in) {
					return errXpress
				}
				length = int(in[at]) + 15
				at++
				if length == 255+15 {
					if at+2 > len(in) {
						return errXpress
					}
					length = int(in[at]) | int(in[at+1])<<8
					at += 2
					if length == 0 {
						if at+4 > len(in) {
							return errXpress
						}
						length = int(u32(in, at))
						at += 4
					}
					if length < 15 {
						return errXpress
					}
				}
			}
			length += 3
			back := 1
			if far > 0 {
				back = int(window>>(32-far)) + 1<<far
				window <<= far
				if spare -= far; spare < 0 {
					window |= word(at) << -spare
					at += 2
					spare += 16
				}
			}
			if back > done {
				return errXpress
			}
			if length > len(out)-done {
				if !start {
					return errXpress
				}
				length = len(out) - done
			}
			if from := done - back; back >= length {
				copy(out[done:done+length], out[from:])
			} else {
				// What it repeats runs into what it writes: each piece copied doubles what is there to copy.
				for copied := 0; copied < length; {
					copied += copy(out[done+copied:done+length], out[from:done+copied])
				}
			}
			done += length
		}
	}
	if at-(16+spare)/16*2 > len(in) {
		return errXpress
	}
	return nil
}
