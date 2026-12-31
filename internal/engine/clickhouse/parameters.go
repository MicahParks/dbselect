package clickhouse

import (
	"database/sql"
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// maxDecimal is Decimal's most digits.
const maxDecimal = 76

// binder names each value with its type, as ClickHouse's query parameters are written. AUTO is a String, which it
// compares with a number or a date by reading one from it.
var binder = engine.Binder{
	Syntax: sqlsplit.ClickHouse,
	Mark: func(n int, v engine.Value) (string, any, error) {
		name := fmt.Sprintf("dbs_%d", n)
		mark := func(as string) string {
			if v.Null {
				as = "Nullable(" + as + ")"
			}
			return "{" + name + ":" + as + "}"
		}
		if v.Null {
			as := "String"
			switch v.Type {
			case dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
				as = "Bool"
			case dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
				as = "Float64"
			case dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
				as = "Date32"
			case dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
				as = "DateTime"
			}
			return mark(as), sql.Named(name, nil), nil
		}
		text, arg := mark("String"), v.Text
		switch v.Type {
		case dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
			text, arg = mark("Bool"), fmt.Sprint(v.Bool)
		case dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
			whole, ok := v.Integer()
			switch {
			case ok && whole >= 0:
				text = mark("UInt64")
			case ok:
				text = mark("Int64")
			case v.Exponent || v.Precision > maxDecimal:
				text = mark("Float64")
			default:
				text = mark(fmt.Sprintf("Decimal(%d,%d)", v.Precision, v.Scale))
			}
		case dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
			text = mark("Date32")
		case dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
			switch {
			case v.Zone:
				text = fmt.Sprintf("parseDateTime64BestEffort(%s, %d)", mark("String"), v.Fraction)
			case v.Fraction > 0:
				text = mark(fmt.Sprintf("DateTime64(%d)", v.Fraction))
			default:
				text = mark("DateTime")
			}
		}
		return text, sql.Named(name, arg), nil
	},
	// A text that is no number or date, an operator no such type has, no common type, and a value that is not of the
	// parameter's type.
	Mistyped: []string{"6", "27", "38", "41", "43", "53", "72", "386", "457"},
	Unread:   []string{"62"},
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.ClickHouse }
