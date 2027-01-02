package sqlserver

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/MicahParks/dbselect/internal/bakfile"
)

// holds is whether codePage has a character. SQL Server writes one that a column's code page lacks as another like it, or
// as a question mark. It is nil where every character is held, or none is known.
func holds(codePage int) func(r rune) bool {
	letters := bakfile.Letters(codePage)
	if letters == nil {
		return nil
	}
	return func(r rune) bool { return letters[r] > 0 }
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
	letters, n := bakfile.Letters(t.codePage), 0
	for _, r := range text {
		// A character the code page lacks is a question mark.
		n += max(letters[r], 1)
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
