package debugger

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	stepOver = dbselectv1.DebugStep_DEBUG_STEP_OVER
	stepOut  = dbselectv1.DebugStep_DEBUG_STEP_OUT

	atBreakpoint = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_BREAKPOINT
	atStep       = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_STEP
	atStart      = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_START

	// namesRead is how many of a frame's variables are looked through for a name.
	namesRead = 1000
)

// onward takes the engine from the stop at from to the next one the client is to see, past each breakpoint whose
// condition does not hold or whose pass has not come. Its caller has the turn.
func (r *Run) onward(ctx context.Context, step dbselectv1.DebugStep, from *dbselectv1.DebugPaused) (engine.DebugStop, error) {
	ask, own := step, true
	var passed *dbselectv1.DebugPaused
	before := from.GetFrames()
	for {
		stop, err := answered(r.silent, func() (engine.DebugStop, error) { return r.engine.Resume(ctx, ask) })
		if passed != nil && errors.Is(err, engine.ErrDebugStep) {
			if ask == stepOut {
				ask = stepOver
				continue
			}
			passed.SetRefused(err.Error())
			return engine.DebugStop{Paused: passed}, nil
		}
		if err != nil || stop.Paused == nil || ctx.Err() != nil {
			return stop, err
		}
		at, by := stop.Paused, uint32(0)
		came := !back(ask, before, at.GetFrames())
		before = at.GetFrames()
		switch at.GetReason() {
		case atBreakpoint:
			if err := r.settle(ctx); err != nil {
				return engine.DebugStop{}, err
			}
			stands, err := r.stands(ctx, at, came)
			if err != nil || stands {
				return stop, err
			}
			at.SetReason(atStep)
			by = 1
		case atStep, atStart:
			// A step that comes to a breakpoint's line is a pass of it, and stops whatever it says.
			if _, err := r.stands(ctx, at, came); err != nil {
				return engine.DebugStop{}, err
			}
			at.SetUnjudged(nil)
			if own || at.GetReason() == atStart {
				return stop, nil
			}
		default:
			return stop, nil
		}
		next, done := rest(step, ask, from.GetFrames(), at.GetFrames())
		if done {
			return stop, nil
		}
		r.mu.Lock()
		r.passed += by
		r.mu.Unlock()
		passed, ask, own = at, next, next == step && next != stepOut
	}
}

// rest is the engine's step that goes on with the client's, which began at from and has come to at. done is a step that
// ends there. asked is what brought it there.
func rest(step, asked dbselectv1.DebugStep, from, at []*dbselectv1.DebugFrame) (next dbselectv1.DebugStep, done bool) {
	switch step {
	case dbselectv1.DebugStep_DEBUG_STEP_CONTINUE:
		return step, false
	case stepOver:
		if len(at) > len(from) {
			return stepOut, false
		}
		// A step out of what the line called ends in the middle of the line.
		if asked == stepOut && len(at) == len(from) && len(at) > 0 && at[0].GetLine() == from[0].GetLine() && proto.Equal(at[0].GetUnit(), from[0].GetUnit()) {
			return stepOver, false
		}
	case stepOut:
		if len(at) >= len(from) {
			return stepOut, false
		}
	}
	return step, true
}

// back reports whether a step out has only brought the run back into a line it stood in before: the engine names the
// line's breakpoints again, and the run has not come to it anew.
func back(asked dbselectv1.DebugStep, before, at []*dbselectv1.DebugFrame) bool {
	if asked != stepOut || len(at) == 0 || len(at) >= len(before) {
		return false
	}
	was := before[len(before)-len(at)]
	return was.GetLine() == at[0].GetLine() && proto.Equal(was.GetUnit(), at[0].GetUnit())
}

// stands reports whether one of the breakpoints the run has come to is to stop it: one with no condition or with one
// that holds, once its pass has come, or one whose condition cannot be judged. at is left with those alone. came is
// false where the run is only back in the line, which counts no pass.
func (r *Run) stands(ctx context.Context, at *dbselectv1.DebugPaused, came bool) (bool, error) {
	ids := at.GetBreakpointIds()
	if len(ids) == 0 {
		return true, nil
	}
	r.mu.Lock()
	asked := map[string]*dbselectv1.DebugBreakpoint{}
	for _, b := range r.breakpoints {
		asked[b.GetId()] = b
	}
	r.mu.Unlock()
	var standing []string
	var unjudged []*dbselectv1.DebugUnjudged
	for _, id := range ids {
		b, known := asked[id]
		if c := b.GetCondition(); c != nil {
			holds, why, err := r.judge(ctx, c)
			if err != nil {
				return false, err
			}
			if why != "" {
				// What cannot be judged is no pass, since it may not have held, and stops whatever the pass.
				unjudged = append(unjudged, dbselectv1.DebugUnjudged_builder{BreakpointId: proto.String(id), Why: proto.String(Sentence(why))}.Build())
				standing = append(standing, id)
				continue
			}
			if !holds {
				continue
			}
		}
		if known && r.pass(id, came) < b.GetPass() {
			continue
		}
		standing = append(standing, id)
	}
	at.SetBreakpointIds(standing)
	at.SetUnjudged(unjudged)
	return len(standing) > 0, nil
}

