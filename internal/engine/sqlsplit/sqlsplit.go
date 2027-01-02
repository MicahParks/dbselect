// Package sqlsplit divides SQL text into statements the way an engine's own command-line client does: on
// semicolons outside quotes, comments, and the bodies of stored programs, on T-SQL's GO lines, on SQL*Plus's
// lone slash, and on the terminator isql's SET TERM sets.
package sqlsplit

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// Statement is one statement with its position in the source as Unicode character offsets.
type Statement struct {
	SQL    string
	Offset int
	Length int
}

// Syntax is what one engine's SQL text may hold a semicolon inside of.
type Syntax struct {
	// Backticks and Brackets quote identifiers: `name` and [name].
	Backticks bool
	Brackets  bool
	// BackslashEscapes lets a backslash escape the next character inside a quoted string; EscapedNames, inside a
	// name in backticks or double quotes too, as ClickHouse's.
	BackslashEscapes bool
	EscapedNames     bool
	// StringQuotes makes "…" a string, as MySQL's, where elsewhere it is a name.
	StringQuotes bool
	// DollarQuotes and EscapeStrings are PostgreSQL's $tag$…$tag$ and E'…'.
	DollarQuotes  bool
	EscapeStrings bool
	// HashComments lets # start a comment that runs to the end of the line.
	HashComments bool
	// SlashComments lets // start one too.
	SlashComments bool
	// NestedComments lets /* */ nest.
	NestedComments bool
	// CodeInComments runs what a /*!, a /*M!, or a /*T! comment holds, and takes a -- with no space after it for two
	// minus signs.
	CodeInComments bool
	// MetaCommands refuses a statement that starts with a backslash, as psql's commands do.
	MetaCommands bool
	// Blocks keeps the semicolons of the body of a CREATE TRIGGER, PROCEDURE, FUNCTION, or EVENT, and those of a block
	// outside one. Neither BEGIN nor END is reserved there, so either may be a column's name.
	Blocks bool
	// GoBatches ends a statement at a line that holds GO alone, as sqlcmd and SSMS end a batch. GO with a count
	// is not one: it reaches the server, which refuses it.
	GoBatches bool
	// BatchPrograms runs a CREATE or ALTER of a PROCEDURE, FUNCTION, or TRIGGER to its batch's end, as T-SQL
	// does: its semicolons are its own.
	BatchPrograms bool
	// BatchBlocks keeps the semicolons between BEGIN and END, and the one before an ELSE, and joins the statements of
	// a batch that use what another of them declares, since a T-SQL variable is gone with the text that declared it.
	BatchBlocks bool
	// SQLBodies keeps the semicolons of a PostgreSQL CREATE FUNCTION's or PROCEDURE's BEGIN ATOMIC … END, and those
	// in the parentheses of a CREATE RULE.
	SQLBodies bool
	// QQuotes are Oracle's and Firebird's q'[…]' strings, closed by the character that pairs with the one after the quote.
	QQuotes bool
	// SlashUnits ends a statement at a line that holds / alone, as SQL*Plus runs its buffer, and runs a PL/SQL
	// unit to one: a block, a CREATE of a stored program or a type, and a query's WITH FUNCTION.
	SlashUnits bool
	// PSQL keeps the semicolons of a Firebird module's body, from its AS to the END that closes it: a CREATE,
	// ALTER, RECREATE, or CREATE OR ALTER of a PROCEDURE, FUNCTION, TRIGGER, or PACKAGE, and an EXECUTE BLOCK.
	PSQL bool
	// SetTerm takes isql's SET TERM x, which makes x the terminator in place of the semicolon and is no
	// statement itself.
	SetTerm bool
	// Delimiter takes the mysql client's DELIMITER x, a line of its own, as SetTerm does.
	Delimiter bool
	// Ternary is a ? b : c, whose colon is no placeholder's.
	Ternary bool
	// Modes is the setting by which a statement changes how the ones after it are read (Readings, After).
	Modes string
	// set is a session whose Modes the script has set, which PostgreSQL's end of a transaction may take back.
	set bool

	// quoted takes psql's :'name' and :"name" for placeholders, and ampersand SQL*Plus's &name, where it is not zero:
	// a script's alone.
	quoted    bool
	ampersand rune
	// defined are the variables the script has set above the statement.
	defined *variables
}

