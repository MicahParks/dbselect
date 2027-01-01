package engine

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// ConditionKind is how a condition narrows the rows of the table it is on.
type ConditionKind int

const (
	// ConditionOther is one that no ordered index on a column serves, as an OR or a pattern.
	ConditionOther ConditionKind = iota
	// ConditionEqual finds the rows of one value, ConditionIn of several, and ConditionNull of none.
	ConditionEqual
	ConditionIn
	ConditionNull
	// ConditionRange finds the rows on one side of a value, or between two.
	ConditionRange
)

// Condition is one of the conditions a plan's filter joins by AND.
type Condition struct {
	Kind ConditionKind
	// Column is the table's own, empty for ConditionOther.
	Column string
	// As is the type the column is converted to before it is compared, and Function what is called on it.
	As, Function string
	// Collated is a comparison by a collation the condition names.
	Collated bool
	// Value is what the column is compared with, and Values how many a ConditionIn lists, zero where that is not told.
	Value  ConditionValue
	Values int
	// Unseen is a comparison with a parameter, whose value the plan does not show.
	Unseen bool
}

// ConditionValue is what a column is compared with. At most one of its fields is set: none is a parameter, or anything
// else that is one value for the whole scan.
type ConditionValue struct {
	// Number and Text are a literal's kind.
	Number, Text bool
	// Table and Column are another table's column, the table as the plan names it.
	Table, Column string
}

// ConditionText is how an engine writes the conditions of its plans.
type ConditionText struct {
	Syntax sqlsplit.Syntax
	// Fold compares names without regard to case, as MySQL's.
	Fold bool
	// Bare is the table that a column written alone is of, empty where the engine always names it.
	Bare string
}

var errCondition = errors.New("the plan's condition could not be read for certain")

// Conditions reads a filter as the server writes it in its plan, for the table that the plan names so. It is strict: a
// condition it does not know whole is ConditionOther, and a text it cannot divide is an error, never a guess.
func (t ConditionText) Conditions(text, table string) ([]Condition, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	p := &conditionParser{text: t, tokens: sqlsplit.Tokens(text, t.Syntax)}
	root, err := p.expression(0)
	if err != nil {
		return nil, err
	}
	if p.at < len(p.tokens) {
		return nil, errCondition
	}
	var out []Condition
	for _, n := range conjuncts(root) {
		out = append(out, t.condition(n, table))
	}
	return out, nil
}

// SortColumns reads a plan's sort key, a column a part: each column and the words after it, in upper case. A part that
// is anything but a column of the table ends the list with false.
func (t ConditionText) SortColumns(keys []string, table string) ([]IndexPart, bool) {
	var out []IndexPart
	for _, key := range keys {
		p := &conditionParser{text: t, tokens: sqlsplit.Tokens(key, t.Syntax)}
		n, err := p.operand()
		if err != nil || n.kind != nodeColumn || !t.same(n.table, table) {
			return nil, false
		}
		var words []string
		for _, w := range p.tokens[p.at:] {
			if w.Kind != sqlsplit.Word || !slices.Contains([]string{"ASC", "DESC", "NULLS", "FIRST", "LAST"}, strings.ToUpper(w.Text)) {
				return nil, false
			}
			words = append(words, strings.ToUpper(w.Text))
		}
		order := strings.Join(words, " ")
		out = append(out, IndexPart{Column: n.column, Order: strings.TrimSpace(strings.TrimPrefix(order, "ASC"))})
	}
	return out, len(out) > 0
}

func (t ConditionText) same(a, b string) bool {
	return a == b || t.Fold && strings.EqualFold(a, b)
}

type nodeKind int

const (
	// nodeOpaque is a part whose columns are not known.
	nodeOpaque nodeKind = iota
	nodeColumn
	nodeValue
	nodeCall
	nodeCast
	nodeCollate
	nodeList
	// nodeSelect is a subquery, its args the columns it names.
	nodeSelect
	nodeAnd
	nodeOr
	nodeNot
	nodeCompare
	nodeIs
	nodeIn
	nodeBetween
	nodeOperator
)

