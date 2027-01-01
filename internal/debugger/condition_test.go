package debugger

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	unspecified = dbselectv1.DebugComparison_DEBUG_COMPARISON_UNSPECIFIED
	equal       = dbselectv1.DebugComparison_DEBUG_COMPARISON_EQUAL
	notEqual    = dbselectv1.DebugComparison_DEBUG_COMPARISON_NOT_EQUAL
	less        = dbselectv1.DebugComparison_DEBUG_COMPARISON_LESS
	lessEqual   = dbselectv1.DebugComparison_DEBUG_COMPARISON_LESS_OR_EQUAL
	greater     = dbselectv1.DebugComparison_DEBUG_COMPARISON_GREATER
	greaterEq   = dbselectv1.DebugComparison_DEBUG_COMPARISON_GREATER_OR_EQUAL
	isNull      = dbselectv1.DebugComparison_DEBUG_COMPARISON_IS_NULL
	isNotNull   = dbselectv1.DebugComparison_DEBUG_COMPARISON_IS_NOT_NULL
)

func holding(category dbselectv1.TypeCategory, text string) *dbselectv1.DebugVariable {
	return dbselectv1.DebugVariable_builder{Category: category.Enum(), Value: dbselectv1.Cell_builder{Text: proto.String(text)}.Build()}.Build()
}

func condition(path string, comparison dbselectv1.DebugComparison, value string) *dbselectv1.DebugCondition {
	return dbselectv1.DebugCondition_builder{Path: proto.String(path), Comparison: comparison.Enum(), Value: proto.String(value)}.Build()
}

func TestJudged(t *testing.T) {
	const (
		text   = dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
		number = dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
		truth  = dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
		when   = dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
		binary = dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
		uuid   = dbselectv1.TypeCategory_TYPE_CATEGORY_UUID
		json   = dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
		yes    = "yes"
		no     = "no"
		cannot = "cannot"
	)
	null := dbselectv1.DebugVariable_builder{Category: number.Enum(), Value: dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()}.Build()
	char := holding(text, "ab   ")
	char.SetDataType("CHAR(5)")
	nocase := holding(text, "Ab c")
	nocase.SetDataType("citext")
	cut := holding(text, "abc")
	cut.SetCut(true)
	for name, tt := range map[string]struct {
		v     *dbselectv1.DebugVariable
		is    dbselectv1.DebugComparison
		value string
		want  string
	}{
		"number, another form":         {holding(number, "10"), equal, "1.0e1", yes},
		"number, not as text":          {holding(number, "9"), less, "10", yes},
		"number, exact":                {holding(number, "0.10000000000000000000001"), greater, ".1", yes},
		"number, more or equal":        {holding(number, "-3"), greaterEq, "-3", yes},
		"number, less or equal":        {holding(number, "-2"), lessEqual, "-3", no},
		"number, not equal":            {holding(number, "5"), notEqual, "5.0", no},
		"number, a word":               {holding(number, "5"), equal, "five", cannot},
		"number, an expression":        {holding(number, "5"), equal, "4 + 1", cannot},
		"number, nothing":              {holding(number, "5"), equal, "", cannot},
		"number, a fraction":           {holding(number, "5"), equal, "10/2", cannot},
		"number, endless":              {holding(number, "5"), equal, "1e999999999", cannot},
		"infinity":                     {holding(number, "~"), greater, "1", cannot},
		"not a number":                 {holding(number, "NaN"), notEqual, "1", cannot},
		"text":                         {holding(text, "it's"), equal, "it's", yes},
		"text, case":                   {holding(text, "A"), equal, "a", no},
		"text, without case":           {nocase, equal, "ab C", yes},
		"text, without case, unlike":   {nocase, notEqual, "AB c", no},
		"text, a number's form":        {holding(text, "10"), equal, "10.0", no},
		"text, ordered":                {holding(text, "a"), less, "b", cannot},
		"text, blanks":                 {holding(text, "ab "), equal, "ab", cannot},
		"text, padded":                 {char, equal, "ab", yes},
		"text, padded, not equal":      {char, notEqual, "ab", no},
		"text, cut":                    {cut, equal, "abc", cannot},
		"text, cut, not null":          {cut, isNotNull, "", yes},
		"bool":                         {holding(truth, "t"), equal, "TRUE", yes},
		"bool, not equal":              {holding(truth, "false"), notEqual, "true", yes},
		"bool, ordered":                {holding(truth, "false"), less, "true", cannot},
		"bool, a number":               {holding(truth, "false"), equal, "0", cannot},
		"date of a day":                {holding(when, "2024-02-03 00:00:00"), equal, "2024-02-03", yes},
		"time, T and a fraction":       {holding(when, "2024-02-03 04:05:06.700000"), equal, "2024-02-03T04:05:06.7", yes},
		"time, before":                 {holding(when, "2024-02-03 04:05:06"), less, "2024-02-03 04:05", no},
		"time, two offsets":            {holding(when, "2024-02-03 04:05:06+00"), equal, "2024-02-03 05:05:06 +01:00", yes},
		"time, one offset":             {holding(when, "2024-02-03 04:05:06+00"), equal, "2024-02-03 04:05:06", cannot},
		"time of day":                  {holding(when, "04:05:06"), greater, "04:05", yes},
		"time of day and a date":       {holding(when, "04:05:06"), greater, "2024-02-03", cannot},
		"time, a month that is not":    {holding(when, "2024-02-03 04:05:06"), equal, "2024-13-03", cannot},
		"interval":                     {holding(when, "+01 02:03:04.000000"), greater, "1", cannot},
		"bytes":                        {holding(binary, `\x00ff`), equal, "00FF", yes},
		"bytes, before":                {holding(binary, `\x00ff`), less, `\x01`, yes},
		"bytes, not hex":               {holding(binary, `\x00ff`), equal, "ff0", cannot},
		"uuid":                         {holding(uuid, "0190a0b0-0000-7000-8000-00000000000a"), equal, "{0190A0B0000070008000-00000000000A}", yes},
		"uuid, part of one":            {holding(uuid, "0190a0b0-0000-7000-8000-00000000000a"), equal, "0190a0b0", cannot},
		"json":                         {holding(json, "{}"), equal, "{}", cannot},
		"json, not null":               {holding(json, "{}"), isNotNull, "", yes},
		"null is null":                 {null, isNull, "", yes},
		"null is not null":             {null, isNotNull, "", no},
		"null equals nothing":          {null, equal, "5", no},
		"null differs from nothing":    {null, notEqual, "5", no},
		"unshown":                      {dbselectv1.DebugVariable_builder{Unshown: proto.String("It is not shown.")}.Build(), isNull, "", cannot},
		"a record":                     {dbselectv1.DebugVariable_builder{Expandable: proto.Bool(true)}.Build(), isNull, "", cannot},
		"no comparison":                {holding(number, "5"), unspecified, "5", cannot},
		"a comparison of a later time": {holding(number, "5"), 99, "5", cannot},
	} {
		t.Run(name, func(t *testing.T) {
			holds, why := judged(condition("x", tt.is, tt.value), tt.v)
			got := no
			switch {
			case why != "":
				got = cannot
			case holds:
				got = yes
			}
			if got != tt.want || why != "" && holds {
				t.Errorf("%s, want %s: %s", got, tt.want, why)
			}
			if tt.value != "" && len(tt.value) > 3 && strings.Contains(why, tt.value) {
				t.Errorf("it quotes the value: %s", why)
			}
		})
	}
}