var (
	PostgreSQL = Syntax{DollarQuotes: true, EscapeStrings: true, NestedComments: true, MetaCommands: true, SQLBodies: true, Modes: "standard_conforming_strings"}
	MySQL      = Syntax{Backticks: true, BackslashEscapes: true, StringQuotes: true, HashComments: true, CodeInComments: true, Blocks: true, Delimiter: true, Modes: sqlMode}
	SQLite     = Syntax{Backticks: true, Brackets: true, Blocks: true}
	TSQL       = Syntax{Brackets: true, NestedComments: true, GoBatches: true, BatchPrograms: true, BatchBlocks: true}
	Oracle     = Syntax{QQuotes: true, SlashUnits: true}
	ClickHouse = Syntax{Backticks: true, BackslashEscapes: true, EscapedNames: true, DollarQuotes: true, HashComments: true, SlashComments: true, NestedComments: true, Ternary: true}
	Trino      = Syntax{Blocks: true}
	Firebird   = Syntax{QQuotes: true, PSQL: true, SetTerm: true}
	// Elasticsearch's SQL quotes a name in double quotes or backticks; OpenSearch's in backticks, a string between
	// either quote, a backslash escaping in it.
	Elasticsearch = Syntax{Backticks: true, NestedComments: true}
	OpenSearch    = Syntax{Backticks: true, BackslashEscapes: true, StringQuotes: true}
)

// nameEscapes reports a backslash that escapes inside "…", which is a string or a name.
func (s Syntax) nameEscapes() bool {
	return s.BackslashEscapes && s.StringQuotes || s.EscapedNames
}

var ErrMetaCommand = errors.New("psql meta-commands are not supported")

// A stored program is one of these, named within the statement's first words and before any parenthesis.
var (
	programs      = []string{"TRIGGER", "PROCEDURE", "FUNCTION", "EVENT"}
	batchPrograms = []string{"TRIGGER", "PROCEDURE", "PROC", "FUNCTION"}
	plsqlUnits    = []string{"PROCEDURE", "FUNCTION", "PACKAGE", "TRIGGER", "TYPE", "LIBRARY", "JAVA"}
	psqlStarts    = []string{"CREATE", "ALTER", "RECREATE", "EXECUTE"}
	psqlUnits     = []string{"PROCEDURE", "FUNCTION", "TRIGGER", "PACKAGE", "BLOCK"}
	// notBlocks follow a BEGIN that no END closes.
	notBlocks = []string{"TRAN", "TRANSACTION", "DISTRIBUTED", "DIALOG", "CONVERSATION"}
)

const programWithin = 8

func Split(sql string, syntax Syntax) ([]Statement, error) {
	items, err := divide(sql, syntax, false)
	if err != nil {
		return nil, err
	}
	var out []Statement
	for _, it := range items {
		out = append(out, it.Statement)
	}
	return out, nil
}

// Divide is Split with what each statement was read by.
func Divide(sql string, syntax Syntax) ([]Item, error) {
	return divide(sql, syntax, false)
}

// divide splits sql into statements and, with commands, the commands of the engine's own client: without, a command
// of psql's is ErrMetaCommand, and any other is its statement's text.
func divide(sql string, syntax Syntax, commands bool) ([]Item, error) {
	return divideFrom([]rune(sql), syntax, commands, place{term: []rune{';'}})
}

// place is where in a script divideFrom begins, as what stands above it left its client.
type place struct {
	at   int
	term []rune
	vars variables
	// seen, where it is set, ends the division after the first statement that is Unsure, and before one it has.
	seen Begun
}