type conditionNode struct {
	kind nodeKind
	// table and column are a nodeColumn's, and word an operator's, a call's, or a type's own.
	table, column string
	word          string
	number, text  bool
	// parameter is a nodeValue the plan does not show.
	parameter bool
	args      []*conditionNode
}

// unseen reports a part that holds a parameter.
func (n *conditionNode) unseen() bool {
	return n.parameter || slices.ContainsFunc(n.args, (*conditionNode).unseen)
}

// mixed reports an IN whose list holds both numbers and texts, which are not compared as either.
func (n *conditionNode) mixed() bool {
	number, text := false, false
	for _, a := range n.args[1:] {
		v := comparedWith(a)
		number, text = number || v.Number, text || v.Text
	}
	return number && text
}

// conjuncts are the conditions an AND joins, however deep.
func conjuncts(n *conditionNode) []*conditionNode {
	if n.kind != nodeAnd {
		return []*conditionNode{n}
	}
	return slices.Concat(conjuncts(n.args[0]), conjuncts(n.args[1]))
}

// touches reports a part that reads the table, or may.
func (t ConditionText) touches(n *conditionNode, table string) bool {
	switch n.kind {
	case nodeOpaque:
		return true
	case nodeColumn:
		return t.same(n.table, table)
	}
	return slices.ContainsFunc(n.args, func(a *conditionNode) bool { return t.touches(a, table) })
}

// flipped is each comparison with its sides changed over.
var flipped = map[string]string{"=": "=", "<": ">", "<=": ">=", ">": "<", ">=": "<=", "<=>": "<=>"}

func (t ConditionText) condition(n *conditionNode, table string) Condition {
	switch n.kind {
	case nodeColumn:
		// A column that is a condition by itself is a boolean.
		if t.same(n.table, table) {
			return Condition{Kind: ConditionEqual, Column: n.column}
		}
	case nodeNot:
		if a := n.args[0]; a.kind == nodeColumn && t.same(a.table, table) {
			return Condition{Kind: ConditionEqual, Column: a.column}
		}
	case nodeOr:
		return t.either(n, table)
	case nodeCompare:
		if _, ok := flipped[n.word]; !ok {
			break
		}
		for i, side := range n.args {
			other := n.args[1-i]
			if t.touches(other, table) {
				continue
			}
			if c, ok := t.compared(side, table); ok {
				c.Kind = ConditionRange
				if n.word == "=" || n.word == "<=>" {
					c.Kind = ConditionEqual
				}
				c.Value, c.Unseen = comparedWith(other), other.unseen()
				c.Collated = c.Collated || other.kind == nodeCollate
				return c
			}
		}
	case nodeBetween:
		if t.touches(n.args[1], table) || t.touches(n.args[2], table) {
			break
		}
		if c, ok := t.compared(n.args[0], table); ok {
			c.Kind, c.Value, c.Unseen = ConditionRange, comparedWith(n.args[1]), n.args[1].unseen() || n.args[2].unseen()
			return c
		}
	case nodeIn:
		if slices.ContainsFunc(n.args[1:], func(a *conditionNode) bool { return a.kind == nodeSelect || t.touches(a, table) }) || n.mixed() {
			break
		}
		if c, ok := t.compared(n.args[0], table); ok {
			c.Kind, c.Values = ConditionIn, len(n.args)-1
			c.Value, c.Unseen = comparedWith(n.args[1]), slices.ContainsFunc(n.args[1:], (*conditionNode).unseen)
			if n.word == "ANY" {
				c.Values = 0
			}
			return c
		}
	case nodeIs:
		if c, ok := t.compared(n.args[0], table); ok && n.word == "NULL" {
			c.Kind = ConditionNull
			return c
		}
	}
	return Condition{}
}

// either reads an OR that compares one column with a value on each side, which is how a list of values may be written.
func (t ConditionText) either(n *conditionNode, table string) Condition {
	if n.word != "OR" {
		return Condition{}
	}
	a, b := t.condition(n.args[0], table), t.condition(n.args[1], table)
	values := func(c *Condition) bool {
		if c.Kind == ConditionEqual && c.Value.Table == "" {
			c.Kind, c.Values = ConditionIn, 1
		}
		return c.Kind == ConditionIn && c.Values > 0
	}
	if !values(&a) || !values(&b) || a.Column != b.Column || a.As != b.As || a.Function != b.Function || a.Collated != b.Collated || a.Value != b.Value {
		return Condition{}
	}
	a.Values, a.Unseen = a.Values+b.Values, a.Unseen || b.Unseen
	return a
}

