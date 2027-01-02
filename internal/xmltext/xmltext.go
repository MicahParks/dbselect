// Package xmltext writes XML for a reader that drops an element's white space.
package xmltext

import (
	"regexp"
	"strings"
)

// blank is an element of white space alone: its start, and the white space. A comment, a CDATA section, or an instruction
// is matched ahead of it, whole, and holds no element.
var blank = regexp.MustCompile(`(?s)<!--.*?-->|<!\[CDATA\[.*?\]\]>|<\?.*?\?>|(<[^\s<>/!?"'=]+(?:\s+[^\s<>/"'=]+\s*=\s*(?:"[^"]*"|'[^']*'))*\s*>)([ \t\r\n]+)</`)

var references = strings.NewReplacer(" ", "&#32;", "\t", "&#9;", "\r\n", "&#10;", "\r", "&#10;", "\n", "&#10;")

// KeepBlank is a document whose elements of white space alone have it as character references. Oracle empties them as it
// reads a text, and keeps what a reference names.
func KeepBlank(text string) string {
	return blank.ReplaceAllStringFunc(text, func(found string) string {
		parts := blank.FindStringSubmatch(found)
		if parts[1] == "" {
			return found
		}
		return parts[1] + references.Replace(parts[2]) + "</"
	})
}
