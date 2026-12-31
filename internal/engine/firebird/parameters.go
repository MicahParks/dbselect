package firebird

import (
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// maxText is the most characters of four bytes a VARCHAR holds.
const maxText = 8191

var errOffset = errors.New("Firebird 3 has no time zones, so write the date and time without the offset")

// binder sends each value as text within a cast to its type, since Firebird types a parameter by the statement alone
// and none that stands by itself. AUTO has no cast.
func (d *DB) binder() engine.Binder {
	return engine.Binder{
		Syntax: sqlsplit.Firebird,
		Each:   true,
		Mark: func(_ int, v engine.Value) (string, any, error) {
			as, text := "", v.Text
			switch v.Type {
			case dbselectv1.ParameterType_PARAMETER_TYPE_TEXT:
				if n := utf8.RuneCountInString(text); n <= maxText {
					as = fmt.Sprintf("VARCHAR(%d)", max(1, n))
				}
			case dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
				as, text = "BOOLEAN", strconv.FormatBool(v.Bool)
			case dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
				_, whole := v.Integer()
				switch {
				case v.Null, v.Exponent, !whole && v.Precision > d.maxDecimal():
					as = "DOUBLE PRECISION"
				case whole:
					as = "BIGINT"
				default:
					as = fmt.Sprintf("DECIMAL(%d,%d)", v.Precision, v.Scale)
				}
			case dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
				as = "DATE"
			case dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
				as = "TIMESTAMP"
				if v.Zone && d.major < 4 {
					return "", nil, errOffset
				}
				if v.Zone {
					as = "TIMESTAMP WITH TIME ZONE"
				}
			}
			mark := "?"
			if as != "" {
				mark = "CAST(? AS " + as + ")"
			}
			if v.Null {
				return mark, nil, nil
			}
			return mark, text, nil
		},
		// A parameter without a type, and a text that cannot be read as the type inferred.
		Mistyped: []string{"HY004", "22018", "42000"},
	}
}

// maxDecimal is DECIMAL's most digits.
func (d *DB) maxDecimal() int {
	if d.major < 4 {
		return 18
	}
	return 38
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.Firebird }
