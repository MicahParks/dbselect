package sqlsplit

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Help is a client's command as a completion offers it.
type Help struct {
	// Command is the command as it is typed, and Args what it takes after it.
	Command, Args string
	Does          string
}

// PsqlHelp are psql's commands that do something here, and the ones most scripts hold.
var PsqlHelp = []Help{
	{`\d`, "[name]", "Describe a table, view, sequence, or index; without a name, list them"},
	{`\d+`, "[name]", "Describe with sizes, storage, and comments"},
	{`\dt`, "[pattern]", "List tables"},
	{`\dv`, "[pattern]", "List views"},
	{`\dm`, "[pattern]", "List materialized views"},
	{`\di`, "[pattern]", "List indexes"},
	{`\ds`, "[pattern]", "List sequences"},
	{`\dE`, "[pattern]", "List foreign tables"},
	{`\dn`, "[pattern]", "List schemas"},
	{`\df`, "[pattern]", "List functions and procedures"},
	{`\dT`, "[pattern]", "List types"},
	{`\dD`, "[pattern]", "List domains"},
	{`\dx`, "[pattern]", "List extensions"},
	{`\du`, "[pattern]", "List roles"},
	{`\dp`, "[pattern]", "List privileges on tables, views, and sequences"},
	{`\l`, "[pattern]", "List databases"},
	{`\sf`, "function", "Show a function's definition"},
	{`\sv`, "view", "Show a view's definition"},
	{`\conninfo`, "", "Show what this tab is connected to"},
	{`\set`, "name value", "Set a variable: :name, :'name', and :\"name\" take it below"},
	{`\unset`, "name", "Forget a variable"},
	{`\prompt`, "[text] name", "Ask for a variable under the editor"},
	{`\echo`, "text", "Write a line in Messages"},
	{`\g`, "", "End a statement, as a semicolon does"},
	{`\q`, "", "End the script here"},
}

// psqlPasses are the commands that shape only what psql prints or how it asks, each with why it is passed over.
var psqlPasses = map[string]string{
	"x":          "it lays out what psql prints, and results are shown in the grid",
	"timing":     "every result shows its time",
	"pset":       "it lays out what psql prints, and results are shown in the grid",
	"a":          "it lays out what psql prints, and results are shown in the grid",
	"C":          "it lays out what psql prints, and results are shown in the grid",
	"f":          "it lays out what psql prints, and results are shown in the grid",
	"H":          "it lays out what psql prints, and results are shown in the grid",
	"html":       "it lays out what psql prints, and results are shown in the grid",
	"t":          "it lays out what psql prints, and results are shown in the grid",
	"T":          "it lays out what psql prints, and results are shown in the grid",
	"encoding":   "dbSelect always talks UTF-8 to the server",
	"p":          "the statement is in the editor",
	"print":      "the statement is in the editor",
	"h":          "it is psql's own help",
	"help":       "it is psql's own help",
	"?":          "it is psql's own help",
	"copyright":  "it is psql's own help",
	"errverbose": "an error is shown with all the server said of it",
	"restrict":   "pg_dump guards its script from commands with it, and dbSelect runs none that reaches a shell or a file",
	"unrestrict": "pg_dump guards its script from commands with it, and dbSelect runs none that reaches a shell or a file",
	"refresh":    "it is psql's own",
	"s":          "History keeps what ran",
}

const (
	noFile  = "dbSelect reads and writes no file for a script"
	noShell = "dbSelect runs no shell command for a script"
)

