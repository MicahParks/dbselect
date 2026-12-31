package dbml

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type kind int

const (
	kindEOF kind = iota
	kindWord
	kindNumber
	// kindString is 'text' or '''text''', kindQuoted "text", kindExpression `text`, and kindColor #hex.
	kindString
	kindQuoted
	kindExpression
	kindColor
	// kindSign is a bracket, a separator, or an operator, a relationship's whole: "<>?".
	kindSign
)

// token is one word of the file with its place in it.
type token struct {
	kind         kind
	text         string
	line, column int
	// first is a token that starts its line, and spaced one with white space before it.
	first, spaced bool
}

func (t token) is(sign string) bool { return t.kind == kindSign && t.text == sign }

// word reports an unquoted word, in any case.
func (t token) word(w string) bool { return t.kind == kindWord && strings.EqualFold(t.text, w) }

// named is a token that can be a name: a word, or anything in double quotes.
func (t token) named() bool { return t.kind == kindWord || t.kind == kindQuoted }

// shown is a token as an error names it, a long one cut.
func (t token) shown() string {
	text := t.text
	if utf8.RuneCountInString(text) > 40 {
		text = string([]rune(text)[:40]) + "…"
	}
	switch t.kind {
	case kindEOF:
		return "the end of the file"
	case kindString:
		return "'" + text + "'"
	case kindQuoted:
		return strconv.Quote(text)
	case kindExpression:
		return "`" + text + "`"
	}
	return text
}

type lexer struct {
	text         string
	at           int
	line, column int
}

func newLexer(text string) *lexer {
	l := &lexer{text: strings.TrimPrefix(text, "\uFEFF"), line: 1, column: 1}
	l.frontMatter()
	return l
}

// frontMatter passes the block of keys between two lines of --- a file may start with.
func (l *lexer) frontMatter() {
	if !strings.HasPrefix(l.text, "---\n") && !strings.HasPrefix(l.text, "---\r\n") {
		return
	}
	end := strings.Index(l.text[3:], "\n---")
	if end < 0 {
		return
	}
	for l.at < 3+end+1 {
		l.advance()
	}
	for l.at < len(l.text) && l.text[l.at] != '\n' {
		l.advance()
	}
}

func (l *lexer) peek() rune {
	if l.at >= len(l.text) {
		return -1
	}
	r, _ := utf8.DecodeRuneInString(l.text[l.at:])
	return r
}

func (l *lexer) advance() rune {
	r, size := utf8.DecodeRuneInString(l.text[l.at:])
	l.at += size
	if r == '\n' {
		l.line, l.column = l.line+1, 1
	} else {
		l.column++
	}
	return r
}

func (l *lexer) starts(s string) bool { return strings.HasPrefix(l.text[l.at:], s) }

func (l *lexer) skip(n int) {
	for end := l.at + n; l.at < end; {
		l.advance()
	}
}

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)
}

// operators are the relationships and the dependencies, the longest first.
var operators = []string{"?<>?", "<>?", "?<>", "?<?", "?>?", "?-?", "<>", "<?", "?<", ">?", "?>", "-?", "?-", "->", "<-", "<", ">", "-"}

// next is the file's next token.
func (l *lexer) next() (token, *Error) {
	t := token{first: l.at == 0}
	for l.at < len(l.text) {
		switch r := l.peek(); {
		case r == '\n':
			t.first, t.spaced = true, true
			l.advance()
		case unicode.IsSpace(r):
			t.spaced = true
			l.advance()
		case l.starts("//"):
			for l.at < len(l.text) && l.text[l.at] != '\n' {
				l.advance()
			}
		case l.starts("/*"):
			end := strings.Index(l.text[l.at+2:], "*/")
			if end < 0 {
				return t, &Error{Line: l.line, Column: l.column, Message: "the comment opened here is never closed"}
			}
			line := l.line
			l.skip(end + 4)
			t.first, t.spaced = t.first || l.line > line, true
		default:
			return l.token(t)
		}
	}
	t.kind, t.first, t.line, t.column = kindEOF, true, l.line, l.column
	return t, nil
}

