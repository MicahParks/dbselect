package engine

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// What a scan must be before an index is suggested in its place.
const (
	// leastScanned is the rows one call reads, and leastRows the table's own: a smaller table is as quickly read whole.
	leastScanned = 10_000
	leastRows    = 1_000
	// leastShare is the part of its plan's cost.
	leastShare = 0.1
	// mostFound is the part of a table that an index may find for a call: for more, reading it whole is as quick.
	mostFound = 0.05
	// lookupPage is the page that an engine reads for each row an index finds, and lookupPart how many of them a scan
	// reads in the time of one, where the engine does not gather them (IndexSpelling.LooksUp).
	lookupPage = 8192
	lookupPart = 4
	// closeTo is how many times the rows of the best key a shorter one may find and still be chosen, and fewRows are so
	// few that no shorter list is worth a column.
	closeTo = 4
	fewRows = 50
	// mostKeys is the most columns of a key.
	mostKeys = 4
	// listed is how many values a list of unknown length is taken to have, as PostgreSQL's planner takes it.
	listed = 10
	// judgedRanges is how many ranges of a query are weighed against each other.
	judgedRanges = 3
)

// candidateColumn is a column of a candidate's key, and why it is there.
type candidateColumn struct {
	part IndexPart
	why  string
}

// source is a query a candidate came from.
type source struct {
	query PlannedQuery
	scan  TableScan
	// found is how many rows the candidate finds for a call, and alone how many its equality columns alone would.
	found, alone float64
	trial        *IndexTrial
}

// candidate is an index that the plans of some queries show is missing. equal are its columns that are compared with one
// value, in groups: the order within a group changes nothing for its queries, and the order of the groups does.
type candidate struct {
	table   TableName
	equal   [][]candidateColumn
	tail    []candidateColumn
	sources []source
	widens  *IndexFact
	// cautions are what the index would refuse.
	cautions []string
}

func (c *candidate) millis() float64 {
	sum := 0.0
	for _, s := range c.sources {
		sum += s.query.GetTotalMillis()
	}
	return sum
}

func (c *candidate) columns() []candidateColumn {
	return slices.Concat(slices.Concat(c.equal...), c.tail)
}

func (c *candidate) index(facts *IndexFacts, name string) NewIndex {
	x := NewIndex{Schema: c.table.Schema, Table: c.table.Name, Name: name, Partitioned: facts.Table(c.table.Schema, c.table.Name).Partitioned}
	for _, column := range c.columns() {
		x.Columns = append(x.Columns, column.part.Column)
		x.Orders = append(x.Orders, column.part.Order)
	}
	return x
}

// mismatch is a comparison no index serves, and the queries that make it.
type mismatch struct {
	table TableName
	ColumnMismatch
	sources []source
}

type foundIndexes struct {
	candidates []*candidate
	mismatches []*mismatch
}

// judged is one scan as it is weighed.
type judged struct {
	TableScan
	facts    *IndexFacts
	columns  map[string]ColumnFact
	all      map[TableName]map[string]ColumnFact
	spelling IndexSpelling
	rows     float64
}

// findCandidates finds the indexes that the scans of some queries miss, merged, each query's first scan that has a
// finding being enough: a query with none is passed over, with why.
func findCandidates(facts *IndexFacts, columns map[TableName]map[string]ColumnFact, read []queryScans, spelling IndexSpelling, passed passedQueries) *foundIndexes {
	facts.begin()
	byTable := map[TableName][]*IndexFact{}
	for _, x := range facts.Indexes {
		name := TableName{x.Schema, x.Table}
		byTable[name] = append(byTable[name], x)
	}
	out := &foundIndexes{}
	for _, q := range read {
		var reason *PassedOver
		heaviest := -1.0
		found := false
		for _, s := range q.scans {
			s.measure(q.query)
			j := &judged{TableScan: s, facts: facts, columns: columns[s.TableName], all: columns, spelling: spelling}
			c, mismatched, why := j.judge(byTable[s.TableName])
			if c != nil {
				c.sources[0].query = q.query
				out.candidates, found = append(out.candidates, c), true
				continue
			}
			for _, m := range mismatched {
				out.mismatch(s, m, q.query)
				found = true
			}
			if read := cmp.Or(s.Read, s.Rows) * max(s.Loops, 1); read > heaviest {
				reason, heaviest = why, read
			}
		}
		if !found && reason != nil {
			passed.add(q.query, reason)
		}
	}
	out.candidates = mergeCandidates(out.candidates)
	for _, c := range out.candidates {
		c.widen(byTable[c.table])
	}
	return out
}