// at is a stop for a reason, depth frames deep, at a line, by the breakpoints named.
func at(reason dbselectv1.DebugPauseReason, depth int, line uint32, ids ...string) engine.DebugStop {
	p := dbselectv1.DebugPaused_builder{Reason: reason.Enum(), BreakpointIds: ids}
	for i := range depth {
		at := line
		if i > 0 {
			at = 100
		}
		p.Frames = append(p.Frames, dbselectv1.DebugFrame_builder{Index: proto.Uint32(uint32(i)), Line: proto.Uint32(at)}.Build())
	}
	return engine.DebugStop{Paused: p.Build()}
}

// TestConditions walks runs by breakpoints x = 3 and always, where x counts the times it is read.
func TestConditions(t *testing.T) {
	const (
		over = dbselectv1.DebugStep_DEBUG_STEP_OVER
		into = dbselectv1.DebugStep_DEBUG_STEP_INTO
		out  = dbselectv1.DebugStep_DEBUG_STEP_OUT
		goOn = dbselectv1.DebugStep_DEBUG_STEP_CONTINUE

		here  = atBreakpoint
		step  = atStep
		raise = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_EXCEPTION
	)
	refused := engine.ErrDebugStep
	for name, tt := range map[string]struct {
		// stops follow a first one, two frames deep on line 10, from which step is asked for.
		stops []engine.DebugStop
		errs  map[int]error
		step  dbselectv1.DebugStep
		// did are the engine's steps, and where the stop the client sees.
		did, where string
		passed     uint32
	}{
		"passed until it holds":           {[]engine.DebugStop{at(here, 1, 5, "x3"), at(here, 1, 5, "x3"), at(here, 1, 5, "x3")}, nil, goOn, "CONTINUE CONTINUE CONTINUE", "BREAKPOINT 1:5 x3", 2},
		"one without a condition":         {[]engine.DebugStop{at(here, 1, 5, "x3", "always")}, nil, goOn, "CONTINUE", "BREAKPOINT 1:5 always", 0},
		"one the engine does not name":    {[]engine.DebugStop{at(here, 1, 5)}, nil, goOn, "CONTINUE", "BREAKPOINT 1:5", 0},
		"an exception":                    {[]engine.DebugStop{at(here, 1, 5, "x3"), at(raise, 1, 6)}, nil, goOn, "CONTINUE CONTINUE", "EXCEPTION 1:6", 1},
		"a step into it":                  {[]engine.DebugStop{at(here, 3, 1, "x3")}, nil, into, "INTO", "STEP 3:1", 0},
		"a step over, on to it":           {[]engine.DebugStop{at(here, 2, 11, "x3")}, nil, over, "OVER", "STEP 2:11", 0},
		"a step over what holds it":       {[]engine.DebugStop{at(here, 4, 1, "x3"), at(step, 3, 7), at(step, 2, 10), at(step, 2, 11)}, nil, over, "OVER OUT OUT OVER", "STEP 2:11", 1},
		"a step over, twice on a line":    {[]engine.DebugStop{at(here, 3, 1, "x3"), at(step, 2, 10), at(step, 2, 10)}, nil, over, "OVER OUT OVER", "STEP 2:10", 1},
		"a step over, out to another":     {[]engine.DebugStop{at(here, 3, 1, "x3"), at(step, 2, 11)}, nil, over, "OVER OUT", "STEP 2:11", 1},
		"a step over, the caller ended":   {[]engine.DebugStop{at(here, 3, 1, "x3"), at(step, 1, 4)}, nil, over, "OVER OUT", "STEP 1:4", 1},
		"a step over, to one that stands": {[]engine.DebugStop{at(here, 3, 1, "x3"), at(here, 3, 2, "always")}, nil, over, "OVER OUT", "BREAKPOINT 3:2 always", 1},
		"a step over, no step out":        {[]engine.DebugStop{at(here, 3, 1, "x3"), {}, at(step, 3, 2), {}, at(step, 2, 10)}, map[int]error{3: refused, 5: refused}, over, "OVER OUT OVER OUT OVER", "STEP 2:10", 1},
		"a step over, no step at all":     {[]engine.DebugStop{at(here, 3, 1, "x3")}, map[int]error{3: refused, 4: refused}, over, "OVER OUT OVER", "STEP 3:1 refused", 1},
		"a step out past it":              {[]engine.DebugStop{at(here, 3, 1, "x3"), at(step, 2, 10), at(step, 1, 4)}, nil, out, "OUT OUT OUT", "STEP 1:4", 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := 0
				f := &fake{run: &fakeRun{stops: append([]engine.DebugStop{at(here, 2, 10, "always")}, tt.stops...), errs: tt.errs}}
				f.run.variable = func(_ context.Context, path string) (*dbselectv1.DebugVariable, error) {
					x++
					return holding(dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, strconv.Itoa(x)), nil
				}
				s := start(t, f, Options{Breakpoints: []*dbselectv1.DebugBreakpoint{
					dbselectv1.DebugBreakpoint_builder{Id: proto.String("always")}.Build(),
					dbselectv1.DebugBreakpoint_builder{Id: proto.String("x3"), Condition: condition("x", equal, "3")}.Build(),
				}})
				time.Sleep(1500 * time.Millisecond)
				mustResume(t, s, tt.step)
				time.Sleep(20 * time.Second)
				s.mu.Lock()
				p, passed := s.paused, s.passed
				s.mu.Unlock()
				where := strings.TrimPrefix(p.GetReason().String(), "DEBUG_PAUSE_REASON_") + " " + strconv.Itoa(len(p.GetFrames())) + ":" + strconv.Itoa(int(p.GetFrames()[0].GetLine()))
				if ids := p.GetBreakpointIds(); len(ids) > 0 {
					where += " " + strings.Join(ids, " ")
				}
				if p.GetRefused() != "" {
					where += " refused"
				}
				if where != tt.where || passed != tt.passed || len(p.GetUnjudged()) > 0 {
					t.Errorf("came to %q past %d, want %q past %d: %v", where, passed, tt.where, tt.passed, p)
				}
				if got := strings.Join(f.run.done()[2:], " "); got != tt.did {
					t.Errorf("the engine did %q, want %q", got, tt.did)
				}
				s.cancel()
				s.over(t)
			})
		})
	}
}

