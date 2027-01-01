package engine

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	auto     = dbselectv1.ParameterType_PARAMETER_TYPE_AUTO
	number   = dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER
	boolean  = dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN
	date     = dbselectv1.ParameterType_PARAMETER_TYPE_DATE
	dateTime = dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME
)

// ErrParameterValue is a value that cannot be bound as its type.
var ErrParameterValue = errors.New("a value cannot be sent")

// ParametersNeeded refuses a run of statements that hold a placeholder with no value, or with one that is not of its
// type: the names of each. It never holds a value, which is the customer's data.
type ParametersNeeded struct {
	Missing    []string
	Unreadable []string
}

func (e *ParametersNeeded) Error() string {
	if len(e.Missing) > 0 {
		return "nothing ran: no value was given for " + marked(e.Missing)
	}
	return "nothing ran: the value is not one of its type for " + marked(e.Unreadable)
}

// marked are placeholders' names as the text writes them: :name, and SQL*Plus's &name, whose name holds its &.
func marked(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		if out[i] = name; !strings.HasPrefix(name, "&") {
			out[i] = ":" + name
		}
	}
	return strings.Join(out, ", ")
}

// needed refuses items where AskParameters is set and one of them holds a placeholder without a value of its type.
func (p ExecParams) needed(items []sqlsplit.Item) error {
	if !p.AskParameters || !p.divided {
		return nil
	}
	var needed ParametersNeeded
	seen := map[string]bool{}
	for _, it := range items {
		for _, ph := range it.Placeholders() {
			if _, set := it.Variable(ph.Name); set || seen[ph.Name] {
				continue
			}
			seen[ph.Name] = true
			param := p.parameter(ph.Name)
			if param == nil {
				needed.Missing = append(needed.Missing, ph.Name)
			} else if _, err := valueOf(param, ph); err != nil {
				needed.Unreadable = append(needed.Unreadable, ph.Name)
			}
		}
	}
	if len(needed.Missing)+len(needed.Unreadable) == 0 {
		return nil
	}
	return &needed
}

// names are the placeholders of one statement that the run binds values for, each once: not one the script gives.
func (p ExecParams) names(it sqlsplit.Item) []string {
	if len(p.Parameters) == 0 || !p.divided {
		return nil
	}
	var out []string
	for _, ph := range it.Placeholders() {
		if _, set := it.Variable(ph.Name); !set && !slices.Contains(out, ph.Name) {
			out = append(out, ph.Name)
		}
	}
	return out
}

func (p ExecParams) parameter(name string) *dbselectv1.QueryParameter {
	for _, q := range p.Parameters {
		if q.GetName() == name {
			return q
		}
	}
	return nil
}

// nameWords take a table's, a column's, or another object's name next, which no parameter stands for.
var nameWords = []string{"FROM", "JOIN", "INTO", "UPDATE", "TABLE", "VIEW", "INDEX", "SCHEMA", "DATABASE", "SEQUENCE", "COLUMN", "SET", "USE", "AS", "BY", "DESCRIBE"}

// PlacedPlaceholder is a placeholder of a query tab's text, and why the database may refuse a parameter there.
type PlacedPlaceholder struct {
	Name         string
	Misplacement dbselectv1.Misplacement
}

// Placeholders are those of every statement of a script that the script does not give a value, in their order. One no
// value can be bound for is left out: the run says why.
func Placeholders(sql string, syntax sqlsplit.Syntax) []PlacedPlaceholder {
	var out []PlacedPlaceholder
	for _, it := range sqlsplit.Script(sql, syntax) {
		for _, ph := range it.Placeholders() {
			if _, set := it.Variable(ph.Name); !set && ph.Unbindable == "" {
				out = append(out, PlacedPlaceholder{Name: ph.Name, Misplacement: misplacement(it.SQL, ph, syntax)})
			}
		}
	}
	return out
}

func misplacement(sql string, ph sqlsplit.Placeholder, syntax sqlsplit.Syntax) dbselectv1.Misplacement {
	switch {
	case ph.Kind == sqlsplit.PlaceholderName:
		return dbselectv1.Misplacement_MISPLACEMENT_UNSPECIFIED
	case !sqlsplit.TakesParameters(sql, syntax):
		return dbselectv1.Misplacement_MISPLACEMENT_STATEMENT
	case slices.Contains(nameWords, ph.After):
		return dbselectv1.Misplacement_MISPLACEMENT_NAME
	case ph.Listed:
		return dbselectv1.Misplacement_MISPLACEMENT_LIST
	}
	return dbselectv1.Misplacement_MISPLACEMENT_UNSPECIFIED
}

