package sqlsplit

import (
	"slices"
	"strings"
	"unicode/utf8"
)

const sqlMode = "sql_mode"

// Readings are the ways a server of syntax may read a text once a statement has changed its session: with a backslash as
// an escape or as itself, and on MySQL with "…" as a string or as a name, where [x] may be one too. None is a syntax no
// statement changes.
func (s Syntax) Readings() []Syntax {
	if s.Modes == "" {
		return nil
	}
	quotes := []struct{ strings, brackets bool }{{}}
	if s.Modes == sqlMode {
		quotes = []struct{ strings, brackets bool }{{strings: true}, {}, {brackets: true}}
	}
	var out []Syntax
	for _, backslash := range []bool{true, false} {
		for _, names := range quotes {
			read := s
			read.BackslashEscapes, read.StringQuotes, read.Brackets, read.set = backslash, names.strings, names.brackets, true
			out = append(out, read)
		}
	}
	return out
}

// SetsModes reports a statement that may change how the ones after it are read: one that names the setting anywhere, in a
// comment the server runs or a text it prepares among them, one that puts every setting back, and MySQL's EXECUTE, whose
// text is not known here. PostgreSQL's runs no SET.
func (s Syntax) SetsModes(sql string) bool {
	if s.Modes == "" {
		return false
	}
	lower := strings.ToLower(sql)
	switch {
	case strings.Contains(lower, s.Modes):
		return true
	case s.Modes == sqlMode:
		if strings.Contains(lower, "execute") && HasWord(sql, s, "EXECUTE") {
			return true
		}
		// MySQL takes a variable's name in letters that its collation holds equal: sql_móde.
		return strings.ContainsFunc(sql, func(r rune) bool { return r >= utf8.RuneSelf }) && (slices.Equal(upperWords(sql, s, 1), []string{"SET"}) || HidesCode(sql, s))
	}
	words := upperWords(sql, s, 2)
	return slices.Equal(words, []string{"RESET", "ALL"}) || slices.Equal(words, []string{"DISCARD", "ALL"}) ||
		s.set && len(words) > 0 && slices.Contains(transactionEnds, words[0])
}

// transactionEnds may take back a PostgreSQL setting changed since the transaction or its savepoint began.
var transactionEnds = []string{"COMMIT", "END", "ROLLBACK", "ABORT", "PREPARE"}

// keepsModes begin a MySQL statement that leaves the session's sql_mode as it was: a routine it calls puts it back.
var keepsModes = []string{
	"SELECT", "WITH", "TABLE", "VALUES", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "INSERT", "REPLACE", "UPDATE", "DELETE",
	"CREATE", "ALTER", "DROP", "TRUNCATE", "CALL", "DO", "LOAD", "PREPARE", "DEALLOCATE",
}

// After is how a session that reads SQL by s reads what follows sql, where sql's own words tell: a SET of the setting to a
// text written out. sure is false where they do not, and the session must be asked.
func (s Syntax) After(sql string) (next Syntax, sure bool) {
	if !s.SetsModes(sql) {
		return s, true
	}
	if HidesCode(sql, s) {
		return s, false
	}
	tokens := Tokens(sql, s)
	word := func(i int) string {
		if i < len(tokens) {
			return strings.ToUpper(tokens[i].Text)
		}
		return ""
	}
	if lead := word(0); lead != "SET" {
		return s, s.Modes == sqlMode && slices.Contains(keepsModes, lead) || lead == "SHOW"
	}
	i, global := 1, false
	switch scope := strings.TrimPrefix(word(1), "@@"); scope {
	case "SESSION":
		i++
	case "LOCAL":
		// PostgreSQL's ends with the transaction, and does nothing outside one.
		if s.Modes != sqlMode {
			return s, false
		}
		i++
	case "GLOBAL", "PERSIST", "PERSIST_ONLY":
		global = true
		i++
	}
	if i == 2 && word(i) == "." {
		i++
	}
	name := strings.ToLower(strings.TrimPrefix(word(i), "@@"))
	i++
	if s.Modes == sqlMode && word(i) == ":" {
		i++
	}
	// One assignment, of one word or one string: a second could set anything.
	if name != s.Modes || i+2 != len(tokens) || word(i) != "=" && (s.Modes == sqlMode || word(i) != "TO") {
		return s, name != s.Modes && len(tokens) == i+2 && strings.HasPrefix(name, "@")
	}
	value := tokens[i+1]
	text := value.Text
	switch {
	case global:
		return s, true
	case value.Kind == Literal && len(text) > 1 && (text[0] == '\'' || text[0] == '"'):
		if text = text[1 : len(text)-1]; strings.ContainsAny(text, `\'"`) {
			return s, false
		}
	case value.Kind != Word || strings.HasPrefix(text, "@"):
		return s, false
	}
	return s.setTo(strings.ToUpper(text))
}

func (s Syntax) setTo(value string) (next Syntax, sure bool) {
	s.set = true
	if s.Modes != sqlMode {
		switch value {
		case "OFF", "FALSE", "NO":
			s.BackslashEscapes = true
		case "ON", "TRUE", "YES":
			s.BackslashEscapes = false
		default:
			return s, false
		}
		return s, true
	}
	if value == "DEFAULT" {
		return s, false
	}
	s.BackslashEscapes, s.StringQuotes, s.Brackets = true, true, false
	for mode := range strings.SplitSeq(value, ",") {
		switch strings.TrimSpace(mode) {
		case "NO_BACKSLASH_ESCAPES":
			s.BackslashEscapes = false
		case "ANSI_QUOTES", "ANSI", "DB2", "MAXDB", "ORACLE", "POSTGRESQL":
			s.StringQuotes = false
		case "MSSQL":
			s.StringQuotes, s.Brackets = false, true
		}
	}
	return s, true
}

// readsAlike reports two syntaxes between which no setting of a session stands.
func (s Syntax) readsAlike(other Syntax) bool {
	return s.BackslashEscapes == other.BackslashEscapes && s.StringQuotes == other.StringQuotes && s.Brackets == other.Brackets
}

func upperWords(sql string, syntax Syntax, n int) []string {
	words := Words(sql, syntax, n)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	return words
}

// Syntax is what the item was read by, a setting the script changed above it among it.
func (it Item) Syntax() Syntax { return it.syntax }

// Unsure reports a statement that may have changed how its session reads what follows it, in a way its words do not tell.
func (it Item) Unsure() bool { return it.unsure }

// ReadsAs reports an item that a session of syntax reads as it was divided.
func (it Item) ReadsAs(syntax Syntax) bool { return it.syntax.readsAlike(syntax) }

// Begun are the places at which the statements of a script were read, and how.
type Begun map[begun]bool

type begun struct {
	at                            int
	term                          string
	backslashes, quotes, brackets bool
}

// before reports a statement that was read at i before, and notes it.
func (b Begun) before(i int, term []rune, syntax Syntax) bool {
	at := begun{at: i, term: string(term), backslashes: syntax.BackslashEscapes, quotes: syntax.StringQuotes, brackets: syntax.Brackets}
	was := b[at]
	b[at] = true
	return was
}

// Rest divides what follows it in its script by syntax's reading: whole, or with seen to the first statement that is
// Unsure, or that seen has already.
func (it Item) Rest(syntax Syntax, commands bool, seen Begun) ([]Item, error) {
	read := it.syntax
	read.BackslashEscapes, read.StringQuotes, read.Brackets, read.set = syntax.BackslashEscapes, syntax.StringQuotes, syntax.Brackets, true
	return divideFrom(it.script, read, commands, place{at: it.next, term: it.term, vars: it.vars, seen: seen})
}
