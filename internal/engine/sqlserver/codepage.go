package sqlserver

import (
	"fmt"
	"strings"
	"unicode/utf16"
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

// utf8Page is the code page of the collations of UTF-8.
const utf8Page = 65001

// unknownPage is a column in a code page whose characters only the server knows.
func (t columnType) unknownPage() bool {
	return t.codePage != 0 && t.codePage != utf8Page && holds(t.codePage) == nil
}

// kept refuses text a column would keep another of without a word: with a character its code page lacks, or with blanks
// past its length, which SQL Server cuts. It is nil for a column that refuses the rest itself.
func (t columnType) kept() func(text string) error {
	inPage := within(t.codePage)
	limited := t.length > 0 && (t.name == "varchar" || t.name == "nvarchar")
	if inPage == nil && !limited {
		return nil
	}
	return func(text string) error {
		if inPage != nil {
			if err := inPage([]byte(text)); err != nil {
				return err
			}
		}
		if limited && strings.HasSuffix(text, " ") && t.size(text) > t.length {
			return fmt.Errorf("it ends in blanks past the column's %d bytes, and SQL Server would cut them", t.length)
		}
		return nil
	}
}

// size is the bytes text takes in a column of varchar or nvarchar.
func (t columnType) size(text string) int {
	if t.name == "nvarchar" {
		return 2 * utf16Length(text)
	}
	if t.codePage == utf8Page {
		return len(text)
	}
	if codePages[t.codePage] != nil {
		return utf8.RuneCountInString(text)
	}
	page, n := widePages[t.codePage], 0
	for _, r := range text {
		size := 2
		if r < utf8.RuneSelf {
			size = 1
		} else if page != nil {
			if b, err := page.NewEncoder().String(string(r)); err == nil {
				size = len(b)
			}
		}
		n += size
	}
	return n
}

func utf16Length(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}
