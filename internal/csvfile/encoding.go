package csvfile

import (
	"bytes"
	"encoding/binary"
	"slices"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// Encoding is how a file writes its characters, by its IANA name in lower case.
type Encoding string

const (
	UTF8        Encoding = "utf-8"
	UTF16LE     Encoding = "utf-16le"
	UTF16BE     Encoding = "utf-16be"
	Latin1      Encoding = "iso-8859-1"
	Windows1250 Encoding = "windows-1250"
	Windows1251 Encoding = "windows-1251"
	Windows1252 Encoding = "windows-1252"
	ShiftJIS    Encoding = "shift_jis"
	EUCJP       Encoding = "euc-jp"
	GB18030     Encoding = "gb18030"
	Big5        Encoding = "big5"
	EUCKR       Encoding = "euc-kr"
)

// Encodings are the ones a file is read in, the commonest first.
var Encodings = []Encoding{UTF8, UTF16LE, UTF16BE, Windows1252, Latin1, Windows1250, Windows1251, ShiftJIS, EUCJP, GB18030, Big5, EUCKR}

var byteOrderMarks = map[Encoding]string{UTF8: "\xEF\xBB\xBF", UTF16LE: "\xFF\xFE", UTF16BE: "\xFE\xFF"}

// codec is how an encoding's bytes are split and decoded.
type codec struct {
	// unit is the bytes of the smallest character.
	unit  int
	order binary.ByteOrder
	// single is an encoding of a byte a character, and holes the bytes it has none for.
	single *charmap.Charmap
	holes  []byte
	// multi is one whose characters may take several bytes, and lead what begins one.
	multi encoding.Encoding
	lead  func(byte) bool
}

func between(c, from, to byte) bool { return from <= c && c <= to }

var codecs = map[Encoding]codec{
	UTF8:        {unit: 1},
	UTF16LE:     {unit: 2, order: binary.LittleEndian},
	UTF16BE:     {unit: 2, order: binary.BigEndian},
	Latin1:      {unit: 1, single: charmap.ISO8859_1},
	Windows1250: {unit: 1, single: charmap.Windows1250, holes: []byte{0x81, 0x83, 0x88, 0x90, 0x98}},
	Windows1251: {unit: 1, single: charmap.Windows1251, holes: []byte{0x98}},
	Windows1252: {unit: 1, single: charmap.Windows1252, holes: []byte{0x81, 0x8D, 0x8F, 0x90, 0x9D}},
	ShiftJIS:    {unit: 1, multi: japanese.ShiftJIS, lead: func(c byte) bool { return between(c, 0x81, 0x9F) || between(c, 0xE0, 0xFC) }},
	EUCJP:       {unit: 1, multi: japanese.EUCJP, lead: func(c byte) bool { return c == 0x8E || c == 0x8F || between(c, 0xA1, 0xFE) }},
	GB18030:     {unit: 1, multi: simplifiedchinese.GB18030, lead: func(c byte) bool { return between(c, 0x81, 0xFE) }},
	Big5:        {unit: 1, multi: traditionalchinese.Big5, lead: func(c byte) bool { return between(c, 0x81, 0xFE) }},
	EUCKR:       {unit: 1, multi: korean.EUCKR, lead: func(c byte) bool { return between(c, 0x81, 0xFE) }},
}

// masks reports a layout whose delimiter or quote may be part of another character: the second byte of a character of
// several is 0x30 or above, so a comma, a tab, and a line break never are.
func (c codec) masks(l Layout) bool {
	return c.unit == 2 || c.multi != nil && (l.Delimiter >= 0x30 || l.Quote >= 0x30)
}

// filler stands in a view for a character that is not ASCII.
const filler = 0x80

// mask writes into view what raw holds, a byte a unit, with the filler for every unit of a character that is not
// ASCII. raw begins at a character.
func (c codec) mask(view, raw []byte) {
	if c.unit == 2 {
		low, high := 0, 1
		if c.order == binary.BigEndian {
			low, high = 1, 0
		}
		for i := range view {
			view[i] = raw[2*i+low]
			if raw[2*i+high] != 0 || view[i] >= utf8.RuneSelf {
				view[i] = filler
			}
		}
		return
	}
	for i := 0; i < len(raw); i++ {
		view[i] = raw[i]
		if raw[i] < utf8.RuneSelf || !c.lead(raw[i]) || i+1 == len(raw) {
			continue
		}
		size := 2
		if between(raw[i+1], 0x30, 0x39) {
			// GB18030's four bytes, whose second and fourth are digits.
			size = 4
		} else if raw[i+1] < 0x40 {
			// No second byte: the character is broken, and what follows it is its own.
			continue
		}
		for j := range size {
			if i+j < len(raw) {
				view[i+j] = filler
			}
		}
		i += size - 1
	}
}

// decoder turns a file's bytes into UTF-8, for one reader at a time.
type decoder struct {
	codec
	multi *encoding.Decoder
}

func newDecoder(e Encoding) decoder {
	d := decoder{codec: codecs[e]}
	if d.codec.multi != nil {
		d.multi = d.codec.multi.NewDecoder()
	}
	return d
}

func ascii(b []byte) bool {
	for len(b) >= 8 {
		if binary.LittleEndian.Uint64(b)&0x8080808080808080 != 0 {
			return false
		}
		b = b[8:]
	}
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// decode appends raw's text to out. A byte the encoding cannot read is U+FFFD.
func (d *decoder) decode(out, raw []byte) []byte {
	switch {
	case d.unit == 2:
		for i := 0; i+1 < len(raw); i += 2 {
			r := rune(d.order.Uint16(raw[i:]))
			if utf16.IsSurrogate(r) {
				var second rune
				if i+3 < len(raw) {
					second = rune(d.order.Uint16(raw[i+2:]))
				}
				if r = utf16.DecodeRune(r, second); r != utf8.RuneError {
					i += 2
				}
			}
			out = utf8.AppendRune(out, r)
		}
		return out
	case ascii(raw):
		return append(out, raw...)
	case d.single != nil:
		for _, c := range raw {
			out = utf8.AppendRune(out, d.single.DecodeByte(c))
		}
		return out
	case d.multi != nil:
		text, err := d.multi.Bytes(raw)
		if err != nil {
			return utf8.AppendRune(out, utf8.RuneError)
		}
		return append(out, text...)
	}
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		out, raw = utf8.AppendRune(out, r), raw[size:]
	}
	return out
}

// readable reports raw as text the encoding reads whole.
func (d *decoder) readable(raw []byte) bool {
	switch {
	case d.unit == 1 && d.single == nil && d.multi == nil:
		return utf8.Valid(raw)
	case d.single != nil:
		return !slices.ContainsFunc(d.holes, func(c byte) bool { return bytes.IndexByte(raw, c) >= 0 })
	case d.unit == 1 && ascii(raw):
		return true
	}
	return !bytes.Contains(d.decode(nil, raw), []byte("\uFFFD"))
}

// detectEncoding is a file's encoding by its byte order mark, whose length it returns, else by its first bytes.
func detectEncoding(head []byte, whole bool) (Encoding, int) {
	for _, e := range []Encoding{UTF8, UTF16LE, UTF16BE} {
		if m := byteOrderMarks[e]; bytes.HasPrefix(head, []byte(m)) {
			return e, len(m)
		}
	}
	// UTF-16 without a mark: text of any language has ASCII among it, whose other byte is zero.
	var zeros [2]int
	for i, c := range head {
		if c == 0 {
			zeros[i%2]++
		}
	}
	if n := len(head) / 2; n > 0 {
		switch {
		case zeros[1] > n/4 && zeros[0] <= n/50:
			return UTF16LE, 0
		case zeros[0] > n/4 && zeros[1] <= n/50:
			return UTF16BE, 0
		}
	}
	text := head
	if !whole {
		// The last character may be cut.
		for i := 1; i < utf8.UTFMax && i <= len(text); i++ {
			if c := text[len(text)-i]; utf8.RuneStart(c) {
				if c >= utf8.RuneSelf && !utf8.FullRune(text[len(text)-i:]) {
					text = text[:len(text)-i]
				}
				break
			}
		}
	}
	if utf8.Valid(text) {
		return UTF8, 0
	}
	return detectLegacy(head, whole), 0
}

func between32(r, from, to rune) bool { return from <= r && r <= to }
