package sqlite

import (
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"zombiezen.com/go/sqlite"
)

// The sqlite3 shell reads its input a line at a time. A line that starts with a dot is a command of its own, .shell
// among them, but only where no statement is open; a statement ends at the line where sqlite3_complete says so. So a
// statement is sent only once this file has read it as the shell and SQLite both will: one statement, its end at its
// last character and nowhere before, with no text left to be read as a command.

// shellText is one statement as it is sent to the shell.
type shellText struct {
	text string
	// skipped is how many characters of the customer's text were dropped before its first word.
	skipped int
	// words are the first ones outside quotes, in upper case.
	words []string
	// reads is a SELECT or VALUES, after its WITH where it has one, which writes nothing.
	reads bool
	// swaps are the named parameters a value was written for, in their order.
	swaps []swap
}

// swap is a named parameter of a statement, and the value written at its place in the text, in characters.
type swap struct {
	mark, value string
	at          int
}

// valued is a value where a named parameter stood. A CASE goes wherever SQLite takes a parameter and nowhere else, has
// no affinity either, and is no literal: 'x' could be a table's or a column's name, and ORDER BY 2 is the second column.
// Its branches never taken are of the other types: a UNION reads its columns' affinity from those a term may have.
func valued(v any) string {
	return "CASE WHEN 1 THEN " + storedLiteral(v) + " WHEN 1 THEN 0 WHEN 1 THEN '' ELSE x'' END"
}

// named are columns by the names SQLite gives them with the parameters in the text.
func (s shellText) named(columns []string) []string {
	if len(s.swaps) == 0 {
		return columns
	}
	var pairs []string
	for _, w := range s.swaps {
		pairs = append(pairs, w.value, w.mark)
	}
	marks := strings.NewReplacer(pairs...)
	for i, column := range columns {
		columns[i] = marks.Replace(column)
	}
	return columns
}

// origin moves a refusal of the text the values are written in to the text that named them.
func (s shellText) origin(r *refusal) {
	at, moved := int(r.position)-1, 0
	for _, w := range s.swaps {
		if at < w.at {
			break
		}
		if at < w.at+utf8.RuneCountInString(w.value) {
			r.position = uint32(w.at+moved) + 1
			r.message = strings.Replace(r.message, `near "CASE"`, `near "`+w.mark+`"`, 1)
			return
		}
		moved += utf8.RuneCountInString(w.mark) - utf8.RuneCountInString(w.value)
	}
	r.position = uint32(at+moved) + 1
}

func (s shellText) verb() string {
	if len(s.words) == 0 {
		return ""
	}
	return s.words[0]
}

// completion is sqlite3_complete's state machine: a statement is complete in started.
type completion int

const (
	invalid completion = iota
	started
	normal
	explain
	create
	trigger
	semicolon
	end
)

func (c completion) word(w string) completion {
	switch c {
	case invalid, started:
		switch w {
		case "EXPLAIN":
			return explain
		case "CREATE":
			return create
		}
		return normal
	case explain:
		switch w {
		case "CREATE":
			return create
		case "EXPLAIN", "TEMP", "TEMPORARY", "TRIGGER", "END":
			return normal
		}
		return explain
	case create:
		switch w {
		case "TEMP", "TEMPORARY":
			return create
		case "TRIGGER":
			return trigger
		}
		return normal
	case semicolon:
		if w == "END" {
			return end
		}
		return trigger
	case trigger, end:
		return trigger
	}
	return normal
}

func (c completion) ends() completion {
	if c == trigger || c == semicolon {
		return semicolon
	}
	return started
}

func refuse(position int, format string, args ...any) error {
	return &refusal{code: sqlite.ResultError, message: fmt.Sprintf(format, args...), position: uint32(position)}
}

// shellNames are what the shell adds to SQLite that reach past the database: they read, write, or run the server's own files, or
// evaluate SQL out of a value, where no name in it could be seen. SQLite spells a name out, so a statement that calls
// one holds its name. The app's own SQLite has none of them.
var shellNames = []string{
	"edit", "fsdir", "load_extension", "lsmode", "readfile", "realpath", "sha1_query", "sha3_query", "shell_add_schema",
	"shell_complete_sql", "shell_module_schema", "shell_prompt_test", "shell_putsnl", "shell_temp_filename",
	"tryeval", "writefile", "zipfile", "zipfile_cds",
}

// shellTables are those of shellNames that are read as a table, which takes no parenthesis.
var shellTables = []string{"fsdir", "zipfile"}

