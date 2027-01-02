package sqlsplit

import (
	"slices"
	"strings"
	"unicode"
)

// Placeholder is a :name in a statement, where a value is asked for and bound, and in a script a client's own
// variable: psql's :'name' and :"name", and SQL*Plus's &name, whose Name keeps its &.
type Placeholder struct {
	Name string
	Kind PlaceholderKind
	// Offset and Length are its place in the statement, the colon included, in characters.
	Offset int
	Length int
	// After is the bare word before it, in upper case, empty where anything but space stands between: LIMIT, FROM. A
	// FROM inside a call, EXTRACT's or SUBSTRING's, or after DISTINCT is none.
	After string
	// Open and Close stand around the value in the statement, where the placeholder was a part of a string: the rest of
	// it, joined on.
	Open, Close string
	// Unbindable is why no value can be bound for a &name, which its client pastes as text; empty where one can.
	Unbindable string
	// Listed is one alone in the list of an IN, where a list of values may be meant.
	Listed bool
}

// PlaceholderKind is what a placeholder's value is to the statement.
type PlaceholderKind int

const (
	// PlaceholderValue is a value of any type.
	PlaceholderValue PlaceholderKind = iota
	// PlaceholderText is text, as within quotes.
	PlaceholderText
	// PlaceholderName is a table's, a column's, or another object's name, written in quotes: no value is bound.
	PlaceholderName
)

// moduleKinds are the words within a CREATE's or an ALTER's first ones that say its text is a stored program's,
// whose colons are its own language's: its variables, its labels, a trigger's :new and :old.
var moduleKinds = []string{"TRIGGER", "PROCEDURE", "PROC", "FUNCTION", "EVENT", "PACKAGE", "TYPE", "LIBRARY", "JAVA"}

// dataKinds are the ones that say it is not, whatever its query names.
var dataKinds = []string{"TABLE", "VIEW", "INDEX", "AS"}

// operatorWords always want a value next, so a colon after one is a placeholder's even where a name's would not be.
var operatorWords = []string{"AND", "BETWEEN", "CASE", "ELSE", "LIKE", "NOT", "OR", "THEN", "VALUE", "WHEN"}

// rowNames are what a trigger calls its rows, which a PL/SQL block in one may name as :new.
var rowNames = []string{"NEW", "OLD", "PARENT"}

// sqlcmdCommands are sqlcmd's own, each a colon and its name at a line's start.
var sqlcmdCommands = []string{"CONNECT", "ED", "ERROR", "EXIT", "HELP", "LIST", "LISTVAR", "ON", "OUT", "PERFTRACE", "QUIT", "R", "RESET", "SERVERLIST", "SETVAR", "XML"}

// token is what a colon stands after, which tells a placeholder from the colon of an operator.
type token int

const (
	// tokenStart is the statement's: a client's own command may start with a colon, and no statement with a value.
	tokenStart token = iota
	// tokenOperator wants a value next: an operator, a comma, an open parenthesis.
	tokenOperator
	// tokenWord is a bare word: a keyword wants a value next, a name does not, and only the text around tells.
	tokenWord
	// tokenValue ends a value: a string, a number, a quoted name, a closing parenthesis.
	tokenValue
	// tokenCast is a run of colons: a type's name is next.
	tokenCast
	// tokenSubscript opens one: a colon next is a slice with no lower bound.
	tokenSubscript
)

// bracket is what the text is inside of.
type bracket struct {
	// pairs takes a colon after a name as its own: a subscript's slice, a JSON object's pair, a map's entry.
	pairs bool
	// ternaries are the a ? b : c operators begun and not yet at their colon.
	ternaries int
	// opens is the index after an IN's parenthesis, zero for any other; query, one that holds a SELECT.
	opens int
	query bool
}

