package accessfile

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

// codePages are those a file of Access 97 has its text in.
var codePages = map[int]encoding.Encoding{
	437: charmap.CodePage437, 850: charmap.CodePage850, 852: charmap.CodePage852, 855: charmap.CodePage855, 860: charmap.CodePage860,
	862: charmap.CodePage862, 863: charmap.CodePage863, 865: charmap.CodePage865, 866: charmap.CodePage866, 874: charmap.Windows874,
	932: japanese.ShiftJIS, 936: simplifiedchinese.GBK, 949: korean.EUCKR, 950: traditionalchinese.Big5,
	1250: charmap.Windows1250, 1251: charmap.Windows1251, 1252: charmap.Windows1252, 1253: charmap.Windows1253, 1254: charmap.Windows1254,
	1255: charmap.Windows1255, 1256: charmap.Windows1256, 1257: charmap.Windows1257, 1258: charmap.Windows1258, 10000: charmap.Macintosh,
}

func encodingOf(codePage int) (encoding.Encoding, error) {
	if e, ok := codePages[codePage]; ok {
		return e, nil
	}
	if codePage == 0 {
		return charmap.Windows1252, nil
	}
	return nil, fmt.Errorf("its text is in code page %d, which is not read", codePage)
}

func encodeANSI(s string, codePage int) []byte {
	e, err := encodingOf(codePage)
	if err != nil {
		return []byte(s)
	}
	out, err := e.NewEncoder().Bytes([]byte(s))
	if err != nil {
		// A character the code page lacks is in no password written in it.
		return append([]byte(s), 0xff)
	}
	return out
}

func decodeWide(b []byte) string { return string(appendWide(nil, b)) }

// appendWide appends UTF-16's text as UTF-8. Half a pair alone and an odd last byte become the replacement character.
func appendWide(out, b []byte) []byte {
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

// text appends a value's text as UTF-8.
func (f *File) text(out, b []byte) ([]byte, error) {
	if f.encoding != nil {
		return f.decode(out, b)
	}
	b, packed := bytes.CutPrefix(b, []byte{0xff, 0xfe})
	if !packed {
		return appendWide(out, b), nil
	}
	// A zero byte turns between one byte a character and two.
	for {
		part, rest, more := bytes.Cut(b, []byte{0})
		if packed {
			for _, c := range part {
				out = utf8.AppendRune(out, rune(c))
			}
		} else {
			out = appendWide(out, part)
		}
		if !more {
			return out, nil
		}
		b, packed = rest, !packed
	}
}

// name is a name in a definition, which is never packed.
func (f *File) name(b []byte) string {
	if f.encoding == nil {
		return decodeWide(b)
	}
	text, _ := f.decode(nil, b)
	return string(text)
}

// decode appends the text of a code page. A byte that is no letter of a page of one byte each is the control character
// of its number, as Windows has it; of any other page it is an error.
func (f *File) decode(out, b []byte) ([]byte, error) {
	if page, ok := f.encoding.(*charmap.Charmap); ok {
		for _, c := range b {
			r := page.DecodeByte(c)
			if r == utf8.RuneError {
				r = rune(c)
			}
			out = utf8.AppendRune(out, r)
		}
		return out, nil
	}
	text, err := f.encoding.NewDecoder().Bytes(b)
	if err == nil && bytes.ContainsRune(text, utf8.RuneError) {
		err = damaged("a text has bytes that are no letter of the file's code page")
	}
	return append(out, text...), err
}