func (f *foundIndexes) mismatch(s TableScan, m ColumnMismatch, q PlannedQuery) {
	from := source{query: q, scan: s}
	for _, o := range f.mismatches {
		if o.table == s.TableName && o.ColumnMismatch == m {
			o.sources = append(o.sources, from)
			return
		}
	}
	f.mismatches = append(f.mismatches, &mismatch{table: s.TableName, ColumnMismatch: m, sources: []source{from}})
}

// Why a scan has no finding.
var (
	passedSystem   = &PassedOver{Reason: "It reads the database's own tables."}
	passedUnseen   = &PassedOver{Reason: "Its table is one that an index report does not read."}
	passedSmall    = &PassedOver{Reason: "It reads too few rows for an index to help."}
	passedShare    = &PassedOver{Reason: "The scan is a small part of what the query costs."}
	passedWhole    = &PassedOver{Reason: "It asks for every row of its table."}
	passedRest     = &PassedOver{Reason: "Its conditions are ones that no index on a column serves, as an OR, a pattern, or a column inside a calculation."}
	passedMany     = &PassedOver{Reason: "Its conditions keep too many rows for an index to help."}
	passedServed   = &PassedOver{Reason: "An index already begins with the columns it filters by, and the planner chose not to read it."}
	passedWide     = &PassedOver{Reason: "The columns it filters by are too wide for an index."}
	passedRange    = &PassedOver{Reason: "It asks for a range whose ends the database does not keep, so how many rows an index would find is not known."}
	passedNoCounts = "No statistics of the columns it filters by could be read, so how many rows an index would find is not known."
)

// judge weighs a scan: the index it misses, the comparisons that keep any from serving, or why neither.
func (j *judged) judge(indexes []*IndexFact) (*candidate, []ColumnMismatch, *PassedOver) {
	if j.System {
		return nil, nil, passedSystem
	}
	t, ok := j.facts.Tables[j.TableName]
	if !ok {
		return nil, nil, passedUnseen
	}
	if j.rows = j.Rows; j.rows == 0 && t.Rows != nil {
		j.rows = float64(*t.Rows)
	}
	j.Loops = max(j.Loops, 1)
	if j.Read == 0 || j.Read > j.rows {
		j.Read = j.rows
	}
	if !j.measured && slices.ContainsFunc(j.Predicates, func(p ScanPredicate) bool { return j.columns[p.Column].Distinct == 0 }) {
		// A planner without statistics gives a guess of its own, which it does not say.
		j.Kept = 0
	}
	if j.Until > 0 && j.Rest+len(j.Mismatches) == 0 {
		kept := j.Kept
		if len(j.Predicates) == 0 {
			kept = j.Read
		}
		if kept > j.Until {
			j.Read *= j.Until / kept
		}
	}
	switch {
	case j.rows < leastRows || j.Read*j.Loops < leastScanned:
		return nil, nil, passedSmall
	case j.Share > 0 && j.Share < leastShare:
		return nil, nil, passedShare
	}
	best, why := j.best(t)
	if best == nil {
		if len(j.Mismatches) > 0 {
			return nil, j.Mismatches, nil
		}
		return nil, nil, why
	}
	for _, x := range indexes {
		if x.Whole {
			best.carried(x)
		}
	}
	var unread *IndexFact
	for _, x := range indexes {
		if !best.servedBy(x) {
			continue
		}
		if !x.Hidden && x.Invalid == "" {
			return nil, nil, passedServed
		}
		if unread == nil {
			unread = x
		}
	}
	if unread != nil {
		return nil, nil, j.unread(unread)
	}
	return best, nil, nil
}

