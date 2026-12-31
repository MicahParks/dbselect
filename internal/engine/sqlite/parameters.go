package sqlite

import (
	"database/sql"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// binder names each value. SQLite keeps no boolean, decimal, or date: a boolean is 1 or 0, as TRUE and FALSE are, a
// number an integer or a double, as a literal is, and a date text as its own functions write one. AUTO is a number
// where SQLite would write that number as the same text: no text is equal to a number, or less than one, but where a
// column's affinity converts it, so a count compared with one would silently find nothing.
var binder = engine.Binder{
	Syntax: sqlsplit.SQLite,
	Mark: func(n int, v engine.Value) (string, any, error) {
		name := "dbs_" + strconv.Itoa(n)
		var arg any = v.Text
		switch {
		case v.Null:
			arg = nil
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
			arg = 0
			if v.Bool {
				arg = 1
			}
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
			arg, _ = v.Number(0)
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_AUTO:
			if n, ok := asNumber(v.Text); ok {
				arg = n
			}
		}
		return ":" + name, sql.Named(name, arg), nil
	},
	Mistyped: []string{"SQLITE_MISMATCH"},
	Unread:   []string{"SQLITE_ERROR"},
}

// asNumber is the number SQLite writes as text, if any: 42 and 1.5, not 007 or 1.50.
func asNumber(text string) (any, bool) {
	if n, err := strconv.ParseInt(text, 10, 64); err == nil && strconv.FormatInt(n, 10) == text {
		return n, true
	}
	const exact = 15
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || len(text) > exact || !strings.Contains(text, ".") {
		return nil, false
	}
	written := strconv.FormatFloat(f, 'f', -1, 64)
	return f, written == text || written+".0" == text
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.SQLite }
