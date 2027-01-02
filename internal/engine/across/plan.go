package across

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// unknownRows is what a table is taken to have where its server does not say, as of a view.
const unknownRows = 100_000

const smallTable = 1000

// plan is how one scan of a table finds its rows.
type plan struct {
	id       int
	relation *relation
	// used are the columns the statement reads of a row.
	used []int
	// where are the conditions whose values are known before it runs, each of which is passed to the scan all the same:
	// SQLite takes one that is not for one the plan does without, and may use it where a row that fails it still counts.
	where []condition
	// later are conditions of a value that the scan is begun with, which may be another each time.
	later []laterFilter
	// on are the columns whose values the rows are looked up by, and served whether the server finds them by an index.
	on     []int
	served bool
	// kept are the conditions the server is not asked by, each with why, and wider those it is asked by for more rows
	// than they keep.
	kept, wider []string
	// looped is a scan begun once for each row of the tables before it.
	looped bool
	// rows is how many a scan, or a lookup, finds about, and scanned how many the conditions of where leave.
	rows, scanned float64
}

type laterFilter struct {
	column int
	op     comparison
}

var operators = map[zombiezen.IndexConstraintOp]comparison{
	zombiezen.IndexConstraintEq: equal, zombiezen.IndexConstraintLT: less, zombiezen.IndexConstraintLE: lessOrEqual,
	zombiezen.IndexConstraintGT: greater, zombiezen.IndexConstraintGE: greaterOrEqual,
	zombiezen.IndexConstraintIsNull: isNull, zombiezen.IndexConstraintIsNotNull: notNull,
}

// comparable reports that a comparison under a collation is the one the column is declared with, or one that finds fewer
// equal: that of its bytes. Numbers are compared under none.
func (c *column) comparable(op comparison, collation string) bool {
	own := c.collation
	if c.hidden && strings.EqualFold(collation, hiddenByNumber) {
		collation = own
	}
	if own == "" {
		own = "BINARY"
	}
	switch {
	case op == isNull || op == notNull || c.class == classNumber || c.class == classFloat:
		return true
	case strings.EqualFold(collation, own):
		return true
	}
	return op == equal && strings.EqualFold(collation, "BINARY")
}

// BestIndex says what of a statement's conditions the table's source is asked for. It never says that it has checked
// one: a source may find more rows than SQLite keeps, which checks each again.
func (t *table) BestIndex(in *zombiezen.IndexInputs) (*zombiezen.IndexOutputs, error) {
	r := t.relation
	p := &plan{relation: r}
	rows := r.rows
	if rows < 0 {
		rows = unknownRows
	}
	rows = max(rows, 1)
	all := rows
	usage := make([]zombiezen.IndexConstraintUsage, len(in.Constraints))
	arguments := 0
	pass := func(i int) {
		arguments++
		usage[i].ArgvIndex = arguments
	}
	var keys, late []int
	for i, c := range in.Constraints {
		if unlike := c.Op == zombiezen.IndexConstraintNE || c.Op == zombiezen.IndexConstraintIsNot; unlike && c.Usable && c.RValueKnown && c.Column >= 0 && c.Column < len(r.columns) {
			if err := r.meaningless(&r.columns[c.Column], equal, argument(c.RValue)); err != nil {
				return nil, t.reading.fail(err)
			}
		}
		op, known := operators[c.Op]
		if !c.Usable || !known || c.Column < 0 || c.Column >= len(r.columns) || t.reading.plain {
			continue
		}
		of := &r.columns[c.Column]
		if of.why != "" || !of.comparable(op, c.Collation) {
			continue
		}
		if op == equal && !c.RValueKnown && of.collation != "" && !of.hidden && of.class != classStored && strings.EqualFold(c.Collation, "BINARY") {
			t.reading.notice("%s.%s is compared as plain text, as the text to the left of the = is: put it on the left to compare %s", r.label, of.name, sameBy[of.collation])
		}
		if !c.RValueKnown && op != isNull && op != notNull {
			if op == equal {
				keys = append(keys, i)
			} else {
				late = append(late, i)
			}
			continue
		}
		v := argument(c.RValue)
		if op != isNull && op != notNull {
			if err := r.meaningless(of, op, v); err != nil {
				return nil, t.reading.fail(err)
			}
			if of.textual() && v.numeric() {
				t.reading.notice("%s.%s is text, and %s is compared with it as the text '%s': a text that writes the same number otherwise is not equal", r.label, of.name, shownValue(v), shownValue(v))
			}
		}
		if v.kind == null && op != isNull && op != notNull {
			// Nothing is equal to NULL, or less: SQLite says so itself.
			continue
		}
		if f, wider := r.filter(c.Column, op, v); f != nil {
			p.where = append(p.where, f)
			if why := said(of, c) + " is sent " + wider + " wider and checked by dbSelect: a server may round the value"; wider != "" && !slices.Contains(p.wider, why) {
				p.wider = append(p.wider, why)
			}
			pass(i)
			rows = max(rows*r.share(c.Column, op, all), 1)
		}
	}
	for _, i := range late {
		p.later = append(p.later, laterFilter{column: in.Constraints[i].Column, op: operators[in.Constraints[i].Op]})
		pass(i)
	}
	p.used = r.used(in.ColumnsUsed)
	p.rows, p.scanned = rows, rows
	cost := rows*10 + 100
	if len(r.key) == 0 && r.file == nil && len(p.where) > 0 {
		// Two scans of a table with no key cannot tell its rows apart but by reading it whole, so a condition of either
		// of two values is better not read as two.
		cost = max(cost, all*6)
	}
	if on := r.lookedUp(in.Constraints, keys); len(on) > 0 {
		for _, i := range on {
			p.on = append(p.on, in.Constraints[i].Column)
			pass(i)
		}
		found, by := r.found(p.on, all)
		p.served = by && r.file == nil
		p.rows = max(min(found, rows), 1)
		cost = 3 + 2*p.rows
		if !p.served {
			// The table is read into memory first, so of two the smaller is the better one to look up in.
			cost = 3 + math.Pow(rows, 1.1)
		}
	}
	for i, c := range in.Constraints {
		if c.Usable && usage[i].ArgvIndex == 0 && !t.reading.plain {
			if why := r.unsent(in.Constraints, i); why != "" && !slices.Contains(p.kept, why) {
				p.kept = append(p.kept, why)
			}
		}
	}
	for _, f := range p.later {
		if r.file == nil && !r.ranged(f.column) {
			p.kept = append(p.kept, fmt.Sprintf("%s %s … is checked by dbSelect: %s", r.columns[f.column].name, signs[f.op], "databases sort these values differently"))
		}
	}
	p.id = len(t.reading.plans)
	t.reading.plans = append(t.reading.plans, p)
	return &zombiezen.IndexOutputs{
		ConstraintUsage: usage,
		ID:              zombiezen.IndexID{Num: int32(p.id), String: planPrefix + strconv.Itoa(p.id)},
		EstimatedCost:   cost,
		EstimatedRows:   int64(min(p.rows, 1e15)),
	}, nil
}

