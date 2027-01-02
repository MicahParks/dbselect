package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	ErrRoutineNotFound = errors.New("routine not found")
	// ErrRoutineChanged is a routine whose source is not what a change of it was made from.
	ErrRoutineChanged = errors.New("the database has a newer source than the one this was changed from, so nothing was saved: open the routine again and make the change there")
)

// RoutineRefused is a change of a routine the database refused.
type RoutineRefused struct {
	// What says what was tried, and what became of the routine; empty where the refusal says enough.
	What string
	// Line is the line of the source the refusal is about, from 1, or zero.
	Line int
	Err  error
}

func (e *RoutineRefused) Error() string {
	if e.What == "" {
		return e.Err.Error()
	}
	return e.What + ": " + e.Err.Error()
}

func (e *RoutineRefused) Unwrap() error { return e.Err }

// RoutineLost is a routine dropped for its new source, which was then refused, and whose old one could not be put
// back.
type RoutineLost struct {
	Name string
	// Source is the statements that make it again.
	Source string
	// Err refused the new source, and Restore the old.
	Err, Restore error
	// Unsure is one whose connection was lost before the database answered: it may still be there, or be the new one.
	Unsure bool
}

func (e *RoutineLost) Error() string {
	if e.Unsure {
		return fmt.Sprintf("%s may be gone: the connection was lost while it was replaced (%v), and the database could not be asked what it has (%v). If it is missing, run this to make it again:\n%s", e.Name, e.Err, e.Restore, e.Source)
	}
	return fmt.Sprintf("%s was dropped, its new source was refused (%v), and the old one could not be put back (%v). Run this to make it again:\n%s", e.Name, e.Err, e.Restore, e.Source)
}

// RoutineReader is an engine that reads its functions', procedures', and packages' source: CAPABILITY_ROUTINES.
type RoutineReader interface {
	// Routines reads every routine of a schema, in as many queries whatever their number. One whose source the
	// login may not read says so in unreadable.
	Routines(ctx context.Context, schema string) ([]*dbselectv1.RoutineDetails, error)
	// Routine reads one by its id, ErrRoutineNotFound where there is none, its source the text to change it from:
	// MySQL's names the definer, which Routines leaves out.
	Routine(ctx context.Context, schema, id string) (*dbselectv1.RoutineDetails, error)
}

// SendRoutine sends one event of a routine's run.
type SendRoutine func(*dbselectv1.RunRoutineResponse) error

// Failed is s, and what its first failure was: the client's, not the database's.
func (s SendRoutine) Failed() (SendRoutine, func() error) {
	var failed error
	return func(e *dbselectv1.RunRoutineResponse) error {
		if failed == nil {
			failed = s(e)
		}
		return failed
	}, func() error { return failed }
}

// Event sends an event of the call as a statement's.
func (s SendRoutine) Event(event *dbselectv1.ExecuteQueryResponse) error {
	return s(dbselectv1.RunRoutineResponse_builder{Run: event}.Build())
}

// Message sends a line the routine printed.
func (s SendRoutine) Message(text string) error {
	return s(dbselectv1.RunRoutineResponse_builder{Message: proto.String(text)}.Build())
}

// Outputs sends the values the routine handed back, where it handed back any.
func (s SendRoutine) Outputs(outputs []*dbselectv1.RoutineOutput) error {
	if len(outputs) == 0 {
		return nil
	}
	return s(dbselectv1.RunRoutineResponse_builder{Outputs: dbselectv1.RoutineOutputs_builder{Outputs: outputs}.Build()}.Build())
}

// RoutineRunner is an engine that calls a routine with values for its arguments: CAPABILITY_RUN_ROUTINES.
type RoutineRunner interface {
	RoutineReader
	// RunRoutine calls a routine on a console of its own, each value a parameter of the call, and commits what it
	// writes; on a read-only connection the database holds the call to reading, as ExecParams.ReadOnly does where
	// the engine has it. A call the database refuses is an event, not an error.
	RunRoutine(ctx context.Context, c RoutineCall, send SendRoutine) error
}

// RoutineCall is a call of a routine.
type RoutineCall struct {
	QueryID string
	// Routine is what is called: a package's own routine, not the package.
	Routine *dbselectv1.RoutineDetails
	Values  []*dbselectv1.ArgumentValue
	MaxRows int
}

// CallArgument is one argument of a call. Value is nil where the call gives none: the argument is left to its
// default, or only returns a value.
type CallArgument struct {
	*dbselectv1.RoutineArgument
	Value *dbselectv1.Cell
}

// Label names an argument in a message: its name, or its place where it has none.
func (a CallArgument) Label(index int) string {
	if a.GetName() != "" {
		return a.GetName()
	}
	return fmt.Sprintf("argument %d", index+1)
}

