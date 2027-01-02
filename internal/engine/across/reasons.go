package across

import (
	"fmt"
	"slices"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// writtenAs are a statement's comparisons as it writes them.
var writtenAs = map[zombiezen.IndexConstraintOp]string{
	zombiezen.IndexConstraintEq: "=", zombiezen.IndexConstraintLT: "<", zombiezen.IndexConstraintLE: "<=",
	zombiezen.IndexConstraintGT: ">", zombiezen.IndexConstraintGE: ">=", zombiezen.IndexConstraintNE: "<>",
	zombiezen.IndexConstraintIs: "IS", zombiezen.IndexConstraintIsNot: "IS NOT",
	zombiezen.IndexConstraintIsNull: "IS NULL", zombiezen.IndexConstraintIsNotNull: "IS NOT NULL",
	zombiezen.IndexConstraintLike: "LIKE", zombiezen.IndexConstraintGlob: "GLOB",
	zombiezen.IndexConstraintRegexp: "REGEXP", zombiezen.IndexConstraintMatch: "MATCH",
}

// unsent says why the condition at a place among those of a scan is not sent to the table's server, and is empty for
// what is no condition of the statement's.
func (r *relation) unsent(all []zombiezen.IndexConstraint, at int) string {
	c := all[at]
	sign := writtenAs[c.Op]
	if r.file != nil || sign == "" || c.Column < 0 || c.Column >= len(r.columns) {
		return ""
	}
	of := &r.columns[c.Column]
	known := c.RValueKnown && c.Op != zombiezen.IndexConstraintIsNull && c.Op != zombiezen.IndexConstraintIsNotNull
	if of.why != "" || known && argument(c.RValue).kind == null {
		return ""
	}
	if op := operators[c.Op]; op == less || op == lessOrEqual || op == greater || op == greaterOrEqual {
		// SQLite adds a range of its own to a LIKE.
		if slices.ContainsFunc(all, func(o zombiezen.IndexConstraint) bool {
			return o.Column == c.Column && (o.Op == zombiezen.IndexConstraintLike || o.Op == zombiezen.IndexConstraintGlob)
		}) {
			return ""
		}
	}
	return said(of, c) + " is checked by dbSelect: " + r.whyUnsent(of, c)
}

// said is a condition on a column as its statement writes it.
func said(of *column, c zombiezen.IndexConstraint) string {
	out := of.name + " " + writtenAs[c.Op]
	if c.Op != zombiezen.IndexConstraintIsNull && c.Op != zombiezen.IndexConstraintIsNotNull {
		value := "…"
		if c.RValueKnown {
			value = shownValue(argument(c.RValue))
		}
		out += " " + value
	}
	return out
}

func (r *relation) whyUnsent(of *column, c zombiezen.IndexConstraint) string {
	op, known := operators[c.Op]
	textual := of.class == classText || of.class == classOther || of.class == classStored && of.declared != "NUMERIC" && of.declared != "REAL"
	switch {
	case c.Op == zombiezen.IndexConstraintLike || c.Op == zombiezen.IndexConstraintGlob || c.Op == zombiezen.IndexConstraintRegexp || c.Op == zombiezen.IndexConstraintMatch:
		return "databases match text differently"
	case c.Op == zombiezen.IndexConstraintNE || c.Op == zombiezen.IndexConstraintIsNot:
		if textual {
			return "databases differ on which texts are equal"
		}
		return "it leaves out few rows"
	case of.hidden:
		return "it compares the digits as text"
	case known && !of.comparable(op, c.Collation):
		return "it compares with SQLite's " + c.Collation
	case op == isNull && of.category == dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME:
		return "the server counts a zero date as NULL"
	case op == isNull:
		return "an empty value may arrive as NULL"
	case known && op != equal && textual:
		return "databases sort text differently"
	case known && op != equal && (of.class == classBytes || of.class == classUUID):
		return "databases sort these values differently"
	}
	return "the server may not find the same rows by it"
}

func shownValue(v value) string {
	switch v.kind {
	case null:
		return "NULL"
	case text:
		return "'" + strings.ReplaceAll(shownText(v.text), "'", "''") + "'"
	case integer, float:
		if digits, ok := numberLiteral(v); ok {
			return digits
		}
	}
	return "…"
}

// whyWhole says why a table is read into memory before the statement has its first row, or may be once it was asked for
// keys.
func (d *reading) whyWhole(p *plan, keys bool) string {
	r := p.relation
	switch {
	case r.file != nil:
		return ""
	case d.byPlace(r):
		return "It has no key that tells its rows apart, so it is read once and kept in memory."
	case len(p.on) == 0:
		return "No column is compared for equality with another table's, so it is read once and kept in memory."
	case p.served:
		return "It has few rows, so it is read once and kept in memory."
	}
	names := make([]string, len(p.on))
	for i, c := range p.on {
		names[i] = r.columns[c].name
	}
	if keys {
		return fmt.Sprintf("No index is known to find its rows by %s: if it is slow, or after %d requests, it is read once and kept in memory.", strings.Join(names, ", "), mostScans)
	}
	return fmt.Sprintf("No index finds its rows by %s, so it is read once and kept in memory.", strings.Join(names, ", "))
}

// filterBy are columns a condition on which the table's server is sent, to read fewer of its rows: first those an index
// of its finds rows by, then its dates.
func (r *relation) filterBy() []string {
	var out []string
	add := func(column int) {
		if name := r.columns[column].name; len(out) < 5 && !slices.Contains(out, name) && r.askable(column) {
			out = append(out, name)
		}
	}
	if r.file != nil {
		return nil
	}
	for _, i := range r.indexes {
		if len(i.columns) > 0 {
			add(i.columns[0])
		}
	}
	for i := range r.columns {
		if c := r.columns[i].class; c == classDate || c == classMoment {
			if name := r.columns[i].name; len(out) < 5 && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}
