package sqlsplit

import (
	"maps"
	"strconv"
	"strings"
	"unicode"
)

// Item is one part of a script as the engine's own client reads it: a statement, or a command of the client's.
type Item struct {
	// Statement's Offset and Length are its place in the script. Its SQL is that text, but for a command that is
	// written another way for the database: SQL*Plus's EXECUTE.
	Statement
	// Command is the client's own, and nil for a statement.
	Command *Command
	// Repeat is how many times a batch runs, by its GO's count. Zero and one are once.
	Repeat int
	// Input is the rows written under a COPY … FROM STDIN, nil for any other statement.
	Input *string

	// begins is where the cursor starts to be in the item: its Offset, but for a command that ended the statement it
	// stands in.
	begins int
	// lead and skip are how many characters SQL and the script hold before the text the two share.
	lead, skip int
	syntax     Syntax
	vars       variables
	// script is the whole text, next where it goes on after the item, and term what then ends a statement, where the syntax
	// has Modes.
	script []rune
	next   int
	term   []rune
	unsure bool
}

// Command is a command of a client's own that stands in a script.
type Command struct {
	// Name is the client's name for it, in full: \dt, DESCRIBE.
	Name string
	Does Does
	// Args are a CommandDescribes's, quotes and all.
	Args []string
	// More is psql's + and System its S.
	More, System bool
	// Says is the line the run says of it, and of one refused why.
	Says string
}

// Does is what becomes of a command in a run.
type Does int

const (
	// CommandPasses is one that only shapes the client's own output: the run says so and goes on.
	CommandPasses Does = iota
	// CommandSays is one that is done as it is said: a line to show, a variable set.
	CommandSays
	// CommandDescribes answers with rows of the catalog.
	CommandDescribes
	// CommandEnds ends the script: nothing after it runs.
	CommandEnds
	// CommandRefused refuses the whole run.
	CommandRefused
)

// variables are what a script has set, by name: psql's \set, and SQL*Plus's DEFINE under &name.
type variables map[string]string

func (v variables) with(name, value string) variables {
	next := maps.Clone(v)
	if next == nil {
		next = variables{}
	}
	next[name] = value
	return next
}

func (v variables) without(name string) variables {
	next := maps.Clone(v)
	delete(next, name)
	return next
}

// Items are statements with nothing of a client's about them.
func Items(stmts []Statement, syntax Syntax) []Item {
	out := make([]Item, len(stmts))
	for i, s := range stmts {
		out[i] = Item{Statement: s, begins: s.Offset, syntax: syntax}
	}
	return out
}

// Script divides a script as the engine's own client does: into its statements, and the commands that client has.
// Text that is not for certain a command stays in its statement, for the database to judge.
func Script(sql string, syntax Syntax) []Item {
	syntax.quoted = syntax.MetaCommands
	if syntax.SlashUnits {
		syntax.ampersand = '&'
	}
	items, _ := divide(sql, syntax, true)
	return items
}

// ItemAt is At for a script's items.
func ItemAt(items []Item, cursor int) Item {
	at := items[0]
	for _, it := range items[1:] {
		if it.begins > cursor {
			break
		}
		at = it
	}
	return at
}

// Placeholders are the statement's, a command's none.
func (it Item) Placeholders() []Placeholder {
	if it.Command != nil {
		return nil
	}
	syntax := it.syntax
	syntax.defined = &it.vars
	return Placeholders(it.SQL, syntax)
}

// Variable is the text the script has set a placeholder's name to above the item.
func (it Item) Variable(name string) (string, bool) {
	value, ok := it.vars[name]
	return value, ok
}

// Origin moves a position in SQL, in characters from 0, to one from the item's Offset.
func (it Item) Origin(at int) int {
	if !it.Moved() {
		return at
	}
	return min(max(at-it.lead+it.skip, 0), it.Length)
}

// Moved reports an SQL that is not the script's own text.
func (it Item) Moved() bool {
	return it.lead > 0
}

// client reads the commands of one client as divide meets them.
type client struct {
	r      []rune
	syntax Syntax
	vars   variables
	out    []Item
	// batch is the index in out of the first item after the last GO.
	batch int
	// declares is set by a DECLARE since the last GO.
	declares bool
	// refused are the commands within the statement being read that a run cannot hold.
	refused []Item
}

// item is a command whose text is r[from:to].
func (c *client) item(from, to int, cmd Command) Item {
	text := strings.TrimRightFunc(string(c.r[from:to]), unicode.IsSpace)
	return Item{
		Statement: Statement{SQL: text, Offset: from, Length: len([]rune(text))},
		Command:   &cmd, begins: from, syntax: c.syntax, vars: c.vars,
	}
}