// Arguments pairs the routine's arguments with the call's values, and refuses a call that cannot be made: a value
// for an argument there is not or that takes none, and an argument with neither a value nor a default.
func (c RoutineCall) Arguments() ([]CallArgument, error) {
	if why := c.Routine.GetUnrunnable(); why != "" {
		return nil, errors.New(why)
	}
	args := make([]CallArgument, len(c.Routine.GetArguments()))
	for i, a := range c.Routine.GetArguments() {
		args[i].RoutineArgument = a
	}
	for _, v := range c.Values {
		i := int(v.GetIndex())
		if i >= len(args) {
			return nil, fmt.Errorf("the routine has no argument %d", i+1)
		}
		a := &args[i]
		switch {
		case a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT:
			return nil, fmt.Errorf("%s only returns a value", a.Label(i))
		case a.GetUnfillable() != "":
			return nil, fmt.Errorf("%s takes no value here: %s", a.Label(i), a.GetUnfillable())
		case a.Value != nil:
			return nil, fmt.Errorf("%s is given twice", a.Label(i))
		case !v.HasValue():
			return nil, fmt.Errorf("%s has no value", a.Label(i))
		}
		a.Value = v.GetValue()
	}
	for i, a := range args {
		if a.Value == nil && a.GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT && !a.GetHasDefault() {
			if why := a.GetUnfillable(); why != "" {
				return nil, fmt.Errorf("%s has no default, and takes no value here: %s", a.Label(i), why)
			}
			return nil, fmt.Errorf("%s needs a value: it has no default", a.Label(i))
		}
	}
	return args, nil
}

// RoutineAlterer is an engine that replaces a routine's source: CAPABILITY_ALTER_ROUTINES.
type RoutineAlterer interface {
	RoutineReader
	// PlanRoutine renders a change of routine, as Routine reads it now, to source, which must make a routine of the
	// same name and kind. Nothing the plan did to find its statements stays.
	PlanRoutine(ctx context.Context, routine *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, source string) (RoutinePlan, error)
	// ApplyRoutine runs the plan. A refusal leaves the routine as it was.
	ApplyRoutine(ctx context.Context, plan RoutinePlan) error
}

// RoutinePlan is a change of a routine.
type RoutinePlan struct {
	Statements []Statement
	// Warnings are what the statements lose, or leave to be done.
	Warnings []string
	// ID is the routine's after the change.
	ID string
	// Drops is a plan whose first statement drops the routine.
	Drops bool
	// Setup sets, on the connection the statements run on, what the routine was made under.
	Setup []Statement
	// Trial proves the statements before the drop, on an engine whose DDL commits: it makes a copy under a name of
	// its own, as they make the routine, and its last statement drops the copy.
	Trial []Statement
	// Restore makes the routine again as it was, where a statement after the drop is refused all the same.
	Restore []Statement
	// Run is how a change of anything but a routine runs, in place of Setup, Trial, Statements, and Restore.
	Run func(context.Context) error
}

// SourceOf is a part of a routine's source.
func SourceOf(r *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart) string {
	if part == dbselectv1.RoutinePart_ROUTINE_PART_BODY {
		return r.GetBody()
	}
	return r.GetSource()
}

// FindRoutine is the routine of id among routines and what their packages declare.
func FindRoutine(routines []*dbselectv1.RoutineDetails, id string) (*dbselectv1.RoutineDetails, bool) {
	for _, r := range routines {
		if r.GetId() == id {
			return r, true
		}
		if in, ok := FindRoutine(r.GetRoutines(), id); ok {
			return in, true
		}
	}
	return nil, false
}

// RoutineSource is a routine's CREATE, cut around its verb and its name.
type RoutineSource struct {
	// Kind is FUNCTION, PROCEDURE, PACKAGE, or PACKAGE BODY.
	Kind string
	// Schema is empty where the source names none.
	Schema, Name sqlsplit.Name

	// comments come before CREATE, or replaces what follows it (OR REPLACE, OR ALTER), and head runs to the name.
	comments, create, or, head, name, rest string
}

// routineKinds are the words that name a routine's kind.
var routineKinds = []string{"FUNCTION", "PROCEDURE", "PROC", "PACKAGE"}

