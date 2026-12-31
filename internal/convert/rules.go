package convert

import (
	"slices"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Rule is one thing a check asks of a column's values.
type Rule struct {
	Column string
	// Op is IN, IS NOT NULL, or a comparison: =, <>, <, <=, >, >=.
	Op string
	// Length is a rule of how long the column's text is, not of the text.
	Length bool
	// Values are the literals the column is compared with, or in a list of.
	Values []string
	// Other is the column it is compared with, in place of a value.
	Other string
}

// Rules reads a check's condition, as an engine's catalog holds it, as rules that must all hold. It is false where
// any part of the condition is not one.
func Rules(e dbselectv1.Engine, condition string, columns []string) ([]Rule, bool) {
	if e == dbselectv1.Engine_ENGINE_MYSQL {
		condition = checkEscapes.Replace(condition)
	}
	root := parse(condition, columns, e == dbselectv1.Engine_ENGINE_MYSQL || e == dbselectv1.Engine_ENGINE_MARIADB)
	if root == nil {
		return nil, false
	}
	return rulesOf(root)
}

var swapped = map[string]string{"=": "=", "<>": "<>", "<": ">", "<=": ">=", ">": "<", ">=": "<="}

func rulesOf(e *expr) ([]Rule, bool) {
	switch e.op {
	case opAnd:
		left, ok := rulesOf(e.args[0])
		right, also := rulesOf(e.args[1])
		return append(left, right...), ok && also
	case opOr:
		return eitherOf(e)
	case opIsNotNull:
		if e.args[0].op == opColumn {
			return []Rule{{Column: e.args[0].text, Op: "IS NOT NULL"}}, true
		}
	case opColumn:
		return []Rule{{Column: e.text, Op: "IN", Values: []string{"true"}}}, true
	case opNot:
		if inner := e.args[0]; inner.op == opIsNull && inner.args[0].op == opColumn {
			return []Rule{{Column: inner.args[0].text, Op: "IS NOT NULL"}}, true
		}
	case opIn:
		rule, ok := subject(e.args[0])
		rule.Op = "IN"
		for _, v := range e.args[1:] {
			ok = ok && literal(v)
			rule.Values = append(rule.Values, v.text)
		}
		return []Rule{rule}, ok
	case opBetween:
		low, ok := subject(e.args[0])
		if !ok || !literal(e.args[1]) || !literal(e.args[2]) {
			return nil, false
		}
		high := low
		low.Op, low.Values = ">=", []string{e.args[1].text}
		high.Op, high.Values = "<=", []string{e.args[2].text}
		return []Rule{low, high}, true
	case opInfix:
		op, compares := swapped[e.text]
		if !compares {
			break
		}
		left, right := e.args[0], e.args[1]
		rule, ok := subject(left)
		switch {
		case ok && literal(right):
			rule.Op, rule.Values = e.text, []string{right.text}
			return []Rule{rule}, true
		case ok && !rule.Length && right.op == opColumn:
			rule.Op, rule.Other = e.text, right.text
			return []Rule{rule}, true
		}
		if rule, ok = subject(right); ok && literal(left) {
			rule.Op, rule.Values = op, []string{left.text}
			return []Rule{rule}, true
		}
	}
	return nil, false
}

// eitherOf reads an OR that is a rule all the same: a list written out, as SQL Server keeps an IN, or a rule that a
// NULL need not keep.
func eitherOf(e *expr) ([]Rule, bool) {
	for i, side := range e.args {
		if side.op != opIsNull || side.args[0].op != opColumn {
			continue
		}
		rules, ok := rulesOf(e.args[1-i])
		if ok && !slices.ContainsFunc(rules, func(r Rule) bool { return r.Column != side.args[0].text }) {
			return rules, true
		}
		return nil, false
	}
	var out Rule
	for i, side := range e.args {
		rules, ok := rulesOf(side)
		if !ok || len(rules) != 1 || rules[0].Other != "" || rules[0].Op != "=" && rules[0].Op != "IN" {
			return nil, false
		}
		r := rules[0]
		if i > 0 && (r.Column != out.Column || r.Length != out.Length) {
			return nil, false
		}
		out = Rule{Column: r.Column, Length: r.Length, Op: "IN", Values: append(out.Values, r.Values...)}
	}
	return []Rule{out}, true
}

func subject(e *expr) (Rule, bool) {
	switch {
	case e.op == opColumn:
		return Rule{Column: e.text}, true
	case e.op == opLength && e.args[0].op == opColumn:
		return Rule{Column: e.args[0].text, Length: true}, true
	}
	return Rule{}, false
}

func literal(e *expr) bool { return e.op == opText || e.op == opNumber || e.op == opBool }
