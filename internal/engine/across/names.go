package across

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// NameError is a name in a statement that means nothing, or more than one thing.
type NameError struct {
	Message string
	// At is the name's first character in the statement, from 0.
	At int
}

func (e *NameError) Error() string { return e.Message }

// Slug is a connection's name as SQL writes it with no quotes: Prod – orders (EU) is prod_orders_eu.
func Slug(name string) string {
	var b strings.Builder
	gap := false
	for _, c := range strings.ToLower(name) {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			gap = b.Len() > 0
			continue
		}
		if gap {
			b.WriteByte('_')
		}
		gap = false
		b.WriteRune(c)
	}
	return b.String()
}

// chain is a name in a statement with the points between its parts: shop.orders.id.
type chain struct {
	parts []string
	// at and end are where it stands, in characters.
	at, end int
	// table is one where a table is named, and alias the name it is given there.
	table bool
	alias string
	// inList is a table that stands for its rows after IN, where SQL gives it no name.
	inList bool
	// star is table.*, its last part left out.
	star bool
}

// names are what a statement names.
type names struct {
	chains []chain
	// own are the names the statement makes: its aliases, and its WITH's tables.
	own map[string]bool
	// with are the latter alone.
	with map[string]bool
	// lists are the literals of each list, as IN's.
	lists [][]value
}

// clauses are the words after a table that do not name it.
var clauses = []string{
	"ON", "USING", "JOIN", "LEFT", "RIGHT", "FULL", "INNER", "CROSS", "NATURAL", "OUTER", "WHERE", "GROUP", "ORDER", "HAVING", "LIMIT",
	"WINDOW", "UNION", "INTERSECT", "EXCEPT", "INDEXED", "NOT", "RETURNING", "SET", "OFFSET",
}

// endsFrom are the words that end a FROM's tables.
var endsFrom = []string{"SELECT", "WHERE", "GROUP", "ORDER", "HAVING", "LIMIT", "WINDOW", "UNION", "INTERSECT", "EXCEPT", "VALUES", "WITH"}

// namesOf reads a statement's names.
func namesOf(sql string) *names {
	tokens := sqlsplit.Tokens(sql, sqlsplit.SQLite)
	out := &names{own: map[string]bool{}, with: map[string]bool{}}
	isMark := func(i int, mark string) bool {
		return i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Mark && tokens[i].Text == mark
	}
	word := func(i int) string {
		if i < 0 || i >= len(tokens) || tokens[i].Kind != sqlsplit.Word {
			return ""
		}
		return strings.ToUpper(tokens[i].Text)
	}
	named := func(i int) bool {
		return i >= 0 && i < len(tokens) && (tokens[i].Kind == sqlsplit.Word || tokens[i].Kind == sqlsplit.Quoted)
	}
	name := func(i int) string { return tokens[i].Name(sqlsplit.SQLite).Text }
	// past is the token after the parenthesis that closes the one at i.
	past := func(i int) int {
		depth := tokens[i].Depth
		for i++; i < len(tokens); i++ {
			if isMark(i, ")") && tokens[i].Depth == depth {
				return i + 1
			}
		}
		return i
	}
	// A WITH's tables: name AS (, or name (columns) AS (.
	for i := range tokens {
		if !named(i) || word(i-1) != "WITH" && word(i-1) != "RECURSIVE" && !isMark(i-1, ",") {
			continue
		}
		next := i + 1
		if isMark(next, "(") {
			next = past(next)
		}
		if word(next) != "AS" {
			continue
		}
		for next++; word(next) == "NOT" || word(next) == "MATERIALIZED"; next++ {
		}
		if isMark(next, "(") {
			out.with[strings.ToLower(name(i))], out.own[strings.ToLower(name(i))] = true, true
		}
	}
	// In a FROM, a table is named after it, after a JOIN, and after a comma, within parentheses too.
	type frame struct{ from, expects bool }
	stack := []frame{{}}
	for i := 0; i < len(tokens); {
		f := &stack[len(stack)-1]
		switch {
		case isMark(i, "("):
			if list := literals(tokens[i+1:]); len(list) > 1 {
				out.lists = append(out.lists, list)
			}
			child := frame{from: f.expects, expects: f.expects}
			f.expects = false
			stack = append(stack, child)
			i++
			continue
		case isMark(i, ")"):
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			i++
			continue
		case isMark(i, ","):
			f.expects = f.from
			i++
			continue
		case !named(i):
			i++
			continue
		}
		c := chain{parts: []string{name(i)}, at: tokens[i].Offset, end: tokens[i].End}
		next := i + 1
		for isMark(next, ".") {
			if isMark(next+1, "*") {
				c.star = true
				break
			}
			if !named(next + 1) {
				break
			}
			c.parts, c.end = append(c.parts, name(next+1)), tokens[next+1].End
			next += 2
		}
		if len(c.parts) == 1 && !c.star {
			w := word(i)
			switch {
			case f.expects && !slices.Contains(endsFrom, w):
			case w == "FROM" && (word(i-1) != "DISTINCT" || word(i-2) != "IS" && word(i-2) != "NOT"):
				f.from, f.expects = true, true
				i = next
				continue
			case w == "JOIN":
				f.from, f.expects = true, true
				i = next
				continue
			case w == "IN" && named(next):
				i = next
				in := chain{parts: []string{name(i)}, at: tokens[i].Offset, end: tokens[i].End, table: true, inList: true}
				for next = i + 1; isMark(next, ".") && named(next+1); next += 2 {
					in.parts, in.end = append(in.parts, name(next+1)), tokens[next+1].End
				}
				if !isMark(next, "(") {
					out.chains = append(out.chains, in)
				}
				i = next
				continue
			default:
				if slices.Contains(endsFrom, w) {
					f.from, f.expects = false, false
				}
				i = next
				continue
			}
		}
		if !f.expects {
			out.chains = append(out.chains, c)
			i = next
			continue
		}
		f.expects = false
		if isMark(next, "(") {
			// A function that returns rows, as json_each.
			i = next
			continue
		}
		c.table = true
		if word(next) == "AS" {
			next++
			if named(next) || next < len(tokens) && tokens[next].Kind == sqlsplit.Literal {
				c.alias = aliasOf(tokens[next])
				next++
			}
		} else if named(next) && !slices.Contains(clauses, word(next)) || next < len(tokens) && tokens[next].Kind == sqlsplit.Literal {
			c.alias = aliasOf(tokens[next])
			next++
		}
		if c.alias != "" {
			out.own[strings.ToLower(c.alias)] = true
		}
		out.chains = append(out.chains, c)
		i = next
	}
	return out
}

