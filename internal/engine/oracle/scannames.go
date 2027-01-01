package oracle

import (
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// side is what a part of a plan gives the columns of: tables, by the names the statement gave them, and views, whose
// columns the plan does not list.
type side struct {
	names, views []string
}

func (s *side) add(o side) {
	s.names, s.views = append(slices.Clone(s.names), o.names...), append(slices.Clone(s.views), o.views...)
}

// gives gathers what an operation's rows have columns of.
func (r *scanRow) gives(into *side) {
	switch r.operation {
	case "VIEW":
		into.views = append(into.views, r.alias)
		return
	case "TABLE ACCESS", "MAT_VIEW ACCESS", "INDEX":
		if !slices.Contains(into.names, r.alias) {
			into.names = append(into.names, r.alias)
		}
		return
	}
	for i, c := range r.below {
		if i > 0 && r.operation == "FILTER" {
			// Its subqueries.
			return
		}
		c.gives(into)
	}
}

// valued writes each subquery in a condition as the one value it is. The plan of a statement that ran leaves its text
// out, as in "ID"=, which it reports. One that reads the rows around it is kept as it is.
func valued(text string) (out string, left bool) {
	runes, tokens := []rune(text), sqlsplit.Tokens(text, sqlsplit.Oracle)
	var b strings.Builder
	from := 0
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.Kind != sqlsplit.Mark {
			continue
		}
		last := i == len(tokens)-1
		if strings.Contains("=<>", t.Text) {
			if last || tokens[i+1].Kind == sqlsplit.Mark && tokens[i+1].Text == ")" || joins(tokens[i+1]) {
				b.WriteString(string(runes[from:t.End]) + ":SUBQUERY")
				from, left = t.End, true
			}
			continue
		}
		if t.Text != "(" || last || !strings.EqualFold(tokens[i+1].Text, "SELECT") {
			continue
		}
		end := i + 1
		for end < len(tokens)-1 && (tokens[end].Kind != sqlsplit.Mark || tokens[end].Text != ")" || tokens[end].Depth > t.Depth) {
			end++
		}
		if !outerRow.MatchString(string(runes[t.Offset:tokens[end].End])) {
			b.WriteString(string(runes[from:t.Offset]) + ":SUBQUERY")
			from = tokens[end].End
		}
		i = end
	}
	return b.String() + string(runes[from:]), left
}

func joins(t sqlsplit.Token) bool {
	return t.Kind == sqlsplit.Word && (t.Text == "AND" || t.Text == "OR")
}

// mention is a column in a condition, with the table it is written after, empty where it stands alone.
type mention struct {
	at            int
	table, column string
}

// mentions are the columns of each condition of a text. A subquery's own are not among them.
func mentions(text string) [][]mention {
	tokens := sqlsplit.Tokens(text, sqlsplit.Oracle)
	out := [][]mention{nil}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if joins(t) {
			out = append(out, nil)
			continue
		}
		if t.Kind == sqlsplit.Word && t.Text == "SELECT" && i > 0 {
			for i < len(tokens)-1 && tokens[i+1].Depth >= t.Depth {
				i++
			}
			continue
		}
		if t.Kind != sqlsplit.Quoted || i > 0 && tokens[i-1].Text == ":" {
			continue
		}
		parts := []string{t.Name(sqlsplit.Oracle).Text}
		for i+2 < len(tokens) && tokens[i+1].Text == "." && tokens[i+2].Kind == sqlsplit.Quoted {
			i += 2
			parts = append(parts, tokens[i].Name(sqlsplit.Oracle).Text)
		}
		if i+2 < len(tokens) && tokens[i+1].Text == "(" && tokens[i+2].Text != "+" {
			// A function.
			continue
		}
		m := mention{at: t.Offset, column: parts[len(parts)-1]}
		if len(parts) > 1 {
			m.table = parts[len(parts)-2]
		}
		out[len(out)-1] = append(out[len(out)-1], m)
	}
	return out
}

// named writes the tables that were found before the columns that stood alone.
func named(text string, found [][]mention) string {
	runes := []rune(text)
	var out strings.Builder
	from := 0
	for _, condition := range found {
		for _, m := range condition {
			if m.table == "" {
				continue
			}
			if written := string(runes[m.at:]); strings.HasPrefix(written, `"`+m.table+`".`) {
				continue
			}
			out.WriteString(string(runes[from:m.at]) + `"` + m.table + `".`)
			from = m.at
		}
	}
	return out.String() + string(runes[from:])
}

// holds are the tables of a side with a column of the name, and whether a view of it may have one too.
func (r *scanReader) holds(s side, column string) (names []string, maybe bool) {
	maybe = len(s.views) > 0
	for _, name := range s.names {
		t := r.columns[r.tables[name]]
		if t == nil || len(t.columns) == 0 {
			maybe = true
		} else if _, ok := t.columns[column]; ok {
			names = append(names, name)
		}
	}
	return names, maybe
}

// ofScan is a scan's own filter with the table of every column named: the server prints a column as the statement wrote
// it. False is a text in which one may be of several tables. Beside its own columns a filter may name only those of the
// rows it runs beside.
func (r *scanReader) ofScan(text, own string, beside side) (string, bool) {
	text, _ = valued(text)
	found := mentions(text)
	for _, condition := range found {
		mine, unsure := false, 0
		for i := range condition {
			m := &condition[i]
			if m.table != "" {
				mine = mine || m.table == own
				continue
			}
			held, _ := r.holds(side{names: []string{own}}, m.column)
			others, maybe := r.holds(beside, m.column)
			switch {
			case len(held) == 1 && len(others) == 0 && !maybe:
				m.table, mine = own, true
			case len(held) == 0 && len(others) == 1 && !maybe:
				m.table = others[0]
			case len(held) == 1:
				unsure++
			}
		}
		if unsure == 0 {
			continue
		}
		if unsure > 1 || mine {
			return "", false
		}
		for i := range condition {
			if held, _ := r.holds(side{names: []string{own}}, condition[i].column); condition[i].table == "" && len(held) == 1 {
				condition[i].table = own
			}
		}
	}
	return named(text, found), true
}

// ofJoin is a join's condition with the table of each column that two sides are equal by.
func (r *scanReader) ofJoin(text string, a, b side) (string, bool) {
	text, _ = valued(text)
	found := mentions(text)
	on := func(m mention, s, other side) bool {
		if m.table != "" {
			return slices.Contains(s.names, m.table) || len(s.views) > 0 && !slices.Contains(other.names, m.table)
		}
		names, maybe := r.holds(s, m.column)
		return len(names) > 0 || maybe
	}
	for _, condition := range found {
		if len(condition) != 2 || condition[0].table != "" && condition[1].table != "" {
			continue
		}
		x, y := &condition[0], &condition[1]
		straight, crossed := on(*x, a, b) && on(*y, b, a), on(*x, b, a) && on(*y, a, b)
		if !straight && !crossed || straight && crossed && x.column != y.column {
			return "", false
		}
		sides := []side{a, b}
		if !straight {
			sides = []side{b, a}
		}
		for i, m := range []*mention{x, y} {
			if m.table != "" {
				continue
			}
			names, maybe := r.holds(sides[i], m.column)
			if len(names) > 1 || len(names) == 1 && maybe {
				return "", false
			}
			switch {
			case len(names) == 1:
				m.table = names[0]
			case len(sides[i].views) == 1:
				m.table = sides[i].views[0]
			}
		}
	}
	return named(text, found), true
}
