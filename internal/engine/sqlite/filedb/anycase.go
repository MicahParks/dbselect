package filedb

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"
)

func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}
	return unicode.ToLower(unicode.ToUpper(r))
}

// compareAnyCase orders two texts by their letters in lower case, and takes spaces at the end of one for none.
func compareAnyCase(a, b string) int {
	a, b = strings.TrimRight(a, " "), strings.TrimRight(b, " ")
	for a != "" && b != "" {
		x, n := utf8.DecodeRuneInString(a)
		y, m := utf8.DecodeRuneInString(b)
		if x != y {
			if x, y = foldRune(x), foldRune(y); x != y {
				return int(x) - int(y)
			}
		}
		a, b = a[n:], b[m:]
	}
	return len(a) - len(b)
}

// folded is the same for any two texts compareAnyCase finds equal.
func folded(text []byte) []byte {
	return bytes.Map(foldRune, bytes.TrimRight(text, " "))
}
