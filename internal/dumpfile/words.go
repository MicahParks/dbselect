package dumpfile

import (
	"bytes"
	"strings"
)

type tokenKind int

const (
	noToken tokenKind = iota
	wordToken
	// nameToken is a quoted name, and stringToken a string, both without their quotes and escapes.
	nameToken
	stringToken
	markToken
)

type token struct {
	kind tokenKind
	text string
	// from and to are its place in the statement.
	from, to int
}

func (t token) is(word string) bool { return t.kind == wordToken && strings.EqualFold(t.text, word) }
func (t token) mark(c string) bool  { return t.kind == markToken && t.text == c }
func (t token) name() bool          { return t.kind == wordToken || t.kind == nameToken }

// words reads a statement that is held, a token at a time. Each byte is read once or twice, however it nests.
type words struct {
	text    []byte
	at      int
	dialect dialect
	escapes bool
	peeked  *token
}

func (w *words) peek() token {
	if w.peeked == nil {
		t := w.read()
		w.peeked = &t
	}
	return *w.peeked
}

func (w *words) next() token {
	if t := w.peeked; t != nil {
		w.peeked = nil
		return *t
	}
	return w.read()
}

// take passes over words that are next, all of them or none.
func (w *words) take(all ...string) bool {
	at, peeked := w.at, w.peeked
	for _, word := range all {
		if !w.next().is(word) {
			w.at, w.peeked = at, peeked
			return false
		}
	}
	return true
}

// here is where the next token begins.
func (w *words) here() int { return w.peek().from }

func (w *words) read() token {
	l := lexer{scanner: overText(w.text), dialect: w.dialect, escapes: w.escapes, delimiter: ";"}
	l.pos = w.at
	for {
		l.skipSpace()
		if l.pos >= l.end {
			w.at = l.end
			return token{from: l.end, to: l.end}
		}
		if was, _ := l.skipComment(); !was {
			break
		}
	}
	from := l.pos
	c := l.buf[from]
	t := token{kind: markToken, from: from}
	switch {
	case c == '\'' || c == '"' && w.dialect == mysql && w.escapes && !ansiName(l.buf[from:]):
		l.pos++
		l.skipString(c, w.escapes)
		t.kind, t.text = stringToken, unquote(l.buf[from:l.pos], w.escapes)
	case (c == 'E' || c == 'e') && w.dialect == postgres && from+1 < l.end && l.buf[from+1] == '\'':
		l.pos += 2
		l.skipString('\'', true)
		t.kind, t.text = stringToken, unquote(l.buf[from+1:l.pos], true)
	case c == '"' || c == '`' && w.dialect == mysql:
		l.pos++
		l.skipString(c, false)
		t.kind, t.text = nameToken, unquote(l.buf[from:l.pos], false)
	case c == '$' && w.dialect == postgres:
		l.pos++
		l.skipDollar()
		t.text = string(l.buf[from:l.pos])
		if l.pos > from+1 {
			t.kind = stringToken
		}
	case isWord(c) || c == '@':
		for l.pos < l.end && (isWord(l.buf[l.pos]) || l.buf[l.pos] == '$' || l.buf[l.pos] == '@' || l.buf[l.pos] == '.' && c >= '0' && c <= '9') {
			l.pos++
		}
		t.kind, t.text = wordToken, string(l.buf[from:l.pos])
	default:
		l.pos++
		t.text = string(c)
	}
	t.to, w.at = l.pos, l.pos
	return t
}

// ansiName reports "…" as MySQL's ANSI mode writes a name: what follows it is no value's.
func ansiName(b []byte) bool {
	i := bytes.IndexByte(b[1:], '"')
	return i > 0 && i < 200 && i+2 < len(b) && (b[i+2] == ' ' || b[i+2] == '.' || b[i+2] == ',' || b[i+2] == ')') && !bytes.ContainsAny(b[1:i+1], "\\\n")
}

// unquote is a string's or a name's own text. A string cut short may lack its last quote.
func unquote(b []byte, escapes bool) string {
	quote := b[0]
	b = b[1:]
	if n := len(b); n > 0 && b[n-1] == quote {
		b = b[:n-1]
	}
	if !bytes.ContainsAny(b, string([]byte{quote, '\\'})) {
		return string(b)
	}
	return string(unescape(nil, b, quote, escapes))
}

// unescape appends a string's text without its escapes: PostgreSQL's E'…' and MySQL's name the same bytes by the same
// letters but for a few, which one of them alone writes.
func unescape(out, b []byte, quote byte, escapes bool) []byte {
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == quote && i+1 < len(b) && b[i+1] == quote {
			i++
		} else if c == '\\' && escapes && i+1 < len(b) {
			i++
			switch c = b[i]; c {
			case '0':
				c = 0
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'Z':
				c = 26
			}
		}
		out = append(out, c)
	}
	return out
}

// names reads a name with what qualifies it.
func (w *words) names() []string {
	var out []string
	for {
		t := w.next()
		if !t.name() {
			return out
		}
		if t.kind == wordToken && w.dialect == postgres {
			t.text = strings.ToLower(t.text)
		}
		out = append(out, t.text)
		if !w.peek().mark(".") {
			return out
		}
		w.next()
	}
}

// skipGroup reads past what is between the parenthesis that is next and its own end, and gives its text.
func (w *words) skipGroup() string {
	from, depth := w.here(), 0
	for {
		t := w.next()
		switch {
		case t.kind == noToken:
			return string(w.text[from:])
		case t.mark("("):
			depth++
		case t.mark(")"):
			if depth--; depth <= 0 {
				return string(w.text[from:t.to])
			}
		}
	}
}