// TestUnjudged is a condition nothing can be said of: the run stops there and says why.
func TestUnjudged(t *testing.T) {
	number := holding(dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "3")
	name := func(name, path string) *dbselectv1.DebugVariable {
		return dbselectv1.DebugVariable_builder{Name: proto.String(name), Path: proto.String(path)}.Build()
	}
	for title, tt := range map[string]struct {
		path, why string
		named     []*dbselectv1.DebugVariable
	}{
		"no such variable":   {"y", Sentence(engine.ErrDebugPath.Error()), nil},
		"by its path":        {"x@3", "", nil},
		"by its name":        {"x", "", []*dbselectv1.DebugVariable{name("X", "other"), name("x", "x@3"), name("y", "y@4")}},
		"by another case":    {"X", "", []*dbselectv1.DebugVariable{name("x", "x@3")}},
		"two of one name":    {"x", "More than one", []*dbselectv1.DebugVariable{name("x", "x@3"), name("x", "x@9")}},
		"the server refuses": {"broken", "No luck", nil},
	} {
		t.Run(title, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{run: &fakeRun{stops: []engine.DebugStop{at(atBreakpoint, 1, 5, "one")}, named: tt.named}}
				f.run.variable = func(_ context.Context, path string) (*dbselectv1.DebugVariable, error) {
					switch path {
					case "x@3":
						return number, nil
					case "broken":
						return nil, errors.New("no luck")
					}
					return nil, engine.ErrDebugPath
				}
				s := start(t, f, Options{Breakpoints: []*dbselectv1.DebugBreakpoint{
					dbselectv1.DebugBreakpoint_builder{Id: proto.String("one"), Condition: condition(tt.path, equal, "3")}.Build(),
				}})
				time.Sleep(2 * time.Second)
				s.mu.Lock()
				p := s.paused
				s.mu.Unlock()
				if u := p.GetUnjudged(); len(u) > 0 != (tt.why != "") || len(u) > 0 && (u[0].GetBreakpointId() != "one" || !strings.Contains(u[0].GetWhy(), tt.why)) {
					t.Errorf("unjudged %v, want %q", u, tt.why)
				}
				if len(p.GetBreakpointIds()) != 1 {
					t.Errorf("stopped by %v", p.GetBreakpointIds())
				}
				s.cancel()
				s.over(t)
			})
		})
	}
}

