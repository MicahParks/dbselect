package across

import (
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// tokens are a statement's. A place before the first or after the last has none of what is asked of it.
type tokens []sqlsplit.Token

func tokensOf(sql string) tokens { return sqlsplit.Tokens(sql, sqlsplit.SQLite) }

// mark reports one of some marks of one character each.
func (t tokens) mark(i int, marks string) bool {
	return i >= 0 && i < len(t) && t[i].Kind == sqlsplit.Mark && strings.Contains(marks, t[i].Text)
}

// word reports one of some words, given in capitals, with no quotes.
func (t tokens) word(i int, words ...string) bool {
	return i >= 0 && i < len(t) && t[i].Kind == sqlsplit.Word && slices.Contains(words, strings.ToUpper(t[i].Text))
}

// named reports a word, or a name in quotes.
func (t tokens) named(i int) bool {
	return i >= 0 && i < len(t) && (t[i].Kind == sqlsplit.Word || t[i].Kind == sqlsplit.Quoted)
}

func (t tokens) name(i int) string { return t[i].Name(sqlsplit.SQLite).Text }

// past is the token after the parenthesis that closes the one at i.
func (t tokens) past(i int) int {
	for end := i + 1; end < len(t); end++ {
		if t.mark(end, ")") && t[end].Depth == t[i].Depth {
			return end + 1
		}
	}
	return len(t)
}
