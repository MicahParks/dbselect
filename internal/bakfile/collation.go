package bakfile

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// The collations, each with its number and its code page, and how each code page reads every byte and pair of bytes, as
// SQL Server answers it. Go's own tables of these pages read some bytes otherwise, and have letters SQL Server's lack.
var (
	//go:embed collations.txt.gz
	collationsPacked []byte
	//go:embed codepages.bin.gz
	codePagesPacked []byte
)

const (
	codePageUTF8 = 65001
	// noLetter is a pair of bytes that is no letter.
	noLetter = uint16(utf8.RuneError)
)

type collation struct {
	name string
	page int
}

type codePage struct {
	single [256]uint16
	// pairs are of the bytes that begin one, which are 0xFFFF alone.
	pairs map[byte]*[256]uint16
}

func inflate(packed []byte) []byte {
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		panic(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		panic(err)
	}
	return b
}

var collations = sync.OnceValue(func() map[int32]collation {
	out := map[int32]collation{}
	for line := range strings.Lines(string(inflate(collationsPacked))) {
		fields := strings.Split(strings.TrimSpace(line), "|")
		id, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			panic(err)
		}
		page, err := strconv.Atoi(fields[2])
		if err != nil {
			panic(err)
		}
		out[int32(id)] = collation{fields[0], page}
	}
	return out
})

var codePages = sync.OnceValue(func() map[int]*codePage {
	out := map[int]*codePage{}
	for b := inflate(codePagesPacked); len(b) > 0; {
		number, leads := u16(b, 0), u16(b, 2)
		page := &codePage{pairs: map[byte]*[256]uint16{}}
		b = b[4:]
		read := func(into *[256]uint16) {
			for i := range into {
				into[i] = binary.LittleEndian.Uint16(b[2*i:])
			}
			b = b[512:]
		}
		read(&page.single)
		var begin []byte
		for i, u := range page.single {
			if u == 0xFFFF {
				begin = append(begin, byte(i))
			}
		}
		for i := range leads {
			pairs := new([256]uint16)
			read(pairs)
			page.pairs[begin[i]] = pairs
			// SQL Server answers a question mark for a pair that is no letter, and in Japanese the middle dot, whose own
			// pair is 81 45. Taken for what is stored, it would be written back in the pair's place.
			for second, u := range pairs {
				if u == '?' || number == 932 && u == '・' && (begin[i] != 0x81 || second != 0x45) {
					pairs[second] = noLetter
				}
			}
		}
		out[number] = page
	}
	return out
})

// Letters are all that a VARCHAR of a code page can hold, each with the bytes it takes there. It is nil for a code page
// that is not known, and for UTF-8, which holds every letter.
func Letters(page int) map[rune]int {
	letters, ok := codePageLetters()[page]
	if !ok {
		return nil
	}
	return letters()
}

var codePageLetters = sync.OnceValue(func() map[int]func() map[rune]int {
	out := map[int]func() map[rune]int{}
	for number, page := range codePages() {
		out[number] = sync.OnceValue(page.letters)
	}
	return out
})

func (p *codePage) letters() map[rune]int {
	out := map[rune]int{}
	for _, second := range p.pairs {
		for _, u := range second {
			if u != noLetter {
				out[rune(u)] = 2
			}
		}
	}
	for _, u := range p.single {
		if u != 0xFFFF {
			out[rune(u)] = 1
		}
	}
	return out
}

// appendRune adds a letter as the code page has it, or a question mark.
func (p *codePage) appendRune(out []byte, r rune) []byte {
	if r < utf8.RuneSelf {
		return append(out, byte(r))
	}
	if r < 0xFFFF {
		for i, u := range p.single {
			if rune(u) == r {
				return append(out, byte(i))
			}
		}
		for lead, second := range p.pairs {
			for i, u := range second {
				if rune(u) == r {
					return append(out, lead, byte(i))
				}
			}
		}
	}
	return append(out, '?')
}

// appendText adds to out what a CHAR or a VARCHAR of a collation holds, in UTF-8.
func appendText(out, b []byte, of int32) ([]byte, error) {
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return append(out, b...), nil
	}
	c, ok := collations()[of]
	if !ok {
		return nil, unread("the collation %d is not one dbSelect knows", of)
	}
	if c.page == codePageUTF8 {
		return appendUTF8(out, b), nil
	}
	page := codePages()[c.page]
	if page == nil {
		return nil, unread("the code page %d of the collation %s is not one dbSelect knows", c.page, c.name)
	}
	for i := 0; i < len(b); i++ {
		if u := page.single[b[i]]; u != 0xFFFF {
			out = utf8.AppendRune(out, rune(u))
			continue
		}
		if i+1 == len(b) {
			out = utf8.AppendRune(out, utf8.RuneError)
			break
		}
		out = utf8.AppendRune(out, rune(page.pairs[b[i]][b[i+1]]))
		i++
	}
	return out, nil
}

// appendUTF8 adds UTF-8 to out, each broken sequence as one U+FFFD. The server takes a second byte that is out of range
// after its first into the sequence, where the standard, and Go, begin another with it.
func appendUTF8(out, b []byte) []byte {
	more := func(at int) bool { return at < len(b) && b[at]&0xC0 == 0x80 }
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			if first := b[0]; first >= 0xE0 && first <= 0xF4 && more(1) {
				n = 2
				if first >= 0xF0 && more(2) && (first != 0xF0 || b[1] >= 0x90) && (first != 0xF4 || b[1] < 0x90) {
					n = 3
				}
			}
		}
		out = utf8.AppendRune(out, r)
		b = b[n:]
	}
	return out
}

// appendWide adds UTF-16 to out in UTF-8, half a pair as U+FFFD.
func appendWide(out, b []byte) []byte {
	for i := 0; i+1 < len(b); i += 2 {
		u := rune(u16(b, i))
		if u < 0x80 {
			out = append(out, byte(u))
			continue
		}
		if utf16.IsSurrogate(u) {
			low := rune(0)
			if i+3 < len(b) {
				low = rune(u16(b, i+2))
			}
			if u = utf16.DecodeRune(u, low); u != utf8.RuneError {
				i += 2
			}
		}
		out = utf8.AppendRune(out, u)
	}
	return out
}