// compared reads a side of a comparison that is the table's column, alone or in one conversion, collation, or call.
func (t ConditionText) compared(n *conditionNode, table string) (Condition, bool) {
	var c Condition
	for {
		switch n.kind {
		case nodeColumn:
			if !t.same(n.table, table) {
				return Condition{}, false
			}
			c.Column = n.column
			return c, true
		case nodeCollate:
			c.Collated = true
			n = n.args[0]
		case nodeCast:
			if c.As != "" || c.Function != "" {
				return Condition{}, false
			}
			c.As, n = n.word, n.args[0]
		case nodeCall:
			if n.word == "nlssort" && len(n.args) == 2 {
				// How Oracle compares by another collation.
				c.Collated, n = true, n.args[0]
				continue
			}
			if c.Function != "" || len(n.args) != 1 || n.word == "" {
				return Condition{}, false
			}
			c.Function, n = n.word, n.args[0]
		default:
			return Condition{}, false
		}
	}
}

func comparedWith(n *conditionNode) ConditionValue {
	for n.kind == nodeCast || n.kind == nodeCollate || n.kind == nodeCall && strings.HasPrefix(n.word, "<") && len(n.args) == 1 {
		n = n.args[0]
	}
	switch n.kind {
	case nodeColumn:
		return ConditionValue{Table: n.table, Column: n.column}
	case nodeValue:
		return ConditionValue{Number: n.number, Text: n.text}
	}
	return ConditionValue{}
}

// conditionParser reads an expression by the strength of its operators, which every engine here shares where its plan
// leaves the parentheses out.
type conditionParser struct {
	text   ConditionText
	tokens []sqlsplit.Token
	at     int
}

const (
	bindOr = iota + 1
	bindXor
	bindAnd
	bindNot
	bindCompare
	bindOperator
	bindSum
	bindProduct
)

func (p *conditionParser) peek(by int) sqlsplit.Token {
	if p.at+by < len(p.tokens) {
		return p.tokens[p.at+by]
	}
	return sqlsplit.Token{Kind: -1}
}

// word is the bare word at, in upper case, empty where there is none.
func (p *conditionParser) word(by int) string {
	if t := p.peek(by); t.Kind == sqlsplit.Word {
		return strings.ToUpper(t.Text)
	}
	return ""
}

func (p *conditionParser) mark(text string) bool {
	if t := p.peek(0); t.Kind == sqlsplit.Mark && t.Text == text {
		p.at++
		return true
	}
	return false
}

func (p *conditionParser) take(words ...string) bool {
	for i, w := range words {
		if p.word(i) != w {
			return false
		}
	}
	p.at += len(words)
	return true
}

// operator is the operator at, as many characters as stand together, and how many tokens it is. One of several
// characters does not end in a sign unless it holds a character that only an operator of an extension has.
func (p *conditionParser) operator() (string, int) {
	var op strings.Builder
	n := 0
	for ; ; n++ {
		t := p.peek(n)
		if t.Kind != sqlsplit.Mark || !strings.Contains("+-*/<>=~!@#%^&|?", t.Text) || n > 0 && p.tokens[p.at+n-1].End != t.Offset {
			break
		}
		op.WriteString(t.Text)
	}
	text := op.String()
	for len(text) > 1 && strings.ContainsAny(text[len(text)-1:], "+-") && !strings.ContainsAny(text, "~!@#%^&|?") {
		text, n = text[:len(text)-1], n-1
	}
	return text, n
}

func (p *conditionParser) expression(least int) (*conditionNode, error) {
	left, err := p.prefix()
	if err != nil {
		return nil, err
	}
	for {
		next, err := p.infix(left, least)
		if err != nil {
			return nil, err
		}
		if next == nil {
			return left, nil
		}
		left = next
	}
}

func (p *conditionParser) prefix() (*conditionNode, error) {
	if p.take("NOT") {
		n, err := p.expression(bindNot)
		if err != nil {
			return nil, err
		}
		return &conditionNode{kind: nodeNot, args: []*conditionNode{n}}, nil
	}
	return p.operand()
}