// unread is the index a query misses, already there and kept from every query: another like it would be one too many.
func (j *judged) unread(x *IndexFact) *PassedOver {
	p := &PassedOver{Reason: "The index " + x.Name + " begins with the columns it filters by, and is hidden from the planner."}
	if x.Invalid != "" {
		p.Reason = "The index " + x.Name + " begins with the columns it filters by, and no query can read it. " + cmp.Or(x.Wait, x.Invalid)
		if x.Wait == "" && j.spelling.Repair != nil {
			p.Remedy = j.spelling.Repair(x)[0].GetSql()
		}
	} else if j.spelling.Show != nil {
		p.Remedy = j.spelling.Show(x)
	}
	return p
}

// weighed is a predicate with the part of the rows it keeps, 1 where that is not known: no fewer than that are found.
type weighed struct {
	ScanPredicate
	part  float64
	known bool
}

func (j *judged) weigh(p ScanPredicate) weighed {
	c := j.columns[p.Column]
	w := weighed{ScanPredicate: p, part: 1}
	one := 0.0
	if c.Distinct > 0 {
		one = (1 - c.Nulls) / c.Distinct
	}
	switch p.Kind {
	case ConditionNull:
		if c.Distinct > 0 {
			w.part, w.known = max(c.Nulls, 1/j.rows), true
		}
	case ConditionEqual:
		if one > 0 {
			w.part, w.known = one, true
		}
	case ConditionIn:
		if one > 0 {
			n := float64(p.Values)
			if p.Values == 0 {
				n = listed
			}
			w.part, w.known = min(1, n*one), true
		}
	}
	return w
}

// variant is a key that might serve, and about how many rows it finds for a call.
type variant struct {
	equal []weighed
	join  *ScanJoin
	// perKey is how many rows each of a join's keys finds.
	perKey float64
	ranged *weighed
	sorted bool
	// spread is a key whose found rests on where the rows wanted lie.
	spread bool
	// found is at most, and sole what the columns compared with one value find alone. rank is found as the keys are
	// compared: a range whose ends are not known is taken to leave a part of what it is given, and a spread key is the last
	// resort.
	found, sole, rank float64
}

func (v *variant) width(j *judged) int {
	n := len(v.equal)
	if v.join != nil {
		n += len(v.join.Columns)
	}
	if v.ranged != nil {
		n++
	}
	if v.sorted {
		n += len(j.Sort)
	}
	return n
}

