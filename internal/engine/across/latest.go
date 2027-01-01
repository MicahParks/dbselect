package across

import (
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// SQLite's max() and min() find their value by the column's collation, and then drop it, as a subquery in parentheses
// does: what is compared with that value, or sorts by it, goes by its bytes. So each is given the collation again.

const collate = " COLLATE "

// collated are the edits that do so.
func (s *statement) collated(sql string) []edit {
	collations, columns := map[string]string{}, map[string]bool{}
	for _, r := range s.relations {
		for _, c := range r.columns {
			columns[strings.ToLower(c.name)] = true
			if c.collation == byMoment || c.collation == byUUID {
				collations[strings.ToLower(c.name)] = c.collation
			}
		}
	}
	if len(collations) == 0 {
		return nil
	}
	d := &digitsReader{tokens: sqlsplit.Tokens(sql, sqlsplit.SQLite)}
	var out []edit
	given := map[int]bool{}
	// A name that a statement gives such a column has its collation too, and may stand before or after where it is given.
	for again := true; again; {
		again = false
		for i := range d.tokens {
			if of, end := d.subquery(i, collations); of != "" && !given[i] {
				given[i] = true
				out = append(out, edit{at: d.tokens[end-1].End, end: d.tokens[end-1].End, text: collate + of})
			}
			if of, at := d.among(i, collations); of != "" && !given[i] {
				given[i] = true
				out = append(out, edit{at: at, end: at, text: collate + of})
			}
			of, end := d.latest(i, collations)
			if of == "" {
				continue
			}
			if d.word(i, "MAX", "MIN") && d.mark(i+1, "(") && !given[i] {
				given[i], again = true, true
				out = append(out, edit{at: d.tokens[end-1].End, end: d.tokens[end-1].End, text: collate + of})
			}
			if d.word(end, "AS") {
				end++
			} else if end+1 < len(d.tokens) && !d.mark(end+1, ",)") && !d.word(end+1, "FROM") {
				continue
			}
			if !d.named(end) {
				continue
			}
			if name := strings.ToLower(d.name(end)); !columns[name] && collations[name] == "" {
				collations[name], again = of, true
			}
		}
	}
	return out
}

// subquery is the collation of the one value of the SELECT in the parenthesis at a token, where it is compared or sorted
// by, and the token after it.
func (d *digitsReader) subquery(i int, collations map[string]string) (collation string, end int) {
	if !d.mark(i, "(") || !d.word(i+1, "SELECT") {
		return "", i
	}
	first := i + 2
	if d.word(first, "DISTINCT", "ALL") {
		first++
	}
	collation, _ = d.latest(first, collations)
	end = d.past(i)
	if _, compared := d.compares(end); !compared && !d.mark(i-1, "<>=!") && !d.word(i-1, "BY", "BETWEEN") && !d.word(end, "BETWEEN", "IN", "NOT") {
		return "", end
	}
	return collation, end
}

// among is the collation of the values of the SELECT in the parenthesis at a token, where the IN before it looks for
// another among them, and where that one ends: SQLite goes by the collation of the one that is looked for.
func (d *digitsReader) among(i int, collations map[string]string) (collation string, at int) {
	in := i - 1
	if !d.mark(i, "(") || !d.word(i+1, "SELECT") || !d.word(in, "IN") {
		return "", 0
	}
	if d.word(in-1, "NOT") {
		in--
	}
	if in < 1 || d.word(in-2, "COLLATE") {
		return "", 0
	}
	if d.row(in - 1) {
		return "", 0
	}
	first := i + 2
	if d.word(first, "DISTINCT", "ALL") {
		first++
	}
	collation, _ = d.latest(first, collations)
	return collation, d.tokens[in-1].End
}

// row reports the parenthesis that ends a row of several values, each of which has its own collation, and no call.
func (d *digitsReader) row(end int) bool {
	if !d.mark(end, ")") {
		return false
	}
	inside := d.tokens[end].Depth + 1
	several, i := false, end-1
	for ; i > 0 && d.tokens[i].Depth >= inside; i-- {
		several = several || d.mark(i, ",") && d.tokens[i].Depth == inside
	}
	return several && (!d.named(i-1) || d.word(i-1, "WHERE", "AND", "OR", "NOT", "ON", "WHEN", "THEN", "ELSE", "SELECT", "HAVING", "BY", "CASE"))
}

// latest is the collation of the column, or the max() or min() of one, that begins at a token, and the token after it.
func (d *digitsReader) latest(i int, collations map[string]string) (collation string, end int) {
	if !d.named(i) || d.mark(i-1, ".") {
		return "", i
	}
	call := i + 1
	called := d.word(i, "MAX", "MIN") && d.mark(call, "(")
	if called {
		if i += 2; d.word(i, "DISTINCT") {
			i++
		}
	}
	if !d.named(i) {
		return "", i
	}
	for end = i + 1; d.mark(end, ".") && d.named(end+1); end += 2 {
	}
	collation = collations[strings.ToLower(d.name(end-1))]
	if !called || collation == "" {
		return collation, end
	}
	if !d.mark(end, "),") {
		return "", end
	}
	end = d.past(call)
	if d.word(end, "FILTER") && d.mark(end+1, "(") {
		end = d.past(end + 1)
	}
	if d.word(end, "OVER") {
		if end++; d.mark(end, "(") {
			end = d.past(end)
		} else {
			end++
		}
	}
	return collation, min(end, len(d.tokens))
}

// uncollated is a result's column's name without what collated added to it.
func uncollated(name string) string {
	return strings.NewReplacer(collate+byMoment, "", collate+byUUID, "").Replace(name)
}
