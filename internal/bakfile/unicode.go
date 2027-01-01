package bakfile

import "math/bits"

func mul64(a, b uint64) (high, low uint64) { return bits.Mul64(a, b) }

// The windows of the Standard Compression Scheme for Unicode (Unicode Technical Standard 6), by which a compressed row
// holds its NVARCHAR values where that is shorter.
var (
	fixedWindows  = [8]uint32{0x0000, 0x0080, 0x0100, 0x0300, 0x2000, 0x2080, 0x2100, 0x3000}
	movingWindows = [8]uint32{0x0080, 0x00C0, 0x0400, 0x0600, 0x0900, 0x3040, 0x30A0, 0xFF00}
	otherWindows  = [7]uint32{0x00C0, 0x0250, 0x0370, 0x0530, 0x3040, 0x30A0, 0xFF60}
)

// expandUnicode adds to out the UTF-16 that b is short for.
func expandUnicode(out, b []byte) ([]byte, error) {
	windows, active, plain := movingWindows, 0, false
	at, short := 0, false
	next := func() uint32 {
		if at >= len(b) {
			short = true
			return 0
		}
		at++
		return uint32(b[at-1])
	}
	unit := func(u uint32) { out = append(out, byte(u), byte(u>>8)) }
	letter := func(c uint32) {
		if c > 0xFFFF {
			c -= 0x10000
			unit(0xD800 | c>>10)
			unit(0xDC00 | c&0x3FF)
			return
		}
		unit(c)
	}
	define := func(n int) bool {
		x := next()
		active = n
		switch {
		case x >= 0x01 && x <= 0x67:
			windows[n] = x * 0x80
		case x >= 0x68 && x <= 0xA7:
			windows[n] = x*0x80 + 0xAC00
		case x >= 0xF9:
			windows[n] = otherWindows[x-0xF9]
		default:
			return false
		}
		return true
	}
	far := func() {
		high, low := next(), next()
		active = int(high >> 5)
		windows[active] = 0x10000 + ((high&0x1F)<<8|low)<<7
	}
	known := true
	for at < len(b) && known && !short {
		x := next()
		switch {
		case plain && x >= 0xE0 && x <= 0xE7:
			active, plain = int(x-0xE0), false
		case plain && x >= 0xE8 && x <= 0xEF:
			known, plain = define(int(x-0xE8)), false
		case plain && x == 0xF0:
			high := next()
			unit(high<<8 | next())
		case plain && x == 0xF1:
			far()
			plain = false
		case plain && x == 0xF2:
			known = false
		case plain:
			unit(x<<8 | next())
		case x >= 0x80:
			letter(windows[active] + x - 0x80)
		case x >= 0x20, x == 0, x == '\t', x == '\n', x == '\r':
			unit(x)
		case x <= 0x08:
			if y := next(); y < 0x80 {
				letter(fixedWindows[x-1] + y)
			} else {
				letter(windows[x-1] + y - 0x80)
			}
		case x == 0x0B:
			far()
		case x == 0x0E:
			high := next()
			unit(high<<8 | next())
		case x == 0x0F:
			plain = true
		case x >= 0x10 && x <= 0x17:
			active = int(x - 0x10)
		case x >= 0x18:
			known = define(int(x - 0x18))
		default:
			known = false
		}
	}
	if !known || short {
		return nil, damaged("a compressed text does not unpack")
	}
	return out, nil
}
