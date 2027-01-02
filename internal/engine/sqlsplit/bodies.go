package sqlsplit

import (
	"slices"
	"strings"
	"unicode"
)

// sqlBody follows a PostgreSQL statement to where its semicolons are its own: in BEGIN ATOMIC … END of a routine, and
// in the parentheses of a rule.
type sqlBody struct {
	lead          [4]string
	routine, rule bool
	// open is a BEGIN ATOMIC with no END yet, and after what stands before the only END that closes it: the ATOMIC,
	// or a semicolon. An END elsewhere is a CASE's, or a column's name.
	open  bool
	after int
	// parens are how many parentheses are open.
	parens int
}

// holds reports a semicolon at i that is the statement's own.
func (b *sqlBody) holds(i int) bool {
	if b.open {
		b.after = i + 1
	}
	return b.open || b.rule && b.parens > 0
}

// word reads the statement's nth word, at r[i:j], in upper case.
func (b *sqlBody) word(r []rune, i, j, n int, word string, syntax Syntax) {
	if n <= len(b.lead) {
		b.lead[n-1] = word
	}
	switch {
	case b.lead[0] == "CREATE" && (n == 2 || n == 4 && b.lead[1] == "OR" && b.lead[2] == "REPLACE"):
		b.routine, b.rule = word == "FUNCTION" || word == "PROCEDURE", word == "RULE"
	case b.open && word == "END" && skipSpace(r, b.after, syntax) == i:
		b.open, b.routine = false, false
	case b.routine && !b.open && b.parens == 0 && word == "BEGIN":
		atomic := skipSpace(r, j, syntax)
		b.open, b.after = wordAfter(r, atomic) == "ATOMIC", atomic+len("ATOMIC")
	}
}

// blocks follows the BEGIN … END, the IF … END IF, and the loops of a stored program where neither BEGIN nor END is
// reserved, so that a column may have either for its name: each opens or closes a block only where a statement may begin.
type blocks struct {
	// open are the words that opened the blocks around the one being read, and cases the CASE expressions of its
	// statement.
	open  []string
	cases int
	// next is where the body's next statement begins: after a BEGIN, or a semicolon.
	next int
	// before is the word, or the mark, before the one being read.
	before string
	// handler is a DECLARE … HANDLER, whose statement follows its condition.
	handler bool
}

var (
	// blockLeads stand before a statement of a body, as a label's colon does, and bodyLeads before the one that is a
	// program's whole body.
	blockLeads = []string{"THEN", "ELSE", "DO", "LOOP", "REPEAT", "ATOMIC", ":"}
	bodyLeads  = []string{"ROW", "DO", ":", ")", "'", "SQL", "DATA", "DETERMINISTIC", "INVOKER", "DEFINER"}
	// handlerLeads end the condition of a handler.
	handlerLeads = []string{"FOUND", "SQLEXCEPTION", "SQLWARNING", "'"}
	// nameLeads stand before a name or a value, and never before a program's body.
	nameLeads = []string{".", ",", "=", "<", ">", "!", "+", "-", "*", "/", "%", "|", "&", "@", "SET", "SELECT", "WHERE", "WHEN", "AND", "OR", "NOT", "BY", "ON"}
	// caseLeads stand before a value of a CASE expression, and never before its END.
	caseLeads = []string{"CASE", "WHEN", "THEN", "ELSE"}
	// endsOther are the blocks whose END says which it closes.
	endsOther = []string{"IF", "LOOP", "WHILE", "REPEAT", "CASE", "FOR"}
)

// holds reports a semicolon at i that is a body's own.
func (b *blocks) holds(i int) bool {
	b.next, b.cases, b.handler = i+1, 0, false
	return len(b.open) > 0
}

// leads reads the first word of a statement, which ends at j, and reports a block: MariaDB runs one outside a program.
func (b *blocks) leads(r []rune, j int, word string, syntax Syntax) bool {
	switch word {
	case "IF", "LOOP", "WHILE", "REPEAT", "CASE":
	case "BEGIN":
		if nextWord(r, j, syntax) != "NOT" {
			return false
		}
	case "FOR":
		if !loopsOver(r, j, syntax) {
			return false
		}
	default:
		return false
	}
	b.open, b.next = append(b.open, word), j
	return true
}