// psqlRefuses are the commands a run cannot hold, each with why and what to use in its place.
var psqlRefuses = map[string]string{
	"!":                noShell + ": run it in a terminal",
	"i":                noFile + ": open the file and put its text here",
	"include":          noFile + ": open the file and put its text here",
	"ir":               noFile + ": open the file and put its text here",
	"include_relative": noFile + ": open the file and put its text here",
	"o":                noFile + ": export a result from its toolbar",
	"out":              noFile + ": export a result from its toolbar",
	"copy":             noFile + ": use Import on the table's page, or export a result from its toolbar",
	"w":                noFile + ": save the query with Ctrl+S",
	"write":            noFile + ": save the query with Ctrl+S",
	"e":                "it opens psql's editor: this is one",
	"edit":             "it opens psql's editor: this is one",
	"ef":               `it opens psql's editor: \sf shows a function's definition`,
	"ev":               `it opens psql's editor: \sv shows a view's definition`,
	"cd":               noFile + ": take it out",
	"c":                "the tab runs on the connection it was opened on: open the other database and run the rest there",
	"connect":          "the tab runs on the connection it was opened on: open the other database and run the rest there",
	"password":         "it asks for a password in a terminal: write ALTER ROLE … PASSWORD",
	"getenv":           "dbSelect gives a script nothing of this machine's environment: write the value with \\set",
	"setenv":           "dbSelect runs no program a script's environment would reach: take it out",
	"if":               "dbSelect runs every statement of a script: leave out the ones that should not run",
	"elif":             "dbSelect runs every statement of a script: leave out the ones that should not run",
	"else":             "dbSelect runs every statement of a script: leave out the ones that should not run",
	"endif":            "dbSelect runs every statement of a script: leave out the ones that should not run",
	"gset":             "dbSelect takes no variable from a result: write the value with \\set",
	"gexec":            "it runs what a query returns, which nobody has read: run the query, read its result, and run that",
	"gdesc":            "run the query: the grid's heads name each column's type",
	"watch":            "it runs a query over and over: run it again with Ctrl+Enter",
	"crosstabview":     "draw the result as a chart, or export it to a spreadsheet",
	"bind":             "write :name for a parameter, which is asked for under the editor",
	"bind_named":       "write :name for a parameter, which is asked for under the editor",
	"parse":            "write the statement itself",
	"close":            "write the statement itself",
	"close_prepared":   "write the statement itself",
	"r":                "take out the text it would discard",
	"reset":            "take out the text it would discard",
	";":                "write ; between statements, and BEGIN and COMMIT around those that belong together",
	"lo_import":        noFile + ": use lo_from_bytea",
	"lo_export":        noFile + ": use lo_get",
}

// relationLetters are what \d lists by a letter each: tables, views, materialized views, indexes, sequences, and
// foreign tables.
const relationLetters = "tvmisE"

// psqlDescribes are the other commands that answer from the catalog.
var psqlDescribes = []string{"dn", "df", "dT", "dD", "dx", "du", "dg", "dp", "z", "l", "list", "sf", "sv", "conninfo"}

// functionLetters pick the kinds \df lists: aggregates, plain functions, procedures, trigger and window functions.
const functionLetters = "anptw"

// psqlName is a command's name at i, past its backslash, and the index after it.
func psqlName(r []rune, i int) (string, int) {
	j := i + 1
	if c := at(r, j); c == '!' || c == ';' || c == '?' {
		return string(c), j + 1
	}
	for j < len(r) && !unicode.IsSpace(r[j]) && r[j] != '\\' && r[j] != ';' {
		j++
	}
	return string(r[i+1 : j]), j
}

// psql reads psql's command at i, where a statement would start. A backslash starts no SQL, so any is a command.
func (c *client) psql(i int) int {
	name, next := psqlName(c.r, i)
	cmd, next, vars := c.psqlCommand(name, next)
	c.add(c.item(i, next, cmd))
	c.vars = vars
	if at(c.r, next) == '\\' && at(c.r, next+1) == '\\' {
		next += 2
	}
	return max(next, i+1)
}

