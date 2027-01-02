// Package trinotype reads the names of Trino's types.
package trinotype

import (
	"slices"
	"strings"
)

// Type is a Trino type as its name spells it: timestamp(6) with time zone, array(row(x integer, y varchar)).
type Type struct {
	// Base is the type without its parameters, in lower case: timestamp with time zone, decimal, array, row.
	Base string
	// Params are a scalar's parameters: a precision, a length, a decimal's precision and scale.
	Params []string
	// Args are an array's element, a map's key and value, and a row's fields; Names, the fields' names, each
	// empty for a field without one.
	Args  []*Type
	Names []string
}

// Parse reads a type's name, as Trino's catalog writes it or as its driver does.
func Parse(name string) *Type {
	name = strings.TrimSpace(name)
	open := strings.IndexByte(name, '(')
	if open < 0 {
		return &Type{Base: strings.ToLower(name)}
	}
	end := closing(name, open)
	if end < 0 {
		return &Type{Base: strings.ToLower(name)}
	}
	head, inner, tail := strings.ToLower(strings.TrimSpace(name[:open])), name[open+1:end], strings.ToLower(name[end+1:])
	switch head {
	case "array":
		return &Type{Base: head, Args: []*Type{Parse(inner)}}
	case "map":
		t := &Type{Base: head}
		for _, part := range split(inner) {
			t.Args = append(t.Args, Parse(part))
		}
		return t
	case "row":
		t := &Type{Base: head}
		for _, part := range split(inner) {
			fieldName, fieldType := field(part)
			t.Names = append(t.Names, fieldName)
			t.Args = append(t.Args, Parse(fieldType))
		}
		return t
	}
	if strings.HasPrefix(head, "interval") {
		return &Type{Base: strings.ToLower(name)}
	}
	t := &Type{Base: head + tail}
	for _, part := range split(inner) {
		t.Params = append(t.Params, strings.TrimSpace(part))
	}
	return t
}

// closing is the index of the parenthesis that closes the one at open, or -1.
func closing(s string, open int) int {
	depth, quoted := 0, false
	for i := open; i < len(s); i++ {
		switch {
		case s[i] == '"':
			quoted = !quoted
		case quoted:
		case s[i] == '(':
			depth++
		case s[i] == ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// split divides a type's parameters at the commas outside parentheses and quoted names.
func split(s string) []string {
	var parts []string
	depth, quoted, start := 0, false, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			quoted = !quoted
		case quoted:
		case s[i] == '(':
			depth++
		case s[i] == ')':
			depth--
		case s[i] == ',' && depth == 0:
			parts = append(parts, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" || len(parts) > 0 {
		parts = append(parts, rest)
	}
	return parts
}

// continues are the words that follow a type's first and belong to it: timestamp with time zone, double precision.
var continues = []string{"with", "without", "to", "precision"}

// intervalFields are the words that follow interval in a type's name.
var intervalFields = []string{"year", "month", "day", "hour", "minute", "second"}

// field reads one of a row's fields: its name, quoted or bare, and its type; or its type alone.
func field(s string) (string, string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		var name strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] != '"' {
				name.WriteByte(s[i])
				continue
			}
			if i+1 < len(s) && s[i+1] == '"' {
				name.WriteByte('"')
				i++
				continue
			}
			return name.String(), strings.TrimSpace(s[i+1:])
		}
		return "", s
	}
	first, rest, found := strings.Cut(s, " ")
	if !found || strings.Contains(first, "(") {
		return "", s
	}
	next, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(rest)), " ")
	next, _, _ = strings.Cut(next, "(")
	if slices.Contains(continues, next) || (strings.EqualFold(first, "interval") && slices.Contains(intervalFields, next)) {
		return "", s
	}
	return first, strings.TrimSpace(rest)
}
