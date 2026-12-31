package sqlsplit

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// plusCommand is a command of SQL*Plus's: its name, how few letters of it are enough, and what becomes of it.
type plusCommand struct {
	name string
	min  int
	does Does
	says string
}

const (
	plusReport = "it lays out what SQL*Plus prints, and results are shown in the grid"
	plusBuffer = "it is SQL*Plus's own editing of a statement: edit it here"
	plusBinds  = "dbSelect keeps no bind variable between statements: write :name in a query, which is asked for under the editor, or DECLARE one in a block"
	plusAdmin  = "it is SQL*Plus's own work on a whole database: run it there"
)

var plusCommands = []plusCommand{
	{"DESCRIBE", 4, CommandDescribes, ""},
	{"EXECUTE", 4, CommandSays, ""},
	{"PROMPT", 3, CommandSays, ""},
	{"REMARK", 3, CommandPasses, ""},
	{"DEFINE", 3, CommandSays, ""},
	{"UNDEFINE", 5, CommandSays, ""},
	{"ACCEPT", 3, CommandSays, ""},
	{"SET", 3, CommandPasses, ""},
	{"SHOW", 3, CommandDescribes, ""},
	{"WHENEVER", 8, CommandPasses, ""},
	{"EXIT", 4, CommandEnds, ""},
	{"QUIT", 4, CommandEnds, ""},
	{"COLUMN", 3, CommandPasses, plusReport},
	{"BREAK", 3, CommandPasses, plusReport},
	{"COMPUTE", 4, CommandPasses, plusReport},
	{"CLEAR", 2, CommandPasses, plusReport},
	{"TTITLE", 3, CommandPasses, plusReport},
	{"BTITLE", 3, CommandPasses, plusReport},
	{"REPHEADER", 4, CommandPasses, plusReport},
	{"REPFOOTER", 4, CommandPasses, plusReport},
	{"PAUSE", 3, CommandPasses, "a run waits for no key"},
	{"TIMING", 4, CommandPasses, "every result shows its time"},
	{"HELP", 4, CommandPasses, "it is SQL*Plus's own help"},
	{"LIST", 4, CommandPasses, "the statement is in the editor"},
	{"SPOOL", 3, CommandRefused, noFile + ": export a result from its toolbar"},
	{"HOST", 2, CommandRefused, noShell + ": run it in a terminal"},
	{"START", 3, CommandRefused, noFile + ": open the file and put its text here"},
	{"GET", 3, CommandRefused, noFile + ": open the file and put its text here"},
	{"SAVE", 3, CommandRefused, noFile + ": save the query with Ctrl+S"},
	{"STORE", 5, CommandRefused, noFile + ": take it out"},
	{"EDIT", 2, CommandRefused, "it opens SQL*Plus's editor: this is one"},
	{"CONNECT", 4, CommandRefused, "the tab runs on the connection it was opened on: open the other one and run the rest there"},
	{"DISCONNECT", 4, CommandRefused, "the tab runs on the connection it was opened on: take it out"},
	{"PASSWORD", 5, CommandRefused, "it asks for a password in a terminal: write ALTER USER … IDENTIFIED BY"},
	{"VARIABLE", 3, CommandRefused, plusBinds},
	{"PRINT", 3, CommandRefused, plusBinds},
	{"RUN", 3, CommandRefused, plusBuffer},
	{"COPY", 4, CommandRefused, "it copies rows between databases: use Data compare"},
	{"STARTUP", 7, CommandRefused, plusAdmin},
	{"SHUTDOWN", 8, CommandRefused, plusAdmin},
	{"RECOVER", 7, CommandRefused, plusAdmin},
	{"ARCHIVE", 7, CommandRefused, plusAdmin},
	{"XQUERY", 6, CommandRefused, "write SELECT … XMLQUERY(…)"},
}

