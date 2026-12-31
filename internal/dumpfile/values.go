package dumpfile

import (
	"bytes"
	"encoding/hex"
	"strconv"
)

// ValueKind is what a dump says a value is.
type ValueKind uint8

const (
	// Null is NULL, and Absent a value the dump does not hold: a generated column's, or one a row is short of.
	Null ValueKind = iota
	Absent
	// Text is a value's text as the server writes it, and Bytes the bytes themselves.
	Text
	Bytes
	// Concealed is a secret, which Hidden stands for.
	Concealed
)

// Value is one of a row's. Its data holds until the next row.
type Value struct {
	Kind ValueKind
	Data []byte
}

var copyNull = []byte(`\N`)

// splitCopy reads a line of COPY's text format. Its values are the line's own bytes, changed in place where they held
// escapes, which are never fewer than what they stand for.
func splitCopy(line []byte, out []Value) []Value {
	for {
		i := bytes.IndexByte(line, '\t')
		field := line
		if i >= 0 {
			field = line[:i]
		}
		switch {
		case bytes.Equal(field, copyNull):
			out = append(out, Value{})
		case bytes.IndexByte(field, '\\') < 0:
			out = append(out, Value{Kind: Text, Data: field})
		default:
			out = append(out, Value{Kind: Text, Data: unescapeCopy(field)})
		}
		if i < 0 {
			return out
		}
		line = line[i+1:]
	}
}

func unescapeCopy(b []byte) []byte {
	out := b[:0]
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c != '\\' || i+1 == len(b) {
			out = append(out, c)
			continue
		}
		i++
		switch c = b[i]; c {
		case 'b':
			c = '\b'
		case 'f':
			c = '\f'
		case 'n':
			c = '\n'
		case 'r':
			c = '\r'
		case 't':
			c = '\t'
		case 'v':
			c = '\v'
		case 'x':
			if n := digits(b[i+1:], 2, 16); n > 0 {
				v, _ := strconv.ParseUint(string(b[i+1:i+1+n]), 16, 8)
				c = byte(v)
				i += n
			}
		default:
			if n := digits(b[i:], 3, 8); n > 0 {
				v, _ := strconv.ParseUint(string(b[i:i+n]), 8, 16)
				c = byte(v)
				i += n - 1
			}
		}
		out = append(out, c)
	}
	return out
}

// digits is how many of a base's digits b begins with, most at most.
func digits(b []byte, most int, base byte) int {
	n := 0
	for n < len(b) && n < most {
		c := b[n] | 0x20
		digit := b[n] >= '0' && b[n] < '0'+min(base, 10) || base == 16 && c >= 'a' && c <= 'f'
		if !digit {
			break
		}
		n++
	}
	return n
}

// splitInsert reads what is between a row's parentheses. A value that is no literal is shown as it is written.
func splitInsert(row []byte, d dialect, escapes bool, out []Value) []Value {
	l := lexer{scanner: overText(row), dialect: d, escapes: escapes, delimiter: ";"}
	for {
		l.skipSpace()
		for {
			was, _ := l.skipComment()
			if !was {
				break
			}
			l.skipSpace()
		}
		if l.pos >= l.end && len(out) == 0 {
			return out
		}
		from := l.pos
		out = append(out, l.value())
		// What is left of an expression up to its comma: its text is the value.
		if l.skipSpace(); l.dialect == postgres && l.at("::") && l.buf[from] == '\'' {
			l.skipValue()
		} else if l.pos < l.end && l.buf[l.pos] != ',' {
			l.pos = from
			l.skipValue()
			out[len(out)-1] = Value{Kind: Text, Data: bytes.TrimSpace(row[from:l.pos])}
		}
		if l.pos >= l.end {
			return out
		}
		l.pos++
	}
}

// skipValue reads to the comma that ends a value.
func (l *lexer) skipValue() {
	depth := 0
	for l.pos < l.end {
		switch c := l.buf[l.pos]; {
		case c == ',' && depth == 0:
			return
		case c == '\'' || c == '"':
			l.pos++
			l.skipString(c, l.escapes)
			continue
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		}
		l.pos++
	}
}

