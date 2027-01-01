package postgres

import (
	"errors"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// plStatement is one statement of a PL/pgSQL body.
type plStatement struct {
	// kind is its first word in upper case, := for an assignment, and BEGIN for a block.
	kind string
	// line counts from 1, the rest of the line that the body's quote opens on, as PL/pgSQL counts.
	line int
	// tokens are its own words, without the statements inside it.
	tokens []sqlsplit.Token
	// inner are the lists of statements inside it, a block's own and then each of its handlers'.
	inner [][]int
	// handled is where a block's handlers begin among the body's statements.
	handled int
	// next are the statements the debugger may stop at next in this call once it is done, plEnds where the call ends.
	next []int
}

// plEnds is the end of a call among plStatement.next.
const plEnds = -1

// stops reports a statement the debugger can stop at. It passes a block by, and PL/pgSQL keeps nothing of a NULL.
func (s plStatement) stops() bool {
	return s.kind != "BEGIN" && s.kind != "NULL"
}

// plBody is a PL/pgSQL body read as statements.
type plBody struct {
	// statements are in the order they stand, those inside a statement after it. The first is the outermost block.
	statements []plStatement
	// declared are its DECLAREs' variables, in order.
	declared []plDeclared
}

// plDeclared is a variable as the source declares it.
type plDeclared struct {
	name, dataType string
	line           int
	tokens         []sqlsplit.Token
}

var errPLBody = errors.New("the source does not read as PL/pgSQL")

// lines are the lines a breakpoint can stop at.
func (b plBody) lines() []int {
	var lines []int
	for _, s := range b.statements {
		if s.stops() {
			lines = append(lines, s.line)
		}
	}
	slices.Sort(lines)
	return slices.Compact(lines)
}

// first is the line of the body's first statement, which the debugger knows only as the routine's start, or 0.
func (b plBody) first() int {
	for _, i := range b.outer() {
		if s := b.statements[i]; s.kind != "NULL" {
			if s.stops() {
				return s.line
			}
			return 0
		}
	}
	return 0
}

// empty reports a body whose outermost block holds no statement PL/pgSQL keeps.
func (b plBody) empty() bool {
	return !slices.ContainsFunc(b.outer(), func(i int) bool { return b.statements[i].kind != "NULL" })
}

// outer are the outermost block's own statements.
func (b plBody) outer() []int {
	if len(b.statements) == 0 {
		return nil
	}
	return b.statements[0].inner[0]
}

// after is where a call that stands on line may stop next once that line's statement is done, and whether it may end
// there without a stop. An exception nothing in the routine handles is neither. A call stands on a block while its
// DECLARE runs.
func (b plBody) after(line int) (lines []int, ends bool) {
	for _, s := range b.statements {
		next := s.next
		switch {
		case s.line != line || s.kind == "NULL":
			continue
		case s.kind == "BEGIN":
			next = b.enters(s.inner[0], s.next)
		}
		for _, n := range next {
			if n == plEnds {
				ends = true
			} else {
				lines = append(lines, b.statements[n].line)
			}
		}
	}
	slices.Sort(lines)
	return slices.Compact(lines), ends
}

// returnsAt reports a line on which every statement is a RETURN that ends the call.
func (b plBody) returnsAt(line int) bool {
	found := false
	for _, s := range b.statements {
		if s.line == line && s.stops() {
			if found = s.kind == "RETURN" && slices.Equal(s.next, []int{plEnds}); !found {
				return false
			}
		}
	}
	return found
}

// enters are the statements the debugger may stop at first in a list, and after where it may hold none.
func (b plBody) enters(list, after []int) []int {
	for k, i := range list {
		switch s := b.statements[i]; s.kind {
		case "NULL":
		case "BEGIN":
			return b.enters(s.inner[0], b.enters(list[k+1:], after))
		default:
			return []int{i}
		}
	}
	return after
}

// flow fills in next. after follows the list, and out are where an EXIT or a CONTINUE may leave for.
func (b plBody) flow(list, after, out []int) {
	for k, i := range list {
		s := &b.statements[i]
		next := b.enters(list[k+1:], after)
		s.next = slices.Clone(next)
		switch s.kind {
		case "BEGIN":
			for _, list := range s.inner {
				b.flow(list, next, slices.Concat(out, next))
			}
			for _, handler := range s.inner[1:] {
				caught := b.enters(handler, next)
				for inside := i + 1; inside < s.handled; inside++ {
					b.statements[inside].next = append(b.statements[inside].next, caught...)
				}
			}
		case "IF", "CASE":
			for _, branch := range s.inner {
				b.flow(branch, next, out)
				s.next = append(s.next, b.enters(branch, next)...)
			}
		case "LOOP", "WHILE", "FOR", "FOREACH":
			again := slices.Concat(b.enters(s.inner[0], nil), next)
			b.flow(s.inner[0], again, slices.Concat(out, again))
			s.next = append(s.next, again...)
		case "EXIT", "CONTINUE":
			s.next = append(s.next, out...)
		case "RETURN":
			if word := plWord(s.tokens, 1); word != "NEXT" && word != "QUERY" {
				s.next = []int{plEnds}
			}
		}
	}
}

// commits reports a body that ends transactions itself.
func (b plBody) commits() bool {
	return slices.ContainsFunc(b.statements, func(s plStatement) bool { return s.kind == "COMMIT" || s.kind == "ROLLBACK" })
}

// plReader reads a body's tokens by PL/pgSQL's grammar: a clause runs to its keyword outside parentheses, as PL/pgSQL
// itself ends it.
type plReader struct {
	source []rune
	tokens []sqlsplit.Token
	// starts are the offsets of the source's lines.
	starts []int
	i      int
	body   plBody
}

func readPL(source string) (plBody, error) {
	r := plReader{source: []rune(source), tokens: sqlsplit.Tokens(source, sqlsplit.PostgreSQL), starts: []int{0}}
	for i, c := range r.source {
		if c == '\n' {
			r.starts = append(r.starts, i+1)
		}
	}
	// The compiler's options (#variable_conflict) come before the block.
	for r.i < len(r.tokens) && !r.is("DECLARE") && !r.is("BEGIN") {
		r.i++
	}
	if _, ok := r.block(); !ok {
		return plBody{}, errPLBody
	}
	r.body.flow([]int{0}, []int{plEnds}, nil)
	return r.body, nil
}

func (r *plReader) word(i int) string {
	if i < len(r.tokens) && r.tokens[i].Kind == sqlsplit.Word {
		return strings.ToUpper(r.tokens[i].Text)
	}
	return ""
}

func (r *plReader) is(words ...string) bool {
	return slices.Contains(words, r.word(r.i))
}

func (r *plReader) mark(i int, text string) bool {
	return i < len(r.tokens) && r.tokens[i].Kind == sqlsplit.Mark && r.tokens[i].Text == text
}

// until passes everything to one of words, or the semicolon words names, outside parentheses, and leaves the reader
// on it.
func (r *plReader) until(words ...string) bool {
	if r.i >= len(r.tokens) {
		return false
	}
	depth := r.tokens[r.i].Depth
	for ; r.i < len(r.tokens); r.i++ {
		if r.tokens[r.i].Depth != depth {
			continue
		}
		if r.is(words...) || slices.Contains(words, ";") && r.mark(r.i, ";") {
			return true
		}
	}
	return false
}

func (r *plReader) add(kind string, from, to int) int {
	r.body.statements = append(r.body.statements, plStatement{kind: kind, line: r.line(from), tokens: r.tokens[from:min(to, len(r.tokens))]})
	return len(r.body.statements) - 1
}

func (r *plReader) line(i int) int {
	line, _ := slices.BinarySearch(r.starts, r.tokens[i].Offset+1)
	return line
}

// declare keeps one declaration: a name, CONSTANT, and a type that runs to what may follow one.
func (r *plReader) declare(tokens []sqlsplit.Token) {
	if len(tokens) < 2 || plWord(tokens, 1) == "ALIAS" || tokens[0].Kind != sqlsplit.Word && tokens[0].Kind != sqlsplit.Quoted {
		return
	}
	line := r.line(r.i - len(tokens))
	from := 1
	if plWord(tokens, 1) == "CONSTANT" {
		from++
	}
	to := from
	for ; to < len(tokens); to++ {
		word := plWord(tokens, to)
		if tokens[to].Depth == tokens[0].Depth && (word == "DEFAULT" || word == "NOT" || word == "COLLATE" || word == "FOR" || tokens[to].Text == ":" || tokens[to].Text == "=") {
			break
		}
	}
	if to == from {
		return
	}
	text := string(r.source[tokens[from].Offset:tokens[to-1].End])
	r.body.declared = append(r.body.declared, plDeclared{name: plFold(tokens[0].Name(sqlsplit.PostgreSQL)), dataType: strings.Join(strings.Fields(text), " "), line: line, tokens: tokens})
}

// block reads [DECLARE …] BEGIN … [EXCEPTION …] END.
func (r *plReader) block() (index int, ok bool) {
	for r.is("DECLARE") {
		for r.i++; r.i < len(r.tokens) && !r.is("BEGIN", "DECLARE"); r.i++ {
			from := r.i
			if !r.until(";") {
				return 0, false
			}
			r.declare(r.tokens[from:r.i])
		}
	}
	if !r.is("BEGIN") {
		return 0, false
	}
	index = r.add("BEGIN", r.i, r.i+1)
	r.i++
	if !r.inside(index) {
		return 0, false
	}
	r.body.statements[index].handled = len(r.body.statements)
	if r.is("EXCEPTION") {
		for r.i++; r.is("WHEN"); {
			if !r.until("THEN") {
				return 0, false
			}
			r.i++
			if !r.inside(index) {
				return 0, false
			}
		}
	}
	if !r.is("END") {
		return 0, false
	}
	r.i++
	return index, true
}

// inside reads a list of statements into the statement at index.
func (r *plReader) inside(index int) bool {
	list, ok := r.list()
	s := &r.body.statements[index]
	s.inner = append(s.inner, list)
	return ok
}

// list reads statements to a word that ends or divides what holds them, and returns their indexes.
func (r *plReader) list() (own []int, ok bool) {
	for r.i < len(r.tokens) {
		if r.mark(r.i, "<") && r.mark(r.i+1, "<") {
			for r.i += 2; r.i < len(r.tokens) && !r.mark(r.i, ">"); r.i++ {
				continue
			}
			r.i += 2
			continue
		}
		if r.is("END", "ELSE", "ELSIF", "ELSEIF", "WHEN") || r.is("EXCEPTION") && r.word(r.i+1) == "WHEN" {
			return own, true
		}
		i, ok := r.statement()
		if !ok {
			return nil, false
		}
		own = append(own, i)
	}
	return nil, false
}

// statement reads one statement and its semicolon.
func (r *plReader) statement() (index int, ok bool) {
	from := r.i
	kind := r.word(from)
	if kind == "" || r.mark(from+1, ":") || r.mark(from+1, "=") || r.mark(from+1, ".") || r.mark(from+1, "[") {
		kind = ":="
	}
	switch kind {
	case "DECLARE", "BEGIN":
		if index, ok = r.block(); !ok {
			return 0, false
		}
	case "IF":
		if !r.until("THEN") {
			return 0, false
		}
		index = r.add(kind, from, r.i)
		for r.is("THEN", "ELSE", "ELSIF", "ELSEIF") {
			if r.is("ELSIF", "ELSEIF") && !r.until("THEN") {
				return 0, false
			}
			r.i++
			if !r.inside(index) {
				return 0, false
			}
		}
		if !r.ends("IF") {
			return 0, false
		}
	case "CASE":
		if !r.until("WHEN") {
			return 0, false
		}
		index = r.add(kind, from, r.i)
		for r.is("WHEN", "ELSE") {
			if r.is("WHEN") && !r.until("THEN") {
				return 0, false
			}
			r.i++
			if !r.inside(index) {
				return 0, false
			}
		}
		if !r.ends("CASE") {
			return 0, false
		}
	case "LOOP", "WHILE", "FOR", "FOREACH":
		if !r.until("LOOP") {
			return 0, false
		}
		index = r.add(kind, from, r.i)
		r.i++
		if !r.inside(index) || !r.ends("LOOP") {
			return 0, false
		}
	case "CREATE":
		if !r.created() {
			return 0, false
		}
		index = r.add(kind, from, r.i)
	default:
		if !r.until(";") {
			return 0, false
		}
		index = r.add(kind, from, r.i)
	}
	if !r.until(";") {
		return 0, false
	}
	r.i++
	return index, true
}

// ends passes END and the word of what it ends.
func (r *plReader) ends(word string) bool {
	if !r.is("END") || r.word(r.i+1) != word {
		return false
	}
	r.i += 2
	return true
}

// created runs to the semicolon that ends a CREATE: those in a routine's BEGIN ATOMIC … END are its own.
func (r *plReader) created() bool {
	open := 0
	for ; r.i < len(r.tokens); r.i++ {
		switch {
		case r.is("BEGIN") && r.word(r.i+1) == "ATOMIC", open > 0 && r.is("CASE"):
			open++
		case open > 0 && r.is("END"):
			open--
		case open == 0 && r.mark(r.i, ";"):
			return true
		}
	}
	return false
}

func plWord(tokens []sqlsplit.Token, i int) string {
	if i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Word {
		return strings.ToUpper(tokens[i].Text)
	}
	return ""
}

// plLiteral is the text a string literal writes, in dollar quotes or in plain ones.
func plLiteral(written string) string {
	if strings.HasPrefix(written, "$") {
		tag := written[:strings.Index(written[1:], "$")+2]
		return strings.TrimSuffix(strings.TrimPrefix(written, tag), tag)
	}
	return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(written, "'"), "'"), "''", "'")
}

