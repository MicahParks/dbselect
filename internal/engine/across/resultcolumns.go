package across

import (
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// typed gives each of a result's columns the kind of the table's column it is, where it is one: SQLite says only how
// the first row's value is kept.
func (s *sender) typed(columns []*dbselectv1.ResultColumn) {
	named := aliased(s.sql)
	for _, c := range columns {
		c.SetName(uncollated(c.GetName()))
		if named[strings.ToLower(c.GetName())] {
			continue
		}
		var of *column
		same := true
		for _, r := range s.relations {
			for i := range r.columns {
				if !strings.EqualFold(r.columns[i].name, c.GetName()) {
					continue
				}
				same = same && (of == nil || of.category == r.columns[i].category)
				of = &r.columns[i]
				// A column of SQLite's own holds values of any kind, whatever it says.
				same = same && of.class != classStored
			}
		}
		if of != nil && same {
			c.SetCategory(of.category)
		}
	}
}

// before are the words that come before a column and give it no name.
var before = []string{
	"SELECT", "DISTINCT", "ALL", "BY", "ON", "AND", "OR", "NOT", "WHERE", "HAVING", "WHEN", "THEN", "ELSE", "CASE", "IN", "IS", "LIKE",
	"GLOB", "BETWEEN", "ESCAPE", "COLLATE", "LIMIT", "OFFSET",
}

// aliased are the names, in lower case, that a statement may give something else than the column of that name.
func aliased(sql string) map[string]bool {
	out := map[string]bool{}
	t := tokensOf(sql)
	for i := 1; i < len(t); i++ {
		if !t.named(i) || t[i-1].Kind == sqlsplit.Mark && !t.mark(i-1, ")") || t.word(i-1, before...) {
			continue
		}
		out[strings.ToLower(t.name(i))] = true
	}
	return out
}