// best is the narrowest key that finds about as few rows as any, or why none is worth making.
func (j *judged) best(t *TableFact) (*candidate, *PassedOver) {
	var equal, ranges []weighed
	rest, wide, remedies := j.Rest+len(j.Mismatches), false, []string{}
	unknown := false
	uncounted := func(c ColumnFact) {
		if c.Distinct > 0 || c.Refused {
			return
		}
		unknown = true
		if c.Remedy != "" && !slices.Contains(remedies, c.Remedy) {
			remedies = append(remedies, c.Remedy)
		}
	}
	for _, join := range j.Joins {
		for _, c := range join.Columns {
			uncounted(j.columns[c])
		}
		for _, c := range join.Filters {
			uncounted(j.all[join.Other][c])
		}
	}
	for _, p := range j.Predicates {
		c := j.columns[p.Column]
		if c.Refused || j.spelling.KeyLimit > 0 && c.Bytes > j.spelling.KeyLimit {
			wide = true
			rest++
			continue
		}
		w := j.weigh(p)
		uncounted(c)
		same := func(o weighed) bool { return o.Column == p.Column }
		switch {
		case slices.ContainsFunc(equal, same):
			// Two conditions on one column are one place in the key.
		case p.Kind == ConditionRange:
			if !slices.ContainsFunc(ranges, same) {
				ranges = append(ranges, w)
			}
		default:
			equal = append(equal, w)
			ranges = slices.DeleteFunc(ranges, same)
		}
	}
	// The one that keeps the fewest rows first, and one that is not known after the known.
	slices.SortStableFunc(equal, func(a, b weighed) int {
		if a.known != b.known {
			if a.known {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.part, b.part)
	})
	sorts := len(j.Sort) > 0 && j.Limit > 0 && !slices.ContainsFunc(j.Sort, func(p IndexPart) bool { return j.columns[p.Column].Refused })
	if len(equal) == 0 && len(ranges) == 0 && len(j.Joins) == 0 && !sorts {
		switch {
		case wide:
			return nil, passedWide
		case rest > 0:
			return nil, passedRest
		}
		return nil, passedWhole
	}

	var variants []*variant
	add := func(v *variant) {
		v.rank = v.found
		switch {
		case v.ranged != nil && v.ranged.Unseen && j.Kept == 0:
			v.rank = v.found / (2 * closeTo)
		case v.spread:
			v.rank = v.found * closeTo
		}
		if n := v.width(j); n > 0 && n <= mostKeys && j.fits(v) {
			variants = append(variants, v)
		}
	}
	for n := range len(equal) + 1 {
		chosen := equal[:n]
		rows := j.rows
		for _, e := range chosen {
			rows *= e.part
		}
		whole := n == len(equal) && rest == 0 && j.Kept > 0
		matched := func(ranged *weighed) float64 {
			switch {
			case whole && len(ranges) == 0, whole && len(ranges) == 1 && ranged != nil:
				return j.Kept
			case j.Kept > 0:
				return max(rows, j.Kept)
			}
			return rows
		}
		sole := matched(nil)
		add(&variant{equal: chosen, found: sole, sole: sole})
		for i := range ranges[:min(len(ranges), judgedRanges)] {
			add(&variant{equal: chosen, ranged: &ranges[i], found: matched(&ranges[i]), sole: sole})
		}
		if sorts && !slices.ContainsFunc(chosen, func(e weighed) bool {
			return e.Kind == ConditionIn && e.Values != 1 || slices.ContainsFunc(j.Sort, func(p IndexPart) bool { return p.Column == e.Column })
		}) {
			v := &variant{equal: chosen, sorted: true, sole: sole, found: sole}
			// A range on the first column the rows are sorted by is where the reading starts.
			left := slices.ContainsFunc(ranges, func(r weighed) bool { return r.Column != j.Sort[0].Column })
			switch {
			case n == len(equal) && rest == 0 && !left:
				v.found = min(sole, j.Limit)
			case j.Kept > 0:
				// As many as it reads before the rest are met, were the rows that meet them spread evenly.
				v.found, v.spread = min(sole, j.Limit*sole/j.Kept), true
			}
			add(v)
		}
		for i := range j.Joins {
			if v := j.joined(&j.Joins[i], chosen, rows); v != nil {
				add(v)
			}
		}
	}
	least := math.Inf(1)
	for _, v := range variants {
		least = min(least, v.rank)
	}
	few := max(1, fewRows/j.Loops)
	var best *variant
	for _, v := range variants {
		if v.rank > max(least*closeTo, few) {
			continue
		}
		if best == nil || cmp.Or(v.width(j)-best.width(j), cmp.Compare(v.rank, best.rank)) < 0 {
			best = v
		}
	}
	if best == nil || !j.worth(best, t) {
		switch {
		case wide && len(equal) == 0:
			return nil, passedWide
		case unknown:
			return nil, &PassedOver{Reason: passedNoCounts, Remedy: strings.Join(remedies, "\n")}
		case rest > 0 && len(equal) == 0 && len(ranges) == 0 && len(j.Joins) == 0:
			return nil, passedRest
		case j.Kept == 0 && slices.ContainsFunc(ranges, func(r weighed) bool { return r.Unseen }):
			return nil, passedRange
		}
		return nil, passedMany
	}
	return j.candidate(best), nil
}

// worth reports a key that finds few enough of the table's rows for a call to be read in place of it.
func (j *judged) worth(v *variant, t *TableFact) bool {
	if v.found > j.Read*mostFound || v.join != nil && v.join.Rows/j.Loops > j.Read*mostFound {
		return false
	}
	if !j.spelling.LooksUp {
		return true
	}
	pages := j.rows / fewRows
	if t.Bytes != nil && *t.Bytes > 0 {
		pages = float64(*t.Bytes) / lookupPage
	}
	return v.found <= max(pages/lookupPart, 1)
}

// fits reports a key within the engine's limit.
func (j *judged) fits(v *variant) bool {
	if j.spelling.KeyLimit == 0 {
		return true
	}
	bytes, limit := 0, j.spelling.KeyLimit
	add := func(column string) {
		c := j.columns[column]
		bytes += c.Bytes
		if c.KeyLimit > 0 {
			limit = min(limit, c.KeyLimit)
		}
	}
	for _, e := range v.equal {
		add(e.Column)
	}
	if v.join != nil {
		for _, c := range v.join.Columns {
			add(c)
		}
	}
	if v.ranged != nil {
		add(v.ranged.Column)
	}
	if v.sorted {
		for _, p := range j.Sort {
			add(p.Column)
		}
	}
	return bytes <= limit
}

// joined is the key that looks up each row of a join's other side, nil where how many it finds is not known.
func (j *judged) joined(join *ScanJoin, equal []weighed, rows float64) *variant {
	if other, ok := j.facts.Tables[join.Other]; ok && join.Rows == 0 && other.Rows != nil {
		join.Rows = math.Ceil(float64(*other.Rows) * join.Part)
	}
	if join.Rows <= 0 || len(join.Columns) == 0 {
		return nil
	}
	part := 1.0
	for _, c := range join.Columns {
		fact := j.columns[c]
		if fact.Refused || slices.ContainsFunc(equal, func(e weighed) bool { return e.Column == c }) {
			return nil
		}
		if fact.Distinct > 0 {
			part *= (1 - fact.Nulls) / fact.Distinct
		}
	}
	if part == 1 {
		// The other side's key says how many values there are at most, where it is the whole of one.
		if other, ok := j.facts.Tables[join.Other]; ok && other.Rows != nil && *other.Rows > 0 && j.facts.unique(join.Other, join.Key) {
			part = 1 / float64(*other.Rows)
		}
	}
	if part == 1 {
		return nil
	}
	perKey := rows * part
	found := max(1, join.Rows/j.Loops) * max(1, perKey)
	return &variant{equal: equal, join: join, perKey: perKey, found: found, sole: found}
}

// unique reports columns that are the whole key of a unique index of the table.
func (f *IndexFacts) unique(t TableName, columns []string) bool {
	return len(columns) > 0 && slices.ContainsFunc(f.Indexes, func(x *IndexFact) bool {
		return x.Schema == t.Schema && x.Table == t.Name && x.Unique && x.Filter == "" && x.Invalid == "" && len(x.Keys) == len(columns) && begins(x, columns)
	})
}

// about is an estimate of rows as a sentence gives it.
func about(rows float64) string {
	n := math.Max(1, math.Round(rows))
	if n == 1 {
		return "about 1 row"
	}
	digits := fmt.Sprintf("%.0f", n)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return "about " + digits + " rows"
}

// candidate writes out the key chosen.
func (j *judged) candidate(v *variant) *candidate {
	c := &candidate{table: j.TableName, sources: []source{{scan: j.TableScan, found: v.found, alone: v.sole}}}
	c.sources[0].scan.Rows, c.sources[0].scan.Read = j.rows, j.Read
	var group []candidateColumn
	if v.join != nil {
		for i, name := range v.join.Columns {
			to := "another table"
			if i < len(v.join.Key) && v.join.Other.Name != "" {
				to = v.join.Other.Name + "." + v.join.Key[i]
			}
			group = append(group, candidateColumn{IndexPart{Column: name}, fmt.Sprintf("%s is joined to %s, %s for each.", name, to, about(v.perKey))})
		}
	}
	for _, e := range v.equal {
		said := e.Column + " is compared with one value"
		switch e.Kind {
		case ConditionIn:
			said = e.Column + " is compared with a list of values"
		case ConditionNull:
			said = e.Column + " is looked for where it is NULL"
		}
		if e.known {
			rows := j.rows * e.part
			if len(j.Predicates) == 1 && j.Rest+len(j.Mismatches) == 0 && j.Kept > 0 {
				// The planner knows this value, where the part is that of a value like any other.
				rows = j.Kept
			}
			said += ", which " + about(rows) + " of the table match"
		}
		group = append(group, candidateColumn{IndexPart{Column: e.Column}, said + "."})
	}
	if len(group) > 0 {
		c.equal = [][]candidateColumn{group}
	}
	switch {
	case v.sorted:
		for i, p := range oneWay(j.Sort) {
			said := p.Column + " is what the rows are sorted by, so the index gives the first of them without a sort."
			if i > 0 {
				said = p.Column + " is sorted by next."
			}
			c.tail = append(c.tail, candidateColumn{p, said})
		}
	case v.ranged != nil:
		said := v.ranged.Column + " is compared with a range"
		if len(group) > 0 {
			said += ", so it comes after what is compared with one value"
		}
		c.tail = []candidateColumn{{IndexPart{Column: v.ranged.Column}, said + "."}}
	}
	for _, column := range c.columns() {
		if caution := j.columns[column.part.Column].Caution; caution != "" {
			c.cautions = append(c.cautions, caution)
		}
	}
	return c
}

// oneWay is a sort's columns without their directions where one reading of an index, forward or backward, gives them all.
func oneWay(sort []IndexPart) []IndexPart {
	out := slices.Clone(sort)
	if slices.ContainsFunc(out, func(p IndexPart) bool { return p.Order != "DESC" }) {
		return out
	}
	for i := range out {
		out[i].Order = ""
	}
	return out
}

// reversed is a direction as an index read backward gives it.
var reversed = map[string]string{"": "DESC", "DESC": "", "NULLS FIRST": "DESC NULLS LAST", "DESC NULLS LAST": "NULLS FIRST"}

// givesOrder reports parts of an index that give a tail's columns in its order, read one way or the other.
func givesOrder(parts []IndexPart, tail []candidateColumn) bool {
	if len(parts) < len(tail) {
		return false
	}
	forward, backward := true, true
	for i, c := range tail {
		p := parts[i]
		if p.Column != c.part.Column || p.Column == "" || p.Prefix > 0 || p.Collation != "" || p.Class != "" {
			return false
		}
		forward = forward && p.Order == c.part.Order
		backward = backward && p.Order == reversed[c.part.Order]
	}
	return forward || backward
}

// plainly reports an index that any query may read, in the order of its columns.
func plainly(x *IndexFact) bool {
	return x.Invalid == "" && !x.Hidden && x.Filter == "" && x.Shape == IndexOrdered && !x.Attached &&
		!slices.ContainsFunc(x.Keys, func(p IndexPart) bool { return p.Column == "" || p.Prefix > 0 || p.Collation != "" || p.Class != "" })
}

// servedBy reports an index that already serves what the candidate would, were it one that queries read.
func (c *candidate) servedBy(x *IndexFact) bool {
	read := *x
	read.Invalid, x = "", &read
	columns := namesOfKey(slices.Concat(c.equal...))
	if len(columns) > 0 && !serves(x, columns) {
		return false
	}
	if len(c.tail) == 0 {
		return true
	}
	return x.Shape == IndexOrdered && x.Filter == "" && givesOrder(x.Keys[len(columns):], c.tail)
}

// carried takes off the end of the key what every index of its table carries: the key the table's rows are kept by.
func (c *candidate) carried(rows *IndexFact) {
	for n := min(len(c.tail), len(rows.Keys)); n > 0; n-- {
		end := c.tail[len(c.tail)-n:]
		same := len(c.equal) > 0 || n < len(c.tail)
		for i, column := range end {
			same = same && rows.Keys[i].Column == column.part.Column && rows.Keys[i].Order == "" && column.part.Order == ""
		}
		if same {
			c.tail = c.tail[:len(c.tail)-n]
			return
		}
	}
}

func namesOfKey(columns []candidateColumn) []string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = c.part.Column
	}
	return out
}