func (c *client) add(it Item) {
	c.out = append(c.out, it)
}

// statement adds a statement that ends at i, or in its place the commands within it that no run can hold: the index
// after it, and after the rows a COPY takes from its client.
func (c *client) statement(it Item, i int, commands bool) int {
	if len(c.refused) > 0 {
		c.refused[0].begins = it.Offset
		c.out = append(c.out, c.refused...)
		c.refused = nil
		return i
	}
	it.begins, it.syntax, it.vars = it.Offset, c.syntax, c.vars
	if commands && c.syntax.MetaCommands && copiesInput(it.SQL, c.syntax) {
		rows, next, ok := copyInput(c.r, i)
		if !ok {
			it.Command = &Command{Name: "COPY … FROM STDIN", Does: CommandRefused, Says: `takes its rows from the script, under it and ended by a line that holds \. alone, and there are none: Import on the table's page reads a file`}
		} else {
			it.Input, i = &rows, next
		}
	}
	c.add(it)
	return i
}

// command reads a command that starts at i, where a statement would: the index after it, or i where none does.
func (c *client) command(i int) int {
	switch {
	case c.syntax.MetaCommands && c.r[i] == '\\':
		return c.psql(i)
	case c.syntax.SlashUnits:
		return c.sqlplus(i)
	case c.syntax.GoBatches:
		return c.sqlcmd(i)
	}
	return i
}

// within reads a command at i that stands inside a statement, which psql's end and sqlcmd's do not: the index after
// it, or i where it is the statement's text.
func (c *client) within(i int) int {
	if c.syntax.MetaCommands {
		return c.psqlWithin(i)
	}
	return c.sqlcmdWithin(i)
}

// repeat joins the statements of the batch that a GO with a count ended into the one text sqlcmd sends, times over.
func (c *client) repeat(end, times int) {
	var kept []Item
	start := -1
	for _, it := range c.out[c.batch:] {
		if it.Command != nil {
			kept = append(kept, it)
		} else if start < 0 {
			start = it.Offset
		}
	}
	if start < 0 {
		return
	}
	c.out = append(c.out[:c.batch:c.batch], kept...)
	text := strings.TrimRightFunc(string(c.r[start:end]), unicode.IsSpace)
	c.statement(Item{Statement: Statement{SQL: text, Offset: start, Length: len([]rune(text))}, Repeat: times}, end, false)
}

// goCount reads the count of a GO whose word ends at i, alone on its line but for the count and a comment: zero
// where the line holds none, or anything else.
func goCount(r []rune, start, i int) int {
	from := i
	for from < len(r) && (r[from] == ' ' || r[from] == '\t') {
		from++
	}
	to := from
	for to < len(r) && r[to] >= '0' && r[to] <= '9' {
		to++
	}
	if from == i || to == from || !startsLine(r, start) || !aloneAfter(r, to) {
		return 0
	}
	n, err := strconv.Atoi(string(r[from:to]))
	if err != nil {
		return 0
	}
	return n
}

// copyInput reads the rows under a COPY … FROM STDIN whose semicolon ends at i: what stands from the next line to
// one that holds \. alone, and the index after it. ok is false where no such line ends them.
func copyInput(r []rune, i int) (rows string, next int, ok bool) {
	at := min(skipLine(r, i)+1, len(r))
	for line := at; line < len(r); {
		end := skipLine(r, line)
		if strings.TrimRight(string(r[line:end]), "\r") == `\.` {
			return string(r[at:line]), end, true
		}
		line = end + 1
	}
	return "", i, false
}

// copiesInput reports a COPY whose rows its client sends: COPY … FROM STDIN.
func copiesInput(sql string, syntax Syntax) bool {
	words := Words(sql, syntax, 1<<20)
	if len(words) == 0 || !strings.EqualFold(words[0], "COPY") {
		return false
	}
	for i, w := range words[1:] {
		if strings.EqualFold(w, "FROM") {
			return i+2 < len(words) && strings.EqualFold(words[i+2], "STDIN")
		}
	}
	return false
}

// restOfLine is the text from i to its line's end, and the line's end.
func restOfLine(r []rune, i int) (string, int) {
	end := skipLine(r, i)
	return strings.TrimSpace(string(r[i:end])), end
}

// aloneAfter reports nothing but space or a comment from i to its line's end.
func aloneAfter(r []rune, i int) bool {
	for ; i < len(r) && r[i] != '\n'; i++ {
		switch {
		case r[i] == '-' && at(r, i+1) == '-':
			return true
		case !unicode.IsSpace(r[i]):
			return false
		}
	}
	return true
}
