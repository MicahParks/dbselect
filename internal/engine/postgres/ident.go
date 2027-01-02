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

// builtin is the schema of PostgreSQL's own names. A statement over the customer's tables runs by their search_path,
// which their triggers and the functions in their views need, so every name the app writes there says its schema.
const builtin = "pg_catalog"

var dialect = engine.Dialect{
	Quote:   ident,
	Builtin: builtin,
	Param:   func(n int) string { return fmt.Sprintf("$%d", n) },
	Text:    func(expr string) string { return expr + "::pg_catalog.text" },
	Matches: func(text, param, escape string) string {
		return text + " OPERATOR(pg_catalog.~~*) pg_catalog.like_escape(" + param + "::pg_catalog.text, " + engine.Literal(escape) + ")"
	},
	Day:         func(param string) string { return param + "::pg_catalog.date" },
	NextDay:     func(param string) string { return "(" + param + "::pg_catalog.date OPERATOR(pg_catalog.+) 1)" },
	EmptyInsert: "DEFAULT VALUES",
	Clauses:     withClauses,
	TableOptions: func(options string) (string, error) {
		with, err := withOptions(options)
		return strings.TrimSpace(with), err
	},
}

var cockroachDialect = func() engine.Dialect {
	d := dialect
	d.BareOperators, d.Matches, d.Like = true, nil, "ILIKE"
	return d
}()

func (d *DB) dialect() engine.Dialect {
	if d.cockroach {
		return cockroachDialect
	}
	return dialect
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
