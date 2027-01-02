package mysql

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	saveModes    = "SET @dbselect_modes = @@SESSION.sql_mode"
	restoreModes = "SET SESSION sql_mode = @dbselect_modes"
	strictModes  = "SET SESSION sql_mode = CONCAT(@@SESSION.sql_mode, ',STRICT_ALL_TABLES')"
	// fileModes are strictModes for a file, whose strings are written for a session in which a backslash escapes.
	fileModes = "SET SESSION sql_mode = CONCAT(REPLACE(@@SESSION.sql_mode, 'NO_BACKSLASH_ESCAPES', ''), ',STRICT_ALL_TABLES')"
)

var _ engine.SessionSetter = (*DB)(nil)

// fitsValues matches a statement that writes a table's rows or keys again, or makes a table: in a session that is not
// strict, it cuts a value to fit its column, writes a NULL as an empty value, shortens a key that is too long, and makes
// a type that is too long another, each with no more than a warning.
var fitsValues = regexp.MustCompile("^CREATE (?:TABLE|(?:UNIQUE )?INDEX) |^ALTER TABLE (?:`(?:[^`]|``)*`\\.)?`(?:[^`]|``)*`\\s+(?s:.*\\n  )?(?:ADD|MODIFY) ")

// readsExpressions matches a statement at which MySQL writes the table's checks, generated columns, and default
// expressions as SQL and reads them again: with a backslash that escapes, and then, in a session of
// NO_BACKSLASH_ESCAPES, as one that does not, so that each such statement doubles every backslash in them.
var readsExpressions = regexp.MustCompile(`^(?:CREATE TABLE|CREATE (?:UNIQUE )?INDEX|DROP INDEX|ALTER TABLE) `)

// SetSession makes the session strict before the first statement that fits values, and has a backslash escape in it from
// the first that needs that: on MySQL one that reads expressions, and in a file one that holds a backslash. A trigger and a routine keep the sql_mode they are made under, so the
// session's own is back before each.
func (d *DB) SetSession(ctx context.Context, stmts []engine.Statement) ([]engine.Statement, error) {
	escape := d.itself && !d.mariaDB()
	// A file is for a session not known here, which its statements read.
	file := d.plan != nil
	wants := func(st engine.Statement) bool {
		return fitsValues.MatchString(st.SQL) || escape && readsExpressions.MatchString(st.SQL) ||
			file && strings.Contains(st.SQL, `\`) && st.Save == nil && !keepsMode(st.SQL)
	}
	if !slices.ContainsFunc(stmts, wants) {
		return stmts, nil
	}
	restore, wanted := restoreModes, fileModes
	if !file {
		wanted = strictModes
		var modes string
		if err := d.db.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode").Scan(&modes); err != nil {
			return nil, err
		}
		strict := strings.Contains(modes, "STRICT_")
		if strict && !escape {
			return stmts, nil
		}
		if escape {
			kept := slices.DeleteFunc(strings.Split(modes, ","), func(mode string) bool { return mode == "NO_BACKSLASH_ESCAPES" })
			if !strict {
				kept = append(kept, "STRICT_ALL_TABLES")
			}
			wanted = "SET SESSION sql_mode = " + engine.Literal(strings.Join(kept, ","))
		}
		restore = "SET SESSION sql_mode = " + engine.Literal(modes)
	}
	var out []engine.Statement
	set := func(sql string, change int) {
		st := engine.DDL(sql)
		st.Session, st.Change = true, change
		out = append(out, st)
	}
	ready, saved := false, false
	for _, st := range stmts {
		switch {
		case !ready && wants(st):
			if file && !saved {
				set(saveModes, st.Change)
				saved = true
			}
			set(wanted, st.Change)
			ready = true
		case ready && (st.Save != nil || keepsMode(st.SQL)):
			set(restore, st.Change)
			ready = false
		}
		if ready && escape {
			st.SQL, st.Display = d.declared(st.SQL), d.declared(st.Display)
		}
		out = append(out, st)
	}
	if file && ready {
		set(restore, stmts[len(stmts)-1].Change)
	}
	return out, nil
}

// keepsMode reports a statement that makes a trigger, a routine, or an event.
func keepsMode(sql string) bool {
	words := sqlsplit.Words(sql, sqlsplit.MySQL, 8)
	return len(words) > 0 && strings.EqualFold(words[0], "CREATE") && slices.ContainsFunc(words[1:], func(w string) bool {
		return slices.Contains([]string{"TRIGGER", "FUNCTION", "PROCEDURE", "EVENT"}, strings.ToUpper(w))
	})
}