// infix reads what follows left and binds at least so strongly, nil where nothing does.
func (p *conditionParser) infix(left *conditionNode, least int) (*conditionNode, error) {
	binary := func(kind nodeKind, word string, tokens, bind int) (*conditionNode, error) {
		if bind <= least {
			return nil, nil
		}
		p.at += tokens
		right, err := p.expression(bind)
		if err != nil {
			return nil, err
		}
		return &conditionNode{kind: kind, word: word, args: []*conditionNode{left, right}}, nil
	}
	if op, n := p.operator(); n > 0 {
		switch op {
		case "=", "<", "<=", ">", ">=", "<=>", "<>", "!=":
			// A comparison with every value of an array is one that no index serves.
			if p.word(n) == "ALL" {
				return binary(nodeOperator, op, n, bindCompare)
			}
			if op == "=" && bindCompare > least {
				if set, err := p.anyOf(left, n); set != nil || err != nil {
					return set, err
				}
			}
			return binary(nodeCompare, op, n, bindCompare)
		case "+", "-":
			return binary(nodeOperator, op, n, bindSum)
		case "*", "/", "%":
			return binary(nodeOperator, op, n, bindProduct)
		}
		return binary(nodeOperator, op, n, bindOperator)
	}
	switch w := p.word(0); w {
	case "AND":
		return binary(nodeAnd, w, 1, bindAnd)
	case "OR":
		return binary(nodeOr, w, 1, bindOr)
	case "XOR":
		return binary(nodeOr, w, 1, bindXor)
	case "DIV", "MOD":
		return binary(nodeOperator, w, 1, bindProduct)
	case "LIKE", "RLIKE", "REGEXP", "LIKEC", "LIKE2", "LIKE4":
		n, err := binary(nodeOperator, w, 1, bindCompare)
		if n != nil && p.take("ESCAPE") {
			_, err = p.operand()
		}
		return n, err
	case "IS", "IN", "BETWEEN", "NOT":
		if bindCompare <= least {
			return nil, nil
		}
		p.at++
		return p.predicate(left, w)
	}
	return nil, nil
}

// anyOf reads = ANY (array), PostgreSQL's IN, whose operator is n tokens, nil where it is none.
func (p *conditionParser) anyOf(left *conditionNode, n int) (*conditionNode, error) {
	if p.word(n) != "ANY" {
		return nil, nil
	}
	p.at += n + 1
	set, err := p.operand()
	if err != nil {
		return nil, err
	}
	if set.kind == nodeList {
		return &conditionNode{kind: nodeIn, args: append([]*conditionNode{left}, set.args...)}, nil
	}
	return &conditionNode{kind: nodeIn, word: "ANY", args: []*conditionNode{left, set}}, nil
}

// predicate reads the rest of an IS, an IN, a BETWEEN, or the NOT of one.
func (p *conditionParser) predicate(left *conditionNode, word string) (*conditionNode, error) {
	switch word {
	case "NOT":
		inner := p.word(0)
		if !slices.Contains([]string{"IN", "BETWEEN", "LIKE", "RLIKE", "REGEXP"}, inner) {
			return nil, errCondition
		}
		n, err := p.infix(left, bindNot)
		if err != nil || n == nil {
			return nil, errCondition
		}
		return &conditionNode{kind: nodeNot, args: []*conditionNode{n}}, nil
	case "IS":
		not := p.take("NOT")
		what := p.word(0)
		if p.at++; !slices.Contains([]string{"NULL", "TRUE", "FALSE", "UNKNOWN"}, what) {
			return nil, errCondition
		}
		n := &conditionNode{kind: nodeIs, word: what, args: []*conditionNode{left}}
		if not {
			n = &conditionNode{kind: nodeNot, args: []*conditionNode{n}}
		}
		return n, nil
	case "IN":
		if t := p.peek(0); t.Text != "(" {
			return nil, errCondition
		}
		set, err := p.operand()
		if err != nil {
			return nil, err
		}
		args := []*conditionNode{left}
		if set.kind == nodeList {
			args = append(args, set.args...)
		} else {
			args = append(args, set)
		}
		return &conditionNode{kind: nodeIn, word: word, args: args}, nil
	}
	low, err := p.expression(bindCompare)
	if err != nil {
		return nil, err
	}
	if !p.take("AND") {
		return nil, errCondition
	}
	high, err := p.expression(bindCompare)
	if err != nil {
		return nil, err
	}
	return &conditionNode{kind: nodeBetween, args: []*conditionNode{left, low, high}}, nil
}