func aliasOf(t sqlsplit.Token) string {
	if t.Kind == sqlsplit.Literal {
		return strings.ReplaceAll(strings.Trim(t.Text, "'"), "''", "'")
	}
	return t.Name(sqlsplit.SQLite).Text
}

// literals are the values of a list of nothing else, up to the parenthesis that closes it.
func literals(tokens []sqlsplit.Token) []value {
	var out []value
	for i := 0; i < len(tokens); i++ {
		minus := tokens[i].Kind == sqlsplit.Mark && tokens[i].Text == "-"
		if minus {
			i++
		}
		if i >= len(tokens) || tokens[i].Kind != sqlsplit.Literal {
			return nil
		}
		s := tokens[i].Text
		if strings.HasPrefix(s, "'") && !minus {
			out = append(out, textValue([]byte(strings.ReplaceAll(s[1:max(len(s)-1, 1)], "''", "'"))))
		} else {
			if minus {
				s = "-" + s
			}
			v, ok := readNumber([]byte(s))
			if !ok {
				return nil
			}
			out = append(out, v)
		}
		if i++; i >= len(tokens) || tokens[i].Kind != sqlsplit.Mark {
			return nil
		}
		switch tokens[i].Text {
		case ")":
			return out
		case ",":
		default:
			return nil
		}
	}
	return nil
}

// edit is a piece of a statement written anew, its places in characters.
type edit struct {
	at, end int
	text    string
}

// rewritten is a statement in SQLite's words.
type rewritten struct {
	sql   string
	edits []edit
}

func rewrite(sql string, edits []edit) rewritten {
	slices.SortFunc(edits, func(a, b edit) int { return cmp.Compare(a.at, b.at) })
	r := []rune(sql)
	var b strings.Builder
	from := 0
	for _, e := range edits {
		b.WriteString(string(r[from:e.at]))
		b.WriteString(e.text)
		from = e.end
	}
	b.WriteString(string(r[from:]))
	return rewritten{sql: b.String(), edits: edits}
}

// written is a character of the rewritten statement as one of the statement itself, both from 0.
func (w rewritten) written(at int) int {
	moved := 0
	for _, e := range w.edits {
		start := e.at + moved
		length := len([]rune(e.text))
		if at < start {
			break
		}
		if at < start+length {
			return e.at
		}
		moved += length - (e.end - e.at)
	}
	return at - moved
}

