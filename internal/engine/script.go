package engine

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Refusal is a command, or a variable, of a script that a run cannot hold.
type Refusal struct {
	// Name is the command's or the variable's, as its client writes it.
	Name string
	// Why says what it is refused for and what to use in its place.
	Why string
	// Offset and Length are its place in the script, in characters, and Line its line, from 1.
	Offset, Length, Line int
}

// CommandsRefused refuses a run that holds a command no run can: a file's, a shell's, another connection's. Nothing of
// the run has run.
type CommandsRefused struct {
	Refusals []Refusal
}

func (e *CommandsRefused) Error() string {
	lines := make([]string, len(e.Refusals))
	for i, r := range e.Refusals {
		lines[i] = fmt.Sprintf("line %d: %s: %s", r.Line, r.Name, r.Why)
	}
	return "nothing ran: " + strings.Join(lines, "; ")
}

// Script is what a run executes of SQL, its Commands among them: the item at Cursor where it is set, else every one to
// the command that ends the script. It refuses as Pick does, and with *CommandsRefused a run that holds a command it
// cannot run. Without Commands it is Statements.
func (p ExecParams) Script(syntax sqlsplit.Syntax) ([]sqlsplit.Item, error) {
	if !p.Commands {
		return p.statements(syntax)
	}
	p = p.WithSyntax(syntax)
	items := sqlsplit.Script(p.SQL, p.reading(syntax))
	if len(items) == 0 {
		return nil, ErrEmptyQuery
	}
	if p.Cursor != nil {
		items = []sqlsplit.Item{sqlsplit.ItemAt(items, *p.Cursor)}
	}
	var refused CommandsRefused
	// breaks are where the lines end: a script of many commands the run cannot hold is not read through for each.
	var breaks []int
	for _, it := range items {
		for _, r := range p.refusals(it) {
			if refused.Refusals == nil {
				for i, c := range []rune(p.SQL) {
					if c == '\n' {
						breaks = append(breaks, i)
					}
				}
			}
			before, _ := slices.BinarySearch(breaks, r.Offset)
			r.Line = before + 1
			refused.Refusals = append(refused.Refusals, r)
		}
	}
	if len(refused.Refusals) > 0 {
		return nil, &refused
	}
	items = ended(items)
	if (p.ReadOnly || p.Single) && StatementCount(items) > 1 {
		return nil, ErrManyStatements
	}
	if err := p.judge(items); err != nil {
		return nil, err
	}
	return items, nil
}

// ended is a script's items to the command that ends it.
func ended(items []sqlsplit.Item) []sqlsplit.Item {
	if end := slices.IndexFunc(items, func(it sqlsplit.Item) bool {
		return it.Command != nil && it.Command.Does == sqlsplit.CommandEnds
	}); end >= 0 {
		return items[:end+1]
	}
	return items
}

// Reread gives what a run of items has left after one of them, divided as a session that now reads SQL by a syntax reads
// it: rest itself where it was divided so. It remembers each division, since a script may set a mode and put it back at
// every other statement.
func (p ExecParams) Reread(items []sqlsplit.Item) func(it sqlsplit.Item, rest []sqlsplit.Item, syntax sqlsplit.Syntax) ([]sqlsplit.Item, error) {
	divisions := [][]sqlsplit.Item{items}
	return func(it sqlsplit.Item, rest []sqlsplit.Item, syntax sqlsplit.Syntax) ([]sqlsplit.Item, error) {
		if len(rest) == 0 || rest[0].ReadsAs(syntax) {
			return rest, nil
		}
		for _, divided := range divisions {
			at, _ := slices.BinarySearchFunc(divided, it.Offset+it.Length, func(next sqlsplit.Item, end int) int { return cmp.Compare(next.Offset, end) })
			if at > 0 && at < len(divided) && divided[at-1].Offset == it.Offset && divided[at-1].Length == it.Length && divided[at].ReadsAs(syntax) {
				return divided[at:], nil
			}
		}
		left, err := it.Rest(syntax, p.Commands, nil)
		if err != nil {
			return nil, err
		}
		left = ended(left)
		const stopped = "the run stopped here: the session now reads the rest of the script in another way, in which it "
		for _, it := range left {
			for _, r := range p.refusals(it) {
				return nil, fmt.Errorf(stopped+"holds %s: %s", r.Name, r.Why)
			}
		}
		if sql, found := p.unasked(items, left, syntax); found {
			return nil, fmt.Errorf(stopped+"may write, which no one was asked: %s. Run the rest on its own", Clip(sql))
		}
		divisions = append(divisions, append([]sqlsplit.Item{it}, left...))
		return left, nil
	}
}