// lead puts columns first among the candidate's equality columns, and reports whether it could: each group is divided
// where they end in it.
func (c *candidate) lead(columns []string) bool {
	left := slices.Clone(columns)
	var groups [][]candidateColumn
	for _, g := range c.equal {
		if len(left) == 0 {
			groups = append(groups, g)
			continue
		}
		var in, out []candidateColumn
		for _, column := range g {
			if i := slices.Index(left, column.part.Column); i >= 0 {
				in, left = append(in, column), slices.Delete(left, i, i+1)
			} else {
				out = append(out, column)
			}
		}
		if len(out) > 0 && len(left) > 0 {
			return false
		}
		for _, part := range [][]candidateColumn{in, out} {
			if len(part) > 0 {
				groups = append(groups, part)
			}
		}
	}
	if len(left) > 0 {
		return false
	}
	c.equal = groups
	return true
}

// merge takes another candidate of the same table into this one, where this one's key, its columns put in another order,
// serves the other's queries too.
func (c *candidate) merge(o *candidate) bool {
	if c.table != o.table {
		return false
	}
	mine, theirs := namesOfKey(slices.Concat(c.equal...)), namesOfKey(slices.Concat(o.equal...))
	switch {
	case len(o.tail) == 0:
		if len(theirs) > len(mine) || !c.lead(theirs) {
			return false
		}
	case !sameSet(mine, theirs):
		return false
	case !givesOrder(parts(c.tail), o.tail):
		// The same equality columns with another ending: near enough to one index where they alone find few.
		enough := !slices.ContainsFunc(o.sources, func(s source) bool { return s.alone > s.scan.Rows*mostFound })
		if len(mine) == 0 || !enough {
			return false
		}
	}
	for _, s := range o.sources {
		// A query that reads the table twice is one query.
		if !slices.ContainsFunc(c.sources, func(mine source) bool { return mine.query == s.query }) {
			c.sources = append(c.sources, s)
		}
	}
	return true
}