// psqlWithin reads a command inside a statement: \g ends it as a semicolon does, and any other that psql has is
// refused. What it has none of is left to the database.
func (c *client) psqlWithin(i int) int {
	name, next := psqlName(c.r, i)
	if name == "g" || name == "gx" {
		rest, end := restOfLine(c.r, next)
		if rest == "" || rest == ";" || strings.HasPrefix(rest, "--") || strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") {
			return end
		}
		if args, stop, _, ok := psqlArgs(c.r, next, c.vars); ok && len(args) == 0 {
			return stop
		}
		c.refused = append(c.refused, c.item(i, end, Command{Name: `\` + name, Does: CommandRefused, Says: noFile + " or a program: export the result from its toolbar"}))
		return end
	}
	why, known := psqlRefuses[name]
	if !known {
		if !psqlKnows(name) {
			return i
		}
		why = "it stands inside a statement: end the statement before it with ;"
	}
	_, end := restOfLine(c.r, next)
	c.refused = append(c.refused, c.item(i, end, Command{Name: `\` + name, Does: CommandRefused, Says: why}))
	return end
}

func psqlKnows(name string) bool {
	if _, ok := psqlPasses[name]; ok {
		return true
	}
	_, refused := psqlRefuses[name]
	_, ok := psqlDescribe(name)
	return ok || refused || slices.Contains([]string{"set", "unset", "echo", "qecho", "warn", "prompt", "q", "quit", "g", "gx"}, name)
}

// psqlDescribe reads a name of the describe family: \dt, \dtv+, \dfS.
func psqlDescribe(name string) (Command, bool) {
	bare := strings.TrimRight(name, "S+")
	cmd := Command{Name: `\` + bare, Does: CommandDescribes, More: strings.Contains(name[len(bare):], "+"), System: strings.Contains(name[len(bare):], "S")}
	switch {
	case bare == "d" || slices.Contains(psqlDescribes, bare):
		return cmd, true
	case strings.HasPrefix(bare, "df"):
		return cmd, strings.Trim(bare[2:], functionLetters) == ""
	case strings.HasPrefix(bare, "d") && strings.Trim(bare[1:], relationLetters) == "":
		return cmd, true
	}
	return Command{}, false
}

// psqlCommand reads the arguments of a command whose name ends at i: what it does, the index after it, and the
// variables it leaves.
func (c *client) psqlCommand(name string, i int) (Command, int, variables) {
	shown := `\` + name
	_, end := restOfLine(c.r, i)
	refuse := func(why string) (Command, int, variables) {
		return Command{Name: shown, Does: CommandRefused, Says: why}, end, c.vars
	}
	if why, ok := psqlRefuses[name]; ok {
		return refuse(why)
	}
	args, next, shell, ok := psqlArgs(c.r, i, c.vars)
	switch {
	case shell && psqlKnows(name):
		return refuse("its backquotes run a shell command, which dbSelect never does: write the value")
	case !ok && psqlKnows(name):
		return refuse("a quote in it has no end on its line")
	}
	cmd, describes := psqlDescribe(name)
	switch {
	case describes:
		cmd.Args = args
		if n := len(args); n > 0 {
			args[n-1] = strings.TrimRight(args[n-1], ";")
		}
		cmd.Args = slices.DeleteFunc(args, func(a string) bool { return a == "" })
		if len(cmd.Args) == 0 && (name == "sf" || name == "sv" || name == "sf+" || name == "sv+") {
			return refuse("it needs a name")
		}
		return cmd, next, c.vars
	case name == "set":
		return c.psqlSet(args, next)
	case name == "unset" && len(args) > 0:
		return Command{Name: shown, Does: CommandSays, Says: args[0] + " is not set"}, next, c.vars.without(args[0])
	case name == "prompt" && len(args) > 0:
		of := args[len(args)-1]
		return Command{Name: shown, Does: CommandSays, Says: "the value of :" + of + " is asked for under the editor"}, next, c.vars.without(of)
	case name == "echo" || name == "qecho" || name == "warn":
		if len(args) > 0 && args[0] == "-n" {
			args = args[1:]
		}
		return Command{Name: shown, Does: CommandSays, Says: strings.Join(args, " ")}, next, c.vars
	case name == "q" || name == "quit":
		return Command{Name: shown, Does: CommandEnds, Says: "the script ends here"}, next, c.vars
	case name == "g" || name == "gx":
		return Command{Name: shown, Does: CommandPasses, Says: "it stands after no statement"}, next, c.vars
	}
	if why, ok := psqlPasses[name]; ok {
		return Command{Name: shown, Does: CommandPasses, Says: why}, next, c.vars
	}
	return refuse("dbSelect does not know it")
}

// psqlSettings are variables psql reads itself, each with what is said of it.
var psqlSettings = map[string]string{
	"ON_ERROR_STOP":     "a run always stops at the first statement that fails",
	"ON_ERROR_ROLLBACK": "a run always stops at the first statement that fails",
	"AUTOCOMMIT":        "each statement outside BEGIN and COMMIT is its own",
	"ECHO":              "it is psql's own", "ECHO_HIDDEN": "it is psql's own", "QUIET": "it is psql's own",
	"VERBOSITY": "an error is shown with all the server said of it", "SHOW_CONTEXT": "an error is shown with all the server said of it",
	"FETCH_COUNT": "rows arrive in the grid as the server sends them", "SINGLELINE": "it is psql's own", "SINGLESTEP": "it is psql's own",
	"PROMPT1": "it is psql's own", "PROMPT2": "it is psql's own", "PROMPT3": "it is psql's own", "HISTFILE": "it is psql's own",
	"HISTSIZE": "it is psql's own", "HISTCONTROL": "it is psql's own", "IGNOREEOF": "it is psql's own", "COMP_KEYWORD_CASE": "it is psql's own",
	"HIDE_TABLEAM": "it is psql's own", "HIDE_TOAST_COMPRESSION": "it is psql's own", "SHOW_ALL_RESULTS": "every result has its own tab",
}

func (c *client) psqlSet(args []string, next int) (Command, int, variables) {
	if len(args) == 0 {
		return Command{Name: `\set`, Does: CommandPasses, Says: "a variable's value is in the script, or under the editor"}, next, c.vars
	}
	name, value := args[0], strings.Join(args[1:], "")
	if name == "AUTOCOMMIT" && slices.Contains([]string{"off", "0", "false", "no"}, strings.ToLower(value)) {
		return Command{Name: `\set AUTOCOMMIT off`, Does: CommandRefused, Says: "every statement would commit where the script expects a transaction: write BEGIN"}, next, c.vars
	}
	if says, ok := psqlSettings[name]; ok {
		return Command{Name: `\set`, Does: CommandPasses, Says: name + ": " + says}, next, c.vars
	}
	return Command{Name: `\set`, Does: CommandSays, Says: ":" + name + " is " + value}, next, c.vars.with(name, value)
}

// psqlArgs reads a command's arguments from i as psql does, to the line's end or an unquoted backslash, with its
// variables put in. shell is one that holds a backquote, and ok is false for a quote with no end.
func psqlArgs(r []rune, i int, vars variables) (args []string, next int, shell, ok bool) {
	for {
		for i < len(r) && r[i] != '\n' && unicode.IsSpace(r[i]) {
			i++
		}
		if i == len(r) || r[i] == '\n' || r[i] == '\\' {
			return args, i, shell, true
		}
		var arg strings.Builder
		for i < len(r) && !unicode.IsSpace(r[i]) && r[i] != '\\' {
			switch q := r[i]; {
			case q == '`':
				return args, skipLine(r, i), true, true
			case q == '\'' || q == '"':
				text, end, closed := psqlQuoted(r, i)
				if !closed {
					return args, skipLine(r, i), shell, false
				}
				arg.WriteString(text)
				i = end
			case q == ':' && at(r, i+1) == ':':
				arg.WriteString("::")
				i += 2
			case q == ':':
				text, end := psqlVariable(r, i, vars)
				arg.WriteString(text)
				i = end
			default:
				arg.WriteRune(q)
				i++
			}
		}
		args = append(args, arg.String())
	}
}

