package sqlserver

import (
	"database/sql"
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// maxDecimal is decimal's most digits.
const maxDecimal = 38

// binder names each value, which the driver sends as sp_executesql's parameters. A decimal and a date go as text
// within a cast, which reads ISO 8601 alike under every language and DATEFORMAT.
var binder = engine.Binder{
	Syntax: sqlsplit.TSQL,
	Mark: func(n int, v engine.Value) (string, any, error) {
		name := fmt.Sprintf("dbs_%d", n)
		cast := func(as string) string { return "CAST(@" + name + " AS " + as + ")" }
		mark := "@" + name
		var arg any = v.Text
		switch {
		case v.Null:
			arg = nil
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
			arg = v.Bool
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
			number, exact := v.Number(maxDecimal)
			arg = number
			if exact {
				mark = cast(fmt.Sprintf("decimal(%d,%d)", v.Precision, v.Scale))
			}
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
			mark = cast("date")
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME && v.Zone:
			mark = cast(fmt.Sprintf("datetimeoffset(%d)", min(v.Fraction, 7)))
		case v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
			mark = cast(fmt.Sprintf("datetime2(%d)", min(v.Fraction, 7)))
		}
		return mark, sql.Named(name, arg), nil
	},
	// A type clash, a failed conversion of text to a number, a date, or an identifier, a row count that is no
	// integer, and an overflow.
	Mistyped: []string{"206", "241", "242", "245", "257", "402", "1060", "8114", "8115", "8116", "8169", "10743", "10744"},
	Unread:   []string{"102", "156", "1087"},
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.TSQL }