// Placeholders are the :name placeholders of sql, one statement of Split's, in their order. A colon that may be the
// language's own is none, and the text is then sent as it stands. psql's :'name' and :"name", and SQL*Plus's &name,
// are none either: they splice text, where a placeholder is bound.
func Placeholders(sql string, syntax Syntax) []Placeholder {
	if !strings.Contains(sql, ":") && (syntax.ampersand == 0 || !strings.ContainsRune(sql, syntax.ampersand)) {
		return nil
	}
	first := Words(sql, syntax, programWithin)
	if len(first) == 0 {
		return nil
	}
	module := isModule(sql, first, syntax)
	if module && syntax.ampersand == 0 {
		return nil
	}
	block := syntax.SlashUnits && isPLSQLUnit([]string{strings.ToUpper(first[0])})
	r := []rune(sql)
	var out []Placeholder
	inside := []bracket{{query: true}}
	last := tokenStart
	word := ""
	for i := 0; i < len(r); {
		c := r[i]
		here := &inside[len(inside)-1]
		switch {
		case unicode.IsSpace(c):
			i++
		case lineComment(r, i, syntax):
			i = skipLine(r, i)
		case c == '/' && at(r, i+1) == '*':
			i = skipBlockComment(r, i, syntax.NestedComments)
		case syntax.ampersand != 0 && (c == '\'' || c == '"' || isQQuote(r, i)):
			end := 0
			if isQQuote(r, i) {
				end = skipQQuote(r, i)
			} else {
				end = skipQuoted(r, i, c, false)
			}
			out = append(out, pasted(r, i, end, word, syntax, module)...)
			i = end
			last, word = tokenValue, ""
		case syntax.ampersand != 0 && c == syntax.ampersand && pastedEnd(r, i) > i:
			end := pastedEnd(r, i)
			ph := Placeholder{Name: pastedName(r, i), Offset: i, Length: end - i, After: word}
			if at(r, end) == '.' {
				ph.Length++
			}
			switch {
			case module:
				ph.Unbindable = inModule
			case last != tokenOperator && last != tokenWord || identRune(at(r, i+ph.Length)) || !standsAlone(r, i, i+ph.Length):
				ph.Unbindable = "is a part of the text around it"
			}
			out = append(out, ph)
			i += ph.Length
			last, word = tokenValue, ""
		case syntax.QQuotes && isQQuote(r, i):
			i = skipQQuote(r, i)
			last, word = tokenValue, ""
		case syntax.EscapeStrings && (c == 'e' || c == 'E') && at(r, i+1) == '\'':
			i = skipQuoted(r, i+1, '\'', true)
			last, word = tokenValue, ""
		case c == '\'':
			i = skipQuoted(r, i, c, syntax.BackslashEscapes)
			last, word = tokenValue, ""
		case c == '"':
			i = skipQuoted(r, i, c, syntax.nameEscapes())
			last, word = tokenValue, ""
		case c == '`' && syntax.Backticks:
			i = skipQuoted(r, i, c, syntax.EscapedNames)
			last, word = tokenValue, ""
		case c == '[' && syntax.Brackets:
			i = skipQuoted(r, i, ']', false)
			last, word = tokenValue, ""
		case c == '$' && syntax.DollarQuotes && skipDollar(r, i) > i+1:
			i = skipDollar(r, i)
			last, word = tokenValue, ""
		case c == '[':
			subscript := last == tokenValue || last == tokenWord && word != "ARRAY"
			inside = append(inside, bracket{pairs: subscript})
			last, word = tokenOperator, ""
			if subscript {
				last = tokenSubscript
			}
			i++
		case c == '(' || c == '{':
			opened := bracket{pairs: c == '{' || strings.HasPrefix(word, "JSON_OBJECT")}
			if c == '(' && word == "IN" {
				opened.opens = i + 1
			}
			inside = append(inside, opened)
			last, word = tokenOperator, ""
			i++
		case c == ')' || c == ']' || c == '}':
			if len(inside) > 1 {
				inside = inside[:len(inside)-1]
			}
			last, word = tokenValue, ""
			i++
		case c == ':':
			end := i
			for at(r, end) == ':' {
				end++
			}
			if end-i > 1 {
				last, word = tokenCast, ""
				i = end
				continue
			}
			if quote := at(r, i+1); syntax.quoted && (quote == '\'' || quote == '"') {
				if end = nameEnd(r, i+2); end > i+2 && at(r, end) == quote && (!joined(at(r, i-1)) || quote == '"' && at(r, i-1) == '.') && (last == tokenOperator || last == tokenWord && !here.pairs) {
					kind := PlaceholderText
					if quote == '"' {
						kind = PlaceholderName
					}
					out = append(out, Placeholder{Name: string(r[i+2 : end]), Kind: kind, Offset: i, Length: end + 1 - i, After: word})
					last, word = tokenValue, ""
					i = end + 1
					continue
				}
			}
			end = nameEnd(r, i+1)
			name := string(r[i+1 : end])
			placed := !module && end > i+1 && standsAlone(r, i, end) &&
				(last == tokenOperator || last == tokenWord && (!here.pairs && here.ternaries == 0 || slices.Contains(operatorWords, word))) &&
				(!block || word != "INTO" && !slices.Contains(rowNames, strings.ToUpper(name))) &&
				(!syntax.GoBatches || !startsLine(r, i) || !slices.Contains(sqlcmdCommands, strings.ToUpper(name)))
			if placed {
				listed := here.opens > 0 && skipSpace(r, here.opens, syntax) == i && at(r, skipSpace(r, end, syntax)) == ')'
				out = append(out, Placeholder{Name: name, Offset: i, Length: end - i, After: word, Listed: listed})
				last, word = tokenValue, ""
				i = end
				continue
			}
			here.ternaries = max(0, here.ternaries-1)
			last, word = tokenOperator, ""
			i++
		case identRune(c) || c == '$' || c == '@' || c == '#':
			end := i + 1
			for end < len(r) && (identRune(r[end]) || r[end] == '$' || r[end] == '@' || r[end] == '#') {
				end++
			}
			last = tokenValue
			if c != '_' && !unicode.IsLetter(c) {
				word = ""
			} else {
				before := word
				last, word = tokenWord, strings.ToUpper(string(r[i:end]))
				here.query = here.query || word == "SELECT"
				if word == "FROM" && (!here.query || before == "DISTINCT") {
					word = ""
				}
			}
			i = end
		default:
			if c == '?' && syntax.Ternary {
				here.ternaries++
			}
			last, word = tokenOperator, ""
			i++
		}
	}
	return out
}