func divideFrom(r []rune, syntax Syntax, commands bool, from place) ([]Item, error) {
	read := &client{r: r, syntax: syntax, vars: from.vars}
	term := from.term
	i := from.at
	for i < len(r) {
		for i < len(r) && unicode.IsSpace(r[i]) {
			i++
		}
		if i == len(r) || from.seen != nil && from.seen.before(i, term, syntax) {
			break
		}
		start := i
		end := -1
		repeat := 0
		token := false
		// above is where in read.out the comments over a command belong, should they hide code.
		above := 0
		words := 0
		create, program, ownsSemicolons, paren := false, false, false, false
		body, closed := false, false
		var lead [7]string
		depth := 0
		var sqlBody sqlBody
		var blocks blocks
		for i < len(r) && end < 0 {
			c := r[i]
			if commands && !token {
				above = len(read.out)
				if next := read.command(i); next > i {
					end, i = i, next
					break
				}
			}
			comment, quote := skipComment(r, i, syntax), skipQuote(r, i, syntax)
			switch {
			case string(term) != ";" && runesAt(r, i, term):
				end = i
				i += len(term)
			case c == ';' && string(term) == ";":
				if depth == 0 && !blocks.holds(i) && !ownsSemicolons && !sqlBody.holds(i) && (!syntax.BatchBlocks || nextWord(r, i+1, syntax) != "ELSE") {
					end = i
				}
				i++
			case comment > i:
				i = comment
			case c == '/' && syntax.SlashUnits && aloneOnLine(r, i, i+1):
				end = i
				i = skipLine(r, i+1)
			case quote > i:
				i = quote
				token = true
				blocks.before = "'"
			case c == '<' && at(r, i+1) == '<' && !token && syntax.SlashUnits:
				// A label, whose block's first word is the statement's.
				i = labelEnd(r, i)
				token = true
			case c == '\\' && !token && syntax.MetaCommands:
				if !commands {
					return nil, fmt.Errorf("%w: %s", ErrMetaCommand, line(r, i))
				}
				token = true
				i++
			case c == '\\' && syntax.MetaCommands && commands:
				if next := read.within(i); next > i {
					end = i
					i = next
					break
				}
				i++
			case commands && syntax.GoBatches && (c == ':' || c == '!') && read.within(i) > i:
				i = skipLine(r, i)
			case c == '_' || unicode.IsLetter(c):
				j := wordEnd(r, i, syntax)
				word := strings.ToUpper(string(r[i:j]))
				if syntax.Delimiter && !token && word == "DELIMITER" {
					if next := wholeWord(r, j); next != "" {
						term = []rune(next)
						end = i
						i = skipLine(r, j)
						break
					}
				}
				if syntax.GoBatches && word == "GO" && aloneOnLine(r, i, j) {
					end = i
					i = skipLine(r, j)
					repeat = 1
					break
				}
				if commands && syntax.GoBatches && word == "GO" {
					if repeat = goCount(r, i, j); repeat > 0 {
						end = i
						i = skipLine(r, j)
						break
					}
				}
				words++
				if (syntax.BatchPrograms || syntax.SlashUnits) && words <= len(lead) {
					lead[words-1] = word
					switch {
					case syntax.BatchPrograms:
						ownsSemicolons = ownsSemicolons || isBatchProgram(lead[:words])
					case !paren:
						ownsSemicolons = ownsSemicolons || isPLSQLUnit(lead[:words])
					}
				}
				if syntax.SQLBodies {
					sqlBody.word(r, i, j, words, word, syntax)
				}
				if syntax.BatchBlocks && !marked(r, i) {
					switch {
					case word == "BEGIN" && !slices.Contains(notBlocks, nextWord(r, j, syntax)), word == "CASE":
						depth++
					case word == "END" && depth > 0 && nextWord(r, j, syntax) != "CONVERSATION":
						depth--
					case word == "DECLARE":
						read.declares = true
					}
				}
				if syntax.PSQL {
					switch {
					case words == 1:
						create = slices.Contains(psqlStarts, word)
					case !program:
						program = create && !paren && words <= programWithin && slices.Contains(psqlUnits, word)
					case word == "AS" && depth == 0:
						body = true
					case !body:
					case word == "BEGIN" || word == "CASE":
						depth++
					case word == "END" && depth > 0:
						depth--
						// A subroutine's END is followed by the module's next declaration, the module's by its end.
						closed = depth == 0 && endsUnit(r, j, term)
					}
					ownsSemicolons = body && !closed
				}
				switch {
				case !syntax.Blocks:
				case words == 1:
					create, program = word == "CREATE", blocks.leads(r, j, word, syntax)
				case !program:
					program = create && !paren && words <= programWithin && slices.Contains(programs, word)
				case sqlBody.parens == 0:
					blocks.word(r, i, j, word, syntax)
				}
				blocks.before = word
				token = true
				i = j
			default:
				switch c {
				case '(':
					paren = true
					sqlBody.parens++
				case ')':
					sqlBody.parens--
				}
				if !unicode.IsSpace(c) {
					token = true
					blocks.before = string(c)
				}
				i++
			}
		}
		if end < 0 {
			end = len(r)
		}
		text := strings.TrimRightFunc(string(r[start:end]), unicode.IsSpace)
		// A comment alone is no statement, but for one whose text the server runs.
		if !token && !HidesCode(text, syntax) {
			text = ""
		}
		if syntax.SetTerm {
			if next, ok := setTerm(r[skipSpace(r, start, syntax):max(end, start)]); ok {
				term = []rune(next)
				continue
			}
		}
		if text != "" {
			i = read.statement(Item{Statement: Statement{SQL: text, Offset: start, Length: len([]rune(text))}}, i, commands)
			if last := &read.out[len(read.out)-1]; syntax.Modes != "" && last.Command == nil {
				next, sure := syntax.After(text)
				last.script, last.next, last.term, last.unsure = r, i, term, !sure
				if !sure && from.seen != nil {
					break
				}
				syntax = next
				read.syntax = next
			}
			if !token && commands {
				last := len(read.out) - 1
				read.out = slices.Insert(read.out[:last], above, read.out[last])
			}
		}
		if repeat > 0 {
			read.join()
			if repeat > 1 {
				read.repeat(end, repeat)
			}
			read.batch = len(read.out)
		}
	}
	read.join()
	return read.out, nil
}