// resolved is a statement whose names are found.
type resolved struct {
	rewritten
	relations []*relation
	lists     [][]value
}

// resolver finds what a name means.
type resolver interface {
	// relation is a table by a name's parts, the connection's first. relation is the same for the same table.
	relation(ctx context.Context, parts []string) (*relation, error)
	// connection reports the source a first part names, nil for none.
	connection(name string) *source
}

// resolve finds a statement's tables, and writes it as SQLite reads it: each table by the name of its virtual one, and
// by its own after that, so that orders.id and shop.orders.id both mean it.
func resolve(ctx context.Context, sql string, by resolver) (*resolved, error) {
	n := namesOf(sql)
	prefix := "dbselect_"
	for strings.Contains(strings.ToLower(sql), prefix) {
		prefix += "t_"
	}
	out := &resolved{lists: n.lists}
	type use struct {
		chain
		relation *relation
	}
	var uses []use
	for _, c := range n.chains {
		if !c.table || len(c.parts) == 1 && (n.with[strings.ToLower(c.parts[0])] || strings.HasPrefix(strings.ToLower(c.parts[0]), "sqlite_")) {
			continue
		}
		r, err := by.relation(ctx, c.parts)
		if err != nil {
			if of, ok := err.(*NameError); ok {
				of.At = c.at
			}
			return nil, err
		}
		if !slices.Contains(out.relations, r) {
			out.relations = append(out.relations, r)
		}
		uses = append(uses, use{chain: c, relation: r})
	}
	// Each table with no alias is known by its own name, or by that and its connection's where the name says too little.
	bare := map[string][]*relation{}
	for _, u := range uses {
		if u.alias == "" && !u.inList {
			name := strings.ToLower(u.relation.name)
			if !slices.Contains(bare[name], u.relation) {
				bare[name] = append(bare[name], u.relation)
			}
		}
	}
	aliases := map[*relation]string{}
	unclear := map[string][]*relation{}
	for name, relations := range bare {
		if len(relations) == 1 && !n.own[name] {
			aliases[relations[0]] = relations[0].name
			continue
		}
		if !n.own[name] {
			unclear[name] = relations
		}
		for _, r := range relations {
			alias := r.source.Name + "." + r.schema + "." + r.name
			for taken := 2; n.own[strings.ToLower(alias)]; taken++ {
				alias = r.label + " " + strconv.Itoa(taken)
			}
			aliases[r] = alias
		}
	}
	var edits []edit
	for _, u := range uses {
		text := quote(prefix + strconv.Itoa(slices.Index(out.relations, u.relation)))
		if u.alias == "" && !u.inList {
			text += " AS " + quote(aliases[u.relation])
		}
		edits = append(edits, edit{at: u.at, end: u.end, text: text})
	}
	for _, c := range n.chains {
		if c.table {
			continue
		}
		of := c.parts
		if !c.star {
			of = of[:len(of)-1]
		}
		if len(of) == 1 {
			if relations := unclear[strings.ToLower(of[0])]; relations != nil {
				return nil, &NameError{At: c.at, Message: fmt.Sprintf("%s is a table of %s and of %s: write %s", of[0], relations[0].source.Name, relations[1].source.Name, relations[0].label+"."+columnPart(c))}
			}
		}
		if len(of) < 2 {
			continue
		}
		s := by.connection(of[0])
		if s == nil {
			continue
		}
		var found []*relation
		for r := range aliases {
			schema := len(of) == 2 || strings.EqualFold(of[1], r.schema)
			if r.source == s && schema && len(of) <= 3 && (strings.EqualFold(of[len(of)-1], r.name) || len(of) == 2 && strings.EqualFold(of[1], r.schema+"."+r.name)) {
				found = append(found, r)
			}
		}
		switch len(found) {
		case 0:
		case 1:
			text := quote(aliases[found[0]])
			if !c.star {
				text += "." + quote(c.parts[len(c.parts)-1])
			}
			edits = append(edits, edit{at: c.at, end: c.end, text: text})
		default:
			return nil, &NameError{At: c.at, Message: fmt.Sprintf("%s is a table of two schemas in this statement: name its schema, or give each table a name with AS", strings.Join(of, "."))}
		}
	}
	out.rewritten = rewrite(sql, edits)
	for i, r := range out.relations {
		r.table = prefix + strconv.Itoa(i)
	}
	return out, nil
}

func columnPart(c chain) string {
	if c.star {
		return "*"
	}
	return c.parts[len(c.parts)-1]
}
