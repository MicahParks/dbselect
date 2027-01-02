package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// An expression of a file is a default's or a check's SQL, which the file's writer chose. It runs only as the
// expression it is: no second statement, comment, subquery, or clause after it.
const (
	maxExpression      = 8 << 10
	maxExpressionDepth = 32
)

type exprKind int

const (
	exprNumber exprKind = iota
	exprText
	exprWord
	exprQuoted
	exprSign
)

type exprToken struct {
	kind exprKind
	text string
}

func (t exprToken) is(words ...string) bool {
	return t.kind != exprText && t.kind != exprQuoted && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, t.text) })
}

var exprSigns = []string{"!~*", "->>", "#>>", "::", "->", "||", "&&", "<=", ">=", "<>", "!=", "!~", "~*", "@>", "<@", "+", "-", "*", "/", "%", "=", "<", ">", "~", "&", "|", "^", ".", ",", "(", ")", "[", "]"}

// exprTokens are an expression's words and signs. What could end the expression or hide the rest of it is an
// error: a semicolon, a comment, a dollar quote, a backslash.
func (w FileWords) exprTokens(text string) ([]exprToken, error) {
	if len(text) > maxExpression {
		return nil, fmt.Errorf("it is longer than %d bytes", maxExpression)
	}
	var out []exprToken
	for at := 0; at < len(text); {
		rest := text[at:]
		r, size := utf8.DecodeRuneInString(rest)
		quoted := func(close byte) (int, error) {
			for i := 1; i < len(rest); i++ {
				switch {
				case rest[i] == '\\':
					return 0, errors.New(`it has a \ in quotes`)
				case rest[i] == close && i+1 < len(rest) && rest[i+1] == close:
					i++
				case rest[i] == close:
					return i + 1, nil
				}
			}
			return 0, errors.New("a quote in it is never closed")
		}
		switch {
		case unicode.IsSpace(r):
			at += size
		case r == '\'':
			end, err := quoted('\'')
			if err != nil {
				return nil, err
			}
			out, at = append(out, exprToken{exprText, rest[:end]}), at+end
		case r == '"' || r == '`' && w.Backslash || r == '[' && w.brackets():
			close := byte(r)
			if r == '[' {
				close = ']'
			}
			end, err := quoted(close)
			if err != nil {
				return nil, err
			}
			out, at = append(out, exprToken{exprQuoted, rest[:end]}), at+end
		case r >= '0' && r <= '9' || r == '.' && len(rest) > 1 && rest[1] >= '0' && rest[1] <= '9':
			end := 1
			for end < len(rest) && (rest[end] >= '0' && rest[end] <= '9' || rest[end] == '.' || rest[end] == 'e' || rest[end] == 'E' ||
				(rest[end] == '-' || rest[end] == '+') && (rest[end-1] == 'e' || rest[end-1] == 'E')) {
				end++
			}
			if !numberText.MatchString(rest[:end]) {
				return nil, fmt.Errorf("%s is no number", rest[:end])
			}
			out, at = append(out, exprToken{exprNumber, rest[:end]}), at+end
		case r == '_' || unicode.IsLetter(r):
			end := strings.IndexFunc(rest, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) })
			if end < 0 {
				end = len(rest)
			}
			out, at = append(out, exprToken{exprWord, rest[:end]}), at+end
		case strings.HasPrefix(rest, "--"), strings.HasPrefix(rest, "/*"):
			return nil, errors.New("it has a comment")
		default:
			i := slices.IndexFunc(exprSigns, func(s string) bool { return strings.HasPrefix(rest, s) })
			if i < 0 || exprSigns[i] == "#>>" && w.Backslash {
				return nil, fmt.Errorf("it has a %c", r)
			}
			out, at = append(out, exprToken{exprSign, exprSigns[i]}), at+len(exprSigns[i])
		}
	}
	return out, nil
}

func (w FileWords) brackets() bool { return w.Bits && !w.NoUpdate }

// refusedWords start a statement, a query, or a clause: no expression a column has names one but in quotes.
var refusedWords = []string{
	"select", "insert", "update", "delete", "drop", "alter", "create", "grant", "revoke", "exec", "execute", "call", "with", "union",
	"intersect", "except", "into", "values", "references", "constraint", "check", "unique", "primary", "foreign", "generated", "default",
	"identity", "on", "where", "begin", "end", "declare", "set", "truncate", "merge", "copy", "do", "go", "when", "then", "else", "stored",
	"virtual", "comment", "and", "or", "from", "having", "group", "order", "limit", "returning", "using", "as", "in", "is", "like", "between",
}

// exprReader checks that tokens are one expression and nothing after it.
type exprReader struct {
	tokens []exprToken
	at     int
	depth  int
}

// expression is an error for SQL that is not one expression a default or a check can be.
func (w FileWords) expression(text string) error {
	tokens, err := w.exprTokens(text)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		return errors.New("it is empty")
	}
	r := &exprReader{tokens: tokens}
	if err := r.expr(); err != nil {
		return err
	}
	if r.at < len(tokens) {
		return fmt.Errorf("%s does not belong after the expression", tokens[r.at].text)
	}
	return nil
}