// unasked is the first write in what a run of items has left that the customer was not asked about: they were, before the
// run, about those of every reading that its text tells of.
func (p ExecParams) unasked(items, left []sqlsplit.Item, syntax sqlsplit.Syntax) (string, bool) {
	p.ConfirmWrites, p.ConfirmNoWhere = p.ConfirmWrites || p.Agreed.Writes, p.ConfirmNoWhere || p.Agreed.NoWhere
	p.divided = false
	var asks, agreed *WritesNeedConfirming
	if !errors.As(p.WithSyntax(syntax).judgeWrites(left), &asks) {
		return "", false
	}
	_ = errors.As(p.WithSyntax(items[0].Syntax()).judgeWrites(items), &agreed)
	return asks.beside(agreed)
}

// refusals are why a run cannot hold it.
func (p ExecParams) refusals(it sqlsplit.Item) []Refusal {
	if cmd := it.Command; cmd != nil {
		r := Refusal{Name: cmd.Name, Why: cmd.Says, Offset: it.Offset, Length: it.Length}
		if cmd.Does != sqlsplit.CommandRefused {
			if p.Explain == dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
				return nil
			}
			r.Why = "it is a command of the database's own client, which has no plan"
		}
		return []Refusal{r}
	}
	if !p.AskParameters {
		return nil
	}
	var out []Refusal
	for _, ph := range it.Placeholders() {
		if why := unbound(it, ph, p.syntax); why != "" {
			at := it.Origin(ph.Offset)
			out = append(out, Refusal{Name: marked([]string{ph.Name}), Why: why, Offset: it.Offset + at, Length: min(ph.Length, it.Length-at)})
		}
	}
	return out
}

const neverPasted = "dbSelect binds a value and never pastes text, so write it in the script"

// unbound is why a variable of a client's own cannot be bound where it stands, empty where it can: its client would
// paste its text there. A placeholder the script does not set is asked for, and left to the database to judge.
func unbound(it sqlsplit.Item, ph sqlsplit.Placeholder, syntax sqlsplit.Syntax) string {
	pasted := strings.HasPrefix(ph.Name, "&")
	text, set := it.Variable(ph.Name)
	switch where := misplacement(it.SQL, ph, syntax); {
	case ph.Unbindable != "":
		return ph.Unbindable + ": " + neverPasted
	case !pasted && !set, ph.Kind == sqlsplit.PlaceholderName:
		return ""
	case where == dbselectv1.Misplacement_MISPLACEMENT_STATEMENT:
		return "it stands in a kind of statement that takes no values from outside: " + neverPasted
	case where == dbselectv1.Misplacement_MISPLACEMENT_NAME && pasted:
		return "it stands where a name goes: " + neverPasted
	case where == dbselectv1.Misplacement_MISPLACEMENT_NAME && ph.Kind == sqlsplit.PlaceholderValue:
		return `it stands where a name goes: write :"` + ph.Name + `"`
	}
	if set {
		if _, err := variableValue(ph, text); err != nil {
			why := "it is set to text that is neither a number nor a string in quotes: " + neverPasted
			if !pasted {
				why += ", or write :'" + ph.Name + "' for the text as a string"
			}
			return why
		}
	}
	return ""
}

// variableValue is the value a script gave a placeholder. Where its client would paste the text bare, only text that is
// one whole literal is a value: a number, a string in quotes, true, false, or null.
func variableValue(ph sqlsplit.Placeholder, text string) (*dbselectv1.QueryParameter, error) {
	value := dbselectv1.QueryParameter_builder{Name: proto.String(ph.Name), Type: auto.Enum(), Text: proto.String(text)}.Build()
	if ph.Kind != sqlsplit.PlaceholderValue {
		return value, nil
	}
	trimmed := strings.TrimSpace(text)
	inside, opens := strings.CutPrefix(trimmed, "'")
	inside, closes := strings.CutSuffix(inside, "'")
	single := strings.ReplaceAll(inside, "''", "")
	switch lower := strings.ToLower(trimmed); {
	case aNumber.MatchString(trimmed):
		value.SetType(number)
	case lower == "true", lower == "false":
		value.SetType(boolean)
	case lower == "null":
		value.SetIsNull(true)
	case opens && closes && !strings.Contains(single, "'"):
		value.SetText(strings.ReplaceAll(inside, "''", "'"))
	default:
		return nil, fmt.Errorf("%w: %s is set to text that is no value", ErrParameterValue, marked([]string{ph.Name}))
	}
	return value, nil
}