const inModule = "stands in a stored program, which takes no values from outside"

// typedStrings are words a string after which is no text but a literal of their type.
var typedStrings = []string{"DATE", "TIMESTAMP", "INTERVAL"}

// pastedEnd is the index after the name of a &name or a &&name at i, or i where none starts there.
func pastedEnd(r []rune, i int) int {
	from := i + 1
	if at(r, from) == r[i] {
		from++
	}
	end := from
	for end < len(r) && (identRune(r[end]) || r[end] == '$' || r[end] == '#') {
		end++
	}
	if end == from {
		return i
	}
	return end
}

// pastedName is the name of the &name at i as a placeholder's: its case is SQL*Plus's to ignore.
func pastedName(r []rune, i int) string {
	return "&" + strings.ToLower(strings.TrimLeft(string(r[i:pastedEnd(r, i)]), string(r[i])))
}

// pasted are the &name variables within the quoted text r[from:to]. An & inside a word, or that begins an entity, is
// the text's own unless the script has defined its name: 'R&D', '&nbsp;'. One that is a whole string is its value, and
// one within it is joined to the rest.
func pasted(r []rune, from, to int, after string, syntax Syntax, module bool) []Placeholder {
	var out []Placeholder
	open := from
	for r[open] != '\'' && r[open] != '"' {
		open++
	}
	first, last := open+1, to-1
	doubles := open > from && (r[open-1] == 'q' || r[open-1] == 'Q')
	if doubles {
		first, last = open+2, to-2
	}
	if from > 0 && (r[from-1] == 'N' || r[from-1] == 'n') && !identRune(at(r, from-2)) {
		from--
		after = ""
	}
	piece := func(a, b int) string {
		text := string(r[a:max(a, b)])
		if doubles {
			text = strings.ReplaceAll(text, "'", "''")
		}
		return text
	}
	done := first
	for i := first; i < last; i++ {
		if r[i] != syntax.ampersand {
			continue
		}
		end := min(pastedEnd(r, i), last)
		if end <= i {
			continue
		}
		name := pastedName(r, i)
		defined := false
		if syntax.defined != nil {
			_, defined = (*syntax.defined)[name]
		}
		if !defined && (identRune(at(r, i-1)) && at(r, i-1) != '_' && i > first || at(r, end) == ';') {
			i = end - 1
			continue
		}
		if at(r, end) == '.' && end < last {
			end++
		}
		ph := Placeholder{Name: name, Kind: PlaceholderText}
		start := from
		if len(out) == 0 {
			ph.Open = "("
			if text := piece(first, i); text != "" {
				ph.Open += "'" + text + "'||"
			}
		} else {
			start = done
			ph.Open = "||"
			if text := piece(done, i); text != "" {
				ph.Open += "'" + text + "'||"
			}
		}
		ph.Offset, ph.Length = start, end-start
		switch {
		case module:
			ph.Unbindable = inModule
		case r[open] == '"':
			ph.Unbindable = "is a part of a name"
		case slices.Contains(typedStrings, after):
			ph.Unbindable = "is within " + after + " '…', which takes no value from outside: write a TO_ function of the text"
		}
		out = append(out, ph)
		done = end
		i = end - 1
	}
	if len(out) == 0 {
		return nil
	}
	end := &out[len(out)-1]
	if text := piece(done, last); text != "" {
		end.Close = "||'" + text + "'"
	}
	end.Close += ")"
	end.Length = to - end.Offset
	if len(out) == 1 && end.Open == "(" && end.Close == ")" {
		end.Open, end.Close = "", ""
	}
	return out
}