func (r *exprReader) peek() exprToken {
	if r.at < len(r.tokens) {
		return r.tokens[r.at]
	}
	return exprToken{kind: exprSign}
}

func (r *exprReader) take(words ...string) bool {
	if !r.peek().is(words...) {
		return false
	}
	r.at++
	return true
}

func (r *exprReader) expect(word string) error {
	if !r.take(word) {
		return r.unexpected()
	}
	return nil
}

func (r *exprReader) unexpected() error {
	if r.at >= len(r.tokens) {
		return errors.New("it ends too soon")
	}
	return fmt.Errorf("%s is not expected there", r.tokens[r.at].text)
}

// expr is operands with an operator between each two.
func (r *exprReader) expr() error {
	if r.depth++; r.depth > maxExpressionDepth {
		return errors.New("it nests too deep")
	}
	defer func() { r.depth-- }()
	for {
		if err := r.operand(); err != nil {
			return err
		}
		switch {
		case r.take("and", "or", "||", "&&", "<=", ">=", "<>", "!=", "=", "<", ">", "+", "-", "*", "/", "%", "&", "|", "^", "~", "~*", "!~", "!~*", "->", "->>", "#>>", "@>", "<@"):
		case r.peek().is("not") || r.peek().is("like", "ilike", "between", "in", "similar", "regexp", "rlike", "glob"):
			r.take("not")
			switch {
			case r.take("in"):
				if err := r.list(); err != nil {
					return err
				}
				if !r.take("and", "or") {
					return nil
				}
			case r.take("similar"):
				if err := r.expect("to"); err != nil {
					return err
				}
			case !r.take("like", "ilike", "between", "regexp", "rlike", "glob"):
				return r.unexpected()
			}
		default:
			return nil
		}
	}
}

// list is expressions in parentheses, a comma between each two, or none.
func (r *exprReader) list() error {
	if err := r.expect("("); err != nil {
		return err
	}
	if r.take(")") {
		return nil
	}
	for {
		if err := r.expr(); err != nil {
			return err
		}
		if !r.take(",") {
			return r.expect(")")
		}
	}
}

func (r *exprReader) operand() error {
	for r.take("not", "-", "+", "~") {
	}
	switch t := r.peek(); {
	case t.is("("):
		if err := r.list(); err != nil {
			return err
		}
	case t.kind == exprNumber, t.kind == exprText:
		r.at++
	case t.is("case"):
		r.at++
		if err := r.cases(); err != nil {
			return err
		}
	case t.is("cast") && r.at+1 < len(r.tokens) && r.tokens[r.at+1].is("("):
		r.at += 2
		if err := r.expr(); err != nil {
			return err
		}
		if err := r.expect("as"); err != nil {
			return err
		}
		if err := r.typed(); err != nil {
			return err
		}
		if err := r.expect(")"); err != nil {
			return err
		}
	case t.is("array") && r.at+1 < len(r.tokens) && r.tokens[r.at+1].is("["):
		r.at += 2
		for !r.take("]") {
			if err := r.expr(); err != nil {
				return err
			}
			if !r.take(",") && !r.peek().is("]") {
				return r.unexpected()
			}
		}
	case t.kind == exprQuoted, t.kind == exprWord && !t.is(refusedWords...):
		if err := r.name(); err != nil {
			return err
		}
	default:
		return r.unexpected()
	}
	return r.after()
}

// name is a column, a function and what it takes, or a type before a text: DATE '2026-01-01', N'n'.
func (r *exprReader) name() error {
	r.at++
	for r.take(".") {
		if t := r.peek(); t.kind != exprWord && t.kind != exprQuoted {
			return r.unexpected()
		}
		r.at++
	}
	if r.peek().kind == exprText {
		r.at++
		return nil
	}
	if r.peek().is("(") {
		return r.list()
	}
	return nil
}

func (r *exprReader) cases() error {
	if !r.peek().is("when") {
		if err := r.expr(); err != nil {
			return err
		}
	}
	for r.take("when") {
		if err := r.expr(); err != nil {
			return err
		}
		if err := r.expect("then"); err != nil {
			return err
		}
		if err := r.expr(); err != nil {
			return err
		}
	}
	if r.take("else") {
		if err := r.expr(); err != nil {
			return err
		}
	}
	return r.expect("end")
}

// after is what may follow an operand: a cast, a subscript, IS NULL, and AT TIME ZONE.
func (r *exprReader) after() error {
	for {
		switch {
		case r.take("::"):
			if err := r.typed(); err != nil {
				return err
			}
		case r.take("["):
			if err := r.expr(); err != nil {
				return err
			}
			if err := r.expect("]"); err != nil {
				return err
			}
		case r.take("is"):
			r.take("not")
			if !r.take("null", "true", "false", "unknown", "json") {
				return r.unexpected()
			}
		case r.peek().is("at") && r.at+2 < len(r.tokens) && r.tokens[r.at+1].is("time") && r.tokens[r.at+2].is("zone"):
			r.at += 3
			if t := r.peek(); t.kind != exprText {
				return r.unexpected()
			}
			r.at++
		default:
			return nil
		}
	}
}

