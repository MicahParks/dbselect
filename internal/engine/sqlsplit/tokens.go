package sqlsplit

import "unicode"

// TokenKind is what a Token is.
type TokenKind int

const (
	// Word is a bare word: a keyword, a name, or a variable with its @ or #.
	Word TokenKind = iota
	// Quoted is a name in quotes.
	Quoted
	// Literal is a string or a number.
	Literal
	// Mark is one character of punctuation or of an operator.
	Mark
)

// Token is one piece of SQL text outside its comments, as the engine's syntax divides it.
type Token struct {
	Kind TokenKind
	// Text is the token as written, its quotes included.
	Text string
	// Offset and End are where it stands, in characters.
	Offset int
	End    int
	// Depth counts the parentheses open around it; a parenthesis has the depth outside it.
	Depth int
}

// Tokens divides sql by syntax, its comments left out.
func Tokens(sql string, syntax Syntax) []Token {
	r := []rune(sql)
	var out []Token
	depth := 0
	add := func(kind TokenKind, i, j int) int {
		out = append(out, Token{Kind: kind, Text: string(r[i:j]), Offset: i, End: j, Depth: depth})
		return j
	}
	for i := 0; i < len(r); {
		c := r[i]
		bare := !identRune(at(r, i-1))
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '-' && at(r, i+1) == '-', c == '#' && syntax.HashComments:
			i = skipLine(r, i)
		case c == '/' && at(r, i+1) == '*':
			i = skipBlockComment(r, i, syntax.NestedComments)
		case syntax.QQuotes && bare && isQQuote(r, i):
			i = add(Literal, i, skipQQuote(r, i))
		case syntax.EscapeStrings && bare && (c == 'e' || c == 'E') && at(r, i+1) == '\'':
			i = add(Literal, i, skipQuoted(r, i+1, '\'', true))
		case c == '\'' || c == '"' && syntax.StringQuotes:
			i = add(Literal, i, skipQuoted(r, i, c, syntax.BackslashEscapes))
		case c == '"':
			i = add(Quoted, i, skipQuoted(r, i, '"', syntax.EscapedNames))
		case c == '`' && syntax.Backticks:
			i = add(Quoted, i, skipQuoted(r, i, '`', syntax.EscapedNames))
		case c == '[' && syntax.Brackets:
			i = add(Quoted, i, skipQuoted(r, i, ']', false))
		case c == '$' && syntax.DollarQuotes && skipDollar(r, i) > i+1:
			i = add(Literal, i, skipDollar(r, i))
		case unicode.IsDigit(c):
			j := i
			for j < len(r) && identRune(r[j]) {
				j++
			}
			i = add(Literal, i, j)
		case c == '_' || c == '@' || c == '#' || unicode.IsLetter(c):
			j := i + 1
			for j < len(r) && (identRune(r[j]) || r[j] == '@' || r[j] == '#' || r[j] == '$') {
				j++
			}
			i = add(Word, i, j)
		case c == ')':
			depth = max(depth-1, 0)
			i = add(Mark, i, i+1)
		default:
			i = add(Mark, i, i+1)
			if c == '(' {
				depth++
			}
		}
	}
	return out
}

// isQQuote reports an Oracle q'…' or nq'…' string that opens at i.
func isQQuote(r []rune, i int) bool {
	if r[i] == 'n' || r[i] == 'N' {
		i++
	}
	return (at(r, i) == 'q' || at(r, i) == 'Q') && at(r, i+1) == '\'' && at(r, i+2) != 0
}

// Name is the identifier a Word or a Quoted token writes, its quotes and escapes taken off.
func (t Token) Name(syntax Syntax) Name {
	if t.Kind != Quoted {
		return Name{Text: t.Text}
	}
	r := []rune(t.Text)
	last := r[0]
	if last == '[' {
		last = ']'
	}
	return Name{Text: unquote(r[1:max(len(r)-1, 1)], last, syntax.EscapedNames), Quoted: true}
}
