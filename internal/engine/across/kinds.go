package across

import (
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// SQLite compares any two values: every number is less than every text, so a comparison of two kinds has an answer, and
// it is no one's question. A database refuses one. What is known to be one here is refused as well, or said.

func (v value) numeric() bool { return v.kind == integer || v.kind == float }

// textual reports a column of text, whatever the text means to its server.
func (c *column) textual() bool {
	return !c.hidden && c.declared == "TEXT" && c.collation == "" && c.class != classStored
}

// odd reports a value that is none of a column's kind, so no row's is equal to it. SQLite's own files keep any value in
// any column, and so have none.
func (c *column) odd(v value) bool {
	switch {
	case v.kind == null || c.hidden || c.class == classStored || c.why != "":
		return false
	case c.class == classNumber || c.class == classFloat || c.category == dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL:
		if v.kind == text {
			_, ok := readNumber(v.text)
			return !ok
		}
		return v.kind == blob
	case c.collation == byMoment:
		m, ok := parseMoment(v.text)
		return v.kind != text || !ok || m.time != c.clock
	case c.collation == byUUID:
		_, ok := parseUUID(v.text)
		return v.kind != text || !ok
	case c.class == classBytes:
		return v.kind != blob
	}
	return v.kind == blob
}

// meaningless refuses a comparison of a column with a constant of another kind.
func (r *relation) meaningless(c *column, op comparison, v value) error {
	if v.kind == null || c.class == classStored || c.hidden {
		return nil
	}
	if r.file != nil && op == equal && v.kind == text && len(v.text) == 0 {
		// A file's empty value is asked after so, whatever its column is. It is NULL here, and equal to nothing.
		return nil
	}
	name := r.label + "." + c.name
	switch {
	case c.textual() && v.numeric() && op != equal:
		return fmt.Errorf("%s is text, and every text is more than the number %s: compare CAST(%s AS REAL) with it, or write '%s' to compare the two as text", name, shownValue(v), c.name, shownValue(v))
	case !c.odd(v):
		return nil
	case c.category == dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL:
		return fmt.Errorf("%s is true or false, and is compared with %s: write true, false, 1, or 0 with no quotes", name, shownValue(v))
	case c.class == classNumber || c.class == classFloat:
		if v.kind == text {
			return fmt.Errorf("%s is a number, and is compared with the text '%s'", name, shownText(v.text))
		}
	case c.collation == byMoment && c.clock:
		return fmt.Errorf("%s is a time of day, and is compared with %s: write one as '15:04:05'", name, shownValue(v))
	case c.collation == byMoment:
		return fmt.Errorf("%s is a date or a time, and is compared with %s: write one as '2026-01-31' or '2026-01-31 15:04:05'", name, shownValue(v))
	case c.collation == byUUID && v.numeric():
		return fmt.Errorf("%s is a UUID, and is compared with %s", name, shownValue(v))
	}
	return nil
}

// kindOf is what the values of a column are, for a message.
func (c *column) kindOf() string {
	switch {
	case c.category == dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL:
		return "true or false, which is 1 or 0 here"
	case c.class == classNumber || c.class == classFloat:
		return "a number"
	case c.clock:
		return "a time of day"
	case c.collation == byMoment:
		return "a date or a time"
	case c.collation == byUUID:
		return "a UUID"
	case c.class == classBytes:
		return "bytes"
	}
	return "text"
}

// misfit is how many values a column was looked up by, and how many of them were of another kind than its own, or were
// numbers.
type misfit struct{ tried, odd, numbers int }

func (l *lookup) fits(args []value) {
	if l.misfits == nil {
		l.misfits = make([]misfit, len(args))
	}
	for i, v := range args {
		if v.kind == null {
			continue
		}
		m := &l.misfits[i]
		m.tried++
		if l.plan.relation.columns[l.plan.on[i]].odd(v) {
			m.odd++
		}
		if v.numeric() {
			m.numbers++
		}
	}
}

// ranged says that a column's range is one of values of another kind, which a parameter or another table gave.
func (d *reading) ranged(p *plan, bounds []value) {
	for i, v := range bounds {
		c := &p.relation.columns[p.later[i].column]
		switch {
		case c.odd(v):
			d.notice("%s.%s is %s, and was compared with a value that is not: every number is less than every text here", p.relation.label, c.name, c.kindOf())
		case c.textual() && v.numeric():
			d.notice("%s.%s is text, and was compared with a number: a text that is none is more than every number", p.relation.label, c.name)
		}
	}
}

// misfitted says which columns had no value to be equal to, which is a join of two kinds and no want of rows.
func (d *reading) misfitted() {
	for _, l := range d.lookups {
		for i, m := range l.misfits {
			c := &l.plan.relation.columns[l.plan.on[i]]
			ofText := c.textual() || c.class == classStored && c.declared == "TEXT" && c.collation == ""
			if m.tried > 0 && m.numbers == m.tried && ofText && !l.matched {
				d.notice("%s.%s is text, and every value that it was compared with is a number, or true or false, which is 1 or 0 here: no row of it was found", l.plan.relation.label, c.name)
			}
			if m.odd == 0 || m.odd < m.tried {
				continue
			}
			d.notice("%s.%s is %s, and no value that it was compared with is one, so no row of it was found", l.plan.relation.label, c.name, c.kindOf())
		}
	}
}
