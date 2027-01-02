package engine

import "strings"

// Compared is what a column's values are compared by, where a Dialect writes each name whole (Dialect.Builtin).
type Compared struct {
	// Schema is the schema of its type's operators, Dialect.Builtin where empty.
	Schema string
	// Type is the whole name of its type, a domain's base in its place, without a length or a precision. Empty is a type
	// of which the engine has no array.
	Type string
	// Equal is the engine's function that compares two values of the type, where = may take them for two of another: a
	// type's owner may cast it to text without a word, and a cast runs a function of theirs.
	Equal string
}

// bare is an engine whose operators are written by their signs alone.
func (d Dialect) bare() bool { return d.Builtin == "" || d.BareOperators }

// Op is the operator op, as the operators of schema or the engine's own where it is empty.
func (d Dialect) Op(schema, op string) string {
	if d.bare() {
		return op
	}
	if schema == "" {
		schema = d.Builtin
	}
	return "OPERATOR(" + d.Quote(schema) + "." + op + ")"
}

// Func is the name of one of the engine's own functions.
func (d Dialect) Func(name string) string {
	if d.Builtin == "" {
		return name
	}
	return d.Builtin + "." + name
}

// Equals renders expr, compared by by, equal to value.
func (d Dialect) Equals(expr string, by Compared, value string) string {
	if by.Equal != "" && !d.bare() {
		// A column of a domain is made its base.
		return d.Func(by.Equal) + "(" + expr + "::" + by.Type + ", " + value + "::" + by.Type + ")"
	}
	return expr + " " + d.Op(by.Schema, "=") + " " + value
}

// OneOf renders expr, compared by by, equal to one of several values. join writes their list, strings.Join where nil.
func (d Dialect) OneOf(expr string, by Compared, values []string, join func(values []string, sep string) string) string {
	if join == nil {
		join = strings.Join
	}
	switch {
	case d.bare():
		return expr + " IN (" + join(values, ", ") + ")"
	case by.Type != "" && by.Equal == "":
		return expr + " " + d.Op(by.Schema, "=") + " ANY (ARRAY[" + join(values, ", ") + "]::" + by.Type + "[])"
	}
	each := make([]string, len(values))
	for i, v := range values {
		each[i] = d.Equals(expr, by, v)
	}
	return "(" + join(each, " OR ") + ")"
}

// Between renders expr from least to most, both of them in it, by the engine's own operators.
func (d Dialect) Between(expr, least, most string) string {
	if d.bare() {
		return expr + " BETWEEN " + least + " AND " + most
	}
	return "(" + expr + " " + d.Op("", ">=") + " " + least + " AND " + expr + " " + d.Op("", "<=") + " " + most + ")"
}

// Within renders expr equal to one of a query's rows, by the operators of schema.
func (d Dialect) Within(expr, schema, query string) string {
	if d.bare() {
		return expr + " IN (" + query + ")"
	}
	return expr + " " + d.Op(schema, "=") + " ANY (" + query + ")"
}