func parts(columns []candidateColumn) []IndexPart {
	out := make([]IndexPart, len(columns))
	for i, c := range columns {
		out[i] = c.part
	}
	return out
}

// mergeCandidates leaves the fewest indexes that serve every query, the widest keeping the narrower's queries, then the
// one whose queries took the most time.
func mergeCandidates(all []*candidate) []*candidate {
	slices.SortStableFunc(all, func(a, b *candidate) int {
		return cmp.Or(len(b.columns())-len(a.columns()), cmp.Compare(b.millis(), a.millis()))
	})
	var out []*candidate
	for _, c := range all {
		if !slices.ContainsFunc(out, func(o *candidate) bool { return o.merge(c) }) {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b *candidate) int { return cmp.Compare(b.millis(), a.millis()) })
	for _, c := range out {
		slices.SortStableFunc(c.sources, func(a, b source) int {
			return cmp.Compare(b.query.GetTotalMillis(), a.query.GetTotalMillis())
		})
	}
	return out
}

// widen finds an index whose whole key begins the candidate's, its columns put in that order where that changes nothing.
func (c *candidate) widen(indexes []*IndexFact) {
	for _, x := range indexes {
		if !plainly(x) || x.Owner != "" || x.Unique || len(x.Include) > 0 || len(x.Keys) >= len(c.columns()) || c.widens != nil && len(x.Keys) <= len(c.widens.Keys) {
			continue
		}
		// Its columns one at a time, so they stand in its order.
		trial := &candidate{equal: slices.Clone(c.equal), tail: c.tail}
		equal := len(slices.Concat(c.equal...))
		ok := !slices.ContainsFunc(x.Keys[:min(len(x.Keys), equal)], func(p IndexPart) bool { return p.Order != "" })
		for i := range x.Keys[:min(len(x.Keys), equal)] {
			ok = ok && trial.lead(x.columns()[:i+1])
		}
		if ok && len(x.Keys) > equal {
			for i, p := range x.Keys[equal:] {
				ok = ok && p == c.tail[i].part
			}
		}
		if ok {
			c.equal, c.widens = trial.equal, x
		}
	}
}