// operand reads one value with what follows it closely: a conversion, a collation, a subscript, a field.
func (p *conditionParser) operand() (*conditionNode, error) {
	n, err := p.primary()
	if err != nil {
		return nil, err
	}
	for {
		switch t := p.peek(0); {
		case t.Kind == sqlsplit.Mark && t.Text == ":" && p.peek(1).Text == ":":
			p.at += 2
			name, err := p.typeName()
			if err != nil {
				return nil, err
			}
			n = &conditionNode{kind: nodeCast, word: name, args: []*conditionNode{n}}
		case p.word(0) == "COLLATE":
			p.at++
			if _, err := p.name(); err != nil {
				return nil, err
			}
			n = &conditionNode{kind: nodeCollate, args: []*conditionNode{n}}
		case t.Kind == sqlsplit.Mark && t.Text == "(" && p.peek(1).Text == "+" && p.peek(2).Text == ")":
			// Oracle's (+) says which side of an outer join may be missing, as the join itself does.
			p.at += 3
		case t.Kind == sqlsplit.Mark && (t.Text == "[" || t.Text == "."):
			// A subscript or a field of a row, which no index on the column serves.
			if t.Text == "[" {
				err = p.skip()
			} else {
				p.at++
				_, err = p.name()
			}
			if err != nil {
				return nil, err
			}
			n = &conditionNode{kind: nodeCall, args: []*conditionNode{n}}
		default:
			return n, nil
		}
	}
}

var closes = map[string]string{"(": ")", "[": "]"}

// skip passes over a bracketed part whole.
func (p *conditionParser) skip() error {
	open := p.peek(0).Text
	depth := 0
	for ; p.at < len(p.tokens); p.at++ {
		if t := p.tokens[p.at]; t.Kind == sqlsplit.Mark {
			switch t.Text {
			case open:
				depth++
			case closes[open]:
				if depth--; depth == 0 {
					p.at++
					return nil
				}
			}
		}
	}
	return errCondition
}

func (p *conditionParser) primary() (*conditionNode, error) {
	t := p.peek(0)
	switch t.Kind {
	case sqlsplit.Literal:
		p.at++
		// A number in hexadecimal is a string of bytes.
		quoted := strings.ContainsAny(t.Text, `'"`) || strings.HasPrefix(t.Text, "$") || p.text.Fold && strings.HasPrefix(strings.ToLower(t.Text), "0x")
		// A number's fraction and exponent are tokens of their own.
		for !quoted {
			next := p.peek(0)
			end := p.tokens[p.at-1]
			if next.Offset != end.End || next.Text != "." && next.Kind != sqlsplit.Literal {
				break
			}
			p.at++
		}
		return &conditionNode{kind: nodeValue, number: !quoted, text: quoted}, nil
	case sqlsplit.Mark:
		return p.marked(t)
	case sqlsplit.Quoted:
		return p.column()
	case sqlsplit.Word:
		return p.worded()
	}
	return nil, errCondition
}

func (p *conditionParser) marked(t sqlsplit.Token) (*conditionNode, error) {
	switch t.Text {
	case "(":
		return p.group()
	case "$", ":":
		// A parameter: $1, or :B1.
		if next := p.peek(1); next.Offset == t.End && (next.Kind == sqlsplit.Literal || next.Kind == sqlsplit.Word || next.Kind == sqlsplit.Quoted) {
			p.at += 2
			return &conditionNode{kind: nodeValue, parameter: true}, nil
		}
	case "?":
		p.at++
		return &conditionNode{kind: nodeValue, parameter: true}, nil
	case "-", "+":
		p.at++
		n, err := p.operand()
		if err != nil {
			return nil, err
		}
		if n.kind == nodeValue {
			return n, nil
		}
		return &conditionNode{kind: nodeOperator, word: t.Text, args: []*conditionNode{n}}, nil
	case "<":
		// MySQL's marks of how it evaluates a part: <cache>(…).
		if p.peek(1).Kind == sqlsplit.Word && p.peek(2).Text == ">" && p.peek(3).Text == "(" {
			word := "<" + strings.ToLower(p.peek(1).Text) + ">"
			p.at += 3
			return p.call(word)
		}
	}
	return nil, errCondition
}

