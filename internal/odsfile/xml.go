package odsfile

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// A workbook's XML is read by its bytes: it is one part of any size, and is read from any row in it.

var (
	errDeclares = errors.New("its XML declares entities, which no workbook has")
	errEntity   = errors.New("its XML has an entity that is not one of XML's own")
)

type tokenKind uint8

const (
	// other is a comment or an instruction, which says nothing.
	other tokenKind = iota
	text
	start
	end
)

// token is a piece of XML. Its bytes are the document's.
type token struct {
	kind tokenKind
	// name and attributes are a tag's, and alone says that it has its end in it.
	name, attributes []byte
	alone            bool
	// text is as it is written, its entities in it unless it is literal.
	text    []byte
	literal bool
}

// next reads the token at a place in raw. It is not ok where raw ends before the token does; of a text it then gives
// what there is.
func next(raw []byte, at int) (t token, after int, ok bool, err error) {
	b := raw[at:]
	if len(b) == 0 {
		return t, at, false, nil
	}
	if b[0] != '<' {
		n := bytes.IndexByte(b, '<')
		if n < 0 {
			return token{kind: text, text: b}, len(raw), false, nil
		}
		return token{kind: text, text: b[:n]}, at + n, true, nil
	}
	if len(b) < 2 {
		return t, at, false, nil
	}
	switch b[1] {
	case '/':
		n := bytes.IndexByte(b, '>')
		if n < 0 {
			return t, at, false, nil
		}
		t = token{kind: end, name: b[2:n]}
		for len(t.name) > 0 && blank(t.name[len(t.name)-1]) {
			t.name = t.name[:len(t.name)-1]
		}
		return t, at + n + 1, true, nil
	case '?':
		n := bytes.Index(b[2:], []byte("?>"))
		if n < 0 {
			return t, at, false, nil
		}
		return t, at + n + 4, true, encoded(b[2 : n+2])
	case '!':
		return declared(b, at)
	}
	quote := byte(0)
	for i := 1; i < len(b); i++ {
		switch c := b[i]; {
		case quote != 0:
			n := bytes.IndexByte(b[i:], quote)
			if n < 0 {
				return t, at, false, nil
			}
			i, quote = i+n, 0
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			t = token{kind: start, name: b[1:i]}
			if b[i-1] == '/' {
				t.name, t.alone = b[1:i-1], true
			}
			for n, c := range t.name {
				if blank(c) {
					t.name, t.attributes = t.name[:n], t.name[n+1:]
					break
				}
			}
			if len(t.name) == 0 {
				return t, at, false, bookfile.ErrCorrupt
			}
			return t, at + i + 1, true, nil
		}
	}
	return t, at, false, nil
}

// encoded refuses a document that an instruction says is not in UTF-8, in which ODF's programs write.
func encoded(instruction []byte) error {
	declaration, ok := bytes.CutPrefix(instruction, []byte("xml"))
	for ok && len(declaration) > 0 && blank(declaration[0]) {
		name, value, rest, more := attribute(declaration)
		if !more {
			break
		}
		if of := strings.ToLower(string(value)); string(name) == "encoding" && of != "utf-8" && of != "utf8" && of != "us-ascii" {
			return fmt.Errorf("its XML is in %.40s, and only UTF-8 is read. Open it in LibreOffice, save it again, and open that", strings.ToValidUTF8(string(value), "?"))
		}
		declaration = append([]byte(" "), rest...)
	}
	return nil
}

