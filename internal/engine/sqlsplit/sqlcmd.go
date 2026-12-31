package sqlsplit

import (
	"strings"
)

// sqlcmdDoes are sqlcmd's commands, each a colon and its name at a line's start.
var sqlcmdDoes = map[string]Command{
	"r":          {Does: CommandRefused, Says: noFile + ": open the file and put its text here"},
	"setvar":     {Does: CommandRefused, Says: "dbSelect puts no text into a statement: write :name where the value goes, which is asked for under the editor"},
	"connect":    {Does: CommandRefused, Says: "the tab runs on the connection it was opened on: open the other server and run the rest there"},
	"out":        {Does: CommandRefused, Says: noFile + ": export a result from its toolbar"},
	"error":      {Does: CommandRefused, Says: noFile + ": take it out"},
	"perftrace":  {Does: CommandRefused, Says: noFile + ": take it out"},
	"ed":         {Does: CommandRefused, Says: "it opens sqlcmd's editor: this is one"},
	"on":         {Does: CommandPasses, Says: "a run always stops at the first statement that fails"},
	"xml":        {Does: CommandPasses, Says: "it lays out what sqlcmd prints, and results are shown in the grid"},
	"help":       {Does: CommandPasses, Says: "it is sqlcmd's own help"},
	"list":       {Does: CommandPasses, Says: "the statement is in the editor"},
	"listvar":    {Does: CommandPasses, Says: "it lists sqlcmd's own variables"},
	"serverlist": {Does: CommandPasses, Says: "the connections list the servers"},
	"reset":      {Does: CommandRefused, Says: "take out the text it would discard"},
	"exit":       {Does: CommandEnds, Says: "the script ends here"},
	"quit":       {Does: CommandEnds, Says: "the script ends here"},
}

// sqlcmdAt reads sqlcmd's command at i, its line's first.
func (c *client) sqlcmdAt(i int) (Command, bool) {
	if !startsLine(c.r, i) {
		return Command{}, false
	}
	shell := Command{Name: "!!", Does: CommandRefused, Says: noShell + ": run it in a terminal"}
	switch {
	case c.r[i] == '!' && at(c.r, i+1) == '!':
		return shell, true
	case c.r[i] != ':':
		return Command{}, false
	case at(c.r, i+1) == '!' && at(c.r, i+2) == '!':
		shell.Name = ":!!"
		return shell, true
	}
	name := strings.ToLower(string(c.r[i+1 : nameEnd(c.r, i+1)]))
	cmd, ok := sqlcmdDoes[name]
	cmd.Name = ":" + name
	return cmd, ok
}

func (c *client) sqlcmd(i int) int {
	cmd, ok := c.sqlcmdAt(i)
	if !ok {
		return i
	}
	end := skipLine(c.r, i)
	c.add(c.item(i, end, cmd))
	return end
}

func (c *client) sqlcmdWithin(i int) int {
	cmd, ok := c.sqlcmdAt(i)
	if !ok {
		return i
	}
	if cmd.Does != CommandRefused {
		cmd.Does, cmd.Says = CommandRefused, "it stands inside a statement: write GO on a line before it"
	}
	end := skipLine(c.r, i)
	c.refused = append(c.refused, c.item(i, end, cmd))
	return end
}
