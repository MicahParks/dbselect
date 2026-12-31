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
