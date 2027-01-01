package sqlserver

import (
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// codePages are those of the collations whose characters are one byte each. SQL Server writes one that a column's
// code page lacks as another like it, or as a question mark.
var codePages = map[int]*charmap.Charmap{
	437: charmap.CodePage437, 850: charmap.CodePage850, 874: charmap.Windows874,
	1250: charmap.Windows1250, 1251: charmap.Windows1251, 1252: charmap.Windows1252, 1253: charmap.Windows1253, 1254: charmap.Windows1254,
	1255: charmap.Windows1255, 1256: charmap.Windows1256, 1257: charmap.Windows1257, 1258: charmap.Windows1258,
}

// widePages are those of Japanese, simplified Chinese, and Korean, whose every character below U+FFFF was compared
// with the server's own conversion. Traditional Chinese, 950, is not here: Go's table has 3,285 characters the
// server's lacks.
var widePages = map[int]encoding.Encoding{932: japanese.ShiftJIS, 936: simplifiedchinese.GBK, 949: korean.EUCKR}

// holds is whether codePage has a character. It is nil where that is not known.
func holds(codePage int) func(r rune) bool {
	if page := codePages[codePage]; page != nil {
		return func(r rune) bool {
			if _, ok := page.EncodeRune(r); ok {
				return true
			}
			// A byte the code page leaves undefined is the control character of its number.
			return r >= 0x80 && r < 0xa0 && page.DecodeByte(byte(r)) == utf8.RuneError
		}
	}
	if page := widePages[codePage]; page != nil {
		return func(r rune) bool {
			if r <= 0x80 || r >= 0xe000 && r < 0xf900 {
				return true
			}
			_, err := page.NewEncoder().String(string(r))
			return err == nil
		}
	}
	return nil
}

// within refuses text with a character codePage lacks. It is nil where that is not known.
func within(codePage int) func(value []byte) error {
	has := holds(codePage)
	if has == nil {
		return nil
	}
	return func(value []byte) error {
		for _, r := range string(value) {
			if !has(r) {
				return fmt.Errorf("its code page, %d, has no %q", codePage, r)
			}
		}
		return nil
	}
}