// Value is one value bound for a placeholder, read by its type.
type Value struct {
	// Type is AUTO, TEXT, NUMBER, BOOLEAN, DATE, or DATE_TIME: an AUTO is text the database types, and one where a
	// number of rows goes was read as a NUMBER.
	Type dbselectv1.ParameterType
	Null bool
	// Text is a text's characters, a number without a leading plus sign, or a date and time as every engine's cast
	// reads it: YYYY-MM-DD HH:MM:SS, a fraction and an offset as +HH:MM after it.
	Text string
	Bool bool
	// Exponent is a number written with one: a double. Any other is exact, of Precision digits, Scale of them after
	// its point.
	Exponent         bool
	Precision, Scale int
	// Zone is a date and time with an offset, and Fraction the digits of its second's.
	Zone     bool
	Fraction int
	// After is the word before the placeholder.
	After string
}

// Integer is a number that is whole and fits 64 bits.
func (v Value) Integer() (int64, bool) {
	if v.Type != number || v.Exponent || v.Scale > 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(v.Text, 10, 64)
	return n, err == nil
}

// Number is what a driver that takes no decimal is handed for a number: an integer, a double where it was written as
// one or has more digits than a decimal of the engine's, and else its text, exact, for an expression that casts it.
func (v Value) Number(maxPrecision int) (arg any, exact bool) {
	if n, ok := v.Integer(); ok {
		return n, false
	}
	if v.Exponent || v.Precision > maxPrecision {
		f, _ := strconv.ParseFloat(v.Text, 64)
		return f, false
	}
	return v.Text, true
}

var (
	aNumber = regexp.MustCompile(`^[+-]?(?:\d+(?:\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)
	aTime   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:[ Tt](\d{2}:\d{2})(:\d{2})?(?:\.(\d{1,9}))?(?: ?([Zz]|[+-]\d{2}(?::?\d{2})?))?)?$`)
)

// countWords take a number of rows next.
var countWords = []string{"LIMIT", "OFFSET", "TOP", "FIRST", "NEXT", "SKIP", "FETCH", "ROWS"}

// valueOf reads a placeholder's value by its type. The error says nothing of the value.
func valueOf(param *dbselectv1.QueryParameter, ph sqlsplit.Placeholder) (Value, error) {
	v := Value{Type: param.GetType(), Null: param.GetIsNull(), Text: param.GetText(), After: ph.After}
	if v.Type == dbselectv1.ParameterType_PARAMETER_TYPE_UNSPECIFIED {
		v.Type = auto
	}
	if v.Null {
		v.Text = ""
		return v, nil
	}
	trimmed := strings.TrimSpace(v.Text)
	if v.Type == auto && slices.Contains(countWords, ph.After) && aNumber.MatchString(trimmed) {
		v.Type = number
	}
	wrong := func(what string) error {
		return fmt.Errorf("%w: the value of %s is not %s", ErrParameterValue, marked([]string{ph.Name}), what)
	}
	switch v.Type {
	case number:
		m := aNumber.FindStringSubmatch(trimmed)
		if m == nil {
			return v, wrong("a number")
		}
		v.Text = strings.TrimPrefix(trimmed, "+")
		if v.Exponent = m[1] != ""; v.Exponent {
			break
		}
		digits, negative := strings.CutPrefix(v.Text, "-")
		whole, fraction, _ := strings.Cut(digits, ".")
		whole = strings.TrimLeft(whole, "0")
		v.Scale, v.Precision = len(fraction), max(1, len(whole)+len(fraction))
		v.Text = whole
		if whole == "" {
			v.Text = "0"
		}
		if fraction != "" {
			v.Text += "." + fraction
		}
		if negative {
			v.Text = "-" + v.Text
		}
	case boolean:
		switch strings.ToLower(trimmed) {
		case "true":
			v.Bool = true
		case "false":
		default:
			return v, wrong("true or false")
		}
	case date:
		if _, err := time.Parse(time.DateOnly, trimmed); err != nil {
			return v, wrong("a date as YYYY-MM-DD")
		}
		v.Text = trimmed
	case dateTime:
		if !v.readTime(trimmed) {
			return v, wrong("a date and time as YYYY-MM-DD HH:MM:SS")
		}
	}
	return v, nil
}

