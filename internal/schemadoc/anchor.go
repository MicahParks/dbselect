package schemadoc

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// anchor is an object's id in a document: ASCII alone, since readers make their own of a heading each their own way,
// and the same whatever else the document holds. A name that is not plain lower case is told from the others by a
// hash of it, so two that differ by case never share a place.
func anchor(kind string, names ...string) string {
	id := kind
	for _, name := range names {
		id += "." + slug(name)
	}
	return id
}

func slug(name string) string {
	var b strings.Builder
	plain := name != ""
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_':
			b.WriteRune(c)
			continue
		case c >= 'A' && c <= 'Z':
			b.WriteRune(c + 'a' - 'A')
		}
		plain = false
	}
	if plain && len(name) <= 80 {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	short := b.String()
	return short[:min(len(short), 40)] + "-" + hex.EncodeToString(sum[:4])
}