// quotedName is a parameter's text as an object's name in quotes, which no text ends.
func quotedName(param *dbselectv1.QueryParameter) (string, error) {
	if param.GetIsNull() || param.GetText() == "" || strings.ContainsRune(param.GetText(), 0) {
		return "", errors.New("it is no name")
	}
	return `"` + strings.ReplaceAll(param.GetText(), `"`, `""`) + `"`, nil
}

// StatementCount counts the items the database is sent something for.
func StatementCount(items []sqlsplit.Item) int {
	n := 0
	for _, it := range items {
		if asks(it) {
			n++
		}
	}
	return n
}

// asks reports an item the database is sent something for.
func asks(it sqlsplit.Item) bool {
	return it.Command == nil || it.Command.Does == sqlsplit.CommandDescribes
}

// EachItem is EachStatement for a script: a command that asks nothing of the database is said and takes no index. After
// each statement that is not the last, reread gives what is left of it (Reread), nil where none changes how the rest is
// read. count is how many the database was sent, and those left.
func EachItem(items []sqlsplit.Item, send Send, run func(index uint32, it sqlsplit.Item) error,
	reread func(it sqlsplit.Item, rest []sqlsplit.Item) ([]sqlsplit.Item, error),
) (count int, stopped bool, err error) {
	index := uint32(0)
	for len(items) > 0 {
		it := items[0]
		items = items[1:]
		if !asks(it) {
			err := send(dbselectv1.ExecuteQueryResponse_builder{
				Said: dbselectv1.CommandSaid_builder{
					Offset: proto.Uint32(uint32(it.Offset)),
					Length: proto.Uint32(uint32(it.Length)),
					Text:   proto.String(it.Command.Says),
					Passed: proto.Bool(it.Command.Does == sqlsplit.CommandPasses),
				}.Build(),
			}.Build())
			if err != nil {
				return 0, false, err
			}
			continue
		}
		stopped, err := EachStatement([]sqlsplit.Statement{it.Statement}, startedAs(send, index, it), func(uint32, string) error {
			return run(index, it)
		})
		index++
		if stopped || err != nil {
			return int(index) + StatementCount(items), stopped, err
		}
		if reread != nil && it.Command == nil && len(items) > 0 {
			if items, err = reread(it, items); err != nil {
				return int(index), false, err
			}
		}
	}
	return int(index), false, nil
}

// startedAs sends it's start with its own index.
func startedAs(send Send, index uint32, it sqlsplit.Item) Send {
	return func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasStarted() {
			e.GetStarted().SetIndex(index)
			e.GetStarted().SetScripted(it.Command != nil || slices.ContainsFunc(it.Placeholders(), func(ph sqlsplit.Placeholder) bool {
				_, set := it.Variable(ph.Name)
				return set
			}))
		}
		return send(e)
	}
}

// joinedSets is how many result sets of a batch a GO repeats are shown.
const joinedSets = 100

// Joined sends several runs as one statement's: their result sets numbered on, and one end for all.
type Joined struct {
	send  Send
	index uint32
	// Tag replaces the last run's command tag.
	Tag string

	sets     uint32
	base     uint32
	last     *dbselectv1.ResultDone
	affected uint64
	millis   uint64
	hidden   bool
}

func Join(index uint32, send Send) *Joined {
	return &Joined{send: send, index: index}
}

// Part sends one run of them. final is the last, and optional one whose result is left out where it holds no rows.
func (j *Joined) Part(final, optional bool) Send {
	j.base = j.sets
	var held *dbselectv1.ExecuteQueryResponse
	return func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasColumns():
			if optional {
				held = e
				return nil
			}
			return j.columns(e)
		case e.HasRows():
			if held != nil {
				if err := j.columns(held); err != nil {
					return err
				}
				held = nil
			}
			if j.hidden {
				return nil
			}
			e.GetRows().SetResult(j.base + e.GetRows().GetResult())
		case e.HasResultDone():
			if j.hidden {
				return nil
			}
			e.GetResultDone().SetResult(j.base + e.GetResultDone().GetResult())
		case e.HasFailed():
			if err := j.end(); err != nil {
				return err
			}
		case e.HasDone():
			return j.done(e, final, held != nil)
		}
		return j.send(e)
	}
}

