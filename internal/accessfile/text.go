package accessfile

import (
	"bytes"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/codepage"
)

func encodeANSI(s string, codePage int) []byte {
	e, err := codepage.Encoding(codePage)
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

// text appends a value's text as UTF-8.
func (f *File) text(out, b []byte) ([]byte, error) {
	if f.encoding != nil {
		return f.decode(out, b)
	}
	b, packed := bytes.CutPrefix(b, []byte{0xff, 0xfe})
	if !packed {
		return codepage.AppendWide(out, b), nil
	}
	// A zero byte turns between one byte a character and two.
	for {
		part, rest, more := bytes.Cut(b, []byte{0})
		if packed {
			for _, c := range part {
				out = utf8.AppendRune(out, rune(c))
			}
		} else {
			out = codepage.AppendWide(out, part)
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
		return codepage.Wide(b)
	}
	text, _ := f.decode(nil, b)
	return string(text)
}

// decode appends the text of a code page.
func (f *File) decode(out, b []byte) ([]byte, error) {
	out, ok := codepage.Append(out, b, f.encoding)
	if !ok {
		return out, damaged("a text has bytes that are no letter of the file's code page")
	}
	return out, nil
}
