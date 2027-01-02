package oracle

import (
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// looseOf are the columns of a type that Oracle has no equality for, and those of text in a session that compares or
// sorts it by a language's rules.
func (t textOrder) looseOf(columns []columnInfo) map[string]engine.Loose {
	out := map[string]engine.Loose{}
	for _, c := range columns {
		if t.linguistic() && byLanguage(c.declared, c.collation) {
			out[c.name] = engine.Loose{Bytewise: binary}
		} else if loose, ok := ancient(c.declared); ok {
			out[c.name] = loose
		} else if equal := equalFor(c.declared); equal != nil {
			loose := engine.Loose{Equal: equal}
			if empty := emptyOf(c.declared); empty != "" {
				loose.Empty, loose.Whole = empty, asLOB(c.declared)
				if c.declared != "BLOB" {
					loose.Long = longestCalled
				}
			}
			out[c.name] = loose
		}
	}
	return out
}

func equalFor(declared string) func(column, param, text string) string {
	name, inside, _ := strings.Cut(strings.TrimSuffix(declared, ")"), "(")
	switch name {
	case "CLOB", "NCLOB", "BLOB":
		return func(column, param, text string) string {
			if text == "" || name == "BLOB" && text == `\x` {
				return findsEmpty(column, param)
			}
			return "SYS.DBMS_LOB.COMPARE(" + column + ", TO_" + name + "(" + param + ")) = 0"
		}
	case "JSON":
		// 21c takes no text of a string, a number, or a boolean here.
		return func(column, param, _ string) string { return "JSON_EQUAL(" + column + ", JSON(" + param + "))" }
	case "XMLTYPE":
		return func(column, param, _ string) string {
			return "SYS.DBMS_LOB.COMPARE(XMLSERIALIZE(CONTENT " + column + " AS CLOB), XMLSERIALIZE(CONTENT SYS.XMLTYPE(" + param + ") AS CLOB)) = 0"
		}
	case "VECTOR":
		return func(column, param, _ string) string {
			return "SYS.DBMS_LOB.COMPARE(FROM_VECTOR(" + column + " RETURNING CLOB), FROM_VECTOR(" + toVector(param, inside) + " RETURNING CLOB)) = 0"
		}
	}
	return nil
}

// toVector reads a vector's text in the dimensions and format of its column, inside the brackets of its type: in none
// it is read as FLOAT32, which cuts a FLOAT64's digits.
func toVector(param, inside string) string {
	if inside != "" {
		param += ", " + inside
	}
	return "TO_VECTOR(" + param + ")"
}
