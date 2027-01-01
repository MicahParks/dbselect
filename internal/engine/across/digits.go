package across

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// A number's digits are text, which SQLite compares with a number by making a float of it, or of the number 15 digits:
// either way two numbers that differ may be equal. So a column of digits is taken only where it is compared as itself.

var aLiteral = regexp.MustCompile(`^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?`)

// keepsDigits are functions that make of digits no number to compare, and what adds them.
var keepsDigits = []string{"DECIMAL_SUM", "COUNT", "LENGTH", "TYPEOF", "QUOTE", "GROUP_CONCAT", "STRING_AGG", "JSON_ARRAY", "JSON_OBJECT", "JSON_GROUP_ARRAY", "PRINTF", "FORMAT", "CAST"}

// calculates are the marks of an operator that a comparison's side goes on with.
const calculates = "+-*/%|&~"

type digitsReader struct {
	sql    []rune
	tokens []sqlsplit.Token
	// known reports the name of a column of digits, and column that of any.
	known, column func(name string) bool
	// aliases are the names a statement gives such columns.
	aliases []string
	// compared are the names of the parameters they are compared with, by the place of each in the statement.
	compared map[string]int
	// met are the columns of digits found as values, and covered those of a BETWEEN or an IN that is allowed.
	met     []int
	covered map[int]bool
}

func (d *digitsReader) mark(i int, marks string) bool {
	return i >= 0 && i < len(d.tokens) && d.tokens[i].Kind == sqlsplit.Mark && strings.Contains(marks, d.tokens[i].Text)
}

func (d *digitsReader) word(i int, words ...string) bool {
	return i >= 0 && i < len(d.tokens) && d.tokens[i].Kind == sqlsplit.Word && slices.Contains(words, strings.ToUpper(d.tokens[i].Text))
}

func (d *digitsReader) named(i int) bool {
	return i >= 0 && i < len(d.tokens) && (d.tokens[i].Kind == sqlsplit.Word || d.tokens[i].Kind == sqlsplit.Quoted)
}

func (d *digitsReader) name(i int) string { return d.tokens[i].Name(sqlsplit.SQLite).Text }

// digits is the column of digits named from the token at i on, and the token after it.
func (d *digitsReader) digits(i int) (end int, ok bool) {
	if !d.named(i) || d.mark(i-1, ".") {
		return i, false
	}
	end = i + 1
	for d.mark(end, ".") && d.named(end+1) {
		end += 2
	}
	last := d.name(end - 1)
	if d.mark(end, "(.") {
		return i, false
	}
	return end, d.known(last) || end == i+1 && slices.ContainsFunc(d.aliases, func(a string) bool { return strings.EqualFold(a, last) })
}

// before is the first token of the column of digits that ends before the token at i.
func (d *digitsReader) before(i int) (start int, ok bool) {
	for start = i - 1; d.mark(start-1, ".") && d.named(start-2); start -= 2 {
	}
	end, ok := d.digits(start)
	return start, ok && end == i
}

// value is a value from the token at i on that digits may be compared with, and the token after it.
func (d *digitsReader) value(i int) (end int, ok bool) {
	if i >= len(d.tokens) {
		return i, false
	}
	if end, ok := d.digits(i); ok {
		d.met = append(d.met, i)
		return end, true
	}
	if d.word(i, "NULL") || d.tokens[i].Kind == sqlsplit.Literal && strings.HasPrefix(d.tokens[i].Text, "'") {
		return i + 1, true
	}
	if d.mark(i, ":") && d.named(i+1) && d.tokens[i+1].Offset == d.tokens[i].End {
		if d.compared == nil {
			d.compared = map[string]int{}
		}
		d.compared[strings.ToLower(d.name(i+1))] = d.tokens[i].Offset
		return i + 2, true
	}
	from := d.tokens[i].Offset
	literal := aLiteral.FindString(string(d.sql[from:min(from+400, len(d.sql))]))
	if literal == "" || !plainly(literal) {
		return i, false
	}
	for end = i; end < len(d.tokens) && d.tokens[end].Offset < from+len(literal); end++ {
	}
	return end, true
}

// plainly reports a number that SQLite writes as text with every digit: an integer of 64 bits, or one of 15 digits.
func plainly(number string) bool {
	if _, err := strconv.ParseInt(number, 10, 64); err == nil {
		return true
	}
	before, _, _ := cutExponent(strings.TrimLeft(number, "+-"))
	return len(strings.Trim(strings.Replace(before, ".", "", 1), "0")) <= 15
}

// compares is an operator that compares two values, from the token at i on.
func (d *digitsReader) compares(i int) (end int, ok bool) {
	end = i
	for d.mark(end, "<>=!") && end < i+2 {
		end++
	}
	if end > i {
		return end, true
	}
	if !d.word(i, "IS") {
		return i, false
	}
	if end++; d.word(end, "NOT") {
		end++
	}
	if d.word(end, "DISTINCT") && d.word(end+1, "FROM") {
		end += 2
	}
	return end, true
}

