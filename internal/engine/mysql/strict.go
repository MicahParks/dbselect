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
)

var _ engine.SessionSetter = (*DB)(nil)

// fitsValues matches a statement that writes a table's rows or keys again, or makes a table: in a session that is not
// strict, it cuts a value to fit its column, writes a NULL as an empty value, shortens a key that is too long, and makes
// a type that is too long another, each with no more than a warning.
var fitsValues = regexp.MustCompile("^CREATE (?:TABLE|(?:UNIQUE )?INDEX) |^ALTER TABLE (?:`(?:[^`]|``)*`\\.)?`(?:[^`]|``)*`\\s+(?s:.*\\n  )?(?:ADD|MODIFY) ")

// SetSession makes the session strict before the first statement that fits values. A trigger and a routine keep the
// sql_mode they are made under, so the session's own is back before each.
func (d *DB) SetSession(ctx context.Context, stmts []engine.Statement) ([]engine.Statement, error) {
	if !slices.ContainsFunc(stmts, func(st engine.Statement) bool { return fitsValues.MatchString(st.SQL) }) {
		return stmts, nil
	}
	restore := restoreModes
	// A file is for a session not known here, which its statements read.
	file := d.plan != nil
	if !file {
		var modes string
		if err := d.db.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode").Scan(&modes); err != nil {
			return nil, err
		}
		if strings.Contains(modes, "STRICT_") {
			return stmts, nil
		}
		restore = "SET SESSION sql_mode = " + engine.Literal(modes)
	}
	var out []engine.Statement
	set := func(sql string, change int) {
		st := engine.DDL(sql)
		st.Session, st.Change = true, change
		out = append(out, st)
	}
	strict, saved := false, false
	for _, st := range stmts {
		switch {
		case !strict && fitsValues.MatchString(st.SQL):
			if file && !saved {
				set(saveModes, st.Change)
				saved = true
			}
			set(strictModes, st.Change)
			strict = true
		case strict && (st.Save != nil || keepsMode(st.SQL)):
			set(restore, st.Change)
			strict = false
		}
		out = append(out, st)
	}
	if file && strict {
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