// plusSettings are what SET sets, each with how few letters are enough. ROLE, TRANSACTION, and CONSTRAINTS are SQL's.
var plusSettings = map[string]int{
	"APPINFO": 4, "ARRAYSIZE": 5, "AUTOCOMMIT": 4, "AUTOPRINT": 5, "AUTORECOVERY": 12, "AUTOTRACE": 5, "BLOCKTERMINATOR": 3,
	"CMDSEP": 4, "COLINVISIBLE": 7, "COLSEP": 6, "CONCAT": 3, "COPYCOMMIT": 5, "COPYTYPECHECK": 13, "DEFINE": 3,
	"DESCRIBE": 8, "ECHO": 4, "EDITFILE": 5, "EMBEDDED": 3, "ERRORDETAILS": 6, "ERRORLOGGING": 6, "ESCAPE": 3, "ESCCHAR": 7,
	"EXITCOMMIT": 5, "FEEDBACK": 4, "FLAGGER": 7, "FLUSH": 3, "HEADING": 3, "HEADSEP": 5, "HISTORY": 4, "INSTANCE": 8,
	"JSONPRINT": 9, "LINESIZE": 3, "LOBOFFSET": 5, "LOBPREFETCH": 6, "LOGSOURCE": 9, "LONG": 4, "LONGCHUNKSIZE": 5, "MARKUP": 4,
	"NEWPAGE": 4, "NULL": 4, "NUMFORMAT": 4, "NUMWIDTH": 3, "PAGESIZE": 4, "PAUSE": 3, "RECSEP": 6, "RECSEPCHAR": 7,
	"ROWLIMIT": 8, "ROWPREFETCH": 11, "SCAN": 4, "SECUREDCOL": 10, "SERVEROUTPUT": 9, "SHIFTINOUT": 5, "SHOWMODE": 4,
	"SPACE": 5, "SQLBLANKLINES": 5, "SQLCASE": 4, "SQLCONTINUE": 5, "SQLFORMAT": 9, "SQLNUMBER": 4, "SQLPLUSCOMPATIBILITY": 13,
	"SQLPREFIX": 6, "SQLPROMPT": 4, "SQLTERMINATOR": 4, "STATEMENTCACHE": 10, "SUFFIX": 3, "TAB": 3, "TERMOUT": 4, "TIME": 2,
	"TIMING": 4, "TRIMOUT": 4, "TRIMSPOOL": 5, "TRUNCATE": 8, "UNDERLINE": 3, "VERIFY": 3, "WRAP": 3, "XMLOPTIMIZATIONCHECK": 6,
	"XQUERY": 6,
}

// sqlplus reads SQL*Plus's command at i, where a statement would start and none of SQL's does: the index after it,
// or i where none does.
func (c *client) sqlplus(i int) int {
	r := c.r
	refuse := func(name, why string) int {
		end := skipLine(r, i)
		c.add(c.item(i, end, Command{Name: name, Does: CommandRefused, Says: why}))
		return end
	}
	switch {
	case r[i] == '@' && at(r, i+1) == '@':
		return refuse("@@", noFile+": open the file and put its text here")
	case r[i] == '@':
		return refuse("@", noFile+": open the file and put its text here")
	case r[i] == '!':
		return refuse("!", noShell+": run it in a terminal")
	case !unicode.IsLetter(r[i]):
		return i
	}
	j := i
	for j < len(r) && (identRune(r[j]) || r[j] == '$' || r[j] == '#') {
		j++
	}
	word := strings.ToUpper(string(r[i:j]))
	k := slices.IndexFunc(plusCommands, func(p plusCommand) bool {
		return len(word) >= p.min && strings.HasPrefix(p.name, word)
	})
	if k < 0 || j < len(r) && !unicode.IsSpace(r[j]) && r[j] != ';' {
		return i
	}
	cmd := plusCommands[k]
	text, end := c.plusLine(j)
	arg := trimCommand(text)
	does := func(d Does, says string) int {
		c.add(c.item(i, end, Command{Name: cmd.name, Does: d, Says: says}))
		return end
	}
	switch cmd.name {
	case "DESCRIBE":
		if arg == "" {
			return does(CommandRefused, "it needs the name of a table, a view, or a program")
		}
		c.add(c.item(i, end, Command{Name: cmd.name, Does: CommandDescribes, Args: []string{c.plusFill(arg)}}))
	case "SHOW":
		return c.plusShow(i, end, arg, does)
	case "EXECUTE":
		return c.plusExecute(i, j, end, does)
	case "PROMPT":
		return does(CommandSays, c.plusFill(strings.TrimSpace(text)))
	case "REMARK":
		return end
	case "DEFINE":
		return c.plusDefine(arg, end, does)
	case "UNDEFINE":
		for _, name := range strings.Fields(arg) {
			c.vars = c.vars.without("&" + strings.ToLower(name))
		}
		return does(CommandSays, arg+" is not defined")
	case "ACCEPT":
		name, _, _ := strings.Cut(arg, " ")
		if name == "" {
			return does(CommandRefused, "it needs a variable's name")
		}
		c.vars = c.vars.without("&" + strings.ToLower(name))
		return does(CommandSays, "the value of &"+name+" is asked for under the editor")
	case "SET":
		return c.plusSet(i, end, arg, does)
	case "WHENEVER":
		words := strings.Fields(strings.ToUpper(arg))
		if len(words) > 1 && words[0] == "SQLERROR" && words[1] == "CONTINUE" {
			return does(CommandRefused, "a run always stops at the first statement that fails: run what may fail by itself, and take this out")
		}
		return does(CommandPasses, "a run always stops at the first statement that fails, and leaves the transaction open")
	case "EXIT", "QUIT":
		return does(CommandEnds, "the script ends here, and what it wrote waits for Commit or Rollback")
	case "COLUMN":
		if name := newValue.FindStringSubmatch(arg); name != nil {
			c.vars = c.vars.without("&" + strings.ToLower(name[1]))
			return does(CommandPasses, "dbSelect takes no variable from a result: the value of &"+name[1]+" is asked for under the editor")
		}
		return does(cmd.does, cmd.says)
	default:
		return does(cmd.does, cmd.says)
	}
	return end
}