// TestJudging is a run that never comes to a condition that holds: it is running all the while, its server hears of the
// app, the client hears seldom, and it ends as soon as it is stopped.
func TestJudging(t *testing.T) {
	for name, slow := range map[string]time.Duration{"passes for good": time.Millisecond, "waits for the variable": time.Hour} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{run: &fakeRun{stops: []engine.DebugStop{at(atBreakpoint, 1, 5, "one")}, again: true}}
				f.run.variable = func(ctx context.Context, _ string) (*dbselectv1.DebugVariable, error) {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(slow):
					}
					return holding(dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "1"), nil
				}
				breakpoints := []*dbselectv1.DebugBreakpoint{dbselectv1.DebugBreakpoint_builder{Id: proto.String("one"), Condition: condition("x", equal, "3")}.Build()}
				s := start(t, f, Options{Breakpoints: breakpoints, Pause: time.Second})
				time.Sleep(100*time.Second + 500*time.Millisecond)
				if err := s.Use(func(engine.DebugRun) error { return nil }); !errors.Is(err, engine.ErrDebugRunning) {
					t.Errorf("a request that takes a paused run: %v", err)
				}
				s.mu.Lock()
				events, passed := len(s.events), s.passed
				s.mu.Unlock()
				if slow == time.Hour && passed != 0 || slow != time.Hour && (passed < 90 || passed > 100) || events > 53 {
					t.Errorf("%d passed, in %d events", passed, events)
				}
				f.run.mu.Lock()
				alive := f.run.alive
				f.run.mu.Unlock()
				if alive < 9 {
					t.Errorf("%d keepalives", alive)
				}
				if slow != time.Hour {
					// Those asked for meanwhile are set as it comes by.
					set, err := s.SetBreakpoints(t.Context(), breakpoints, false)
					if err != nil || set[0].GetState() != dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_PENDING {
						t.Errorf("set while it runs: %v %v", set, err)
					}
					time.Sleep(3 * time.Second)
					if !strings.Contains(s.sent(), "breakpoints") {
						t.Error("the new breakpoints were not set")
					}
				}
				asked := time.Now()
				end, err := s.End(t.Context(), false)
				if err != nil || end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED || time.Since(asked) != 0 {
					t.Errorf("ended with %v %v after %s", end, err, time.Since(asked))
				}
				s.over(t)
			})
		})
	}
}