// planPrefix begins a plan's name in SQLite's own.
const planPrefix = "plan "

var sameBy = map[string]string{
	byMoment: "the moments they name",
	byUUID:   "the two as UUIDs",
}

// used are the columns of SQLite's mask, whose last bit stands for every one from its own on.
func (r *relation) used(mask uint64) []int {
	var out []int
	for i := range r.columns {
		if mask&(1<<min(i, 63)) != 0 {
			out = append(out, i)
		}
	}
	return out
}

// share is about how many of a table's rows a condition keeps.
func (r *relation) share(column int, op comparison, rows float64) float64 {
	switch op {
	case equal:
		found, _ := r.found([]int{column}, rows)
		return found / rows
	case isNull:
		return 0.1
	case notNull:
		return 1
	}
	return 0.3
}

// found is about how many rows have one set of values of some columns, and whether an index finds them.
func (r *relation) found(columns []int, rows float64) (found float64, indexed bool) {
	found = max(rows/10, 1)
	for _, i := range r.indexes {
		n := 0
		for n < len(i.columns) && slices.Contains(columns, i.columns[n]) {
			n++
		}
		switch {
		case n == 0:
		case n == len(i.columns) && i.unique:
			return 1, true
		default:
			found, indexed = min(found, max(math.Sqrt(rows)/float64(2*n), 1)), true
		}
	}
	return found, indexed
}

// lookedUp are the conditions of keys a table's rows are looked up by, as places in constraints, each column once: those
// that the server can be asked for where an index of its finds them, and else every one.
func (r *relation) lookedUp(constraints []zombiezen.IndexConstraint, keys []int) []int {
	var every, servable []int
	seen := map[int]bool{}
	for _, i := range keys {
		c := constraints[i].Column
		if seen[c] {
			continue
		}
		seen[c] = true
		every = append(every, i)
		if r.askable(c) {
			servable = append(servable, i)
		}
	}
	// A statement takes so many parameters.
	servable = servable[:min(len(servable), 4)]
	columns := make([]int, len(servable))
	for n, i := range servable {
		columns[n] = constraints[i].Column
	}
	if _, indexed := r.found(columns, 1); indexed {
		return servable
	}
	return every
}

// askable reports a column whose server can be asked for the rows of a value.
func (r *relation) askable(place int) bool {
	c := &r.columns[place]
	if r.file != nil || c.hidden {
		return false
	}
	switch c.class {
	case classNumber:
		return baseType(r.fields[c.of]) != moneyType || r.source.Engine != dbselectv1.Engine_ENGINE_POSTGRESQL
	case classDate, classUUID:
		return true
	case classText:
		return slices.Contains(textColumns[r.source.Engine], baseType(r.fields[c.of]))
	case classBytes:
		return slices.Contains(bytesColumns[r.source.Engine], baseType(r.fields[c.of]))
	case classStored:
		return c.collation == "" && (c.declared == "NUMERIC" || c.declared == "TEXT")
	}
	return false
}
