package oracle

import (
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// program is a unit's source as the debugger needs it, which lists no variable: its routines and blocks, each with what
// it declares. It reads any source, and of one it does not follow it leaves out what it did not find.
type program struct {
	text   []rune
	tokens []sqlsplit.Token
	// lines are the characters each line starts at.
	lines []int
	// root is the unit: a package's declarations, or the one routine or block.
	root *scope
	// body is the line a trigger's own code starts on, which its debugger counts from, else 1.
	body int
	// compound is a compound trigger, whose sections are blocks of the root.
	compound bool
	at       int
}

type scopeKind int

const (
	// unitScope holds a package's or a type's declarations.
	unitScope scopeKind = iota
	routineScope
	blockScope
	loopScope
)

// scope is a part of a unit whose names hold within it.
type scope struct {
	kind scopeKind
	// name is a routine's.
	name string
	// from and to are its lines, and first and last its tokens.
	from, to    int
	first, last int
	variables   []variable
	types       map[string]string
	cursors     map[string]string
	outer       *scope
	inner       []*scope
}

// variable is a name a scope declares, its type as it is written there.
type variable struct {
	name, dataType string
	line           int
	argument       bool
	constant       bool
	// query is the query a cursor loop's record is a row of, or the name of its cursor.
	query, cursor string
}

func parsePLSQL(source string) *program {
	p := &program{text: []rune(source), tokens: sqlsplit.Tokens(source, sqlsplit.Oracle), lines: []int{0}, body: 1}
	for i, c := range p.text {
		if c == '\n' {
			p.lines = append(p.lines, i+1)
		}
	}
	p.root = &scope{from: 1, to: len(p.lines), last: len(p.tokens)}
	p.unit()
	return p
}

// word is the i-th token in upper case where it is a bare word, and empty elsewhere.
func (p *program) word(i int) string {
	if i < 0 || i >= len(p.tokens) || p.tokens[i].Kind != sqlsplit.Word {
		return ""
	}
	return strings.ToUpper(p.tokens[i].Text)
}

func (p *program) mark(i int, text string) bool {
	return i >= 0 && i < len(p.tokens) && p.tokens[i].Kind == sqlsplit.Mark && p.tokens[i].Text == text
}

// name is the i-th token as the dictionary has the name, empty where it is none.
func (p *program) name(i int) string {
	if i < 0 || i >= len(p.tokens) || p.tokens[i].Kind != sqlsplit.Word && p.tokens[i].Kind != sqlsplit.Quoted {
		return ""
	}
	return folded(p.tokens[i].Name(sqlsplit.Oracle))
}

// commits is the verb of the definition a literal at the i-th token holds, which Oracle commits before: empty where it
// holds none. known is false where more than a literal makes the statement.
func (p *program) commits(i int) (verb string, known bool) {
	if i >= len(p.tokens) || p.tokens[i].Kind != sqlsplit.Literal || p.mark(i+1, "|") {
		return "", false
	}
	words := sqlsplit.Words(strings.TrimLeft(p.tokens[i].Text, "nNqQ'[{(<! \t\r\n"), sqlsplit.Oracle, 2)
	if len(words) == 0 {
		return "", false
	}
	verb = strings.ToUpper(words[0])
	if !slices.Contains(definitions, verb) || verb == "ALTER" && len(words) > 1 && slices.Contains([]string{"SESSION", "SYSTEM"}, strings.ToUpper(words[1])) {
		return "", true
	}
	return verb, true
}

// line is the line the i-th token stands on, from 1.
func (p *program) line(i int) int {
	if len(p.tokens) == 0 {
		return 1
	}
	offset := p.tokens[min(max(i, 0), len(p.tokens)-1)].Offset
	n, found := slices.BinarySearch(p.lines, offset)
	if found {
		n++
	}
	return n
}

// written is the source from token i up to token j.
func (p *program) written(i, j int) string {
	if i >= j || i >= len(p.tokens) {
		return ""
	}
	return string(p.text[p.tokens[i].Offset:p.tokens[min(j, len(p.tokens))-1].End])
}

func (p *program) done() bool { return p.at >= len(p.tokens) }

// skipTo moves to the next token at depth or less that is one of words, or to the end.
func (p *program) skipTo(depth int, words ...string) {
	for ; !p.done(); p.at++ {
		t := p.tokens[p.at]
		if t.Depth > depth {
			continue
		}
		if t.Kind == sqlsplit.Mark && slices.Contains(words, t.Text) || slices.Contains(words, p.word(p.at)) {
			return
		}
	}
}

func (p *program) unit() {
	for p.word(p.at) == "CREATE" || p.word(p.at) == "OR" || p.word(p.at) == "REPLACE" || p.word(p.at) == "EDITIONABLE" || p.word(p.at) == "NONEDITIONABLE" {
		p.at++
	}
	switch p.word(p.at) {
	case "FUNCTION", "PROCEDURE":
		p.routine(p.root)
	case "PACKAGE", "TYPE":
		p.skipTo(0, "IS", "AS")
		p.at++
		p.declarations(p.root)
		if p.word(p.at) == "BEGIN" {
			p.at++
			p.statements(p.root)
		}
	case "TRIGGER":
		p.trigger()
	default:
		p.statements(p.root)
	}
}

func (p *program) trigger() {
	p.at++
	p.skipTo(0, "DECLARE", "BEGIN", "COMPOUND", "CALL")
	for p.named(p.at) {
		p.at++
		p.skipTo(0, "DECLARE", "BEGIN", "COMPOUND", "CALL")
	}
	p.body = p.line(p.at)
	if p.word(p.at) != "COMPOUND" {
		p.statements(p.root)
		return
	}
	p.compound = true
	p.at += 2
	p.declarations(p.root)
	// Each timing point is a block: BEFORE EACH ROW IS … END BEFORE EACH ROW;
	for !p.done() {
		p.skipTo(0, "IS", "AS")
		if p.done() {
			return
		}
		s := p.open(p.root, blockScope, p.at)
		p.at++
		p.declarations(s)
		if p.word(p.at) == "BEGIN" {
			p.at++
			p.statements(s)
		}
		p.close(s)
		p.skipTo(0, ";")
		p.at++
	}
}

// named reports a word of a trigger's head that names an object, as in TRIGGER call ON compound.
func (p *program) named(i int) bool {
	return !p.done() && (p.mark(i-1, ".") || p.mark(i-1, ",") || slices.Contains([]string{"TRIGGER", "ON", "OF", "AS", "FOLLOWS", "PRECEDES"}, p.word(i-1)) ||
		p.word(i) == "COMPOUND" && p.word(i+1) != "TRIGGER")
}

func (p *program) open(outer *scope, kind scopeKind, first int) *scope {
	s := &scope{kind: kind, outer: outer, from: p.line(first), first: first}
	outer.inner = append(outer.inner, s)
	return s
}

func (p *program) close(s *scope) {
	s.last = min(p.at+1, len(p.tokens))
	s.to = p.line(s.last - 1)
}

// routine reads a FUNCTION or a PROCEDURE, whose declaration alone may be here.
func (p *program) routine(outer *scope) {
	s := p.open(outer, routineScope, p.at)
	p.at++
	s.name = p.name(p.at)
	p.at++
	for p.mark(p.at, ".") {
		s.name = p.name(p.at + 1)
		p.at += 2
	}
	if p.mark(p.at, "(") {
		s.variables = p.arguments()
	}
	p.skipTo(0, "IS", "AS", ";")
	if p.done() || p.mark(p.at, ";") {
		outer.inner = outer.inner[:len(outer.inner)-1]
		p.at++
		return
	}
	p.at++
	p.declarations(s)
	if p.word(p.at) == "BEGIN" {
		p.at++
		p.statements(s)
	}
	p.skipTo(0, ";")
	p.close(s)
	p.at++
}

// arguments reads a parenthesized list, and leaves what follows it next.
func (p *program) arguments() []variable {
	var out []variable
	depth := p.tokens[p.at].Depth + 1
	p.at++
	for !p.done() {
		first := p.at
		p.skipTo(depth, ",", ")")
		for p.mark(p.at, ")") && p.tokens[p.at].Depth == depth {
			p.at++
			p.skipTo(depth, ",", ")")
		}
		if p.name(first) != "" {
			from := first + 1
			for w := p.word(from); w == "IN" || w == "OUT" || w == "NOCOPY"; w = p.word(from) {
				from++
			}
			out = append(out, variable{name: p.name(first), dataType: p.written(from, p.typeEnd(from, p.at)), line: p.line(first), argument: true})
		}
		closes := p.mark(p.at, ")")
		p.at++
		if closes {
			break
		}
	}
	return out
}

// typeEnd is where the type that starts at i ends, before until: at NOT NULL, :=, or DEFAULT.
func (p *program) typeEnd(i, until int) int {
	depth := 0
	if i < len(p.tokens) {
		depth = p.tokens[i].Depth
	}
	for ; i < until; i++ {
		if p.tokens[i].Depth > depth {
			continue
		}
		if w := p.word(i); w == "DEFAULT" || w == "NOT" && p.word(i+1) == "NULL" || p.mark(i, ":") && p.mark(i+1, "=") {
			return i
		}
	}
	return until
}

// declarations reads up to the BEGIN or the END that ends them, which is next.
func (p *program) declarations(s *scope) {
	for !p.done() {
		first := p.at
		switch w := p.word(p.at); w {
		case "BEGIN", "END":
			return
		case "BEFORE", "AFTER", "INSTEAD":
			// A compound trigger's first timing point.
			if p.body > 1 || p.word(0) == "TRIGGER" {
				return
			}
		case "FUNCTION", "PROCEDURE":
			p.routine(s)
			continue
		case "MEMBER", "STATIC", "CONSTRUCTOR", "MAP", "ORDER", "OVERRIDING", "FINAL", "INSTANTIABLE", ",":
			if next := p.word(p.at + 1); next == "FUNCTION" || next == "PROCEDURE" || next == "MEMBER" {
				p.at++
				continue
			}
		case "PRAGMA":
			p.skipTo(p.tokens[p.at].Depth, ";")
			p.at++
			continue
		case "TYPE", "SUBTYPE":
			name := p.name(p.at + 1)
			if next := p.word(p.at + 2); next == "IS" {
				from := p.at + 3
				p.skipTo(p.tokens[p.at].Depth, ";")
				if s.types == nil {
					s.types = map[string]string{}
				}
				s.types[name] = p.written(from, p.at)
				p.at++
				continue
			}
		case "CURSOR":
			name, depth := p.name(p.at+1), p.tokens[p.at].Depth
			p.at += 2
			p.skipTo(depth, "IS", ";")
			from := p.at + 1
			p.skipTo(depth, ";")
			if s.cursors == nil {
				s.cursors = map[string]string{}
			}
			s.cursors[name] = p.written(from, p.at)
			p.at++
			continue
		}
		depth := p.tokens[p.at].Depth
		p.skipTo(depth, ";")
		if name := p.name(first); name != "" && p.at > first+1 {
			from, constant := first+1, false
			if p.word(from) == "CONSTANT" {
				from, constant = from+1, true
			}
			if dataType := p.written(from, p.typeEnd(from, p.at)); dataType != "" && !strings.EqualFold(dataType, "EXCEPTION") {
				s.variables = append(s.variables, variable{name: name, dataType: dataType, line: p.line(first), constant: constant})
			}
		}
		p.at++
	}
}

// statements reads a body up to the END that ends it, which is next, and with it the blocks and loops inside.
func (p *program) statements(s *scope) {
	// open are the words whose END is still to come, and scopes the blocks and loops among them.
	type part struct {
		word  string
		scope *scope
	}
	var open []part
	in := func() *scope {
		for _, o := range slices.Backward(open) {
			if o.scope != nil {
				return o.scope
			}
		}
		return s
	}
	starts := true
	for !p.done() {
		w := p.word(p.at)
		began := starts
		starts = p.mark(p.at, ";") || slices.Contains([]string{"BEGIN", "THEN", "ELSE", "LOOP", "EXCEPTION"}, w) ||
			p.mark(p.at, ">") && p.mark(p.at-1, ">")
		if p.mark(p.at-1, ".") || p.mark(p.at-1, "$") || p.mark(p.at-1, "%") || p.mark(p.at-1, ":") {
			// A field, $IF and $END, and :NEW.
			w = ""
		}
		switch w {
		case "DECLARE", "BEGIN":
			if !began {
				break
			}
			b := p.open(in(), blockScope, p.at)
			p.at++
			if w == "DECLARE" {
				p.declarations(b)
				p.at++
			}
			open = append(open, part{w, b})
			starts = true
			continue
		case "IF", "CASE":
			open = append(open, part{w, nil})
		case "FOR":
			if !began {
				break
			}
			l := p.open(in(), loopScope, p.at)
			p.loop(l)
			if p.word(p.at) != "LOOP" {
				l.outer.inner = l.outer.inner[:len(l.outer.inner)-1]
				continue
			}
			open = append(open, part{"LOOP", l})
			starts = true
		case "LOOP":
			open = append(open, part{w, nil})
		case "END":
			if len(open) == 0 {
				return
			}
			last := open[len(open)-1]
			open = open[:len(open)-1]
			if next := p.word(p.at + 1); next == "IF" || next == "LOOP" || next == "CASE" {
				p.at++
			}
			if last.scope != nil {
				p.close(last.scope)
			}
		}
		p.at++
	}
	for _, o := range open {
		if o.scope != nil {
			p.close(o.scope)
		}
	}
}

// loop reads a FOR loop's head up to its LOOP, and declares what it counts or walks in.
func (p *program) loop(l *scope) {
	first, depth := p.at+1, p.tokens[p.at].Depth
	p.skipTo(depth, "IN", ";")
	in := p.at + 1
	p.skipTo(depth, "LOOP", ";")
	v := variable{name: p.name(first), line: p.line(first), constant: true}
	switch {
	case p.mark(in, "(") && (p.word(in+1) == "SELECT" || p.word(in+1) == "WITH"):
		v.query = p.written(in+1, p.at-1)
	case p.ranges(in, p.at):
		v.dataType = "PLS_INTEGER"
	default:
		v.cursor = p.written(in, p.at)
		if i := strings.IndexByte(v.cursor, '('); i >= 0 {
			v.cursor = strings.TrimSpace(v.cursor[:i])
		}
	}
	if v.name != "" {
		l.variables = append(l.variables, v)
	}
}

// ranges reports two dots between the tokens i and j.
func (p *program) ranges(i, j int) bool {
	for ; i+1 < j; i++ {
		if p.mark(i, ".") && p.mark(i+1, ".") && p.tokens[i].End == p.tokens[i+1].Offset {
			return true
		}
		// 1..10 is a number, then its dots.
		if p.tokens[i].Kind == sqlsplit.Literal && strings.Contains(p.tokens[i].Text, "..") {
			return true
		}
	}
	return false
}

// within is the innermost scope that holds the line, in the routine path names where it names one: P.INNER_P.
func (p *program) within(path string, line int) *scope {
	s := p.root
	if path != "" {
		if r := p.routineOf(path, line); r != nil {
			s = r
		}
	}
	for {
		i := slices.IndexFunc(s.inner, func(in *scope) bool { return in.from <= line && line <= in.to })
		if i < 0 {
			return s
		}
		s = s.inner[i]
	}
}

// routineOf is the routine path names whose lines hold line: two overloads have one name.
func (p *program) routineOf(path string, line int) *scope {
	s := p.root
	for name := range strings.SplitSeq(path, ".") {
		i := slices.IndexFunc(s.inner, func(in *scope) bool {
			return in.kind == routineScope && in.name == name && in.from <= line && line <= in.to
		})
		if i < 0 {
			return nil
		}
		s = s.inner[i]
	}
	if s == p.root {
		return nil
	}
	return s
}

// routineAt is the innermost routine the scope is in, nil where it is in none.
func (s *scope) routineAt() *scope {
	for ; s != nil; s = s.outer {
		if s.kind == routineScope {
			return s
		}
	}
	return nil
}