func (v *Value) readTime(text string) bool {
	m := aTime.FindStringSubmatch(text)
	if m == nil || m[3] == "" && m[4] != "" {
		return false
	}
	day, clock, seconds, fraction, offset := m[1], m[2], m[3], m[4], strings.ReplaceAll(strings.ToUpper(m[5]), ":", "")
	if clock == "" {
		clock = "00:00"
	}
	if seconds == "" {
		seconds = ":00"
	}
	if _, err := time.Parse(time.DateTime, day+" "+clock+seconds); err != nil {
		return false
	}
	v.Text = day + " " + clock + seconds
	if fraction != "" {
		v.Fraction, v.Text = len(fraction), v.Text+"."+fraction
	}
	switch {
	case offset == "":
		return true
	case offset == "Z":
		offset = "+0000"
	case len(offset) == 3:
		offset += "00"
	}
	v.Zone, v.Text = true, v.Text+offset[:3]+":"+offset[3:]
	return offset[1:3] < "19" && offset[3:] < "60"
}

// Binder is how one engine's console sends a statement's values: Mark writes the nth of them, from 1, in the
// statement's text, and gives what the driver binds there. The text says nothing of a value but its type and size.
type Binder struct {
	Syntax sqlsplit.Syntax
	Mark   func(n int, v Value) (mark string, arg any, err error)
	// Refuses is why a statement holding placeholders cannot run, nil where it can.
	Refuses func(sql string, syntax sqlsplit.Syntax) error
	// Each numbers a value again at every place it stands, for a mark that names none: ?.
	Each bool
	// Mistyped are the codes of the refusals a value of another type may end: a comparison of two types, a text that
	// is no number.
	Mistyped []string
	// Unread are the codes of a refusal to read the statement, which a parameter where none can go ends in.
	Unread []string
}

// Bound is a statement as the engine runs it.
type Bound struct {
	SQL  string
	Args []any
	// Places are the index in Args of each value the text names, in their order in it.
	Places []int

	binder Binder
	marks  []mark
	item   sqlsplit.Item
}

// mark is what stands for a placeholder of the statement.
type mark struct {
	sqlsplit.Placeholder
	text  string
	arg   int
	typed bool
	// set is one the script gave its value.
	set bool
	// at and length are its place in the bound text, in characters.
	at, length int
	misplaced  dbselectv1.Misplacement
}

// Bind writes the placeholders of it, one statement, as b's own parameters, and one that names an object as that name in
// quotes. A statement without one, or a run that was given no Parameters and asks for none, stands as it was.
func (p ExecParams) Bind(it sqlsplit.Item, b Binder) (*Bound, error) {
	sql := it.SQL
	bound := &Bound{SQL: sql, binder: b, item: it}
	if len(p.Parameters) == 0 && !p.AskParameters || b.Mark == nil {
		return bound, nil
	}
	r := []rune(sql)
	var out strings.Builder
	from, length := 0, 0
	write := func(s string) {
		out.WriteString(s)
		length += utf8.RuneCountInString(s)
	}
	for _, ph := range it.Placeholders() {
		param := p.parameter(ph.Name)
		text, set := it.Variable(ph.Name)
		if set {
			var err error
			if param, err = variableValue(ph, text); err != nil {
				return nil, err
			}
		}
		if param == nil {
			continue
		}
		m := mark{Placeholder: ph, misplaced: misplacement(sql, ph, b.Syntax), arg: -1, set: set}
		again := slices.IndexFunc(bound.marks, func(m mark) bool { return m.Name == ph.Name && m.Kind == ph.Kind })
		if ph.Kind == sqlsplit.PlaceholderName {
			name, err := quotedName(param)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrParameterValue, marked([]string{ph.Name}), err)
			}
			m.text = name
		} else if again >= 0 && !b.Each {
			m.text, m.arg, m.typed = bound.marks[again].text, bound.marks[again].arg, bound.marks[again].typed
		} else {
			v, err := valueOf(param, ph)
			if err != nil {
				return nil, err
			}
			text, arg, err := b.Mark(len(bound.Args)+1, v)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrParameterValue, marked([]string{ph.Name}), err)
			}
			m.text, m.arg, m.typed = text, len(bound.Args), v.Type != auto
			bound.Args = append(bound.Args, arg)
		}
		write(string(r[from:ph.Offset]))
		m.at = length
		write(ph.Open + m.text + ph.Close)
		m.length = length - m.at
		bound.marks = append(bound.marks, m)
		if m.arg >= 0 {
			bound.Places = append(bound.Places, m.arg)
		}
		from = ph.Offset + ph.Length
	}
	if len(bound.marks) == 0 {
		return bound, nil
	}
	if b.Refuses != nil && len(bound.Args) > 0 {
		if err := b.Refuses(sql, b.Syntax); err != nil {
			return nil, err
		}
	}
	write(string(r[from:]))
	bound.SQL = out.String()
	return bound, nil
}