// At is the statement holding the character offset cursor, or else the last one before it, or else the first.
// stmts is Split's: in order, and never empty.
func At(stmts []Statement, cursor int) Statement {
	at := stmts[0]
	for _, s := range stmts[1:] {
		if s.Offset > cursor {
			break
		}
		at = s
	}
	return at
}

// isBatchProgram reports a statement that begins CREATE, ALTER, or CREATE OR ALTER, then a program's kind.
func isBatchProgram(lead []string) bool {
	switch {
	case len(lead) == 2:
		return (lead[0] == "CREATE" || lead[0] == "ALTER") && slices.Contains(batchPrograms, lead[1])
	case len(lead) == 4:
		return lead[0] == "CREATE" && lead[1] == "OR" && lead[2] == "ALTER" && slices.Contains(batchPrograms, lead[3])
	}
	return false
}

// isPLSQLUnit reports a statement that is a PL/SQL unit by its first words: a block, a CREATE [OR REPLACE] of a
// stored program or a type, editionable or not, Java's AND COMPILE or AND RESOLVE among them, and WITH FUNCTION.
func isPLSQLUnit(lead []string) bool {
	switch {
	case len(lead) == 1:
		return lead[0] == "BEGIN" || lead[0] == "DECLARE"
	case lead[0] == "WITH":
		return len(lead) == 2 && (lead[1] == "FUNCTION" || lead[1] == "PROCEDURE")
	case lead[0] != "CREATE":
		return false
	}
	rest := lead[1:]
	if len(rest) >= 2 && rest[0] == "OR" && rest[1] == "REPLACE" {
		rest = rest[2:]
	}
	if len(rest) >= 1 && (rest[0] == "EDITIONABLE" || rest[0] == "NONEDITIONABLE" || rest[0] == "EDITIONING") {
		rest = rest[1:]
	}
	if len(rest) >= 2 && rest[0] == "AND" && (rest[1] == "COMPILE" || rest[1] == "RESOLVE") {
		rest = rest[2:]
	}
	return len(rest) == 1 && slices.Contains(plsqlUnits, rest[0]) && len(lead) <= 7
}

// aloneOnLine reports a word at r[i:j] that is its line's only one, a comment after it aside.
func aloneOnLine(r []rune, i, j int) bool {
	for k := i - 1; k >= 0 && r[k] != '\n'; k-- {
		if !unicode.IsSpace(r[k]) {
			return false
		}
	}
	for ; j < len(r) && r[j] != '\n'; j++ {
		switch {
		case r[j] == '-' && at(r, j+1) == '-':
			return true
		case !unicode.IsSpace(r[j]):
			return false
		}
	}
	return true
}

// HasWord reports a word of sql outside its quotes and comments, by syntax, in any case: a keyword, where the
// engine reserves it.
func HasWord(sql string, syntax Syntax, word string) bool {
	found := false
	eachWord(sql, syntax, func(w string) bool {
		found = strings.EqualFold(w, word)
		return !found
	})
	return found
}