func (l *lexer) value() Value {
	if l.pos >= l.end {
		return Value{Kind: Text}
	}
	c := l.buf[l.pos]
	if c == '\'' || c == '"' && l.dialect == mysql {
		return Value{Kind: Text, Data: l.quoted(l.escapes)}
	}
	from := l.pos
	if c != '-' && c != '+' && !isWord(c) {
		l.pos = min(l.pos+1, l.end)
		return Value{Kind: Text, Data: l.buf[from:l.pos]}
	}
	l.pos++
	for l.pos < l.end && (isWord(l.buf[l.pos]) || l.buf[l.pos] == '.' || (l.buf[l.pos] == '-' || l.buf[l.pos] == '+') && (l.buf[l.pos-1]|0x20) == 'e') {
		l.pos++
	}
	word := l.buf[from:l.pos]
	if l.pos < l.end && l.buf[l.pos] == '\'' {
		// A string of a kind: E'…', B'0101', X'41', _binary '…', _utf8mb4'…'.
		return l.marked(word)
	}
	switch {
	case bytes.EqualFold(word, []byte("NULL")):
		return Value{}
	case bytes.EqualFold(word, []byte("DEFAULT")):
		return Value{Kind: Absent}
	case l.dialect == mysql && len(word) > 1 && word[0] == '0' && word[1] == 'x':
		if raw, ok := unhex(word[2:]); ok {
			return Value{Kind: Bytes, Data: raw}
		}
	case l.dialect == mysql && word[0] == '_':
		l.skipSpace()
		if l.pos < l.end && l.buf[l.pos] == '\'' {
			return l.marked(word)
		}
		if l.pos+1 < l.end && l.buf[l.pos] == '0' && l.buf[l.pos+1] == 'x' {
			return l.value()
		}
	}
	return Value{Kind: Text, Data: word}
}

// marked is the string that is next, after the word that says its kind.
func (l *lexer) marked(word []byte) Value {
	switch {
	case len(word) == 1 && word[0]|0x20 == 'e' && l.dialect == postgres:
		return Value{Kind: Text, Data: l.quoted(true)}
	case len(word) == 1 && word[0]|0x20 == 'b':
		bits := l.quoted(false)
		if l.dialect == postgres {
			return Value{Kind: Text, Data: bits}
		}
		raw := make([]byte, (len(bits)+7)/8)
		for i, c := range bits {
			if at := len(bits) - 1 - i; c == '1' {
				raw[len(raw)-1-at/8] |= 1 << (at % 8)
			}
		}
		return Value{Kind: Bytes, Data: raw}
	case len(word) == 1 && word[0]|0x20 == 'x':
		if raw, ok := unhex(l.quoted(false)); ok {
			return Value{Kind: Bytes, Data: raw}
		}
	case bytes.EqualFold(word, []byte("_binary")):
		return Value{Kind: Bytes, Data: l.quoted(l.escapes)}
	}
	return Value{Kind: Text, Data: l.quoted(l.escapes)}
}

func unhex(digits []byte) ([]byte, bool) {
	if len(digits)%2 != 0 {
		return nil, false
	}
	out := make([]byte, len(digits)/2)
	_, err := hex.Decode(out, digits)
	return out, err == nil
}

// quoted is the text of the string that is next.
func (l *lexer) quoted(escapes bool) []byte {
	quote := l.buf[l.pos]
	l.pos++
	from := l.pos
	l.skipString(quote, escapes)
	b := l.buf[from:max(from, l.pos-1)]
	if bytes.IndexByte(b, quote) < 0 && (!escapes || bytes.IndexByte(b, '\\') < 0) {
		return b
	}
	into := b[:0]
	if l.pos < l.end && l.buf[l.pos] != ',' {
		// What follows may make the whole an expression, which is then read again.
		into = nil
	}
	return unescape(into, b, quote, escapes)
}