// side reports that the comparison of the value that ends before the token at i goes no further.
func (d *digitsReader) side(i int) bool { return !d.mark(i, calculates) && !d.word(i, "COLLATE") }

// allowed reports a column of digits, from one token to another, that stands where its digits are compared by their
// value, or not at all.
func (d *digitsReader) allowed(start, end int, list bool) bool {
	if d.mark(start-1, calculates) || !d.side(end) {
		return false
	}
	// A comparison to its right.
	at := end
	if d.word(at, "ISNULL", "NOTNULL") || d.word(at, "NOT") && d.word(at+1, "NULL") {
		return true
	}
	if d.word(at, "NOT") {
		at++
	}
	d.met = nil
	cover := func() bool {
		for _, i := range d.met {
			d.covered[i] = true
		}
		return true
	}
	switch {
	case d.word(at, "BETWEEN"):
		next, ok := d.value(at + 1)
		if !ok || !d.word(next, "AND") {
			return false
		}
		next, ok = d.value(next + 1)
		return ok && d.side(next) && !d.follows(start) && cover()
	case d.word(at, "IN"):
		if !d.mark(at+1, "(") || d.follows(start) {
			return false
		}
		for at += 2; ; at++ {
			next, ok := d.value(at)
			if !ok {
				return false
			}
			if at = next; d.mark(at, ")") {
				return cover()
			}
			if !d.mark(at, ",") {
				return false
			}
		}
	}
	if after, ok := d.compares(end); ok {
		next, ok := d.value(after)
		return ok && d.side(next) && !d.follows(start)
	}
	// Or one to its left.
	for from := start - 1; from > max(start-5, 0); from-- {
		if after, ok := d.compares(from); ok && after == start && !d.mark(from-1, "<>=!") {
			return d.left(from)
		}
	}
	if list || d.word(start-1, "BY") && (d.mark(end, ",);") || end == len(d.tokens) || d.word(end, "ASC", "DESC", "NULLS", "LIMIT", "HAVING", "ORDER", "ROWS")) {
		return true
	}
	argument := (d.mark(start-1, "(,") || d.word(start-1, "DISTINCT")) && (d.mark(end, "),") || d.word(end, "AS", "ORDER"))
	return argument && slices.Contains(keepsDigits, d.function(start))
}

// follows reports a value that the operator before it takes, and not the one after it: a = b = c is (a = b) = c.
func (d *digitsReader) follows(start int) bool {
	if d.mark(start-1, "<>=!") || d.word(start-1, "IS", "BETWEEN", "LIKE", "GLOB", "REGEXP", "MATCH", "ESCAPE") ||
		d.word(start-1, "NOT") && d.word(start-2, "IS") || d.word(start-1, "FROM") && d.word(start-2, "DISTINCT") && d.word(start-3, "IS", "NOT") {
		return true
	}
	if !d.word(start-1, "AND") {
		return false
	}
	for i := start - 2; i >= 0 && d.tokens[i].Depth >= d.tokens[start].Depth; i-- {
		if d.tokens[i].Depth > d.tokens[start].Depth {
			continue
		}
		if d.word(i, "BETWEEN") {
			return true
		}
		if d.word(i, "AND", "OR", "WHERE", "ON", "HAVING", "WHEN", "SELECT") {
			return false
		}
	}
	return false
}

// left reports that what ends before the operator at i may be compared with digits.
func (d *digitsReader) left(i int) bool {
	if start, ok := d.before(i); ok {
		return !d.mark(start-1, calculates)
	}
	// A literal is one token, or a number's few.
	for start := i - 1; start >= max(0, i-6); start-- {
		if end, ok := d.value(start); ok && end == i {
			if d.mark(start-1, "-+") || d.mark(start-1, ".") {
				continue
			}
			return !d.mark(start-1, calculates)
		}
	}
	return false
}

// past is the token after the parenthesis that closes the one at i.
func (d *digitsReader) past(i int) int {
	for end := i + 1; end < len(d.tokens); end++ {
		if d.mark(end, ")") && d.tokens[end].Depth == d.tokens[i].Depth {
			return end + 1
		}
	}
	return len(d.tokens)
}

// function is the name of the one that the token at i is an argument of.
func (d *digitsReader) function(i int) string {
	depth := d.tokens[i].Depth
	for i--; i > 0; i-- {
		if d.mark(i, "(") && d.tokens[i].Depth == depth-1 {
			if d.tokens[i-1].Kind == sqlsplit.Word {
				return strings.ToUpper(d.tokens[i-1].Text)
			}
			return ""
		}
	}
	return ""
}

// sum is the token after a decimal_sum() that begins at the one at i. Its text has no collation to be compared by.
func (d *digitsReader) sum(i int) (end int, ok bool) {
	if !d.word(i, "DECIMAL_SUM") || !d.mark(i+1, "(") {
		return i, false
	}
	return d.past(i + 1), true
}