// Words are sql's first n words outside its quotes and comments, by syntax, as written: a quoted name is none.
func Words(sql string, syntax Syntax, n int) []string {
	var out []string
	eachWord(sql, syntax, func(w string) bool {
		out = append(out, w)
		return len(out) < n
	})
	return out
}

// HidesCode reports text that a server may run and Words passes over as a comment: what MySQL's /*!, MariaDB's /*M!, or
// TiDB's /*T! holds, and what follows a carriage return alone, which ends a line's comment on PostgreSQL, SQL Server,
// and Firebird.
func HidesCode(sql string, syntax Syntax) bool {
	r := []rune(sql)
	for i := 0; i < len(r); {
		if r[i] == '_' || unicode.IsLetter(r[i]) {
			if next := skipOpaque(r, i, syntax); next > i {
				i = next
			} else {
				i = wordEnd(r, i, syntax)
			}
			continue
		}
		next := skipOpaque(r, i, syntax)
		if lineComment(r, i, syntax) {
			if cr := slices.Index(r[i:next], '\r'); cr >= 0 && i+cr+1 < next {
				return true
			}
		} else if syntax.CodeInComments && r[i] == '/' && at(r, i+1) == '*' && (at(r, i+2) == '!' || (at(r, i+2) == 'M' || at(r, i+2) == 'T') && at(r, i+3) == '!') {
			return true
		}
		i = max(next, i+1)
	}
	return false
}

// CutWord cuts sql around its first word outside quotes, comments, and parentheses, by syntax, in any case: a
// view's CREATE before its AS, and its query after.
func CutWord(sql string, syntax Syntax, word string) (before, after string, found bool) {
	r := []rune(sql)
	depth := 0
	for i := 0; i < len(r); {
		if next := skipOpaque(r, i, syntax); next > i {
			i = next
			continue
		}
		switch c := r[i]; {
		case c == '(':
			depth++
			i++
		case c == ')':
			depth--
			i++
		case c == '_' || unicode.IsLetter(c):
			j := wordEnd(r, i, syntax)
			if depth == 0 && strings.EqualFold(string(r[i:j]), word) {
				return string(r[:i]), string(r[j:]), true
			}
			i = j
		default:
			i++
		}
	}
	return sql, "", false
}

// CutLead cuts sql after the words it starts with, past the space and comments around them, taking each while it
// is one of words in any case: the words taken, in upper case, and what follows them.
func CutLead(sql string, syntax Syntax, words ...string) (lead []string, rest string) {
	r := []rune(sql)
	i := 0
	for {
		start := skipSpace(r, i, syntax)
		end := start
		for end < len(r) && identRune(r[end]) {
			end++
		}
		word := strings.ToUpper(string(r[start:end]))
		if end == start || !slices.Contains(words, word) {
			return lead, string(r[i:])
		}
		lead = append(lead, word)
		i = end
	}
}