// ParseRoutine cuts a routine's source: comments, CREATE, an engine's own words, its kind, and its name.
func ParseRoutine(source string, syntax sqlsplit.Syntax) (RoutineSource, error) {
	const want = "the source is one statement: CREATE, FUNCTION or PROCEDURE, and the routine's name"
	var p RoutineSource
	verb := sqlsplit.Words(source, syntax, 1)
	if len(verb) == 0 || !strings.EqualFold(verb[0], "CREATE") && (!strings.EqualFold(verb[0], "ALTER") || !syntax.BatchPrograms) {
		return p, errors.New(want)
	}
	before, after, found := sqlsplit.CutWord(source, syntax, verb[0])
	if !found {
		return p, errors.New(want)
	}
	p.comments, p.create = before, verb[0]
	if _, rest := sqlsplit.CutLead(after, syntax, "OR", "REPLACE", "ALTER"); rest != after {
		p.or, after = after[:len(after)-len(rest)], rest
	}
	at := -1
	for _, kind := range routineKinds {
		if head, rest, found := sqlsplit.CutWord(after, syntax, kind); found && (at < 0 || len(head) < at) {
			at = len(head)
			p.Kind, p.head, p.rest = kind, after[:len(after)-len(rest)], rest
		}
	}
	if at < 0 {
		return p, errors.New(want)
	}
	switch p.Kind {
	case "PROC":
		p.Kind = "PROCEDURE"
	case "PACKAGE":
		if lead, rest := sqlsplit.CutLead(p.rest, syntax, "BODY"); len(lead) == 1 {
			p.Kind, p.head, p.rest = "PACKAGE BODY", p.head+p.rest[:len(p.rest)-len(rest)], rest
		}
	}
	if lead, rest := sqlsplit.CutLead(p.rest, syntax, "IF", "NOT", "EXISTS"); slices.Equal(lead, []string{"IF", "NOT", "EXISTS"}) {
		p.rest = rest
	}
	parts, rest := sqlsplit.CutName(p.rest, syntax)
	p.name, p.rest = p.rest[:len(p.rest)-len(rest)], rest
	switch len(parts) {
	case 1:
		p.Name = parts[0]
	case 2:
		p.Schema, p.Name = parts[0], parts[1]
	default:
		return p, errors.New(want)
	}
	return p, nil
}

// Replacing is the statement with OR REPLACE after its CREATE, and its name qualified by schema where it names
// none. Its lines are the source's.
func (p RoutineSource) Replacing(schema string) string {
	or := p.or
	if or == "" {
		or = " OR REPLACE"
	}
	return p.comments + p.create + or + p.head + p.qualified(schema) + p.rest
}

// Creating is the statement as a plain CREATE of the routine, qualified as Replacing's.
func (p RoutineSource) Creating(schema string) string {
	return p.comments + p.create + p.head + p.qualified(schema) + p.rest
}

// Altering is the statement as T-SQL's ALTER, qualified as Replacing's.
func (p RoutineSource) Altering(schema string) string {
	return p.comments + "ALTER" + p.head + p.qualified(schema) + p.rest
}

// Named is Creating's statement under another name, quoted.
func (p RoutineSource) Named(name string) string {
	return p.comments + p.create + p.head + " " + name + p.rest
}

// With is the statement with a clause right after its CREATE, as MySQL writes a definer.
func (p RoutineSource) With(clause string) string {
	return p.comments + p.create + p.or + " " + clause + p.head + p.name + p.rest
}

// qualified is the name as the source writes it, after schema where it names none.
func (p RoutineSource) qualified(schema string) string {
	if p.Schema.Text != "" || schema == "" {
		return p.name
	}
	bare := strings.TrimLeft(p.name, " \t\r\n")
	return p.name[:len(p.name)-len(bare)] + schema + "." + bare
}

// SameRoutine refuses a source that makes another routine than r: another kind, name, or schema, by same, which
// compares a name as the engine reads it with one of its catalog.
func (p RoutineSource) SameRoutine(r *dbselectv1.RoutineDetails, part dbselectv1.RoutinePart, same func(n sqlsplit.Name, want string) bool) error {
	kind := map[dbselectv1.RoutineKind]string{
		dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION:  "FUNCTION",
		dbselectv1.RoutineKind_ROUTINE_KIND_WINDOW:    "FUNCTION",
		dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE: "PROCEDURE",
		dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE:   "PACKAGE",
	}[r.GetKind()]
	if part == dbselectv1.RoutinePart_ROUTINE_PART_BODY {
		kind = "PACKAGE BODY"
	}
	if p.Kind != kind {
		return fmt.Errorf("the source makes a %s, and this is a %s", strings.ToLower(p.Kind), strings.ToLower(kind))
	}
	if !same(p.Name, r.GetName()) || p.Schema.Text != "" && !same(p.Schema, r.GetSchema()) {
		name := p.Name.Text
		if p.Schema.Text != "" {
			name = p.Schema.Text + "." + name
		}
		return fmt.Errorf("the source makes %s, and this is %s.%s: run it in a query tab to make another routine", name, r.GetSchema(), r.GetName())
	}
	return nil
}
