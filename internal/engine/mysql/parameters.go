package mysql

import (
	"errors"
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	// maxDecimal and maxScale are DECIMAL's most digits, and the most of them after the point.
	maxDecimal = 65
	maxScale   = 30
)

var errOffset = errors.New("a date and time here has no time zone, so write it without the offset")

// binder prepares the statement on the server and sends each value apart from it. The protocol has no decimal and
// takes a date as text, so a cast gives those the type a literal would have.
var binder = engine.Binder{
	Syntax: sqlsplit.MySQL,
	Each:   true,
	Mark: func(_ int, v engine.Value) (string, any, error) {
		if v.Null {
			return "?", nil, nil
		}
		switch v.Type {
		case dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
			return "?", v.Bool, nil
		case dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
			arg, exact := v.Number(maxDecimal)
			if exact && v.Scale <= maxScale {
				return fmt.Sprintf("CAST(? AS DECIMAL(%d,%d))", v.Precision, v.Scale), arg, nil
			}
			return "?", arg, nil
		case dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
			return "CAST(? AS DATE)", v.Text, nil
		case dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
			if v.Zone {
				return "", nil, errOffset
			}
			return fmt.Sprintf("CAST(? AS DATETIME(%d))", min(v.Fraction, 6)), v.Text, nil
		}
		return "?", v.Text, nil
	},
	// A text that is no number or date.
	Mistyped: []string{"22007", "22018"},
	Unread:   []string{"42000"},
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.MySQL }