// CutParens cuts sql after the parenthesized list it starts with, past the space and comments before it: the
// list's inside, and what follows it. found is false where sql starts with anything else, or the list never closes.
func CutParens(sql string, syntax Syntax) (inside, rest string, found bool) {
	r := []rune(sql)
	open := skipSpace(r, 0, syntax)
	if at(r, open) != '(' {
		return "", sql, false
	}
	depth := 0
	for i := open; i < len(r); {
		if next := skipOpaque(r, i, syntax); next > i {
			i = next
			continue
		}
		switch r[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		i++
		if depth == 0 {
			return string(r[open+1 : i-1]), string(r[i:]), true
		}
	}
	return "", sql, false
}

// CutName cuts sql after the name it starts with, past the space and comments before it: the name's parts, a dot
// between each, and what follows them. A bare part may hold $ and #. No parts is sql that starts with no name.
func CutName(sql string, syntax Syntax) (parts []Name, rest string) {
	r := []rune(sql)
	i := skipSpace(r, 0, syntax)
	quoted := func(close rune, escapes bool) {
		j := skipQuoted(r, i, close, escapes)
		parts = append(parts, Name{Text: unquote(r[i+1:max(j-1, i+1)], close, escapes), Quoted: true})
		i = j
	}
	for {
		switch c := at(r, i); {
		case c == '"':
			quoted('"', syntax.EscapedNames)
		case c == '`' && syntax.Backticks:
			quoted('`', syntax.EscapedNames)
		case c == '[' && syntax.Brackets:
			quoted(']', false)
		case identRune(c):
			j := i
			for j < len(r) && (identRune(r[j]) || r[j] == '$' || r[j] == '#') {
				j++
			}
			parts = append(parts, Name{Text: string(r[i:j])})
			i = j
		default:
			return parts, string(r[i:])
		}
		next := skipSpace(r, i, syntax)
		if at(r, next) != '.' {
			return parts, string(r[i:])
		}
		i = skipSpace(r, next+1, syntax)
	}
}

// skipSpace is the index of the first character at or after i that is neither space nor inside a comment.
func skipSpace(r []rune, i int, syntax Syntax) int {
	for i < len(r) {
		next := skipComment(r, i, syntax)
		switch {
		case unicode.IsSpace(r[i]):
			i++
		case next > i:
			i = next
		default:
			return i
		}
	}
	return i
}

// eachWord calls f with each word of sql outside its quotes and comments until f returns false.
func eachWord(sql string, syntax Syntax, f func(string) bool) {
	r := []rune(sql)
	for i := 0; i < len(r); {
		if next := skipOpaque(r, i, syntax); next > i {
			i = next
			continue
		}
		if unicode.IsDigit(r[i]) {
			i = numberEnd(r, i, syntax)
			continue
		}
		if r[i] != '_' && !unicode.IsLetter(r[i]) {
			i++
			continue
		}
		j := wordEnd(r, i, syntax)
		if !f(string(r[i:j])) {
			return
		}
		i = j
	}
}

// skipOpaque is the index after the comment, the string, or the quoted name that opens at i, and i where none does.
func skipOpaque(r []rune, i int, syntax Syntax) int {
	if next := skipComment(r, i, syntax); next > i {
		return next
	}
	return skipQuote(r, i, syntax)
}

// skipComment is skipOpaque of a comment alone.
func skipComment(r []rune, i int, syntax Syntax) int {
	switch {
	case lineComment(r, i, syntax):
		return skipLine(r, i)
	case r[i] == '/' && at(r, i+1) == '*':
		return skipBlockComment(r, i, syntax.NestedComments)
	}
	return i
}

// skipQuote is skipOpaque of a string or a quoted name alone.
func skipQuote(r []rune, i int, syntax Syntax) int {
	c := r[i]
	switch {
	case syntax.QQuotes && isQQuote(r, i) && !identRune(at(r, i-1)):
		return skipQQuote(r, i)
	case syntax.EscapeStrings && (c == 'e' || c == 'E') && at(r, i+1) == '\'' && !identRune(at(r, i-1)):
		return skipEscaped(r, i+1)
	case c == '\'':
		return skipQuoted(r, i, c, syntax.BackslashEscapes)
	case c == '"':
		return skipQuoted(r, i, c, syntax.nameEscapes())
	case c == '`' && syntax.Backticks:
		return skipQuoted(r, i, c, syntax.EscapedNames)
	case c == '[' && syntax.Brackets:
		return skipQuoted(r, i, ']', false)
	case c == '$' && syntax.DollarQuotes:
		return skipDollar(r, i)
	}
	return i
}

// quotesName reports a quote of skipQuote's that opens a name, and no string.
func quotesName(c rune, syntax Syntax) bool {
	return c == '`' || c == '[' || c == '"' && !syntax.StringQuotes
}

// Name is an identifier in SQL text, its quotes and escapes taken off.
type Name struct {
	Text string
	// Quoted is a name written in quotes, which keeps its case.
	Quoted bool
	// Called is a bare name a parenthesis follows, as a function's and IN's are.
	Called bool
}

// Names are sql's identifiers outside its strings and comments, by syntax, in their order: every bare word, a
// keyword included, and every quoted name.
func Names(sql string, syntax Syntax) []Name {
	r := []rune(sql)
	var names []Name
	for i := 0; i < len(r); {
		c, next := r[i], skipOpaque(r, i, syntax)
		switch {
		case next > i:
			if quotesName(c, syntax) {
				names = append(names, quotedName(r[i:next], syntax))
			}
			i = next
		case c == '_' || unicode.IsLetter(c):
			j := wordEnd(r, i, syntax)
			k := j
			for k < len(r) && unicode.IsSpace(r[k]) {
				k++
			}
			names = append(names, Name{Text: string(r[i:j]), Called: at(r, k) == '('})
			i = j
		case unicode.IsDigit(c):
			for i < len(r) && identRune(r[i]) {
				i++
			}
		default:
			i++
		}
	}
	return names
}

// quotedName is a name written in its quotes.
func quotedName(r []rune, syntax Syntax) Name {
	last := r[0]
	if last == '[' {
		last = ']'
	}
	return Name{Text: unquote(r[1:max(len(r)-1, 1)], last, syntax.EscapedNames), Quoted: true}
}

// unquote is a quoted name's text: a doubled closing quote is one, and with escapes a backslash keeps the
// character after it.
func unquote(r []rune, close rune, escapes bool) string {
	var b strings.Builder
	for i := 0; i < len(r); i++ {
		switch {
		case escapes && r[i] == '\\' && i+1 < len(r):
			i++
		case r[i] == close && at(r, i+1) == close:
			i++
		}
		b.WriteRune(r[i])
	}
	return b.String()
}

// setTerm reads isql's SET TERM x: the terminator it sets.
func setTerm(text []rune) (string, bool) {
	// No statement this short is anything else, and a long one is not read through for it.
	if len(text) < len("SET TERM x") || !strings.EqualFold(string(text[:3]), "SET") {
		return "", false
	}
	fields := strings.Fields(string(text))
	if len(fields) != 3 || !strings.EqualFold(fields[0], "SET") || !strings.EqualFold(fields[1], "TERM") {
		return "", false
	}
	return fields[2], true
}

// wholeWord is what stands between the spaces after r[:i] and the next, on the same line.
func wholeWord(r []rune, i int) string {
	for i < len(r) && (r[i] == ' ' || r[i] == '\t') {
		i++
	}
	j := i
	for j < len(r) && !unicode.IsSpace(r[j]) {
		j++
	}
	return string(r[i:j])
}

// marked reports a word at i that is a T-SQL variable's or a temporary table's, its @ or # before it: @end.
func marked(r []rune, i int) bool {
	return at(r, i-1) == '@' || at(r, i-1) == '#'
}

// labelEnd is the index after the <<label>> that opens at i, or after its first two characters where it is none.
func labelEnd(r []rune, i int) int {
	for j := i + 2; j < len(r) && r[j] != '\n' && r[j] != ';'; j++ {
		if r[j] == '>' && at(r, j+1) == '>' {
			return j + 2
		}
	}
	return i + 2
}

// endsUnit reports a PSQL module's last END at r[:i]: the terminator or the text's end follows it, past comments.
func endsUnit(r []rune, i int, term []rune) bool {
	for i < len(r) {
		switch {
		case unicode.IsSpace(r[i]):
			i++
		case r[i] == '-' && at(r, i+1) == '-':
			i = skipLine(r, i)
		case r[i] == '/' && at(r, i+1) == '*':
			i = skipBlockComment(r, i, false)
		default:
			return runesAt(r, i, term)
		}
	}
	return true
}

func runesAt(r []rune, i int, s []rune) bool {
	return i+len(s) <= len(r) && string(r[i:i+len(s)]) == string(s)
}

func wordAfter(r []rune, i int) string {
	for i < len(r) && unicode.IsSpace(r[i]) {
		i++
	}
	j := i
	for j < len(r) && identRune(r[j]) {
		j++
	}
	return strings.ToUpper(string(r[i:j]))
}

// nextWord is wordAfter past comments too.
func nextWord(r []rune, i int, syntax Syntax) string {
	return wordAfter(r, skipSpace(r, i, syntax))
}

func at(r []rune, i int) rune {
	if i < 0 || i >= len(r) {
		return 0
	}
	return r[i]
}

// wordEnd is the index after the bare word at i. Where a dollar sign opens a string, one within a word is the word's:
// a$$ is a name, and no string begins there.
func wordEnd(r []rune, i int, syntax Syntax) int {
	for i < len(r) && (identRune(r[i]) || r[i] == '$' && syntax.DollarQuotes) {
		i++
	}
	return i
}

// numberEnd is the index after the number at i: a server reads 1e5INTO as 1e5 and INTO, and T-SQL 1eINTO as 1e and INTO.
func numberEnd(r []rune, i int, syntax Syntax) int {
	digits := func(i int, more string) int {
		for i < len(r) && (unicode.IsDigit(r[i]) || strings.ContainsRune(more, r[i])) {
			i++
		}
		return i
	}
	if r[i] == '0' && (at(r, i+1) == 'x' || at(r, i+1) == 'X') {
		return digits(i+2, "abcdefABCDEF")
	}
	i = digits(i, "")
	if at(r, i) == '.' {
		i = digits(i+1, "")
	}
	if at(r, i) != 'e' && at(r, i) != 'E' {
		return i
	}
	power := i + 1
	if at(r, power) == '+' || at(r, power) == '-' {
		power++
	}
	switch end := digits(power, ""); {
	case end > power:
		return end
	case syntax.GoBatches:
		return i + 1
	}
	return i
}

func identRune(c rune) bool {
	return c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c)
}