// pass is how many passes the breakpoint has had, with this one where the run came to it.
func (r *Run) pass(id string, came bool) uint32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if came {
		if r.passes == nil {
			r.passes = map[string]uint32{}
		}
		r.passes[id]++
		r.counted = true
	}
	return r.passes[id]
}

// counts are the passes as the client is told them, in the breakpoints' order. Its caller holds mu.
func (r *Run) counts() []*dbselectv1.DebugPasses {
	var counts []*dbselectv1.DebugPasses
	for _, b := range r.breakpoints {
		if n := r.passes[b.GetId()]; n > 0 {
			counts = append(counts, dbselectv1.DebugPasses_builder{BreakpointId: proto.String(b.GetId()), Passes: proto.Uint32(n)}.Build())
		}
	}
	return counts
}

// recount keeps the passes of the breakpoints that stay as next has them. One that has another condition counts anew:
// its passes were those of the old one. Its caller holds mu.
func (r *Run) recount(next []*dbselectv1.DebugBreakpoint) {
	was := map[string]*dbselectv1.DebugCondition{}
	for _, b := range r.breakpoints {
		was[b.GetId()] = b.GetCondition()
	}
	kept := map[string]uint32{}
	for _, b := range next {
		if n := r.passes[b.GetId()]; n > 0 && proto.Equal(was[b.GetId()], b.GetCondition()) {
			kept[b.GetId()] = n
		}
	}
	r.counted = r.counted || len(kept) != len(r.passes)
	r.passes = kept
}

// Sentence is a text as the client shows it by itself.
func Sentence(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(first)) + text[size:]
}

// judge reports whether a condition holds where the run stands, or why that is not known. The error is the run's end.
func (r *Run) judge(ctx context.Context, c *dbselectv1.DebugCondition) (holds bool, why string, err error) {
	v, err := answered(r.silent, func() (*dbselectv1.DebugVariable, error) { return r.variable(ctx, c.GetPath()) })
	switch {
	case ctx.Err() != nil:
		return false, "", ctx.Err()
	case errors.Is(err, engine.ErrConnectionLost):
		return false, "", err
	case err != nil:
		return false, cmp.Or(r.describe(err).GetMessage(), err.Error()), nil
	}
	holds, why = judged(c, v)
	return holds, why, nil
}

// variable is the innermost frame's at path, or the one that has path for its name.
func (r *Run) variable(ctx context.Context, path string) (*dbselectv1.DebugVariable, error) {
	v, err := r.engine.Variable(ctx, 0, path)
	if !errors.Is(err, engine.ErrDebugPath) {
		return v, err
	}
	page, listErr := r.engine.Variables(ctx, 0, "", 0, namesRead)
	if listErr != nil {
		return nil, listErr
	}
	for _, same := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		var named []string
		for _, v := range page.Variables {
			if same(v.GetName(), path) {
				named = append(named, v.GetPath())
			}
		}
		switch len(named) {
		case 0:
		case 1:
			return r.engine.Variable(ctx, 0, named[0])
		default:
			return nil, errors.New("more than one variable of this frame has this name")
		}
	}
	return nil, err
}

// judged reports whether c holds for v, or why that cannot be said. It names no value.
func judged(c *dbselectv1.DebugCondition, v *dbselectv1.DebugVariable) (holds bool, why string) {
	switch {
	case c.GetComparison() == dbselectv1.DebugComparison_DEBUG_COMPARISON_UNSPECIFIED:
		return false, "the condition has no comparison"
	case v.GetUnshown() != "":
		return false, strings.TrimSuffix(v.GetUnshown(), ".")
	case !v.HasValue():
		return false, "the variable is a record or a collection, and only one of its parts compares"
	}
	null := v.GetValue().GetIsNull()
	switch c.GetComparison() {
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_IS_NULL:
		return null, ""
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_IS_NOT_NULL:
		return !null, ""
	}
	if null {
		return false, ""
	}
	if v.GetCut() {
		return false, "only the start of the variable's value is known"
	}
	order, ordered, why := compare(v, v.GetValue().GetText(), c.GetValue())
	if why != "" {
		return false, why
	}
	equal := order == 0
	switch c.GetComparison() {
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_EQUAL:
		return equal, ""
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_NOT_EQUAL:
		return !equal, ""
	}
	if !ordered {
		return false, "a value of this type is compared only as equal or not equal"
	}
	switch c.GetComparison() {
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_LESS:
		return order < 0, ""
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_LESS_OR_EQUAL:
		return order <= 0, ""
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_GREATER:
		return order > 0, ""
	case dbselectv1.DebugComparison_DEBUG_COMPARISON_GREATER_OR_EQUAL:
		return order >= 0, ""
	}
	return false, "this comparison is not known"
}

