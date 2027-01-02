package mysql

import (
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// reading is what a view's text reads: a table or a view with the columns taken of it, a function, or a sequence. A
// function of the view's own database has no schema.
type reading struct {
	kind         dbselectv1.DependencyKind
	schema, name string
	columns      []sqlsplit.Name
}

// viewScope is one SELECT of a view's text: what its FROM names, each by its alias or its name. A subquery's
// result is there with no reading.
type viewScope struct {
	outer *viewScope
	from  map[string][]int
}

// viewReadings follows a view's text as both servers keep it: each table a FROM names in full, `schema`.`table`, and
// each column after its table in full, its table's name, or its alias, which is the nearest SELECT's that has it.
func viewReadings(text string) []reading {
	tokens := sqlsplit.Tokens(text, sqlsplit.MySQL)
	mark := func(i int, text string) bool {
		return i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Mark && tokens[i].Text == text
	}
	word := func(i int, words ...string) bool {
		return i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Word && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, tokens[i].Text) })
	}
	quoted := func(i int) bool { return i < len(tokens) && tokens[i].Kind == sqlsplit.Quoted }

	var out []reading
	add := func(kind dbselectv1.DependencyKind, schema, name string) int {
		for i, g := range out {
			if g.kind == kind && g.schema == schema && g.name == name {
				return i
			}
		}
		out = append(out, reading{kind: kind, schema: schema, name: name})
		return len(out) - 1
	}
	type column struct {
		scope *viewScope
		of    string
		name  sqlsplit.Name
	}
	var columns []column
	scope := &viewScope{from: map[string][]int{}}
	var open []*viewScope
	for i := 0; i < len(tokens); i++ {
		switch {
		case mark(i, "("):
			open = append(open, scope)
			continue
		case mark(i, ")"):
			if len(open) > 0 {
				scope, open = open[len(open)-1], open[:len(open)-1]
			}
			// A subquery in a FROM is followed by its alias alone.
			if quoted(i + 1) {
				i++
				scope.from[tokens[i].Name(sqlsplit.MySQL).Text] = nil
			}
			continue
		case word(i, "SELECT"):
			var outer *viewScope
			if len(open) > 0 {
				outer = open[len(open)-1]
			}
			scope = &viewScope{outer: outer, from: map[string][]int{}}
			continue
		case !quoted(i):
			continue
		}
		before := i - 1
		for mark(before, "(") {
			before--
		}
		chain := []sqlsplit.Name{tokens[i].Name(sqlsplit.MySQL)}
		for mark(i+1, ".") && quoted(i+2) {
			i += 2
			chain = append(chain, tokens[i].Name(sqlsplit.MySQL))
		}
		last := chain[len(chain)-1]
		switch {
		case word(before, "FROM", "JOIN", "STRAIGHT_JOIN"):
			var table []int
			if len(chain) == 2 {
				table = []int{add(kindTable, chain[0].Text, last.Text)}
			}
			if quoted(i + 1) {
				i++
				last = tokens[i].Name(sqlsplit.MySQL)
			}
			scope.from[last.Text] = append(scope.from[last.Text], table...)
		case mark(i+1, "(") && len(chain) <= 2:
			schema := ""
			if len(chain) == 2 {
				schema = chain[0].Text
			}
			add(kindFunction, schema, last.Text)
		case len(chain) == 3:
			at := add(kindTable, chain[0].Text, chain[1].Text)
			out[at].columns = append(out[at].columns, last)
		case len(chain) == 2 && word(before, "NEXTVAL", "LASTVAL", "SETVAL"):
			add(kindSequence, chain[0].Text, last.Text)
		case len(chain) == 2:
			columns = append(columns, column{scope, chain[0].Text, last})
		}
	}
	// A SELECT names its columns before the FROM that says what they are of.
	for _, c := range columns {
		for s := c.scope; s != nil; s = s.outer {
			tables, ok := s.from[c.of]
			if !ok {
				continue
			}
			for _, at := range tables {
				out[at].columns = append(out[at].columns, c.name)
			}
			break
		}
	}
	return out
}
