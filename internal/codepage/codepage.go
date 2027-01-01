// Package codepage has the encodings of Windows' code pages, which older files name by number.
package codepage

import (
	"bytes"
	"fmt"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

var pages = map[int]encoding.Encoding{
	437: charmap.CodePage437, 850: charmap.CodePage850, 852: charmap.CodePage852, 855: charmap.CodePage855, 860: charmap.CodePage860,
	862: charmap.CodePage862, 863: charmap.CodePage863, 865: charmap.CodePage865, 866: charmap.CodePage866, 874: charmap.Windows874,
	932: japanese.ShiftJIS, 936: simplifiedchinese.GBK, 949: korean.EUCKR, 950: traditionalchinese.Big5,
	1250: charmap.Windows1250, 1251: charmap.Windows1251, 1252: charmap.Windows1252, 1253: charmap.Windows1253, 1254: charmap.Windows1254,
	1255: charmap.Windows1255, 1256: charmap.Windows1256, 1257: charmap.Windows1257, 1258: charmap.Windows1258, 10000: charmap.Macintosh,
}

// Encoding is a code page's, and Windows-1252 for zero, which names none.
func Encoding(page int) (encoding.Encoding, error) {
	if e, ok := pages[page]; ok {
		return e, nil
	}
	if page == 0 {
		return charmap.Windows1252, nil
	}
	return nil, fmt.Errorf("its text is in code page %d, which is not read", page)
}

// Append appends the text of a code page as UTF-8. A byte that is no letter of a page of one byte each is the control
// character of its number, as Windows has it; of any other page it is not ok, and the text has a replacement for it.
func Append(out, b []byte, page encoding.Encoding) (_ []byte, ok bool) {
	if page, single := page.(*charmap.Charmap); single {
		for _, c := range b {
			r := page.DecodeByte(c)
			if r == utf8.RuneError {
				r = rune(c)
			}
			out = utf8.AppendRune(out, r)
		}
		return out, true
	}
	text, err := page.NewDecoder().Bytes(b)
	return append(out, text...), err == nil && !bytes.ContainsRune(text, utf8.RuneError)
}

// Wide is the text of bytes of UTF-16.
func Wide(b []byte) string { return string(AppendWide(nil, b)) }

// AppendWide appends UTF-16's text as UTF-8. Half a pair alone and an odd last byte become the replacement character.
func AppendWide(out, b []byte) []byte {
	for i := 0; i+1 < len(b); i += 2 {
		c := rune(b[i]) | rune(b[i+1])<<8
		if c < utf8.RuneSelf {
			out = append(out, byte(c))
			continue
		}
		if utf16.IsSurrogate(c) {
			next := rune(0)
			if i+3 < len(b) {
				next = rune(b[i+2]) | rune(b[i+3])<<8
			}
			if c = utf16.DecodeRune(c, next); c != utf8.RuneError {
				i += 2
			}
		}
		out = utf8.AppendRune(out, c)
	}
	if len(b)%2 != 0 {
		out = utf8.AppendRune(out, utf8.RuneError)
	}
	return out
}