// word reads the program's word at r[i:j], in upper case, outside any parentheses.
func (b *blocks) word(r []rune, i, j int, word string, syntax Syntax) {
	starts := func() bool {
		if len(b.open) == 0 {
			return false
		}
		b.next = skipSpace(r, b.next, syntax)
		return b.next == i
	}
	begins := func() bool {
		switch {
		case b.cases > 0:
			return false
		case len(b.open) == 0:
			return slices.Contains(bodyLeads, b.before)
		}
		return starts() || slices.Contains(blockLeads, b.before) || b.handler && slices.Contains(handlerLeads, b.before)
	}
	// The words before a program's body may end with any: a type, or another trigger's name.
	body := len(b.open) == 0 && b.cases == 0 && b.before != "END" && !slices.Contains(nameLeads, b.before) && !slices.Contains(programs, b.before)
	opens := false
	switch word {
	case "HANDLER":
		b.handler = true
	case "BEGIN":
		opens = body || begins() || b.cases == 0 && b.handler
	case "IF", "LOOP", "WHILE", "REPEAT":
		opens = body || begins()
	case "FOR":
		opens = (body || begins()) && loopsOver(r, j, syntax)
	case "CASE":
		if opens = begins(); !opens && b.before != "END" {
			b.cases++
		}
	case "END":
		if b.cases > 0 {
			if !slices.Contains(caseLeads, b.before) && !slices.Contains(nameLeads, b.before) {
				b.cases--
			}
			break
		}
		// UNTIL's condition has no semicolon after it.
		if of := nextWord(r, j, syntax); of == "REPEAT" || starts() {
			b.close(of)
		}
	}
	if opens {
		b.open = append(b.open, word)
		b.next, b.handler = j, false
	}
}

// close ends the block that an END before word closes, and with it any in it whose own was not read.
func (b *blocks) close(word string) {
	if !slices.Contains(endsOther, word) {
		word = "BEGIN"
	}
	for i := len(b.open) - 1; i >= 0; i-- {
		if b.open[i] == word {
			b.open = b.open[:i]
			return
		}
	}
}

// loopsOver reports MariaDB's FOR x IN after a FOR that ends at i.
func loopsOver(r []rune, i int, syntax Syntax) bool {
	i = skipSpace(r, i, syntax)
	for identRune(at(r, i)) {
		i++
	}
	return nextWord(r, i, syntax) == "IN"
}

// cursorUses stand before a cursor's name where a statement uses it.
var cursorUses = []string{"OPEN", "FETCH", "FROM", "GLOBAL", "CLOSE", "DEALLOCATE", "OF"}

// afterDeclare begin the statement after a DECLARE that no semicolon ends.
var afterDeclare = []string{
	"select", "set", "exec", "execute", "insert", "update", "delete", "merge", "with", "if", "while", "begin", "print", "open", "fetch", "return", "raiserror", "throw", "truncate",
}

// join makes one statement of those of the last batch that share a variable or a cursor: from the one that declares it
// to the last that uses it, with all between them.
func (c *client) join() {
	if !c.declares || !c.syntax.BatchBlocks {
		return
	}
	c.declares = false
	batch := slices.Clone(c.out[c.batch:])
	c.out = c.out[:c.batch]
	declared, cursors := map[string]int{}, map[string]int{}
	// starts are where each statement to send begins in batch.
	var starts []int
	for k, it := range batch {
		starts = append(starts, k)
		if it.Command != nil {
			if it.Command.Does == CommandEnds {
				clear(declared)
				clear(cursors)
			}
			continue
		}
		declaring := false
		from := func(k int) {
			for starts[len(starts)-1] > k {
				starts = starts[:len(starts)-1]
			}
		}
		tokens := Tokens(it.SQL, c.syntax)
		for i, t := range tokens {
			if t.Kind != Word && t.Kind != Quoted {
				continue
			}
			name := strings.ToLower(t.Name(c.syntax).Text)
			before := ""
			if i > 0 {
				before = strings.ToUpper(tokens[i-1].Text)
			}
			switch {
			case t.Kind == Word && name == "declare":
				declaring = true
			case t.Kind == Word && t.Depth == 0 && slices.Contains(afterDeclare, name):
				declaring = false
			case t.Kind == Word && strings.HasPrefix(name, "@@"):
			case t.Kind == Word && strings.HasPrefix(name, "@"):
				if declaring && t.Depth == 0 && (before == "DECLARE" || before == ",") {
					declared[name] = k
				} else if at, ok := declared[name]; ok {
					from(at)
				}
			case before == "DECLARE":
				cursors[name] = k
			case slices.Contains(cursorUses, before):
				if at, ok := cursors[name]; ok {
					from(at)
				}
			}
		}
	}
	for n, start := range starts {
		end := len(batch)
		if n+1 < len(starts) {
			end = starts[n+1]
		}
		c.out = append(c.out, c.joined(batch[start:end])...)
	}
}

// joined is one statement of the items' text, after the commands that stood between them, each blank in it.
func (c *client) joined(items []Item) []Item {
	if len(items) == 1 {
		return items
	}
	first, last := items[0], items[len(items)-1]
	text := slices.Clone(c.r[first.Offset : last.Offset+last.Length])
	var out []Item
	for _, it := range items {
		if it.Command == nil {
			continue
		}
		out = append(out, it)
		for i := it.Offset; i < it.Offset+it.Length; i++ {
			text[i-first.Offset] = ' '
		}
	}
	first.SQL = strings.TrimRightFunc(string(text), unicode.IsSpace)
	first.Length = last.Offset + last.Length - first.Offset
	return append(out, first)
}