// lineComment reports a comment at i that runs to the end of its line.
func lineComment(r []rune, i int, syntax Syntax) bool {
	switch r[i] {
	case '-':
		after := at(r, i+2)
		return at(r, i+1) == '-' && (!syntax.CodeInComments || after <= ' ' || after == 0x7f)
	case '#':
		return syntax.HashComments
	case '/':
		return syntax.SlashComments && at(r, i+1) == '/'
	}
	return false
}

func skipLine(r []rune, i int) int {
	for i < len(r) && r[i] != '\n' {
		i++
	}
	return i
}

func skipBlockComment(r []rune, i int, nested bool) int {
	depth := 0
	for i < len(r) {
		switch {
		case r[i] == '/' && at(r, i+1) == '*' && (nested || depth == 0):
			depth++
			i += 2
		case r[i] == '*' && at(r, i+1) == '/':
			depth--
			i += 2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return i
}

// skipQuoted returns the index after the run that opens at i and closes at q. A doubled q stays inside it, and
// so does anything after a backslash when backslash is set.
func skipQuoted(r []rune, i int, q rune, backslash bool) int {
	i++
	for i < len(r) {
		switch {
		case backslash && r[i] == '\\':
			i += 2
		case r[i] == q && at(r, i+1) == q:
			i += 2
		case r[i] == q:
			return i + 1
		default:
			i++
		}
	}
	return min(i, len(r))
}

// skipEscaped is skipQuoted of an E'…' string, and of the strings after it that a line break alone stands before: the
// server reads them as its next parts, a backslash in them too.
func skipEscaped(r []rune, i int) int {
	for {
		i = skipQuoted(r, i, '\'', true)
		next, broken := i, false
		for next < len(r) {
			if r[next] == '-' && at(r, next+1) == '-' {
				next = skipLine(r, next)
			} else if unicode.IsSpace(r[next]) {
				broken = broken || r[next] == '\n' || r[next] == '\r'
				next++
			} else {
				break
			}
		}
		if !broken || at(r, next) != '\'' {
			return i
		}
		i = next
	}
}

// skipQQuote returns the index after an Oracle q'X…X' string that opens at i, N prefix and all. An opening
// bracket closes at its pair: [ ], { }, < >, ( ).
func skipQQuote(r []rune, i int) int {
	if r[i] == 'n' || r[i] == 'N' {
		i++
	}
	open := at(r, i+2)
	closing := open
	switch open {
	case '[':
		closing = ']'
	case '{':
		closing = '}'
	case '<':
		closing = '>'
	case '(':
		closing = ')'
	}
	for k := i + 3; k+1 < len(r); k++ {
		if r[k] == closing && r[k+1] == '\'' {
			return k + 2
		}
	}
	return len(r)
}

// skipDollar is the index after the $tag$…$tag$ that opens at i, and i where none does.
func skipDollar(r []rune, i int) int {
	j := i + 1
	if j < len(r) && (r[j] == '_' || unicode.IsLetter(r[j])) {
		for j < len(r) && identRune(r[j]) {
			j++
		}
	}
	if at(r, j) != '$' {
		return i
	}
	tag := r[i : j+1]
	for k := j + 1; k+len(tag) <= len(r); k++ {
		if string(r[k:k+len(tag)]) == string(tag) {
			return k + len(tag)
		}
	}
	return len(r)
}

func line(r []rune, i int) string {
	return strings.TrimRightFunc(string(r[i:skipLine(r, i)]), unicode.IsSpace)
}