// boundless are the first words of statements that take no parameters: they change what the database holds of its
// own, not rows.
var boundless = []string{"ALTER", "COMMENT", "CREATE", "DROP", "GRANT", "REVOKE", "TRUNCATE"}

// TakesParameters reports a statement of Split's that a database may bind a value in: any that is no DDL, and a
// CREATE TABLE of a query's rows, on an engine but Oracle.
func TakesParameters(sql string, syntax Syntax) bool {
	first := Words(sql, syntax, 1)
	switch {
	case len(first) == 0:
		return true
	case strings.EqualFold(first[0], "CREATE"):
		return !syntax.SlashUnits && HasWord(sql, syntax, "TABLE") && HasWord(sql, syntax, "SELECT")
	case strings.EqualFold(first[0], "SET"):
		return !syntax.EscapeStrings
	}
	return !slices.Contains(boundless, strings.ToUpper(first[0]))
}

// isModule reports a statement whose text is a stored program's: a CREATE or an ALTER of one, Firebird's EXECUTE
// BLOCK, and Oracle's WITH FUNCTION.
func isModule(sql string, first []string, syntax Syntax) bool {
	for i, w := range first {
		first[i] = strings.ToUpper(w)
	}
	switch first[0] {
	case "CREATE", "ALTER", "RECREATE":
		head, _, _ := strings.Cut(sql, "(")
		for _, w := range first[1:max(len(Words(head, syntax, len(first))), 1)] {
			if slices.Contains(moduleKinds, w) || slices.Contains(dataKinds, w) {
				return slices.Contains(moduleKinds, w)
			}
		}
	case "EXECUTE":
		return syntax.PSQL && len(first) > 1 && first[1] == "BLOCK"
	case "WITH":
		return syntax.SlashUnits && isPLSQLUnit(first[:min(2, len(first))])
	}
	return false
}

// OwnParameter is the first $1 of sql outside its quotes and comments, by syntax, empty where it holds none: the
// engine's own numbered parameter, which a placeholder bound beside it would be given the number of.
func OwnParameter(sql string, syntax Syntax) string {
	r := []rune(sql)
	for i := 0; i < len(r); {
		c := r[i]
		switch {
		case lineComment(r, i, syntax):
			i = skipLine(r, i)
		case c == '/' && at(r, i+1) == '*':
			i = skipBlockComment(r, i, syntax.NestedComments)
		case syntax.EscapeStrings && (c == 'e' || c == 'E') && at(r, i+1) == '\'' && !identRune(at(r, i-1)):
			i = skipQuoted(r, i+1, '\'', true)
		case c == '\'':
			i = skipQuoted(r, i, c, syntax.BackslashEscapes)
		case c == '"':
			i = skipQuoted(r, i, c, syntax.nameEscapes())
		case c == '$' && unicode.IsDigit(at(r, i+1)) && !identRune(at(r, i-1)):
			end := i + 1
			for unicode.IsDigit(at(r, end)) {
				end++
			}
			return string(r[i:end])
		case c == '$':
			i = skipDollar(r, i)
		default:
			i++
		}
	}
	return ""
}

// startsLine reports only space before i on its line.
func startsLine(r []rune, i int) bool {
	for i--; i >= 0 && r[i] != '\n'; i-- {
		if !unicode.IsSpace(r[i]) {
			return false
		}
	}
	return true
}

// nameEnd is the index after a placeholder's name at i, or i where none starts there: a digit starts none, as a
// slice's and a time's do not.
func nameEnd(r []rune, i int) int {
	if c := at(r, i); c != '_' && !unicode.IsLetter(c) {
		return i
	}
	for i < len(r) && identRune(r[i]) {
		i++
	}
	return i
}

// standsAlone reports a colon at i, its name ending at end, that touches no text on either side that would make it
// something else's: a label, a slice, a record's field, a call, an assignment's target.
func standsAlone(r []rune, i, end int) bool {
	if joined(at(r, i-1)) {
		return false
	}
	switch at(r, end) {
	case '$', '@', '#', '\'', '"', '`', '(', '[', '{', '.':
		return false
	case ':':
		return at(r, end+1) == ':'
	}
	next := skipSpace(r, end, Syntax{})
	return at(r, next) != ':' || at(r, next+1) != '='
}

// joined reports a character that text after it is a part of: a name's, a quote, a closing bracket, a dot.
func joined(before rune) bool {
	return identRune(before) || strings.ContainsRune("$@#'\"`)]}.", before) && before != 0
}
