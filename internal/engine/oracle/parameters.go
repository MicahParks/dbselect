package oracle

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// maxDecimal is NUMBER's most digits.
const maxDecimal = 38

// binder names each value by a number, since Oracle takes no reserved word for a bind variable's name and :date is
// one. A decimal and a date go as text within a TO_ function whose format does not follow the session's. A date and
// time without a fraction is a DATE: a TIMESTAMP compared with a DATE column would keep its index from serving.
func (d *DB) binder() engine.Binder {
	return engine.Binder{
		Syntax: sqlsplit.Oracle,
		Mark: func(n int, v engine.Value) (string, any, error) {
			name := ":dbs_" + strconv.Itoa(n)
			if v.Null {
				return name, nil, nil
			}
			switch v.Type {
			case dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
				if d.booleans {
					return "TO_BOOLEAN(" + name + ")", strconv.FormatBool(v.Bool), nil
				}
				if v.Bool {
					return name, 1, nil
				}
				return name, 0, nil
			case dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
				number, exact := v.Number(maxDecimal)
				if exact {
					mask := strings.Repeat("9", max(1, v.Precision-v.Scale)) + "D" + strings.Repeat("9", v.Scale)
					return fmt.Sprintf("TO_NUMBER(%s, '%s', 'NLS_NUMERIC_CHARACTERS=''.,''')", name, mask), number, nil
				}
				return name, number, nil
			case dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
				return "TO_DATE(" + name + ", 'YYYY-MM-DD')", v.Text, nil
			case dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
				format := "YYYY-MM-DD HH24:MI:SS"
				if v.Fraction > 0 {
					format += ".FF"
				}
				switch {
				case v.Zone:
					return "TO_TIMESTAMP_TZ(" + name + ", '" + format + "TZH:TZM')", v.Text, nil
				case v.Fraction > 0:
					return "TO_TIMESTAMP(" + name + ", '" + format + "')", v.Text, nil
				}
				return "TO_DATE(" + name + ", '" + format + "')", v.Text, nil
			}
			return name, v.Text, nil
		},
		// Inconsistent types, and a text that is no number, date, or boolean.
		Mistyped: []string{"ORA-00932", "ORA-01722", "ORA-01830", "ORA-01840", "ORA-01841", "ORA-01843", "ORA-01858", "ORA-01861", "ORA-06502", "ORA-61800"},
		Unread:   []string{"ORA-00903", "ORA-00904", "ORA-00907", "ORA-00911", "ORA-00923", "ORA-00933", "ORA-00936", "ORA-03048", "ORA-03049"},
	}
}

// boundArgs is a value for each place its name stands, as Oracle takes a SQL statement's, and each value once in a
// PL/SQL block. EXPLAIN PLAN takes none: it plans a bind variable without its value.
func boundArgs(b *engine.Bound) []any {
	switch verb := sqldb.Verb(b.SQL); {
	case slices.Contains([]string{"BEGIN", "DECLARE"}, verb):
		return b.Args
	case verb == "EXPLAIN":
		return nil
	}
	out := make([]any, len(b.Places))
	for i, at := range b.Places {
		out[i] = b.Args[at]
	}
	return out
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.Oracle }