// check refuses a column of digits in any other place.
func (d *digitsReader) check() error {
	d.covered = map[int]bool{}
	refused := func(i int) error {
		name := d.name(i)
		instead := "the column itself"
		if of, ok := strings.CutSuffix(name, digitsSuffix); ok {
			instead = of
		}
		return &NameError{At: d.tokens[i].Offset, Message: quote(name) + " is a number's digits as text: select, sort, or group by it, add it with decimal_sum(), or compare it with a number in quotes or with another column of digits. " +
			"Anywhere else, in a subquery too, use " + instead}
	}
	// The statement's own lists, and in which of them a column of digits is a whole part.
	var arms [][]int
	lists := map[int]bool{}
	var sums []string
	selects, sorts, item, begun := false, false, 0, 0
	for i := 0; i <= len(d.tokens); i++ {
		if i < len(d.tokens) && d.tokens[i].Depth > 0 {
			continue
		}
		ends := i == len(d.tokens) || d.mark(i, ",;")
		closes := d.word(i, "FROM", "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "WINDOW", "UNION", "INTERSECT", "EXCEPT") && (!d.word(i, "FROM") || !d.word(i-1, "DISTINCT") || i <= begun+1)
		if (ends || closes) && (selects || sorts) && begun < i {
			end, ok := d.digits(begun)
			sum := false
			if !ok && selects {
				end, sum = d.sum(begun)
			}
			if ok || sum {
				switch {
				case sorts:
					lists[begun] = end == i || d.word(end, "ASC", "DESC", "NULLS")
				case end == i || d.word(end, "AS") || d.named(end) && end+1 == i:
					lists[begun], arms[len(arms)-1] = true, append(arms[len(arms)-1], item)
					if end == i {
						break
					}
					// The alias is no use of the column.
					lists[i-1] = true
					switch alias := d.name(i - 1); {
					case d.known(alias) || d.column(alias) && !sum:
					case sum:
						sums = append(sums, alias)
					default:
						d.aliases = append(d.aliases, alias)
					}
				}
			}
			item++
		}
		switch {
		case d.word(i, "SELECT"):
			selects, sorts, item, begun = true, false, 0, i+1
			arms = append(arms, nil)
			if d.word(begun, "DISTINCT", "ALL") {
				begun++
			}
		case closes:
			selects = false
			if sorts = d.word(i, "GROUP", "ORDER") && d.word(i+1, "BY"); sorts {
				begun = i + 2
			}
		case ends:
			begun = i + 1
		}
	}
	for i := 0; i < len(d.tokens); i++ {
		_, sum := d.sum(i)
		alias := !lists[i] && d.named(i) && !d.mark(i+1, "(.") && !d.mark(i-1, ".") && slices.ContainsFunc(sums, func(a string) bool { return strings.EqualFold(a, d.name(i)) })
		if sum && !lists[i] && !slices.Contains(keepsDigits, d.function(i)) || alias {
			return &NameError{At: d.tokens[i].Offset, Message: "decimal_sum() gives text, to be shown and not compared or sorted by: use sum() there, or CAST(decimal_sum(…) AS REAL)"}
		}
		end, ok := d.digits(i)
		if !ok {
			continue
		}
		if !d.allowed(i, end, lists[i]) && !d.covered[i] {
			return refused(end - 1)
		}
		i = end - 1
	}
	for _, arm := range arms {
		if !slices.Equal(arm, arms[0]) {
			return &NameError{Message: "a column of digits has a number beside it in the other SELECT: name such a column in the same place of each, or in none"}
		}
	}
	return nil
}

// checkDigits refuses a statement that uses a column of digits where SQLite would compare it as some other number, and
// returns the parameters that such a column is compared with.
func (s *statement) checkDigits(sql string) (map[string]int, error) {
	is := func(hidden bool) func(string) bool {
		return func(name string) bool {
			return slices.ContainsFunc(s.relations, func(r *relation) bool {
				return slices.ContainsFunc(r.columns, func(c column) bool { return c.hidden == hidden && strings.EqualFold(c.name, name) })
			})
		}
	}
	d := &digitsReader{sql: []rune(sql), tokens: sqlsplit.Tokens(sql, sqlsplit.SQLite), known: is(true), column: is(false)}
	if err := d.check(); err != nil {
		return nil, err
	}
	return d.compared, nil
}

// checkParameters refuses a number whose digits are not all kept on the way to what they are compared with.
func checkParameters(compared map[string]int, given []*dbselectv1.QueryParameter) error {
	for _, p := range given {
		at, ok := compared[strings.ToLower(strings.TrimLeft(p.GetName(), ":"))]
		if ok && !p.GetIsNull() && p.GetType() != dbselectv1.ParameterType_PARAMETER_TYPE_TEXT && !plainly(strings.TrimSpace(p.GetText())) {
			return &NameError{At: at, Message: "the value of :" + p.GetName() + " has more digits than a number in SQLite: give it the type Text"}
		}
	}
	return nil
}
