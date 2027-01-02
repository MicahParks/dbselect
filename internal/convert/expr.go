package convert

import (
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// expr is a default or a check in terms no engine owns: an operator or a function and its operands, a column, or a
// literal.
type expr struct {
	op   op
	text string
	size string
	args []*expr
}

type op int

const (
	opColumn op = iota
	opText
	opNumber
	opBool
	opNull
	opBytes
	// opInfix is an operator between two operands, and opCall a function every engine has by one name: text says which.
	opInfix
	opCall
	opAnd
	opOr
	opNot
	opNegative
	opIsNull
	opIsNotNull
	opIn
	opBetween
	// opLength's text is the function's name, whose meaning is its engine's.
	opLength
	// opCast is a value made another type, which text names and size limits.
	opCast
	opNow
	opUTC
	opToday
	opUUID
	opSequence
)

// calls are the functions spelled alike everywhere, and special those that are not.
var (
	calls   = []string{"upper", "lower", "abs", "coalesce", "nullif"}
	special = map[string]op{
		"char_length": opLength, "character_length": opLength, "length": opLength, "len": opLength,
		"now": opNow, "current_timestamp": opNow, "localtimestamp": opNow, "transaction_timestamp": opNow, "statement_timestamp": opNow,
		"clock_timestamp": opNow, "getdate": opNow, "sysdatetime": opNow, "sysdatetimeoffset": opNow, "systimestamp": opNow, "sysdate": opNow,
		"getutcdate": opUTC, "sysutcdatetime": opUTC, "utc_timestamp": opUTC,
		"current_date": opToday, "curdate": opToday,
		"gen_random_uuid": opUUID, "uuid_generate_v4": opUUID, "uuid": opUUID, "newid": opUUID, "newsequentialid": opUUID,
		"nextval": opSequence,
	}
	// bare are the functions a dialect calls with no parentheses.
	bare = []string{"current_timestamp", "localtimestamp", "current_date", "systimestamp", "sysdate"}
	// typeWords follow a cast's ::, a type of more than one word.
	typeWords = []string{"character", "varying", "double", "precision", "with", "without", "time", "zone", "timestamp"}
)

type lexeme struct {
	kind lexemeKind
	text string
}

type lexemeKind int

const (
	lexWord lexemeKind = iota
	lexQuoted
	lexText
	lexBytes
	lexNumber
	lexSymbol
	lexEnd
)

// symbols are those of more than one character, the longest first.
var symbols = []string{"!~~", "::", "<>", "!=", "<=", ">=", "||", "~~"}

// mostLexemes bounds an expression, which is read and written by functions that call themselves: a dump may hold one of
// millions, and a stack that overflows ends the app.
const mostLexemes = 20_000

// lex splits an expression, false for one with a token no engine shares, or too long. backslashes is MySQL's text, in
// which one escapes what follows.
func lex(text string, backslashes bool) ([]lexeme, bool) {
	var out []lexeme
	// ended is where the last word did: one right before a quote says what the text in it is, as N'text' does.
	ended := -1
	word := func(c byte) bool {
		return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	for i := 0; i < len(text); {
		if len(out) == mostLexemes {
			return nil, false
		}
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'':
			prefixed := i == ended
			var b strings.Builder
			closed := false
			for i++; i < len(text); i++ {
				if text[i] == '\\' && backslashes && i+1 < len(text) {
					i++
					b.WriteByte(unescaped(text[i]))
					continue
				}
				if text[i] == '\'' {
					if i+1 < len(text) && text[i+1] == '\'' {
						b.WriteByte('\'')
						i++
						continue
					}
					i, closed = i+1, true
					break
				}
				b.WriteByte(text[i])
			}
			if !closed {
				return nil, false
			}
			token := lexeme{lexText, b.String()}
			if prefixed {
				last := len(out) - 1
				name := strings.ToLower(out[last].text)
				if name != "x" && name != "b" && name != "n" && (name != "e" || strings.Contains(token.text, `\`)) && !strings.HasPrefix(name, "_") {
					return nil, false
				}
				switch name {
				case "x":
					token.kind = lexBytes
				case "b":
					token = lexeme{lexNumber, bitsOf(token.text)}
				}
				out = out[:last]
			}
			out = append(out, token)
		case c == '"' || c == '`' || c == '[':
			end := map[byte]byte{'"': '"', '`': '`', '[': ']'}[c]
			at := strings.IndexByte(text[i+1:], end)
			if at < 0 {
				return nil, false
			}
			out = append(out, lexeme{lexQuoted, text[i+1 : i+1+at]})
			i += at + 2
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9':
			start := i
			for i < len(text) && (word(text[i]) || text[i] == '.' || (text[i] == '-' || text[i] == '+') && (text[i-1] == 'e' || text[i-1] == 'E')) {
				i++
			}
			if !engine.Numeral(text[start:i]) {
				return nil, false
			}
			out = append(out, lexeme{lexNumber, text[start:i]})
		case word(c):
			start := i
			for i < len(text) && word(text[i]) {
				i++
			}
			out, ended = append(out, lexeme{lexWord, text[start:i]}), i
		default:
			symbol := string(c)
			for _, s := range symbols {
				if strings.HasPrefix(text[i:], s) {
					symbol = s
					break
				}
			}
			out = append(out, lexeme{lexSymbol, symbol})
			i += len(symbol)
		}
	}
	return out, true
}

func unescaped(c byte) byte {
	switch c {
	case '0':
		return 0
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	}
	return c
}

// bitsOf is the number bits name.
func bitsOf(bits string) string {
	n := uint64(0)
	for _, c := range bits {
		n = n<<1 | uint64(c&1)
	}
	return strconv.FormatUint(n, 10)
}

type parser struct {
	tokens  []lexeme
	at      int
	columns []string
	failed  bool
}

// parse reads a source's expression, nil for one that is not every engine's.
func parse(text string, columns []string, backslashes bool) *expr {
	tokens, ok := lex(text, backslashes)
	if !ok || len(tokens) == 0 {
		return nil
	}
	p := &parser{tokens: tokens, columns: columns}
	e := p.or()
	if p.failed || p.at < len(p.tokens) {
		return nil
	}
	return e
}

func (p *parser) peek() lexeme {
	if p.at < len(p.tokens) {
		return p.tokens[p.at]
	}
	return lexeme{kind: lexEnd}
}

func (p *parser) word(words ...string) bool {
	t := p.peek()
	if t.kind == lexWord && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, t.text) }) {
		p.at++
		return true
	}
	return false
}

func (p *parser) symbol(symbols ...string) string {
	if t := p.peek(); t.kind == lexSymbol && slices.Contains(symbols, t.text) {
		p.at++
		return t.text
	}
	return ""
}

func (p *parser) fail() *expr {
	p.failed = true
	p.at = len(p.tokens)
	return &expr{op: opNull}
}

func (p *parser) need(symbol string) {
	if p.symbol(symbol) == "" {
		p.fail()
	}
}

func (p *parser) or() *expr {
	left := p.and()
	for !p.failed && p.word("or") {
		left = &expr{op: opOr, args: []*expr{left, p.and()}}
	}
	return left
}

func (p *parser) and() *expr {
	left := p.not()
	for !p.failed && p.word("and") {
		left = &expr{op: opAnd, args: []*expr{left, p.not()}}
	}
	return left
}

func (p *parser) not() *expr {
	if p.word("not") {
		return &expr{op: opNot, args: []*expr{p.not()}}
	}
	return p.comparison()
}

func (p *parser) comparison() *expr {
	left := p.sum()
	for !p.failed {
		if p.word("is") {
			kind := opIsNull
			if p.word("not") {
				kind = opIsNotNull
			}
			if !p.word("null") {
				return p.fail()
			}
			left = &expr{op: kind, args: []*expr{left}}
			continue
		}
		negated := p.word("not")
		var e *expr
		switch symbol := ""; {
		case p.word("in"):
			p.need("(")
			e = &expr{op: opIn, args: append([]*expr{left}, p.list(")")...)}
		case p.word("between"):
			low := p.sum()
			if !p.word("and") {
				return p.fail()
			}
			e = &expr{op: opBetween, args: []*expr{left, low, p.sum()}}
		case negated:
			return p.fail()
		default:
			if symbol = p.symbol("=", "<>", "!=", "<=", ">=", "<", ">"); symbol == "" {
				return left
			}
			if symbol == "!=" {
				symbol = "<>"
			}
			if symbol == "=" && p.word("any") {
				e = p.any(left)
				break
			}
			e = &expr{op: opInfix, text: symbol, args: []*expr{left, p.sum()}}
		}
		if negated {
			e = &expr{op: opNot, args: []*expr{e}}
		}
		left = e
	}
	return left
}

// any reads PostgreSQL's = ANY (ARRAY[…]), which is how it keeps an IN.
func (p *parser) any(left *expr) *expr {
	depth := 0
	for p.symbol("(") != "" {
		depth++
	}
	if depth == 0 || !p.word("array") || p.peek().kind != lexQuoted {
		return p.fail()
	}
	// The list was lexed as a name in brackets.
	inside, ok := lex(p.peek().text, false)
	if !ok {
		return p.fail()
	}
	p.at++
	inner := &parser{tokens: append(inside, lexeme{lexSymbol, ")"}), columns: p.columns}
	values := inner.list(")")
	if inner.failed || inner.at < len(inner.tokens) {
		return p.fail()
	}
	// The list's own cast is to what its values are compared as.
	for ; depth > 0; depth-- {
		p.cast(&expr{op: opNull})
		p.need(")")
	}
	return &expr{op: opIn, args: append([]*expr{left}, values...)}
}

func (p *parser) list(end string) []*expr {
	var out []*expr
	for !p.failed {
		out = append(out, p.or())
		if p.symbol(",") == "" {
			p.need(end)
			break
		}
	}
	return out
}

func (p *parser) sum() *expr {
	left := p.product()
	for !p.failed {
		symbol := p.symbol("+", "-", "||")
		if symbol == "" {
			break
		}
		left = &expr{op: opInfix, text: symbol, args: []*expr{left, p.product()}}
	}
	return left
}

func (p *parser) product() *expr {
	left := p.unary()
	for !p.failed && p.symbol("*") != "" {
		left = &expr{op: opInfix, text: "*", args: []*expr{left, p.unary()}}
	}
	return left
}

func (p *parser) unary() *expr {
	if p.symbol("-") != "" {
		inner := p.unary()
		if inner.op == opNumber && !strings.HasPrefix(inner.text, "-") {
			return &expr{op: opNumber, text: "-" + inner.text}
		}
		return &expr{op: opNegative, args: []*expr{inner}}
	}
	p.symbol("+")
	return p.primary()
}

func (p *parser) primary() *expr {
	t := p.peek()
	p.at++
	var e *expr
	switch t.kind {
	case lexText:
		e = &expr{op: opText, text: t.text}
	case lexNumber:
		e = &expr{op: opNumber, text: t.text}
	case lexBytes:
		e = &expr{op: opBytes, text: t.text}
	case lexQuoted:
		e = p.column(t.text, true)
	case lexWord:
		e = p.named(t.text)
	case lexSymbol:
		if t.text != "(" {
			return p.fail()
		}
		e = p.or()
		p.need(")")
	default:
		return p.fail()
	}
	return p.cast(e)
}

// cast reads PostgreSQL's ::type after a value.
func (p *parser) cast(e *expr) *expr {
	for !p.failed && p.symbol("::") != "" {
		e = p.typed(e)
	}
	return e
}

// typed reads a type's name, and is e made that type: e itself where that changes nothing of it.
func (p *parser) typed(e *expr) *expr {
	t := p.peek()
	if t.kind != lexWord && t.kind != lexQuoted {
		return p.fail()
	}
	p.at++
	name := []string{strings.ToLower(t.text)}
	words := func() {
		for p.word(typeWords...) {
			name = append(name, strings.ToLower(p.tokens[p.at-1].text))
		}
	}
	words()
	if p.symbol(".") != "" {
		name = []string{strings.ToLower(p.peek().text)}
		p.at++
	}
	size := ""
	if p.symbol("(") != "" {
		for p.at < len(p.tokens) && p.symbol(")") == "" {
			size += p.peek().text
			p.at++
		}
		words()
	}
	if t := p.peek(); t.kind == lexQuoted && t.text == "" {
		p.at++
	}
	out := &expr{op: opCast, text: strings.Join(name, " "), size: size, args: []*expr{e}}
	if out.constant() {
		return e
	}
	return out
}

// The names of types a cast is known by, whatever the engine.
var (
	textTypes    = []string{"text", "character varying", "varchar", "nvarchar", "character", "char", "nchar", "bpchar"}
	integerTypes = map[string]int{"smallint": 16, "int2": 16, "integer": 32, "int": 32, "int4": 32, "bigint": 64, "int8": 64}
	decimalTypes = []string{"numeric", "decimal"}
)

// constant reports a cast of a literal that leaves it as it is written.
func (e *expr) constant() bool {
	of := e.args[0]
	first, second, _ := strings.Cut(e.size, ",")
	size, err := strconv.Atoi(first)
	sized := err == nil
	scale, _ := strconv.Atoi(second)
	_, fraction, _ := strings.Cut(of.text, ".")
	whole := !strings.ContainsAny(of.text, ".eE")
	_, integer := integerTypes[e.text]
	moment := strings.HasPrefix(e.text, "time") || strings.HasPrefix(e.text, "datetime")
	switch of.op {
	case opNull:
		return true
	case opBool:
		return e.text == "boolean" || e.text == "bool"
	case opBytes:
		return e.size == "" && (e.text == "bytea" || e.text == "varbinary")
	case opNumber:
		switch {
		case integer, e.text == "tinyint":
			return whole
		case e.text == "bit":
			return of.text == "0" || of.text == "1"
		case slices.Contains(decimalTypes, e.text):
			return e.size == "" || !strings.ContainsAny(of.text, "eE") && len(fraction) <= scale
		case e.text == "double precision", e.text == "float8", e.text == "float" && e.size == "":
			return len(of.text) <= 15
		}
	case opText:
		switch {
		case slices.Contains(textTypes, e.text):
			if e.text == "character" || e.text == "char" {
				size, sized = max(size, 1), true
			}
			return !sized || utf8.RuneCountInString(of.text) <= size
		case e.text == "date":
			return !strings.Contains(of.text, ":")
		case moment:
			return !sized || len(strings.TrimRight(fraction, "0123456789")) == 0 && len(fraction) <= size
		}
		return e.size == ""
	}
	return false
}

// uncast is e without its casts, for what asks only which values keep a rule.
func (e *expr) uncast() *expr {
	for e.op == opCast {
		e = e.args[0]
	}
	for i := range e.args {
		e.args[i] = e.args[i].uncast()
	}
	return e
}

func (p *parser) column(name string, quoted bool) *expr {
	i := slices.Index(p.columns, name)
	if i < 0 && !quoted {
		i = slices.IndexFunc(p.columns, func(c string) bool { return strings.EqualFold(c, name) })
	}
	if i < 0 {
		return p.fail()
	}
	return &expr{op: opColumn, text: p.columns[i]}
}

func (p *parser) named(name string) *expr {
	lower := strings.ToLower(name)
	switch lower {
	case "null":
		return &expr{op: opNull}
	case "true", "false":
		return &expr{op: opBool, text: lower}
	case "date", "timestamp", "time":
		// A literal with its type before it.
		if t := p.peek(); t.kind == lexText {
			p.at++
			return &expr{op: opText, text: t.text}
		}
	}
	if p.peek().kind == lexSymbol && p.peek().text == "(" {
		p.at++
		var args []*expr
		if lower == "convert" || lower == "cast" {
			return p.converted(lower)
		}
		if p.symbol(")") == "" {
			args = p.list(")")
		}
		if p.failed {
			return p.fail()
		}
		if kind, ok := special[lower]; ok {
			if kind != opLength {
				return &expr{op: kind}
			}
			if len(args) != 1 {
				return p.fail()
			}
			return &expr{op: kind, text: lower, args: args}
		}
		if slices.Contains(calls, lower) && len(args) > 0 {
			return &expr{op: opCall, text: strings.ToUpper(lower), args: args}
		}
		return p.fail()
	}
	if slices.Contains(bare, lower) && !slices.Contains(p.columns, name) {
		return &expr{op: special[lower]}
	}
	return p.column(name, false)
}

// converted reads SQL Server's CONVERT([type], value) and CAST(value AS type), of a literal alone.
func (p *parser) converted(call string) *expr {
	at := p.at
	if call == "convert" {
		p.typed(&expr{op: opNull})
		p.need(",")
	}
	e := p.or()
	if p.failed || e.op != opText && e.op != opNumber && e.op != opNull && e.op != opBool {
		return p.fail()
	}
	if call == "cast" {
		if !p.word("as") {
			return p.fail()
		}
		e = p.typed(e)
		p.need(")")
		return e
	}
	p.need(")")
	after := p.at
	p.at = at
	e = p.typed(e)
	p.at = after
	// SQL Server's own size of a type that says none.
	if e.op != opCast && len(e.text) > 0 {
		switch name := strings.ToLower(p.tokens[at].text); {
		case p.tokens[at+1].text == "(":
		case slices.Contains(decimalTypes, name) && strings.Contains(e.text, "."),
			slices.Contains(textTypes, name) && name != "text" && utf8.RuneCountInString(e.text) > 30:
			return p.fail()
		}
	}
	return e
}

// writer spells expressions in the target's SQL.
type writer struct {
	e     engine.ConvertExpressions
	quote func(parts ...string) string
	// column is the target's column for a source's, nil where it has none.
	column func(source string) *Column
	// source and target are the engines whose functions and comparisons the expression is read and written in.
	source, target dbselectv1.Engine
	// failed says why the expression has no translation; empty where it has one.
	failed string
}

// either reports a source or a target of the engine.
func (w *writer) either(e dbselectv1.Engine) bool { return w.source == e || w.target == e }

func (w *writer) fail(why string) string {
	if w.failed == "" {
		w.failed = why
	}
	return ""
}

// condition writes e where a truth is asked for.
func (w *writer) condition(e *expr) string {
	switch e.op {
	case opAnd, opOr:
		word := " AND "
		if e.op == opOr {
			word = " OR "
		}
		return "(" + w.condition(e.args[0]) + word + w.condition(e.args[1]) + ")"
	case opNot:
		return "NOT (" + w.condition(e.args[0]) + ")"
	case opIsNull:
		return w.value(e.args[0], nil) + " IS NULL"
	case opIsNotNull:
		return w.value(e.args[0], nil) + " IS NOT NULL"
	case opCast:
		if w.casts(e) {
			return w.condition(e.args[0])
		}
	case opIn:
		c := w.typeOf(e.args[0])
		for _, v := range e.args[1:] {
			w.compares(e.args[0], "=", v)
		}
		values := make([]string, len(e.args)-1)
		for i, v := range e.args[1:] {
			values[i] = w.value(v, c)
		}
		return w.e.Spelled.OneOf(w.value(e.args[0], nil), engine.Compared{}, values, nil)
	case opBetween:
		c := w.typeOf(e.args[0])
		w.compares(e.args[0], ">=", e.args[1])
		w.compares(e.args[0], "<=", e.args[2])
		return w.e.Spelled.Between(w.value(e.args[0], nil), w.value(e.args[1], c), w.value(e.args[2], c))
	case opInfix:
		if slices.Contains([]string{"=", "<>", "<", "<=", ">", ">="}, e.text) {
			w.compares(e.args[0], e.text, e.args[1])
			left, right := w.typeOf(e.args[0]), w.typeOf(e.args[1])
			return w.value(e.args[0], right) + " " + w.e.Spelled.Op("", e.text) + " " + w.value(e.args[1], left)
		}
	case opColumn:
		if c := w.typeOf(e); c != nil && c.from.t.Kind == engine.KindBool {
			return w.value(e, nil) + " " + w.e.Spelled.Op("", "=") + " " + w.truth(true, c)
		}
	}
	return w.fail("it has no translation")
}

// compares refuses a comparison that two databases may answer otherwise.
func (w *writer) compares(a *expr, symbol string, b *expr) {
	left, right := w.typeOf(a), w.typeOf(b)
	if left != nil && right != nil && left.from.t.Kind != right.from.t.Kind && (!left.reckons() || !right.reckons()) {
		w.fail("it compares two columns of different types")
	}
	for _, side := range [][2]*expr{{a, b}, {b, a}} {
		c, other := w.typeOf(side[0]), side[1]
		if c == nil || side[0].op == opLength {
			continue
		}
		switch kind := c.from.t.Kind; {
		case kind == engine.KindJSON, kind == engine.KindOwn:
			w.fail("it compares " + c.SourceType)
		case kind == engine.KindText && other.op == opNumber:
			w.fail("it compares text with a number")
		case kind == engine.KindText && strings.ContainsAny(symbol, "<>") && symbol != "<>" && (other.op != opText || other.text != ""):
			w.fail("the order of text is each database's own")
		case kind == engine.KindFloat && c.from.t.Bits == 32 && other.op == opNumber && strings.ContainsAny(other.text, ".eE"):
			w.fail("a 32-bit number is rounded before one database compares it, and after in another")
		}
	}
}

func (c *Column) reckons() bool {
	return c.from.t.Kind == engine.KindNumber || c.from.t.Kind == engine.KindFloat
}

// casts reports a cast that changes no value of what it is made of, and fails on any other.
func (w *writer) casts(e *expr) bool {
	of := e.args[0]
	same := false
	c := w.typeOf(of)
	switch {
	case w.textual(of):
		n, err := strconv.Atoi(e.size)
		same = slices.Contains(textTypes, e.text) && (e.size == "" && e.text != "character" && e.text != "char" ||
			err == nil && of.op == opColumn && c.from.t.Length > 0 && c.from.t.Length <= n && c.from.t.Unit != engine.UnitBytes)
	case c == nil || of.op == opLength || e.size != "":
	case c.from.t.Kind == engine.KindNumber:
		bits := integerTypes[e.text]
		whole := c.from.t.Bits > 0 && c.from.t.Scale == 0 && !c.from.t.Unsigned
		same = of.op == opColumn && (slices.Contains(decimalTypes, e.text) || whole && bits >= c.from.t.Bits ||
			whole && c.from.t.Bits <= 32 && e.text == "double precision")
	case c.from.t.Kind == engine.KindFloat:
		same = e.text == "double precision"
	case c.from.t.Kind == engine.KindBool:
		same = e.text == "boolean"
	case c.from.t.Kind == engine.KindDate:
		same = e.text == "date" && of.op == opColumn
	case c.from.t.Kind == engine.KindTimestamp:
		same = e.text == "timestamp without time zone" && of.op == opColumn
	case c.from.t.Kind == engine.KindInstant:
		same = e.text == "timestamp with time zone" && of.op == opColumn
	}
	if !same {
		w.fail("its cast to " + e.text + " may change a value")
	}
	return same
}

// textual reports an expression whose value is text in every database, and no column that pads it.
func (w *writer) textual(e *expr) bool {
	switch e.op {
	case opText:
		return true
	case opColumn:
		c := w.column(e.text)
		return c != nil && c.from.t.Kind == engine.KindText && !c.from.t.Fixed && !c.from.carried
	case opCast:
		return slices.Contains(textTypes, e.text) && w.textual(e.args[0])
	case opCall:
		return e.text != "ABS" && !slices.ContainsFunc(e.args, func(a *expr) bool { return a.op != opNull && !w.textual(a) })
	case opInfix:
		return e.text == "||"
	}
	return false
}

// length writes a length, which one engine counts in characters and another in bytes.
func (w *writer) length(e *expr) string {
	mysql := w.source == dbselectv1.Engine_ENGINE_MYSQL || w.source == dbselectv1.Engine_ENGINE_MARIADB
	of := w.value(e.args[0], nil)
	switch {
	case !w.textual(e.args[0]):
		return w.fail("it measures what is no text, or is padded")
	case mysql && e.text == "length":
		return w.fail("it counts bytes")
	case e.text == "len" && w.target == dbselectv1.Engine_ENGINE_ORACLE:
		return w.fail("it counts no space at the end")
	case e.text == "len":
		of = w.e.Spelled.Func("RTRIM") + "(" + of + ")"
	}
	return "(" + strings.ReplaceAll(w.e.Length, "%s", of) + ")"
}

// typeOf is the column whose type a literal beside e is written in.
func (w *writer) typeOf(e *expr) *Column {
	switch e.op {
	case opColumn:
		return w.column(e.text)
	case opNegative, opCall, opCast:
		return w.typeOf(e.args[0])
	case opInfix:
		if c := w.typeOf(e.args[0]); c != nil {
			return c
		}
		return w.typeOf(e.args[1])
	}
	return nil
}

func (w *writer) truth(is bool, c *Column) string {
	if c != nil && c.holds.Kind != engine.KindBool {
		if is {
			return "1"
		}
		return "0"
	}
	if is {
		return w.e.True
	}
	return w.e.False
}

// value writes e as a value beside column c, or alone where c is nil.
func (w *writer) value(e *expr, c *Column) string {
	switch e.op {
	case opColumn:
		column := w.column(e.text)
		if column == nil {
			return w.fail("it names " + e.text + ", which is not converted")
		}
		if column.from.carried && c == nil && column.holds.Kind == engine.KindText && column.from.t.Kind != engine.KindText {
			return w.fail(e.text + " is kept as text")
		}
		return w.quote(column.Target)
	case opNull:
		return "NULL"
	case opCast:
		if !w.casts(e) {
			return ""
		}
		return w.value(e.args[0], c)
	case opText, opNumber, opBool, opBytes:
		if e.op == opText && e.text == "" && w.either(dbselectv1.Engine_ENGINE_ORACLE) {
			return w.fail("Oracle takes empty text for NULL")
		}
		if c == nil {
			switch e.op {
			case opText:
				return w.e.Text(e.text)
			case opNumber:
				return e.text
			case opBool:
				return w.truth(e.text == "true", nil)
			}
			return w.fail("it has no translation")
		}
		return c.literal(w, e)
	case opNegative:
		return w.e.Spelled.Op("", "-") + "(" + w.value(e.args[0], nil) + ")"
	case opLength:
		return w.length(e)
	case opCall:
		if (e.text == "UPPER" || e.text == "LOWER") && w.either(dbselectv1.Engine_ENGINE_SQLITE) {
			return w.fail("SQLite changes the case of no letter but A to Z")
		}
		args := make([]string, len(e.args))
		for i, a := range e.args {
			var beside *Column
			if a.op == opText || a.op == opNumber || a.op == opBool {
				beside = w.typeOf(e)
			}
			args[i] = w.value(a, beside)
		}
		switch e.text {
		case "COALESCE", "NULLIF":
			// NULLIF compares by the operator =, which none of its own names.
			if e.text == "NULLIF" && w.e.Spelled.Builtin != "" && len(args) == 2 {
				return "CASE WHEN " + args[0] + " " + w.e.Spelled.Op("", "=") + " " + args[1] + " THEN NULL ELSE " + args[0] + " END"
			}
			return e.text + "(" + strings.Join(args, ", ") + ")"
		}
		return w.e.Spelled.Func(e.text) + "(" + strings.Join(args, ", ") + ")"
	case opInfix:
		symbol := e.text
		switch symbol {
		case "+", "-", "*":
		case "||":
			switch symbol = w.e.Concat; {
			case symbol == "", !w.textual(e.args[0]), !w.textual(e.args[1]):
				return w.fail("it joins what may be no text")
			case w.either(dbselectv1.Engine_ENGINE_ORACLE):
				return w.fail("Oracle joins a NULL as empty text")
			}
		default:
			return w.fail("it has no translation")
		}
		if t := w.typeOf(e); t != nil && t.from.t.Kind != engine.KindNumber && t.from.t.Kind != engine.KindFloat && e.text != "||" {
			return w.fail("it reckons with a date")
		}
		return "(" + w.value(e.args[0], nil) + " " + w.e.Spelled.Op("", symbol) + " " + w.value(e.args[1], nil) + ")"
	}
	return w.fail("it has no translation")
}

func unhex(text string) ([]byte, error) { return hex.DecodeString(text) }