func (l *lexer) token(t token) (token, *Error) {
	t.line, t.column = l.line, l.column
	r := l.peek()
	switch {
	case l.starts("'''"):
		return l.quoted(t, kindString, "'''")
	case r == '\'':
		return l.quoted(t, kindString, "'")
	case r == '"':
		return l.quoted(t, kindQuoted, `"`)
	case r == '`':
		end := strings.IndexByte(l.text[l.at+1:], '`')
		if end < 0 {
			return t, &Error{Line: t.line, Column: t.column, Message: "the expression opened here is never closed"}
		}
		t.kind, t.text = kindExpression, l.text[l.at+1:l.at+1+end]
		l.skip(end + 2)
		return t, nil
	case r == '#':
		start := l.at
		l.advance()
		for wordRune(l.peek()) {
			l.advance()
		}
		t.kind, t.text = kindColor, l.text[start:l.at]
		return t, nil
	case unicode.IsDigit(r):
		l.number(&t)
		return t, nil
	case wordRune(r):
		start := l.at
		for wordRune(l.peek()) {
			l.advance()
		}
		t.kind, t.text = kindWord, l.text[start:l.at]
		return t, nil
	}
	t.kind = kindSign
	for _, op := range operators {
		if l.starts(op) {
			t.text = op
			l.skip(len(op))
			return t, nil
		}
	}
	if !strings.ContainsRune("{}[]():,.~*+;", r) {
		return t, &Error{Line: t.line, Column: t.column, Message: "unexpected " + strconv.QuoteRune(r)}
	}
	t.text = string(l.advance())
	return t, nil
}

// number reads digits, one point, and an exponent; digits a letter follows start a name.
func (l *lexer) number(t *token) {
	start := l.at
	digits := func() {
		for unicode.IsDigit(l.peek()) {
			l.advance()
		}
	}
	digits()
	if rest := l.text[l.at:]; len(rest) > 1 && rest[0] == '.' && rest[1] >= '0' && rest[1] <= '9' {
		l.advance()
		digits()
	}
	if rest := l.text[l.at:]; len(rest) > 1 && (rest[0] == 'e' || rest[0] == 'E') {
		sign := 1
		if rest[1] == '+' || rest[1] == '-' {
			sign = 2
		}
		if len(rest) > sign && rest[sign] >= '0' && rest[sign] <= '9' {
			l.skip(sign)
			digits()
		}
	}
	t.kind = kindNumber
	if wordRune(l.peek()) {
		t.kind = kindWord
		for wordRune(l.peek()) {
			l.advance()
		}
	}
	t.text = l.text[start:l.at]
}

var escapes = map[rune]string{
	't': "\t", 'n': "\n", 'r': "\r", '\\': `\`, '\'': "'", '"': `"`, '`': "`", '0': "\x00", 'b': "\b", 'v': "\v", 'f': "\f",
}

// quoted reads a string to its closing quote, its escapes undone: one on a single line, or one of several lines.
func (l *lexer) quoted(t token, k kind, quote string) (token, *Error) {
	t.kind = k
	unclosed := &Error{Line: t.line, Column: t.column, Message: "the quote opened here is never closed"}
	l.skip(len(quote))
	var b strings.Builder
	for !l.starts(quote) {
		if l.at >= len(l.text) || l.text[l.at] == '\n' && len(quote) == 1 {
			return t, unclosed
		}
		r := l.advance()
		if r != '\\' {
			b.WriteRune(r)
			continue
		}
		if l.at >= len(l.text) {
			return t, unclosed
		}
		line, column := l.line, l.column-1
		switch e := l.advance(); {
		case e == '\n':
		case e == '\r':
			if l.peek() == '\n' {
				l.advance()
			}
		case e == 'u':
			end := min(l.at+4, len(l.text))
			n, err := strconv.ParseUint(l.text[l.at:end], 16, 16)
			if err != nil || end-l.at < 4 {
				return t, &Error{Line: line, Column: column, Message: `\u takes four hexadecimal digits`}
			}
			l.skip(4)
			b.WriteRune(rune(n))
		case escapes[e] != "":
			b.WriteString(escapes[e])
		default:
			b.WriteRune('\\')
			b.WriteRune(e)
		}
	}
	l.skip(len(quote))
	t.text = b.String()
	if quote == "'''" {
		t.text = dedent(t.text)
	}
	return t, nil
}

// dedent takes the least indentation of a block's lines off each, and its first and last lines where they are blank.
func dedent(text string) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	least := -1
	for _, line := range lines {
		if indent := len(line) - len(strings.TrimLeft(line, " \t")); !blank(line) && (least < 0 || indent < least) {
			least = indent
		}
	}
	for i, line := range lines {
		lines[i] = line[min(max(least, 0), len(line)):]
	}
	return strings.Join(lines, "\n")
}
