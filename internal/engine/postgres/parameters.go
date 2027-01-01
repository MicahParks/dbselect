package postgres

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// binder sends a value as text with the type PostgreSQL gives the literal it would be. AUTO goes without one,
// so the server infers it from where the placeholder stands, as it does a quoted literal's.
var binder = engine.Binder{
	Syntax: sqlsplit.PostgreSQL,
	Mark: func(n int, v engine.Value) (string, any, error) {
		return "$" + strconv.Itoa(n), argument(v), nil
	},
	Refuses: func(sql string, syntax sqlsplit.Syntax) error {
		if own := sqlsplit.OwnParameter(sql, syntax); own != "" {
			return fmt.Errorf("the statement holds %s beside a :name placeholder: write every one as a :name", own)
		}
		return nil
	},
	// An indeterminate, ambiguous, or mismatched type, a function or an operator that no such type has, and a text
	// that is no value of the type inferred.
	Mistyped: []string{"42P18", "42P08", "42725", "42883", "42804", "42846", "22P02", "22007", "22008"},
	Unread:   []string{"42601"},
}

var errAnalyzeParameters = errors.New("CockroachDB's EXPLAIN ANALYZE takes no parameters: use Explain, or write the values in the query")

type typedText struct {
	oid  uint32
	text []byte
}

func argument(v engine.Value) typedText {
	arg := typedText{text: []byte(v.Text)}
	switch v.Type {
	case dbselectv1.ParameterType_PARAMETER_TYPE_TEXT:
		arg.oid = pgtype.TextOID
	case dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN:
		arg.oid, arg.text = pgtype.BoolOID, strconv.AppendBool(nil, v.Bool)
	case dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER:
		n, whole := v.Integer()
		switch {
		case !whole:
			arg.oid = pgtype.NumericOID
		case n >= math.MinInt32 && n <= math.MaxInt32:
			arg.oid = pgtype.Int4OID
		default:
			arg.oid = pgtype.Int8OID
		}
	case dbselectv1.ParameterType_PARAMETER_TYPE_DATE:
		arg.oid = pgtype.DateOID
	case dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME:
		arg.oid = pgtype.TimestampOID
		if v.Zone {
			arg.oid = pgtype.TimestamptzOID
		}
	}
	if v.Null {
		arg.text = nil
	}
	return arg
}

// arguments are a bound statement's values and their types, as the extended protocol sends them.
type arguments struct {
	values [][]byte
	types  []uint32
}

func argsOf(bound *engine.Bound) arguments {
	var out arguments
	for _, arg := range bound.Args {
		a := arg.(typedText)
		out.values = append(out.values, a.text)
		out.types = append(out.types, a.oid)
	}
	return out
}

// ParameterSyntax reports CAPABILITY_QUERY_PARAMETERS: a console binds ExecParams.Parameters.
func (d *DB) ParameterSyntax() sqlsplit.Syntax { return d.syntax }