// typed is a cast's type.
func (r *exprReader) typed() error {
	start := r.at
	r.at = castEnd(r.tokens, r.at)
	if r.at == start || r.tokens[start].kind != exprQuoted && r.tokens[start].is(refusedWords...) {
		return r.unexpected()
	}
	return nil
}

// castEnd is where the type that starts at a token ends.
func castEnd(tokens []exprToken, at int) int {
	is := func(i int, words ...string) bool { return i < len(tokens) && tokens[i].is(words...) }
	if at >= len(tokens) || tokens[at].kind != exprWord && tokens[at].kind != exprQuoted {
		return at
	}
	first := at
	at++
	for is(at, ".") && at+1 < len(tokens) && (tokens[at+1].kind == exprWord || tokens[at+1].kind == exprQuoted) {
		at += 2
	}
	if is(first, "character", "bit") && is(at, "varying") || is(first, "double") && is(at, "precision") {
		at++
	}
	if is(at, "(") {
		end := at + 1
		for end < len(tokens) && (tokens[end].kind == exprNumber || tokens[end].is(",", "max")) {
			end++
		}
		if is(end, ")") {
			at = end + 1
		}
	}
	if is(at, "with", "without") && is(at+1, "time") && is(at+2, "zone") {
		at += 3
	}
	for is(at, "[") && is(at+1, "]") {
		at += 2
	}
	return at
}

// loose is an expression as two compare: its words in lower case, a plain name without its quotes, a cast and
// parentheses that change nothing left out.
func (w FileWords) loose(text string) string {
	text = w.plain(text)
	tokens, err := w.exprTokens(text)
	if err != nil {
		return strings.ToLower(collapse(text))
	}
	var out []exprToken
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case t.is("::"):
			i = castEnd(tokens, i+1) - 1
			continue
		case t.kind == exprWord:
			t.text = strings.ToLower(t.text)
			if t.text == "n" && i+1 < len(tokens) && tokens[i+1].kind == exprText {
				continue
			}
			if slices.Contains(w.Now, t.text) {
				t.text = "current_timestamp"
				if i+2 < len(tokens) && tokens[i+1].is("(") && tokens[i+2].is(")") {
					i += 2
				}
			}
		case t.kind == exprQuoted:
			if name := unquoted(t.text); plainName.MatchString(name) && (w.Folds || name == strings.ToLower(name)) {
				t = exprToken{exprWord, strings.ToLower(name)}
			}
		case t.is("!="):
			t.text = "<>"
		}
		out = append(out, t)
	}
	out = unwrapped(out)
	parts := make([]string, len(out))
	for i, t := range out {
		parts[i] = t.text
	}
	return strings.Join(parts, " ")
}

// unwrapped is tokens without the parentheses that change nothing: around all of it, around parentheses, around
// one token, and around a comparison that AND, OR, or NOT joins.
func unwrapped(tokens []exprToken) []exprToken {
	closes := make([]int, len(tokens))
	var open []int
	for i, t := range tokens {
		switch {
		case t.is("("):
			open = append(open, i)
		case t.is(")"):
			if len(open) == 0 {
				return tokens
			}
			closes[open[len(open)-1]] = i
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		return tokens
	}
	drop := make([]bool, len(tokens))
	beside := func(i, step int) exprToken {
		for i += step; i >= 0 && i < len(tokens); i += step {
			if !drop[i] {
				return tokens[i]
			}
		}
		return exprToken{kind: exprSign}
	}
	for i := len(tokens) - 1; i >= 0; i-- {
		end := closes[i]
		if end == 0 {
			continue
		}
		before, after := beside(i, -1), beside(end, 1)
		joined, count, depth := false, 0, 0
		for j := i + 1; j < end; j++ {
			if drop[j] {
				continue
			}
			count++
			switch t := tokens[j]; {
			case t.is("("):
				depth++
			case t.is(")"):
				depth--
			case depth == 0 && t.is("and", "or", ","):
				joined = true
			}
		}
		starts := before.text == "" || before.is("(", "and", "or", "not")
		ends := after.text == "" || after.is(")", "and", "or")
		called := before.kind != exprSign && !before.is("and", "or", "not") || before.is(")", "]")
		whole := before.text == "" && after.text == "" || before.is("(") && after.is(")") && !joined
		drop[i] = whole || count == 1 && !called || starts && ends && !joined && count > 0
		drop[end] = drop[i]
	}
	var out []exprToken
	for i, t := range tokens {
		if !drop[i] {
			out = append(out, t)
		}
	}
	return out
}
