package across

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// each runs a statement as the app does, and with every table read whole and no condition sent, and returns both.
func each(t testing.TB, d *DB, sql string) (sent, unsent *outcome, err error) {
	t.Helper()
	run := func(plain bool) (*outcome, error) {
		s, err := d.prepare(t.Context(), sql)
		if err != nil {
			return nil, err
		}
		defer s.close()
		s.reading.plain, s.reading.confirmed, s.reading.small = plain, true, -1
		if err := s.preflight(true); err != nil {
			return nil, err
		}
		out := &outcome{}
		sends := &sender{statement: s, send: func(e *dbselectv1.ExecuteQueryResponse) error {
			if e.HasRows() {
				for _, r := range e.GetRows().GetRows() {
					cells := make([]string, len(r.GetCells()))
					for i, c := range r.GetCells() {
						if cells[i] = "NULL"; !c.GetIsNull() {
							cells[i] = fmt.Sprintf("%q", c.GetText())
						}
					}
					out.rows = append(out.rows, strings.Join(cells, "|"))
				}
			}
			return nil
		}}
		if err := s.console.Execute(s.ctx, engine.ExecParams{SQL: s.sql, MaxRows: 1 << 20, CountAll: true}, sends.event); err != nil {
			return nil, err
		}
		if sends.failed != nil {
			return out, errors.New(sends.failed.GetMessage())
		}
		out.reads = ReadsProto(s.reading.reads)
		return out, nil
	}
	if sent, err = run(false); err != nil {
		return nil, nil, err
	}
	unsent, err = run(true)
	return sent, unsent, err
}

// statements makes statements of some tables' columns, with the joins, conditions, and values that are traps.
type statements struct {
	*rand.Rand
	tables map[string][]string
	// literals are values to compare with, by what a column's name begins with.
	literals map[byte][]string
}

func pick[T any](r *rand.Rand, of []T) T { return of[r.IntN(len(of))] }

func (s *statements) column(alias, table string, kind byte) string {
	return alias + "." + pick(s.Rand, s.columns(table, kind, false))
}

func (s *statements) columns(table string, kind byte, digits bool) []string {
	var of []string
	for _, c := range s.tables[table] {
		if (kind == 0 || c[0] == kind) && strings.HasSuffix(c, digitsSuffix) == digits {
			of = append(of, named(c))
		}
	}
	return of
}

// equal compares a column of each of two tables, now and then by the digits of both.
func (s *statements) equal(alias, table, otherAlias, other string, kind byte) string {
	if one, two := s.columns(table, 'n', true), s.columns(other, 'n', true); kind == 'n' && len(one) > 0 && len(two) > 0 && s.IntN(3) == 0 {
		return alias + "." + pick(s.Rand, one) + " = " + otherAlias + "." + pick(s.Rand, two)
	}
	return s.column(alias, table, kind) + " = " + s.column(otherAlias, other, kind)
}

// named quotes the name of a column of a number's digits.
func named(column string) string {
	if strings.HasSuffix(column, digitsSuffix) {
		return quote(column)
	}
	return column
}

func (s *statements) condition(aliases, tables []string) string {
	i := s.IntN(len(aliases))
	c := s.column(aliases[i], tables[i], 0)
	if digits := s.columns(tables[i], 'n', true); len(digits) > 0 && s.IntN(8) == 0 {
		c = aliases[i] + "." + pick(s.Rand, digits)
	}
	name := strings.TrimPrefix(c, aliases[i]+".")
	kind := strings.Trim(name, `"`)[0]
	literal := func() string {
		of := pick(s.Rand, s.literals[kind])
		if name[0] == '"' && of != "NULL" && of[0] != '\'' {
			// SQLite writes a number that is compared with text in 15 digits.
			of = "'" + of + "'"
		}
		return of
	}
	value := literal()
	switch s.IntN(9) {
	case 0:
		return c + " IS NULL"
	case 1:
		return c + " IS NOT NULL"
	case 2, 3:
		return c + " = " + value
	case 4:
		return c + " IN (" + value + ", " + literal() + ")"
	case 5:
		return c + " BETWEEN " + value + " AND " + literal()
	case 6:
		return "NOT " + c + " < " + value
	case 7:
		return value + " <= " + c
	}
	return c + pick(s.Rand, []string{" < ", " > ", " >= ", " <> "}) + value
}

func (s *statements) next() string {
	names := slices.Sorted(func(yield func(string) bool) {
		for n := range s.tables {
			if !yield(n) {
				return
			}
		}
	})
	n := 1 + s.IntN(3)
	var aliases, tables []string
	from := ""
	for i := range n {
		alias, table := string(rune('a'+i)), pick(s.Rand, names)
		if i == 0 {
			from = table + " " + alias
		} else {
			join := pick(s.Rand, []string{" JOIN ", " JOIN ", " LEFT JOIN ", " RIGHT JOIN ", " FULL JOIN "})
			kind := pick(s.Rand, []byte("nntdu"))
			other := s.IntN(i)
			on := s.equal(aliases[other], tables[other], alias, table, kind)
			switch s.IntN(5) {
			case 0:
				on += " AND " + s.condition(append(slices.Clone(aliases), alias), append(slices.Clone(tables), table))
			case 1:
				kind = pick(s.Rand, []byte("nntdu"))
				on += " OR " + s.equal(aliases[other], tables[other], alias, table, kind)
			case 2:
				kind = pick(s.Rand, []byte("nntdu"))
				on += " AND " + s.equal(aliases[other], tables[other], alias, table, kind)
			}
			from += join + table + " " + alias + " ON " + on
		}
		aliases, tables = append(aliases, alias), append(tables, table)
	}
	var selected []string
	for i := range aliases {
		selected = append(selected, aliases[i]+".id", s.column(aliases[i], tables[i], 0))
	}
	sql := "SELECT " + strings.Join(selected, ", ") + " FROM " + from
	switch s.IntN(4) {
	case 0:
		sql += " WHERE " + s.condition(aliases, tables)
	case 1:
		sql += " WHERE " + s.condition(aliases, tables) + pick(s.Rand, []string{" AND ", " OR "}) + s.condition(aliases, tables)
	case 2:
		sql += " WHERE " + s.column(aliases[0], tables[0], 'n') + " IN (SELECT " + s.column("x", tables[0], 'n') + " FROM " + tables[0] + " x WHERE " + s.condition([]string{"x"}, tables[:1]) + ")"
	}
	return sql
}
