package engine

import (
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Loose is a column that the text a result shows of a value, bound as it is, does not find or does not write, or may
// find another value by. Each part is nil where the text does as it is.
type Loose struct {
	// Find is the text a filter or a key compares in place of the one shown.
	Find func(shown string) string
	// Equal renders the column equal to a parameter that holds text, or nothing where = does. Shown is how a statement
	// shown to the customer has it, Equal's where nil.
	Equal, Shown func(column, param, text string) string
	// Bytewise renders the column or a text it is compared with as they compare and sort by their bytes, in a session
	// that does so by a language's rules, as Oracle's may: a key and the order that breaks a page's ties go by them too.
	Bytewise func(expr string) string
	// Value renders a parameter that holds text, written to the column, and Literal that text in a statement shown to the
	// customer, or nothing where it is shown as any text is.
	Value   func(param, text string) string
	Literal func(text string) string
	// Empty writes an empty value to the column, for a type that keeps one and a server that takes a parameter of it as
	// NULL.
	Empty string
	// Long is the most bytes of text that a parameter in a statement of several rows holds as it is, 0 for any.
	Long int
	// Whole renders a parameter as the column's type, for a statement of several rows, one of which holds an empty value,
	// a longer one, or one that Value renders as more than its parameter: a UNION takes one type.
	Whole func(param string) string
	// Text renders the column as text in place of Dialect.Text.
	Text func(expr string) string
	// By is what = compares it by.
	By Compared
}

// empty reports an empty value of a column that does not take it as a parameter.
func (d Dialect) empty(column string, c *dbselectv1.Cell) bool {
	if d.loose[column].Empty == "" || c == nil || c.GetIsNull() {
		return false
	}
	text := c.GetText()
	if _, ok := d.bytes[column]; ok {
		text = strings.TrimPrefix(text, `\x`)
	}
	return text == ""
}

// WithLoose is d for a relation whose loose columns are those named.
func (d Dialect) WithLoose(columns map[string]Loose) Dialect {
	d.loose = columns
	return d
}

// Bare is d as the statements shown to the customer have it: each operator by its sign alone.
func (d Dialect) Bare() Dialect {
	d.Builtin = ""
	return d
}

// equal renders column, whose quoted name is name, equal to one of params, which hold texts and are rendered by sought.
// It names them in their order, by which a server that numbers no parameter binds them.
func (d Dialect) equal(column, name string, params, texts []string) string {
	var plain, conds []string
	loose := d.loose[column]
	equal := loose.Equal
	if d.bare() && loose.Shown != nil {
		equal = loose.Shown
	}
	flush := func() {
		switch len(plain) {
		case 0:
		case 1:
			conds = append(conds, d.Equals(name, loose.By, plain[0]))
		default:
			conds = append(conds, d.OneOf(name, loose.By, plain, nil))
		}
		plain = nil
	}
	for i, p := range params {
		cond := ""
		if equal != nil {
			cond = equal(name, p, texts[i])
		}
		if cond == "" {
			plain = append(plain, p)
			continue
		}
		flush()
		conds = append(conds, cond)
	}
	flush()
	if len(conds) == 1 {
		return conds[0]
	}
	return "(" + strings.Join(conds, " OR ") + ")"
}

// alone reports whether what a key's text finds in column is shown by that text, and nothing else is.
func (d Dialect) alone(column, text string) bool {
	equal := d.loose[column].Equal
	return equal == nil || equal(d.Quote(column), d.Param(1), text) == ""
}

// sought is a parameter compared with column: as value renders one, but for a loose column's, which Equal compares.
func (d Dialect) sought(column, param string) string {
	if d.loose[column].Value == nil {
		param = d.value(column, param, "")
	}
	return d.bytewise(column, param)
}

// text renders column as text, to match it against a pattern.
func (d Dialect) text(column string) string {
	if text := d.loose[column].Text; text != nil {
		return text(d.Quote(column))
	}
	return d.Text(d.Quote(column))
}

// bytewise is expr, of column's type, as it compares and sorts by its bytes.
func (d Dialect) bytewise(column, expr string) string {
	if bytewise := d.loose[column].Bytewise; bytewise != nil {
		return bytewise(expr)
	}
	return expr
}

// looked is a key's cell with the text its column is compared with.
func (d Dialect) looked(column string, c *dbselectv1.Cell) *dbselectv1.Cell {
	if find := d.loose[column].Find; find != nil && c != nil && !c.GetIsNull() {
		return CellOf([]byte(find(c.GetText())))
	}
	return c
}