func identifierByte(c byte) bool {
	return c >= 0x80 || c == '_' || c == '$' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

func blank(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

// skip is where the whitespace and comments that start at i end.
func skip(sql string, i int) int {
	for i < len(sql) {
		switch {
		case blank(sql[i]):
			i++
		case strings.HasPrefix(sql[i:], "--"):
			line := strings.IndexByte(sql[i:], '\n')
			if line < 0 {
				return len(sql)
			}
			i += line + 1
		case strings.HasPrefix(sql[i:], "/*") && len(sql) > i+2:
			close := strings.Index(sql[i+2:], "*/")
			if close < 0 {
				return len(sql)
			}
			i += close + 4
		default:
			return i
		}
	}
	return i
}

// quoted is where the quote that starts at i ends, past its closing mark, or -1.
func quoted(sql string, i int) int {
	mark := sql[i]
	if mark == '[' {
		mark = ']'
	}
	for {
		close := strings.IndexByte(sql[i+1:], mark)
		if close < 0 {
			return -1
		}
		i += close + 1
		if mark == ']' || i+1 >= len(sql) || sql[i+1] != mark {
			return i + 1
		}
		i++
	}
}

func unquoted(token string) string {
	mark := token[:1]
	if mark == "[" {
		return token[1 : len(token)-1]
	}
	return strings.ReplaceAll(token[1:len(token)-1], mark+mark, mark)
}

// expressive are the statements that take an expression where they take a text literal.
var expressive = []string{"SELECT", "VALUES", "WITH", "INSERT", "UPDATE", "DELETE", "REPLACE"}

// forShell reads sql as one statement and returns it as the shell will be sent it, exact but for the whitespace and
// comments at its ends and around a lone / or go, or refuses it.
func forShell(sql string) (shellText, error) {
	i := skip(sql, 0)
	out := shellText{skipped: utf8.RuneCountInString(sql[:i])}
	if at := strings.IndexByte(sql, 0); at >= 0 {
		return out, refuse(at+1, "the statement holds a zero byte, which would end it")
	}
	if i == len(sql) {
		return out, refuse(0, "there is no statement to run")
	}
	if c := sql[i]; !identifierByte(c) || '0' <= c && c <= '9' {
		return out, refuse(i+1, "near %q: syntax error", sql[i:i+1])
	}
	var b strings.Builder
	state := invalid
	depth, withMain := 0, ""
	// name is the last token where it is a name of shellNames, which a parenthesis after it calls.
	name := ""
	for i < len(sql) {
		if sql[i:] == "/*" {
			// At the end of a statement SQLite reads this as two operators, and the shell as a comment.
			return out, refuse(i+1, "near %q: syntax error", "*")
		}
		if next := skip(sql, i); next == len(sql) {
			break
		} else if next > i {
			b.WriteString(sql[i:next])
			i = next
			continue
		}
		called := name
		name = ""
		switch c := sql[i]; {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			stop := quoted(sql, i)
			if stop < 0 {
				return out, refuse(i+1, "unrecognized token: %q", sql[i:])
			}
			token := sql[i:stop]
			state = state.word("")
			plain := strings.ToLower(unquoted(token))
			if slices.Contains(shellTables, plain) {
				return out, refuse(i+1, "no such table: %s", plain)
			}
			if c != '\'' {
				name = plain
			}
			// The shell drops a carriage return before a line feed.
			if strings.Contains(token, "\r\n") {
				if c != '\'' || !slices.Contains(expressive, out.verb()) {
					return out, refuse(i+1, "text in quotes here holds a line ending of a carriage return and a line feed, which the server's sqlite3 would change: write it with line feeds alone")
				}
				token = text(unquoted(token))
			}
			b.WriteString(token)
			i = stop
		case c == ';':
			if state = state.ends(); state == started {
				if skip(sql, i+1) < len(sql) {
					return out, refuse(i+1, "the server's sqlite3 would read this as more than one statement")
				}
				i = len(sql)
				continue
			}
			b.WriteByte(c)
			i++
		case c == '$' || c == '@' || c == ':' || c == '#':
			// SQLite reads $name(…) as one variable, whatever the parentheses hold; the shell sees what is in them.
			stop := i + 1
			for stop < len(sql) && (identifierByte(sql[stop]) || sql[stop] == ':') {
				stop++
			}
			if stop < len(sql) && sql[stop] == '(' {
				return out, refuse(stop+1, "near %q: syntax error", "(")
			}
			state = state.word("")
			b.WriteString(sql[i:stop])
			i = stop
		case identifierByte(c):
			stop := i
			for stop < len(sql) && identifierByte(sql[stop]) {
				stop++
			}
			word := strings.ToUpper(sql[i:stop])
			state = state.word(word)
			if len(out.words) < 4 {
				out.words = append(out.words, word)
			}
			if depth == 0 && withMain == "" && out.words[0] == "WITH" && slices.Contains(expressive, word) && word != "WITH" {
				withMain = word
			}
			name = strings.ToLower(word)
			if slices.Contains(shellTables, name) {
				return out, refuse(i+1, "no such table: %s", name)
			}
			b.WriteString(sql[i:stop])
			i = stop
			if word == "GO" {
				i = lone(sql, i, len(word), &b)
			}
		default:
			switch c {
			case '(':
				if slices.Contains(shellNames, called) {
					return out, refuse(i-len(called)+1, "no such function: %s", called)
				}
				depth++
			case ')':
				depth--
			}
			state = state.word("")
			b.WriteByte(c)
			i++
			if c == '/' {
				i = lone(sql, i, 1, &b)
			}
		}
	}
	if state != started && state.ends() != started {
		return out, refuse(0, "incomplete input")
	}
	b.WriteByte(';')
	out.text = b.String()
	main := out.verb()
	if main == "WITH" {
		main = withMain
	}
	out.reads = main == "SELECT" || main == "VALUES"
	return out, nil
}

// lone keeps what follows a / or a go that starts its line on that line, since the shell takes either alone on a line
// for a statement's end. size is the token's.
func lone(sql string, i, size int, b *strings.Builder) int {
	written := b.String()
	for at := len(written) - size - 1; at >= 0; at-- {
		if written[at] == '\n' {
			break
		}
		if !blank(written[at]) {
			return i
		}
	}
	next := skip(sql, i)
	if next > i && next < len(sql) {
		b.WriteByte(' ')
	}
	return next
}

// blobParam is how the dialect reads a BLOB from its hex (hexBytes), by a function SQLite has only from 3.41.
var blobParam = hexBytes.Decode("?")

var errParam = errors.New("sqlite: the statement has no such parameter")

// bound writes args into query in place of its parameters, each a literal no column's affinity tells from the value
// bound. A parameter is ? or ?1, or :name where args are named, outside quotes and comments. The shell binds NULL for one
// that is left, so an argument the text does not name is refused.
func bound(query string, args []driver.NamedValue) (string, []swap, error) {
	if len(args) == 0 {
		return query, nil, nil
	}
	var b strings.Builder
	var swaps []swap
	last := 0
	given := map[string]bool{}
	for i := 0; i < len(query); {
		if next := skip(query, i); next > i {
			b.WriteString(query[i:next])
			i = next
			continue
		}
		switch c := query[i]; {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			stop := quoted(query, i)
			if stop < 0 {
				stop = len(query)
			}
			b.WriteString(query[i:stop])
			i = stop
		case args[0].Name == "" && (c == '?' || strings.HasPrefix(query[i:], blobParam)):
			blob := c != '?'
			stop := i + 1
			if blob {
				stop = i + len(blobParam)
			}
			n := last + 1
			for digits := stop; !blob && stop < len(query) && '0' <= query[stop] && query[stop] <= '9'; {
				stop++
				n, _ = strconv.Atoi(query[digits:stop])
			}
			last = max(last, n)
			if n < 1 || n > len(args) {
				return "", nil, errParam
			}
			value := args[n-1].Value
			if s, ok := value.(string); ok && blob {
				// As unhex has it: NULL where the text is not hex.
				value = nil
				if raw, err := hex.DecodeString(strings.ReplaceAll(s, `\x`, "")); err == nil {
					value = raw
				}
			}
			b.WriteString(literal(value))
			i = stop
		case c == ':' && i+1 < len(query) && identifierByte(query[i+1]):
			stop := i + 1
			for stop < len(query) && identifierByte(query[stop]) {
				stop++
			}
			mark := query[i:stop]
			i = stop
			n := slices.IndexFunc(args, func(arg driver.NamedValue) bool { return arg.Name == mark[1:] })
			if n < 0 {
				b.WriteString(mark)
				continue
			}
			given[mark[1:]] = true
			w := swap{mark: mark, value: valued(args[n].Value), at: utf8.RuneCountInString(b.String())}
			swaps = append(swaps, w)
			b.WriteString(w.value)
		case identifierByte(c):
			stop := i
			for stop < len(query) && identifierByte(query[stop]) {
				stop++
			}
			b.WriteString(query[i:stop])
			i = stop
		default:
			b.WriteByte(c)
			i++
		}
	}
	for _, arg := range args {
		if arg.Name != "" && !given[arg.Name] {
			return "", nil, errParam
		}
	}
	return b.String(), swaps, nil
}

// literal is storedLiteral where an operator may stand before it.
func literal(v any) string {
	switch v.(type) {
	case int64, float64:
		return "(" + storedLiteral(v) + ")"
	}
	return storedLiteral(v)
}