// group reads what a pair of parentheses holds: an expression, a list, or a part of the plan, named in words.
func (p *conditionParser) group() (*conditionNode, error) {
	from := p.at
	p.at++
	if p.word(0) == "INITPLAN" {
		// PostgreSQL's subquery that ran once, before the scan.
		p.at = from
		return &conditionNode{kind: nodeValue, parameter: true}, p.skip()
	}
	if p.word(0) == "SELECT" {
		p.at = from
		return p.selected()
	}
	args, err := p.list(")")
	if err != nil {
		p.at = from
		return &conditionNode{kind: nodeOpaque}, p.skip()
	}
	if len(args) == 1 {
		return args[0], nil
	}
	return &conditionNode{kind: nodeList, args: args}, nil
}

// selected passes over a subquery, keeping the columns it names: one that names none of the scan's table is one value.
func (p *conditionParser) selected() (*conditionNode, error) {
	from := p.at
	if err := p.skip(); err != nil {
		return nil, err
	}
	n := &conditionNode{kind: nodeSelect, parameter: true}
	var parts []string
	for i, t := range p.tokens[from:p.at] {
		if t.Kind == sqlsplit.Mark && t.Text == ":" && oracleOuter(p.tokens[from+i+1]) {
			n.args = append(n.args, &conditionNode{kind: nodeOpaque})
		}
		if t.Kind != sqlsplit.Word && t.Kind != sqlsplit.Quoted {
			continue
		}
		parts = append(parts, t.Name(p.text.Syntax).Text)
		if next := p.tokens[from+i+1]; next.Kind == sqlsplit.Mark && next.Text == "." {
			continue
		}
		if len(parts) > 1 {
			n.args = append(n.args, &conditionNode{kind: nodeColumn, table: parts[len(parts)-2], column: parts[len(parts)-1]})
		}
		parts = nil
	}
	return n, nil
}

// oracleOuter reports what follows the colon of :B1, which is how Oracle writes a column of the query around a subquery.
func oracleOuter(t sqlsplit.Token) bool {
	return t.Kind == sqlsplit.Word && len(t.Text) > 1 && t.Text[0] == 'B' && strings.Trim(t.Text[1:], "0123456789") == ""
}

// list reads expressions between commas to the bracket that closes them.
func (p *conditionParser) list(closing string) ([]*conditionNode, error) {
	var out []*conditionNode
	if p.mark(closing) {
		return out, nil
	}
	for {
		n, err := p.expression(0)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
		if p.mark(closing) {
			return out, nil
		}
		if !p.mark(",") {
			return nil, errCondition
		}
	}
}

// call reads a function's arguments: those it cannot read leave it opaque.
func (p *conditionParser) call(name string) (*conditionNode, error) {
	from := p.at
	if name == "<cache>" {
		// What MySQL works out once, before the scan.
		return &conditionNode{kind: nodeValue}, p.skip()
	}
	p.at++
	if name == "cast" {
		if n := p.cast(); n != nil {
			return n, nil
		}
		p.at = from + 1
	}
	args, err := p.list(")")
	if err != nil {
		p.at = from
		return &conditionNode{kind: nodeOpaque}, p.skip()
	}
	return &conditionNode{kind: nodeCall, word: name, args: args}, nil
}

// cast reads what stands between the parentheses of CAST(… AS type), nil where it is anything else.
func (p *conditionParser) cast() *conditionNode {
	n, err := p.expression(0)
	if err != nil || !p.take("AS") {
		return nil
	}
	from := p.peek(0).Offset
	for p.at < len(p.tokens) && !p.mark(")") {
		if p.peek(0).Text != "(" {
			p.at++
		} else if p.skip() != nil {
			return nil
		}
	}
	return &conditionNode{kind: nodeCast, word: p.between(from, p.tokens[p.at-1].Offset), args: []*conditionNode{n}}
}