// psqlQuoted reads a quoted part of an argument: '…' with its quotes off and its C-like escapes read, "…" as it is.
func psqlQuoted(r []rune, i int) (text string, end int, closed bool) {
	q := r[i]
	var b strings.Builder
	if q == '"' {
		b.WriteRune(q)
	}
	for j := i + 1; j < len(r) && r[j] != '\n'; j++ {
		switch {
		case r[j] == q && at(r, j+1) == q:
			if q == '"' {
				b.WriteRune(q)
			}
			b.WriteRune(q)
			j++
		case r[j] == q:
			if q == '"' {
				b.WriteRune(q)
			}
			return b.String(), j + 1, true
		case r[j] == '\\' && q == '\'' && at(r, j+1) != '\n' && j+1 < len(r):
			char, last := psqlEscape(r, j+1)
			b.WriteRune(char)
			j = last
		default:
			b.WriteRune(r[j])
		}
	}
	return "", i, false
}

// psqlEscape reads the escape after a backslash at i-1: its character, and the index of its last.
func psqlEscape(r []rune, i int) (rune, int) {
	digits := func(from, most, base int) (rune, int) {
		to := from
		for to < len(r) && to-from < most && strings.ContainsRune("0123456789abcdef"[:base], unicode.ToLower(r[to])) {
			to++
		}
		n, _ := strconv.ParseUint(string(r[from:to]), base, 8)
		return rune(n), to - 1
	}
	switch c := r[i]; {
	case c == 'n':
		return '\n', i
	case c == 't':
		return '\t', i
	case c == 'b':
		return '\b', i
	case c == 'r':
		return '\r', i
	case c == 'f':
		return '\f', i
	case c >= '0' && c <= '7':
		return digits(i, 3, 8)
	case c == 'x' && strings.ContainsRune("0123456789abcdefABCDEF", at(r, i+1)) && at(r, i+1) != 0:
		return digits(i+1, 2, 16)
	}
	return r[i], i
}

// psqlVariable reads a :name, :'name', or :"name" at i: its value, or the text itself where it is not set.
func psqlVariable(r []rune, i int, vars variables) (string, int) {
	q := at(r, i+1)
	from := i + 1
	if q == '\'' || q == '"' {
		from++
	}
	end := from
	for end < len(r) && identRune(r[end]) {
		end++
	}
	value, set := vars[string(r[from:end])]
	switch {
	case end == from || from > i+1 && at(r, end) != q || from == i+1 && !set:
		return ":", i + 1
	case from == i+1:
		return value, end
	case !set:
		return string(r[i : end+1]), end + 1
	}
	return string(q) + strings.ReplaceAll(value, string(q), string(q)+string(q)) + string(q), end + 1
}