// plFold is a name as the server keeps it.
func plFold(n sqlsplit.Name) string {
	if n.Quoted {
		return n.Text
	}
	return strings.ToLower(n.Text)
}

// plUse is a table or a routine that SQL names, and the verb it is named for: a lock's word, or callVerb.
type plUse struct {
	name []sqlsplit.Name
	verb string
}

// callVerb is the verb of a routine's name.
const callVerb = "CALL"

// lockVerbs are the words that lock what the name after them names, by the words that stand between.
var lockVerbs = map[string][]string{
	"INSERT": {"INTO"}, "MERGE": {"INTO"}, "DELETE": {"FROM"}, "UPDATE": {}, "TRUNCATE": {"TABLE"}, "LOCK": {"TABLE"},
	"ALTER": {"TABLE", "IF", "EXISTS"}, "DROP": {"TABLE", "IF", "EXISTS"}, "REFRESH": {"MATERIALIZED", "VIEW", "CONCURRENTLY"},
}

// plUses are what a statement's own text writes to, locks, or calls. Every name before a parenthesis counts as a call,
// a built-in function's too. dynamic reports text run by EXECUTE, whose names are not in it.
func plUses(tokens []sqlsplit.Token) (uses []plUse, dynamic bool) {
	dynamic = plWord(tokens, 0) == "EXECUTE"
	var read [][]sqlsplit.Name
	// tables are where a table's name begins: its list of columns is no call.
	tables := map[int]bool{}
	for i, t := range tokens {
		word := plWord(tokens, i)
		before := plWord(tokens, i-1)
		// RETURN QUERY UPDATE, FOR r IN DELETE, EXPLAIN ANALYZE DELETE, BEGIN ATOMIC INSERT.
		lead := i == 0 || tokens[i-1].Kind == sqlsplit.Mark && tokens[i-1].Text != "." ||
			slices.Contains([]string{"THEN", "AS", "EXPLAIN", "ANALYZE", "VERBOSE", "QUERY", "IN", "ATOMIC"}, before)
		switch {
		case word == "EXECUTE":
			dynamic = true
		case word == "FROM" || word == "JOIN" || word == "USING":
			at := i + 1
			for plWord(tokens, at) == "ONLY" || plWord(tokens, at) == "LATERAL" {
				at++
			}
			if name, _ := plName(tokens, at); len(name) > 0 {
				read = append(read, name)
			}
		case before == "FOR" && (word == "UPDATE" || word == "SHARE" || word == "NO" || word == "KEY"):
			for _, name := range read {
				uses = append(uses, plUse{name: name, verb: "SELECT FOR UPDATE"})
			}
		case word == "NOTIFY" && i == 0:
			uses = append(uses, plUse{name: []sqlsplit.Name{{Text: plNotify}}, verb: callVerb})
		case lockVerbs[word] != nil && lead:
			at := i + 1
			for plWord(tokens, at) == "ONLY" || slices.Contains(lockVerbs[word], plWord(tokens, at)) {
				at++
			}
			// Without them it is another statement's word, or a variable: INSERT alone, DROP FUNCTION.
			if len(lockVerbs[word]) > 0 && at == i+1 && word != "TRUNCATE" && word != "LOCK" {
				continue
			}
			for {
				name, end := plName(tokens, at)
				if len(name) == 0 {
					break
				}
				uses = append(uses, plUse{name: name, verb: word})
				tables[at] = true
				// TRUNCATE, LOCK, and DROP take a list.
				if word != "TRUNCATE" && word != "LOCK" && word != "DROP" || end >= len(tokens) || tokens[end].Text != "," {
					break
				}
				at = end + 1
			}
		}
		if !tables[i] && (t.Kind == sqlsplit.Word || t.Kind == sqlsplit.Quoted) && (i == 0 || tokens[i-1].Text != ".") {
			if name, end := plName(tokens, i); end < len(tokens) && tokens[end].Kind == sqlsplit.Mark && tokens[end].Text == "(" {
				uses = append(uses, plUse{name: name, verb: callVerb})
			}
		}
	}
	return uses, dynamic
}

// plName is the name that begins at i, words or quoted names with dots between, and where it ends.
func plName(tokens []sqlsplit.Token, i int) (name []sqlsplit.Name, end int) {
	for i < len(tokens) && (tokens[i].Kind == sqlsplit.Word || tokens[i].Kind == sqlsplit.Quoted) {
		name = append(name, tokens[i].Name(sqlsplit.PostgreSQL))
		i++
		if i+1 >= len(tokens) || tokens[i].Kind != sqlsplit.Mark || tokens[i].Text != "." {
			break
		}
		i++
	}
	return name, i
}