func (p *conditionParser) worded() (*conditionNode, error) {
	w := p.word(0)
	next := p.peek(1)
	switch {
	case w == "CASE":
		return p.cased()
	case w == "ARRAY" && next.Text == "[":
		p.at += 2
		args, err := p.list("]")
		return &conditionNode{kind: nodeList, args: args}, err
	case w == "NULL", w == "TRUE", w == "FALSE":
		p.at++
		return &conditionNode{kind: nodeValue, number: w != "NULL" && p.text.Fold}, nil
	case next.Kind == sqlsplit.Literal && strings.HasPrefix(next.Text, "'"):
		// A typed literal: DATE'2026-01-01'.
		p.at += 2
		return &conditionNode{kind: nodeValue, text: true}, nil
	case w == "SYSDATE", w == "SYSTIMESTAMP", w == "CURRENT_DATE", w == "CURRENT_TIMESTAMP", w == "LOCALTIMESTAMP":
		if next.Text != "." {
			if p.at++; p.peek(0).Text == "(" {
				return &conditionNode{kind: nodeValue}, p.skip()
			}
			return &conditionNode{kind: nodeValue}, nil
		}
	}
	return p.column()
}

// cased passes over a CASE to its END.
func (p *conditionParser) cased() (*conditionNode, error) {
	for depth := 0; p.at < len(p.tokens); {
		w := p.word(0)
		p.at++
		if w == "CASE" {
			depth++
		}
		if w == "END" {
			if depth--; depth == 0 {
				return &conditionNode{kind: nodeOpaque}, nil
			}
		}
	}
	return nil, errCondition
}

func (p *conditionParser) name() (string, error) {
	t := p.peek(0)
	if t.Kind != sqlsplit.Word && t.Kind != sqlsplit.Quoted {
		return "", errCondition
	}
	p.at++
	return t.Name(p.text.Syntax).Text, nil
}

// column reads a name, its table before it, or the call it begins.
func (p *conditionParser) column() (*conditionNode, error) {
	var parts []string
	for {
		part, err := p.name()
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
		if t := p.peek(0); t.Kind != sqlsplit.Mark || t.Text != "." {
			break
		}
		p.at++
	}
	if t := p.peek(0); t.Kind == sqlsplit.Mark && t.Text == "(" && (p.peek(1).Text != "+" || p.peek(2).Text != ")") {
		return p.call(strings.ToLower(parts[len(parts)-1]))
	}
	switch {
	case len(parts) > 1:
		return &conditionNode{kind: nodeColumn, table: parts[len(parts)-2], column: parts[len(parts)-1]}, nil
	case p.text.Bare != "":
		return &conditionNode{kind: nodeColumn, table: p.text.Bare, column: parts[0]}, nil
	}
	// A name alone may be anything.
	return &conditionNode{kind: nodeOpaque}, nil
}

// typeTail go on a type's name of several words.
var typeTail = []string{"VARYING", "PRECISION", "WITHOUT", "WITH", "TIME", "ZONE"}

// typeName reads a type as format_type writes it.
func (p *conditionParser) typeName() (string, error) {
	from := p.peek(0).Offset
	if _, err := p.name(); err != nil {
		return "", err
	}
	for p.mark(".") {
		if _, err := p.name(); err != nil {
			return "", err
		}
	}
	for {
		switch t := p.peek(0); {
		case slices.Contains(typeTail, p.word(0)):
			p.at++
			continue
		case t.Text == "(" || t.Text == "[":
			if err := p.skip(); err != nil {
				return "", err
			}
			continue
		}
		break
	}
	return p.between(from, p.tokens[p.at-1].End), nil
}

// between is the text of the tokens from one offset to another, a space wherever the text has one.
func (p *conditionParser) between(from, to int) string {
	var out strings.Builder
	last := from
	for _, t := range p.tokens {
		if t.Offset < from || t.End > to {
			continue
		}
		if t.Offset > last {
			out.WriteByte(' ')
		}
		out.WriteString(t.Text)
		last = t.End
	}
	return strings.TrimFunc(out.String(), unicode.IsSpace)
}