// Send is send for the bound statement's run. Its end names what was bound. A refusal's position is moved to the
// text the customer wrote, the parameters it may name are mapped to their placeholders, and one a placeholder may be
// the cause of says how.
func (b *Bound) Send(send Send) Send {
	if len(b.marks) == 0 && !b.item.Moved() {
		return send
	}
	return func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasDone():
			var names []string
			for _, m := range b.marks {
				if !m.set && !slices.Contains(names, m.Name) {
					names = append(names, m.Name)
				}
			}
			e.GetDone().SetParameters(names)
		case e.HasFailed():
			qe := e.GetFailed().GetError()
			at := b.origin(qe)
			qe.SetParameters(b.sent())
			if hint := b.hint(qe, at); hint != "" {
				qe.SetHint(strings.TrimSpace(qe.GetHint() + " " + hint))
			}
			if position := qe.GetPosition(); position > 0 {
				qe.SetPosition(uint32(b.item.Origin(int(position)-1)) + 1)
			}
		}
		return send(e)
	}
}

// sent is each placeholder as the text named it, where a mark names one: not ?.
func (b *Bound) sent() []*dbselectv1.SentParameter {
	if b.binder.Each {
		return nil
	}
	var out []*dbselectv1.SentParameter
	for i, m := range b.marks {
		if m.arg < 0 || slices.ContainsFunc(b.marks[:i], func(before mark) bool { return before.Name == m.Name && before.arg >= 0 }) {
			continue
		}
		out = append(out, dbselectv1.SentParameter_builder{Name: &m.Name, SentAs: new(parameterName.FindString(m.text))}.Build())
	}
	return out
}

// parameterName is the parameter in a mark, whose cast is around it.
var parameterName = regexp.MustCompile(`[$@:{]\w+`)

// origin moves a refusal's position from the bound text to the written one, and returns the placeholder it is at,
// nil where it is at none.
func (b *Bound) origin(qe *dbselectv1.QueryError) *mark {
	if qe.GetPosition() == 0 {
		return nil
	}
	at := int(qe.GetPosition()) - 1
	moved := at
	for i, m := range b.marks {
		if at < m.at {
			break
		}
		if at < m.at+m.length {
			qe.SetPosition(uint32(m.Offset) + 1)
			return &b.marks[i]
		}
		moved = at - (m.at + m.length) + m.Offset + m.Length
	}
	qe.SetPosition(uint32(moved) + 1)
	return nil
}

// hint says what a placeholder may have to do with a refusal, empty where nothing says it has. at is the placeholder
// the refusal is at.
func (b *Bound) hint(qe *dbselectv1.QueryError, at *mark) string {
	for _, m := range b.marks {
		switch m.misplaced {
		case dbselectv1.Misplacement_MISPLACEMENT_STATEMENT:
			return "This kind of statement takes no parameters: write the value of " + marked([]string{m.Name}) + " in the query."
		case dbselectv1.Misplacement_MISPLACEMENT_NAME:
			return marked([]string{m.Name}) + " stands where a name goes. A parameter carries a value, never a table's or a column's name: write the name in the query."
		}
	}
	var untyped []string
	for _, m := range b.marks {
		if !m.typed && m.arg >= 0 && !slices.Contains(untyped, m.Name) {
			untyped = append(untyped, m.Name)
		}
	}
	switch {
	case slices.Contains(b.binder.Mistyped, qe.GetCode()):
		if len(untyped) == 0 {
			return "The database may want another type for a parameter: change it, or write a cast around the placeholder."
		}
		return "The database may need the type of " + marked(untyped) + ": choose one in place of Auto, or write a cast around the placeholder."
	case at != nil && slices.Contains(b.binder.Unread, qe.GetCode()):
		return "The database stopped at " + marked([]string{at.Name}) + ". A parameter carries one value: it cannot be a name, a keyword, or a part of the query."
	}
	return ""
}