var newValue = regexp.MustCompile(`(?i)\b(?:NEW_V(?:A|AL|ALU|ALUE)?|OLD_V(?:A|AL|ALU|ALUE)?)\s+(\w+)`)

// plusLine is a command's text from i to its line's end, and on through each line a hyphen continues: the hyphens
// are spaces, so each character keeps its place.
func (c *client) plusLine(i int) (string, int) {
	r := c.r
	end := skipLine(r, i)
	text := slices.Clone(r[i:end])
	for {
		last := len(text) - 1
		for last >= 0 && unicode.IsSpace(text[last]) {
			last--
		}
		if last < 0 || text[last] != '-' || last > 0 && text[last-1] == '-' || end == len(r) {
			return string(text), end
		}
		text[last] = ' '
		next := skipLine(r, end+1)
		text = append(text, r[end:next]...)
		end = next
	}
}

// trimCommand is a command's text without the comment and the semicolon that may end it.
func trimCommand(text string) string {
	r := []rune(text)
	return strings.TrimRight(strings.TrimSpace(string(r[:commentAt(r)])), "; \t\r\n")
}

// commentAt is the index of the line comment that ends a command's text, or its length.
func commentAt(r []rune) int {
	for i := 0; i < len(r); {
		switch {
		case r[i] == '-' && at(r, i+1) == '-':
			return i
		case isQQuote(r, i) && !identRune(at(r, i-1)):
			i = skipQQuote(r, i)
		case r[i] == '\'' || r[i] == '"':
			i = skipQuoted(r, i, r[i], false)
		default:
			i++
		}
	}
	return len(r)
}

// plusExecute makes EXECUTE x the block BEGIN x; END; that SQL*Plus sends for it.
func (c *client) plusExecute(i, j, end int, does func(Does, string) int) int {
	text, _ := c.plusLine(j)
	body := trimCommand(text)
	if body == "" {
		return does(CommandRefused, "it needs a statement")
	}
	if strings.HasPrefix(body, ":") && assigns.MatchString(body) {
		return does(CommandRefused, plusBinds)
	}
	from := j
	for unicode.IsSpace(c.r[from]) {
		from++
	}
	const begin = "BEGIN "
	source := strings.TrimRightFunc(string(c.r[i:end]), unicode.IsSpace)
	c.out = append(c.out, Item{
		Statement: Statement{SQL: begin + body + "; END;", Offset: i, Length: len([]rune(source))},
		begins:    i, lead: len(begin), skip: from - i, syntax: c.syntax, vars: c.vars,
	})
	return end
}

var assigns = regexp.MustCompile(`^:\w+\s*:=`)

// plusDefine sets a variable. Alone, or with a name alone, it shows what is set.
func (c *client) plusDefine(arg string, end int, does func(Does, string) int) int {
	name, value, sets := strings.Cut(arg, "=")
	name = strings.TrimSpace(name)
	if !sets {
		if value, ok := c.vars["&"+strings.ToLower(name)]; ok {
			return does(CommandSays, "&"+name+" is "+value)
		}
		return does(CommandPasses, "a variable's value is in the script, or under the editor")
	}
	value = c.plusFill(strings.TrimSpace(value))
	if n := len(value); n > 1 && (value[0] == '\'' || value[0] == '"') && value[n-1] == value[0] {
		value = value[1 : n-1]
	}
	c.vars = c.vars.with("&"+strings.ToLower(name), value)
	return does(CommandSays, "&"+name+" is "+value)
}