const (
	strangeValue = "the variable's value is not one that compares"
	strangeWant  = "the condition's value is not of the variable's type"
)

// compare puts a variable's value and a condition's in order, as v's type has it. Where ordered is not set it says only
// whether they are equal.
func compare(v *dbselectv1.DebugVariable, value, want string) (order int, ordered bool, why string) {
	switch v.GetCategory() {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
		return parsed(value, want, parseNumber, (*big.Rat).Cmp)
	case dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
		return parsed(value, want, parseBytes, bytes.Compare)
	case dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME:
		a, ok := parseMoment(value)
		if !ok {
			return 0, false, strangeValue
		}
		b, ok := parseMoment(want)
		if !ok {
			return 0, false, strangeWant
		}
		if a.kind != b.kind && (a.kind != day && a.kind != local || b.kind != day && b.kind != local) {
			return 0, false, "one of the two values has a time zone or a date, and the other has none"
		}
		return a.at.Compare(b.at), true, ""
	case dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL:
		return parsedEqual(value, want, parseBool)
	case dbselectv1.TypeCategory_TYPE_CATEGORY_UUID:
		return parsedEqual(value, want, parseUUID)
	case dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM:
		if strings.EqualFold(v.GetDataType(), "citext") {
			value, want = strings.ToLower(value), strings.ToLower(want)
		}
		if value != want && strings.TrimRight(value, " ") == strings.TrimRight(want, " ") {
			if !padded(v.GetDataType()) {
				return 0, false, "the two values differ only in the blanks at their end"
			}
			return 0, false, ""
		}
		return strings.Compare(value, want), false, ""
	}
	return 0, false, "a value of this type does not compare"
}

func parsed[T any](value, want string, parse func(string) (T, bool), compare func(a, b T) int) (order int, ordered bool, why string) {
	a, ok := parse(value)
	if !ok {
		return 0, false, strangeValue
	}
	b, ok := parse(want)
	if !ok {
		return 0, false, strangeWant
	}
	return compare(a, b), true, ""
}

func parsedEqual(value, want string, parse func(string) (string, bool)) (order int, ordered bool, why string) {
	order, _, why = parsed(value, want, parse, strings.Compare)
	return order, false, why
}

// padded reports a type whose values SQL compares without the blanks at their end.
func padded(dataType string) bool {
	word, _, _ := strings.Cut(strings.ToLower(dataType), "(")
	switch strings.TrimSpace(word) {
	case "char", "nchar", "character", "bpchar":
		return true
	}
	return false
}

// numberText bounds the exponent, for an exact number is as long as it says.
var numberText = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d{1,4})?$`)

func parseNumber(text string) (*big.Rat, bool) {
	text = strings.TrimSpace(text)
	if !numberText.MatchString(text) {
		return nil, false
	}
	return new(big.Rat).SetString(text)
}

func parseBytes(text string) ([]byte, bool) {
	b, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(text), `\x`))
	return b, err == nil
}

func parseBool(text string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "t", "true":
		return "true", true
	case "f", "false":
		return "false", true
	}
	return "", false
}

func parseUUID(text string) (string, bool) {
	text = strings.ToLower(strings.ReplaceAll(strings.Trim(strings.TrimSpace(text), "{}"), "-", ""))
	_, err := hex.DecodeString(text)
	return text, err == nil && len(text) == 32
}

// A moment is a day, a date and a time with an offset or with none, or a time of the day.
type moment struct {
	at   time.Time
	kind momentKind
}

type momentKind int

const (
	day momentKind = iota
	local
	zoned
	clock
)

func parseMoment(text string) (moment, bool) {
	text = strings.TrimSpace(text)
	if len(text) > 10 && text[10] == 'T' {
		text = text[:10] + " " + text[11:]
	}
	for _, l := range []struct {
		layout string
		kind   momentKind
	}{
		{"2006-01-02", day},
		{"2006-01-02 15:04", local},
		{"2006-01-02 15:04:05", local},
		{"2006-01-02 15:04:05Z07:00", zoned},
		{"2006-01-02 15:04:05 Z07:00", zoned},
		{"2006-01-02 15:04:05-07", zoned},
		{"2006-01-02 15:04:05 -07", zoned},
		{"15:04", clock},
		{"15:04:05", clock},
	} {
		if at, err := time.Parse(l.layout, text); err == nil {
			return moment{at, l.kind}, true
		}
	}
	return moment{}, false
}
