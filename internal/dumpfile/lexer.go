package dumpfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
)

// dialect is whose SQL a dump is.
type dialect int

const (
	postgres dialect = iota
	mysql
)

// lexer reads SQL as its dialect's own client does, to tell where a statement ends, and gives none a meaning.
type lexer struct {
	*scanner
	dialect dialect
	// escapes is a backslash that escapes in every string: MySQL's, but under NO_BACKSLASH_ESCAPES, and PostgreSQL's
	// with standard_conforming_strings off.
	escapes bool
	// delimiter ends a statement: MySQL's client can be given another.
	delimiter string
}

// errUnfinished is a file that ends inside a string, a comment, or a statement.
var errUnfinished = errors.New("the file ends here")

func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c >= 0x80
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\t' || c == '\r' || c == '\f' || c == '\v'
}

// eightOf is a byte eight times, and hasZero reports that one of eight is zero.
func eightOf(c byte) uint64 { return uint64(c) * 0x0101010101010101 }

func hasZero(eight uint64) bool { return (eight-0x0101010101010101)&^eight&0x8080808080808080 != 0 }

// skipString reads past a string's end, its first quote read already. A quote doubled is in it.
func (l *lexer) skipString(quote byte, escapes bool) bool {
	quotes, slashes := eightOf(quote), eightOf('\\')
	if !escapes {
		slashes = quotes
	}
	for {
		b := l.buf[l.pos:l.end]
		i := 0
		for len(b)-i >= 8 {
			next := binary.LittleEndian.Uint64(b[i:])
			if hasZero(next^quotes) || hasZero(next^slashes) {
				break
			}
			i += 8
		}
		for i < len(b) && b[i] != quote && (b[i] != '\\' || !escapes) {
			i++
		}
		l.pos += i
		if i == len(b) {
			if !l.fill() {
				return false
			}
			continue
		}
		c := b[i]
		l.pos++
		next, ok := l.peek(0)
		if c == '\\' {
			if !ok {
				return false
			}
			l.pos++
			continue
		}
		if !ok || next != quote {
			return true
		}
		l.pos++
	}
}

// skipDollar reads past $tag$…$tag$ where one begins, its first $ read already, and does nothing where none does.
func (l *lexer) skipDollar() bool {
	const longest = 256
	n := 0
	for ; n < longest; n++ {
		c, ok := l.peek(n)
		if !ok || c == '$' && n == 0 {
			break
		}
		if c == '$' {
			break
		}
		if !isWord(c) || n == 0 && c >= '0' && c <= '9' {
			return true
		}
	}
	if c, ok := l.peek(n); !ok || c != '$' {
		return true
	}
	end := []byte("$" + string(l.buf[l.pos:l.pos+n]) + "$")
	l.pos += n + 1
	for {
		if i := bytes.Index(l.buf[l.pos:l.end], end); i >= 0 {
			l.pos += i + len(end)
			return true
		}
		l.pos = max(l.pos, l.end-len(end)+1)
		if !l.fill() {
			return false
		}
	}
}

// skipComment reads past a comment where one is next. MySQL's /*!40101 … */ is no comment to MySQL: its two marks
// alone are passed over.
func (l *lexer) skipComment() (was, ended bool) {
	c, _ := l.peek(0)
	next, ok := l.peek(1)
	switch {
	case c == '#' && l.dialect == mysql:
		return true, l.skipLine()
	case !ok:
		return false, true
	case c == '-' && next == '-':
		if after, ok := l.peek(2); l.dialect == mysql && ok && !isSpace(after) {
			return false, true
		}
		return true, l.skipLine()
	case c == '*' && next == '/' && l.dialect == mysql:
		l.pos += 2
		return true, true
	case c != '/' || next != '*':
		return false, true
	}
	l.pos += 2
	if l.dialect == mysql {
		mark := 0
		if l.at("!") {
			mark = 1
		} else if l.at("M!") {
			mark = 2
		}
		if mark > 0 {
			for c, ok := l.peek(mark); ok && c >= '0' && c <= '9'; c, ok = l.peek(mark) {
				mark++
			}
			l.pos += mark
			return true, true
		}
	}
	for depth := 1; ; {
		c, ok := l.peek(0)
		if !ok {
			return true, false
		}
		next, _ := l.peek(1)
		l.pos++
		switch {
		case c == '*' && next == '/':
			l.pos++
			if depth--; depth == 0 {
				return true, true
			}
		case c == '/' && next == '*' && l.dialect == postgres:
			l.pos++
			depth++
		}
	}
}

func (l *lexer) skipSpace() {
	for {
		for l.pos < l.end && isSpace(l.buf[l.pos]) {
			l.pos++
		}
		if l.pos < l.end || !l.fill() {
			return
		}
	}
}

// word reads the word that is next, in upper case, and is empty where none is or it is longer than any the caller
// looks for.
func (l *lexer) word() string {
	var out []byte
	for {
		c, ok := l.peek(0)
		if !ok || !isWord(c) {
			break
		}
		if l.pos++; len(out) <= 64 {
			out = append(out, c)
		}
	}
	if len(out) > 64 {
		return ""
	}
	return strings.ToUpper(string(out))
}

// skipStatement reads past the delimiter that ends the statement that is next. Nothing is held but from keep on.
func (l *lexer) skipStatement() error {
	depth, blocks, words := 0, 0, 0
	routine, first := false, false
	var last byte
	for {
		c, ok := l.peek(0)
		if !ok {
			return l.unfinished()
		}
		ended := true
		switch {
		case c == l.delimiter[0] && l.at(l.delimiter) && (l.dialect == mysql || depth <= 0 && blocks == 0):
			l.pos += len(l.delimiter)
			return nil
		case c == '\'':
			l.pos++
			ended = l.skipString(c, l.escapes || l.dialect == postgres && (last == 'e' || last == 'E'))
			last = 0
		case c == '"':
			l.pos++
			ended = l.skipString(c, l.escapes && l.dialect == mysql)
		case c == '`' && l.dialect == mysql:
			l.pos++
			ended = l.skipString(c, false)
		case c == '$' && l.dialect == postgres:
			l.pos++
			ended = l.skipDollar()
		case c == '-' || c == '/' || c == '#' || c == '*':
			was, done := l.skipComment()
			if ended = done; !was {
				l.pos++
			}
		case isWord(c):
			// A string's E stands alone before it.
			start := l.offset()
			w := l.word()
			last = 0
			if l.offset() == start+1 && len(w) == 1 {
				last = w[0]
			}
			if l.dialect == postgres {
				// A body between BEGIN ATOMIC and END has statements of its own, which end none of it.
				words++
				switch {
				case words == 1:
					first = w == "CREATE"
				case first && words <= 4 && (w == "FUNCTION" || w == "PROCEDURE"):
					routine = true
				case routine && w == "BEGIN":
					blocks++
				case blocks > 0 && w == "CASE":
					blocks++
				case blocks > 0 && w == "END":
					blocks--
				}
			}
			// A tag's $ cannot follow a word.
			for c, ok := l.peek(0); ok && c == '$' && l.dialect == postgres; c, ok = l.peek(0) {
				l.pos++
				l.word()
			}
			continue
		default:
			switch c {
			case '(':
				depth++
			case ')':
				depth--
			}
			l.pos++
		}
		if c != '\'' {
			last = 0
		}
		if !ended {
			return l.unfinished()
		}
	}
}

// unfinished is why the scanner has no more.
func (l *lexer) unfinished() error {
	if err := l.failed(); err != nil {
		return err
	}
	return errUnfinished
}
