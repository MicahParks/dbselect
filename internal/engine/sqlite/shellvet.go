package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"zombiezen.com/go/sqlite"
)

// The shell's edit() runs a command, and a file can hold a call to it: in a view, a trigger, a default, or a check.
// Whoever may write the file would so run commands as the user who signed in to the server. Neither -safe nor
// trusted_schema keeps a check from it in a shell before 3.54, and trusted_schema = OFF takes with it the triggers that
// keep a full-text index. So the schema is read before a statement runs, and again once it has changed. No other program
// has the shell's functions, so an app's own file calls none of them.

// callsNothing is the first sqlite3 whose schema cannot call the shell's functions.
var callsNothing = [3]int{3, 54, 0}

// vetted is what was read of the schemas a session has open.
type vetted struct {
	// databases are their names, the file's first, and nil where one was attached since.
	databases []string
	// versions are what each schema's changes had counted to.
	versions map[string]string
	// within is a transaction open since, in which no one else changes a schema.
	within bool
}

// idle are the statements that run nothing a schema holds.
var idle = []string{"BEGIN", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE", "ATTACH", "DETACH"}

// vet refuses st where the schema calls a function of the shell's.
func (c *farConn) vet(ctx context.Context, s *shell, st shellText) error {
	if s.atLeast(callsNothing) || s.open && s.vetted.within || slices.Contains(idle, st.verb()) || st.text == changesSQL {
		return nil
	}
	open := s.open
	stop := c.watch(ctx, s)
	err := s.vet()
	stop()
	return c.end(s, open || s.open, err)
}

func (s *shell) vet() error {
	if s.vetted.databases == nil {
		rows, err := s.read("PRAGMA database_list;")
		if err != nil {
			return err
		}
		s.vetted = vetted{versions: map[string]string{}}
		for _, row := range rows {
			if len(row) < 2 {
				return fmt.Errorf("%w: the databases", errOutput)
			}
			if name := row[1].text; name != "temp" {
				s.vetted.databases = append(s.vetted.databases, name)
			}
		}
	}
	for _, database := range s.vetted.databases {
		rows, err := s.read("PRAGMA " + quote(database) + ".schema_version;")
		if err != nil {
			return err
		}
		if len(rows) != 1 || len(rows[0]) != 1 {
			return fmt.Errorf("%w: a schema's version", errOutput)
		}
		version := rows[0][0].text
		if s.vetted.versions[database] == version {
			continue
		}
		like := make([]string, len(shellNames))
		for i, name := range shellNames {
			like[i] = "instr(lower(sql), '" + name + "')"
		}
		rows, err = s.read("SELECT type, name, sql FROM " + quote(database) + ".sqlite_master WHERE " + strings.Join(like, " OR ") + ";")
		if err != nil {
			return err
		}
		for _, row := range rows {
			if len(row) != 3 {
				return fmt.Errorf("%w: the schema", errOutput)
			}
			if name := shellCall(row[0].text, row[2].text); name != "" {
				return &refusal{code: sqlite.ResultAuth, message: fmt.Sprintf(
					"the file's %s %s calls %s(), a function of the sqlite3 program's own that reaches past the database, so dbSelect runs nothing on the file. No app needs it there: find out who put it there, and drop it with the server's own sqlite3",
					row[0].text, quote(row[1].text), name)}
			}
		}
		s.vetted.versions[database] = version
	}
	s.vetted.within = s.open
	return nil
}

// read is the rows of a statement of dbSelect's own.
func (s *shell) read(sql string) ([][]value, error) {
	st := shellText{text: sql}
	if err := s.ask(st, ""); err != nil {
		return nil, err
	}
	var rows [][]value
	for {
		row, err := s.row(nil)
		if err != nil {
			return nil, s.why(st, err)
		}
		if row == nil {
			break
		}
		rows = append(rows, row)
	}
	if err := s.finish(st); err != nil || len(rows) == 0 {
		return nil, err
	}
	// The first is the columns' names.
	return rows[1:], nil
}

// shellCall is the function of the shell's that the text of an object of this kind calls, or "".
func shellCall(kind, sql string) string {
	// last is the word just read, and before the one it follows: a table's name has a parenthesis after it too.
	var last, before string
	on := false
	for i := 0; i < len(sql); {
		if next := skip(sql, i); next > i {
			i = next
			continue
		}
		switch c := sql[i]; {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			stop := quoted(sql, i)
			if stop < 0 {
				return ""
			}
			before, last = last, ""
			if c != '\'' {
				last = strings.ToLower(unquoted(sql[i:stop]))
			}
			i = stop
		case identifierByte(c):
			stop := i
			for stop < len(sql) && identifierByte(sql[stop]) {
				stop++
			}
			before, last = last, strings.ToLower(sql[i:stop])
			i = stop
		default:
			names := slices.Contains([]string{"table", "into", "references"}, before)
			if before == "on" && kind == "index" && !on {
				on, names = true, true
			}
			if c == '(' && slices.Contains(shellNames, last) && !names {
				return last
			}
			last, before = "", ""
			i++
		}
	}
	return ""
}