// findings writes the candidates and the mismatches as a report's.
func (f *foundIndexes) findings(facts *IndexFacts, spelling IndexSpelling) []*dbselectv1.IndexFinding {
	taken := facts.names()
	out := make([]*dbselectv1.IndexFinding, 0, len(f.candidates)+len(f.mismatches))
	for _, c := range f.candidates {
		x := taken.index(c.index(facts, ""), spelling)
		b := facts.finding(dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISSING, c.table, c.sources)
		b.Index, b.Statements, b.Cautions = new(x.Name), spelling.Create(x), c.cautions
		for _, column := range c.columns() {
			b.Columns = append(b.Columns, column.part.String())
			b.Reasons = append(b.Reasons, column.why)
		}
		if c.widens != nil {
			b.WidensIndex, b.WidensDefinition = new(c.widens.Name), new(c.widens.Definition)
		}
		for _, s := range c.sources {
			if s.trial != nil {
				b.TriedWith = new(s.trial.With)
			}
		}
		made := &IndexFact{Shape: IndexOrdered, Keys: parts(c.columns())}
		for _, k := range facts.Keys {
			if k.Schema == c.table.Schema && k.Table == c.table.Name && serves(made, k.Columns) &&
				!slices.ContainsFunc(facts.Indexes, func(x *IndexFact) bool { return x.Schema == k.Schema && x.Table == k.Table && serves(x, k.Columns) }) {
				b.ForeignKeys = append(b.ForeignKeys, k.Name)
			}
		}
		out = append(out, b.Build())
	}
	for _, m := range f.mismatches {
		b := facts.finding(dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_MISMATCH, m.table, m.sources)
		b.Index, b.Columns, b.Cautions = new(m.Column), []string{m.Column}, []string{m.Why}
		out = append(out, b.Build())
	}
	return out
}

func (f *IndexFacts) finding(kind dbselectv1.IndexFindingKind, table TableName, sources []source) dbselectv1.IndexFinding_builder {
	t := f.Table(table.Schema, table.Name)
	b := dbselectv1.IndexFinding_builder{
		Kind: kind.Enum(), Schema: new(table.Schema), Table: new(table.Name),
		TableRows: t.Rows, TableBytes: t.Bytes, TableWrites: t.Writes,
	}
	if t.Rows == nil && len(sources) > 0 && sources[0].scan.Rows > 0 {
		b.TableRows = new(uint64(sources[0].scan.Rows))
	}
	for _, s := range sources {
		q := dbselectv1.CandidateQuery_builder{
			Query: s.query.QueryStatistic, Operation: new(s.scan.Operation),
			RowsRead: rounded(cmp.Or(s.scan.Read, s.scan.Rows)), Loops: rounded(max(s.scan.Loops, 1)),
		}
		if s.found > 0 {
			q.RowsFound = new(math.Ceil(s.found))
		}
		if s.trial != nil && s.trial.Before > 0 {
			q.CostBefore, q.CostAfter = new(s.trial.Before), new(s.trial.After)
		}
		b.Queries = append(b.Queries, q.Build())
	}
	return b
}