func blank(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

// trimmed is b without the blanks ahead of it.
func trimmed(b []byte) []byte {
	for len(b) > 0 && blank(b[0]) {
		b = b[1:]
	}
	return b
}

// declared reads what begins with "<!".
func declared(b []byte, at int) (t token, after int, ok bool, err error) {
	comment, literal := []byte("<!--"), []byte("<![CDATA[")
	switch {
	case bytes.HasPrefix(b, comment):
		n := bytes.Index(b[len(comment):], []byte("-->"))
		if n < 0 {
			return t, at, false, nil
		}
		return t, at + len(comment) + n + 3, true, nil
	case bytes.HasPrefix(b, literal):
		n := bytes.Index(b, []byte("]]>"))
		if n < 0 {
			return t, at, false, nil
		}
		return token{kind: text, text: b[len(literal):n], literal: true}, at + n + 3, true, nil
	case len(b) < len(literal) && (bytes.HasPrefix(comment, b) || bytes.HasPrefix(literal, b)):
		return t, at, false, nil
	}
	return t, at, false, errDeclares
}

// attribute takes the next off a tag's. It is not ok after the last.
func attribute(b []byte) (name, value, rest []byte, ok bool) {
	b = trimmed(b)
	n := bytes.IndexByte(b, '=')
	if n < 0 {
		return nil, nil, nil, false
	}
	name = bytes.TrimSpace(b[:n])
	if b = trimmed(b[n+1:]); len(b) == 0 || b[0] != '"' && b[0] != '\'' {
		return nil, nil, nil, false
	}
	if n = bytes.IndexByte(b[1:], b[0]); n < 0 {
		return nil, nil, nil, false
	}
	return name, b[1 : 1+n], b[n+2:], true
}

// plain appends a text with its entities read.
func plain(out, b []byte) ([]byte, error) {
	for {
		n := bytes.IndexByte(b, '&')
		if n < 0 {
			return append(out, b...), nil
		}
		out, b = append(out, b[:n]...), b[n+1:]
		if n = bytes.IndexByte(b[:min(len(b), 12)], ';'); n < 0 {
			return out, errEntity
		}
		name := string(b[:n])
		b = b[n+1:]
		switch name {
		case "lt":
			out = append(out, '<')
		case "gt":
			out = append(out, '>')
		case "amp":
			out = append(out, '&')
		case "quot":
			out = append(out, '"')
		case "apos":
			out = append(out, '\'')
		default:
			if len(name) < 2 || name[0] != '#' {
				return out, errEntity
			}
			digits, base := name[1:], 10
			if digits[0] == 'x' {
				digits, base = digits[1:], 16
			}
			c, err := strconv.ParseUint(digits, base, 32)
			if err != nil || c > utf8.MaxRune {
				return out, errEntity
			}
			out = utf8.AppendRune(out, rune(c))
		}
	}
}

// worth is an attribute's value as text.
func worth(v []byte) (string, error) {
	if bytes.IndexByte(v, '&') < 0 {
		return string(v), nil
	}
	out, err := plain(nil, v)
	return string(out), err
}

// space is one that a workbook's names are in.
type space uint8

const (
	unknown space = iota
	office
	table
	words
	style
	extended
)

var spaces = map[string]space{
	"urn:oasis:names:tc:opendocument:xmlns:office:1.0":                     office,
	"urn:oasis:names:tc:opendocument:xmlns:table:1.0":                      table,
	"urn:oasis:names:tc:opendocument:xmlns:text:1.0":                       words,
	"urn:oasis:names:tc:opendocument:xmlns:style:1.0":                      style,
	"urn:org:documentfoundation:names:experimental:calc:xmlns:calcext:1.0": extended,
}

// prefixes are the spaces by the prefixes that a document's first element gives them.
type prefixes []prefix

type prefix struct {
	name  string
	space space
}

func prefixesOf(attributes []byte) (p prefixes) {
	for {
		name, value, rest, ok := attribute(attributes)
		if !ok {
			return p
		}
		if name, found := bytes.CutPrefix(name, []byte("xmlns:")); found && len(p) < 2*len(spaces) {
			if s, known := spaces[string(value)]; known {
				p = append(p, prefix{string(name), s})
			}
		}
		attributes = rest
	}
}

// of is a name's space and the rest of it.
func (p prefixes) of(name []byte) (space, []byte) {
	n := bytes.IndexByte(name, ':')
	if n < 0 {
		return unknown, name
	}
	for i := range p {
		if p[i].name == string(name[:n]) {
			return p[i].space, name[n+1:]
		}
	}
	return unknown, name[n+1:]
}

// is says whether a tag is of a name.
func (p prefixes) is(name []byte, s space, local string) bool {
	of, rest := p.of(name)
	return of == s && string(rest) == local
}

// count is a number of repeats, which a hostile one is bounded to.
func count(v []byte) int64 {
	n, err := strconv.ParseInt(string(v), 10, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 1
	}
	return min(max(n, 1), 1<<31)
}