func (j *Joined) columns(e *dbselectv1.ExecuteQueryResponse) error {
	if j.hidden = j.sets >= joinedSets; j.hidden {
		return nil
	}
	if err := j.end(); err != nil {
		return err
	}
	e.GetColumns().SetResult(j.sets)
	j.sets++
	return j.send(e)
}

// end sends the end of a run's last result set, once something follows it.
func (j *Joined) end() error {
	if j.last == nil {
		return nil
	}
	last := j.last
	j.last = nil
	return j.send(dbselectv1.ExecuteQueryResponse_builder{ResultDone: last}.Build())
}

func (j *Joined) done(e *dbselectv1.ExecuteQueryResponse, final, empty bool) error {
	done := e.GetDone()
	j.affected += done.GetRowsAffected()
	j.millis += done.GetDurationMillis()
	if j.sets > j.base && !j.hidden && !empty {
		j.last = dbselectv1.ResultDone_builder{
			Index:          proto.Uint32(j.index),
			Result:         proto.Uint32(j.sets - 1),
			RowCount:       proto.Uint64(done.GetRowCount()),
			Truncated:      proto.Bool(done.GetTruncated()),
			RowCountCapped: proto.Bool(done.GetRowCountCapped()),
		}.Build()
	}
	if !final {
		return nil
	}
	if j.last != nil {
		done.SetRowCount(j.last.GetRowCount())
		done.SetTruncated(j.last.GetTruncated())
		done.SetRowCountCapped(j.last.GetRowCountCapped())
	}
	done.SetRowsAffected(j.affected)
	done.SetDurationMillis(j.millis)
	if j.Tag != "" {
		done.SetCommandTag(j.Tag)
	}
	return j.send(e)
}

// Repeat runs a batch as many times as its GO says, as one statement, up to the first run that fails, which its error
// names.
func Repeat(it sqlsplit.Item, index uint32, send Send, run func(send Send) error) error {
	if it.Repeat < 2 {
		return run(send)
	}
	j := Join(index, send)
	for n := 1; n <= it.Repeat; n++ {
		part := j.Part(n == it.Repeat, false)
		err := run(func(e *dbselectv1.ExecuteQueryResponse) error {
			switch {
			case e.HasFailed():
				qe := e.GetFailed().GetError()
				qe.SetHint(strings.TrimSpace(fmt.Sprintf("%s It failed the %s of %d times GO runs it.", qe.GetHint(), ordinal(n), it.Repeat)))
			case e.HasDone() && n == it.Repeat:
				verb, _, _ := strings.Cut(e.GetDone().GetCommandTag(), " ")
				if all := j.affected + e.GetDone().GetRowsAffected(); all > 0 {
					verb = fmt.Sprintf("%s %d", verb, all)
				}
				j.Tag = fmt.Sprintf("%s ×%d", verb, it.Repeat)
				if j.hidden {
					j.Tag += fmt.Sprintf(", the first %d results shown", joinedSets)
				}
			}
			return part(e)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s", n, suffix)
}

// Described is send for a query of ours that answers a command: an error's place in it is no place in the script.
func Described(send Send) Send {
	return func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			e.GetFailed().GetError().ClearPosition()
		}
		return send(e)
	}
}

// RefusedEvents are a refused run as a run's own events: its first refused command as a statement that failed, with
// every other in the detail.
func RefusedEvents(refused *CommandsRefused, send Send) error {
	first := refused.Refusals[0]
	qe := dbselectv1.QueryError_builder{
		Message: proto.String(first.Name + ": " + first.Why),
	}
	if rest := refused.Refusals[1:]; len(rest) > 0 {
		lines := make([]string, len(rest))
		for i, r := range rest {
			lines[i] = fmt.Sprintf("Line %d: %s: %s.", r.Line, r.Name, r.Why)
		}
		qe.Detail = proto.String(strings.Join(lines, "\n"))
	}
	for _, e := range []*dbselectv1.ExecuteQueryResponse_builder{
		{Started: dbselectv1.StatementStarted_builder{Index: proto.Uint32(0), Offset: proto.Uint32(uint32(first.Offset)), Length: proto.Uint32(uint32(first.Length))}.Build()},
		{Failed: dbselectv1.StatementFailed_builder{Index: proto.Uint32(0), Error: qe.Build(), Refused: proto.Bool(true)}.Build()},
	} {
		if err := send(e.Build()); err != nil {
			return err
		}
	}
	return nil
}