// plusFill puts the variables a command's own text names in it, as SQL*Plus does. One that is not set stays.
func (c *client) plusFill(text string) string {
	if c.syntax.ampersand == 0 || !strings.ContainsRune(text, c.syntax.ampersand) {
		return text
	}
	r := []rune(text)
	var b strings.Builder
	for i := 0; i < len(r); i++ {
		if r[i] == c.syntax.ampersand {
			if value, ok := c.vars[pastedName(r, i)]; ok {
				b.WriteString(value)
				i = pastedEnd(r, i)
				if at(r, i) != '.' {
					i--
				}
				continue
			}
		}
		b.WriteRune(r[i])
	}
	return b.String()
}

// plusSet reads the settings of one SET: the character that starts a variable is taken, a setting that would change
// how the script is read or what is committed is refused, and the rest is passed over. SQL's own SET is i.
func (c *client) plusSet(i, end int, arg string, does func(Does, string) int) int {
	words := strings.Fields(arg)
	if len(words) == 0 || plusSetting(words[0]) == "" {
		return i
	}
	says := plusReport
	for k := 0; k < len(words); k++ {
		name := plusSetting(words[k])
		value := ""
		if k+1 < len(words) {
			value = strings.ToUpper(words[k+1])
		}
		switch name {
		case "MARKUP":
			k = len(words)
		case "DEFINE", "SCAN":
			char := strings.Trim(value, `'"`)
			switch {
			case value == "OFF":
				c.syntax.ampersand = 0
			case value == "ON":
				c.syntax.ampersand = '&'
			case len(char) == 1:
				if char != "&" {
					return does(CommandRefused, "dbSelect reads a variable by & alone: write &name in place of "+char+"name")
				}
				c.syntax.ampersand = '&'
			}
			says = "&name is a variable below"
			if c.syntax.ampersand == 0 {
				says = "&name is text below"
			}
			k++
		case "AUTOCOMMIT":
			if value != "OFF" {
				return does(CommandRefused, "a query tab on Oracle holds what it writes until you commit: take it out, and write COMMIT")
			}
		case "ESCAPE", "CMDSEP":
			if value != "OFF" {
				return does(CommandRefused, "it changes how the script is read: take it out, and use SET DEFINE OFF for text that holds an &")
			}
		case "CONCAT":
			if value != "ON" && value != "." && value != "'.'" {
				return does(CommandRefused, "it changes how the script is read: take it out")
			}
		case "SQLTERMINATOR":
			if value != "ON" && value != "" && value != ";" && value != "';'" {
				return does(CommandRefused, "it changes how the script is read: end a statement with ; or a line that holds / alone")
			}
		case "SERVEROUTPUT":
			says = "dbSelect does not show what DBMS_OUTPUT holds"
			if value == "OFF" {
				says = plusReport
			}
		case "TIMING", "TIME":
			says = "every result shows its time"
		case "AUTOTRACE":
			says = "Explain draws a statement's plan"
		case "SQLBLANKLINES":
			says = "a statement may always hold a blank line"
		}
	}
	return does(CommandPasses, says)
}

func plusSetting(word string) string {
	word = strings.ToUpper(word)
	for name, min := range plusSettings {
		if len(word) >= min && strings.HasPrefix(name, word) {
			return name
		}
	}
	return ""
}

// plusShows are what SHOW answers from the database.
var plusShows = []struct {
	name string
	min  int
}{{"ERRORS", 3}, {"USER", 4}, {"CON_NAME", 8}, {"PARAMETERS", 9}, {"SPPARAMETERS", 11}}

func (c *client) plusShow(i, end int, arg string, does func(Does, string) int) int {
	words := strings.Fields(arg)
	if len(words) == 0 {
		return does(CommandRefused, "it needs what to show")
	}
	word := strings.ToUpper(words[0])
	for _, s := range plusShows {
		if len(word) >= s.min && strings.HasPrefix(s.name, word) {
			c.add(c.item(i, end, Command{Name: "SHOW " + s.name, Does: CommandDescribes, Args: words[1:]}))
			return end
		}
	}
	if word == "ALL" || plusSetting(word) != "" {
		return does(CommandPasses, "it shows SQL*Plus's own settings")
	}
	return does(CommandRefused, "dbSelect shows ERRORS, USER, CON_NAME, and PARAMETERS: query the V$ view that holds the rest")
}
