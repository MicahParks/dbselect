package postgres

import (
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const DefaultPort = 5432

// TLSModes are the values tlsMode takes: PostgreSQL's sslmode.
var TLSModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

var dialect = engine.Dialect{
	Quote:       ident,
	Param:       func(n int) string { return fmt.Sprintf("$%d", n) },
	Text:        func(expr string) string { return expr + "::text" },
	Like:        "ILIKE",
	Day:         func(param string) string { return param + "::date" },
	NextDay:     func(param string) string { return param + "::date + 1" },
	EmptyInsert: "DEFAULT VALUES",
	Clauses:     withClauses,
	TableOptions: func(options string) (string, error) {
		with, err := withOptions(options)
		return strings.TrimSpace(with), err
	},
}

func ident(parts ...string) string {
	return pgx.Identifier(parts).Sanitize()
}

func textArgs(args []string) [][]byte {
	out := make([][]byte, len(args))
	for i, a := range args {
		out[i] = []byte(a)
	}
	return out
}

func cellArgs(cells []*dbselectv1.Cell) [][]byte {
	out := make([][]byte, len(cells))
	for i, c := range cells {
		if c != nil && !c.GetIsNull() {
			out[i] = []byte(c.GetText())
		}
	}
	return out
}
