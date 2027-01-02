package debugger

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestPasses walks runs by breakpoints that stop from a pass on, where x counts the times it is read.
func TestPasses(t *testing.T) {
	const (
		over = dbselectv1.DebugStep_DEBUG_STEP_OVER
		out  = dbselectv1.DebugStep_DEBUG_STEP_OUT
		goOn = dbselectv1.DebugStep_DEBUG_STEP_CONTINUE

		here  = atBreakpoint
		step  = atStep
		raise = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_EXCEPTION
	)
	point := func(id string, pass uint32, when *dbselectv1.DebugCondition) *dbselectv1.DebugBreakpoint {
		return dbselectv1.DebugBreakpoint_builder{Id: proto.String(id), Pass: proto.Uint32(pass), Condition: when}.Build()
	}
	third := point("third", 3, nil)
	for name, tt := range map[string]struct {
		breakpoints []*dbselectv1.DebugBreakpoint
		stops       []engine.DebugStop
		// steps are asked for at each stop the client sees, after the run's own first.
		steps []dbselectv1.DebugStep
		start bool
		// stood are the stops the client sees, each with the passes it was told of before.
		stood []string
		did   string
	}{
		"goes by until its pass, then stops each time": {
			breakpoints: []*dbselectv1.DebugBreakpoint{third},
			stops:       []engine.DebugStop{at(here, 1, 5, "third"), at(here, 1, 5, "third"), at(here, 1, 5, "third"), at(here, 1, 5, "third")},
			steps:       []dbselectv1.DebugStep{goOn},
			stood:       []string{"BREAKPOINT 1:5 third, third 3, 2 gone by", "BREAKPOINT 1:5 third, third 4, 0 gone by"},
			did:         "CONTINUE CONTINUE CONTINUE CONTINUE",
		},
		"zero and one stop at the first": {
			breakpoints: []*dbselectv1.DebugBreakpoint{point("zero", 0, nil), point("one", 1, nil)},
			stops:       []engine.DebugStop{at(here, 1, 5, "zero"), at(here, 1, 6, "one")},
			steps:       []dbselectv1.DebugStep{goOn},
			stood:       []string{"BREAKPOINT 1:5 zero, zero 1, 0 gone by", "BREAKPOINT 1:6 one, zero 1 one 1, 0 gone by"},
			did:         "CONTINUE CONTINUE",
		},
		"counts only where its condition holds": {
			breakpoints: []*dbselectv1.DebugBreakpoint{point("held", 2, condition("x", greaterEq, "3"))},
			stops:       []engine.DebugStop{at(here, 1, 5, "held"), at(here, 1, 5, "held"), at(here, 1, 5, "held"), at(here, 1, 5, "held")},
			stood:       []string{"BREAKPOINT 1:5 held, held 2, 3 gone by"},
			did:         "CONTINUE CONTINUE CONTINUE CONTINUE",
		},
		"stops at what cannot be judged, which is no pass": {
			breakpoints: []*dbselectv1.DebugBreakpoint{point("unknown", 9, condition("broken", equal, "3"))},
			stops:       []engine.DebugStop{at(here, 1, 5, "unknown")},
			stood:       []string{"BREAKPOINT 1:5 unknown unjudged, 0 gone by"},
			did:         "CONTINUE",
		},
		"one of a line whose pass has come stops for both": {
			breakpoints: []*dbselectv1.DebugBreakpoint{third, point("always", 0, nil)},
			stops:       []engine.DebugStop{at(here, 1, 5, "third", "always")},
			stood:       []string{"BREAKPOINT 1:5 always, third 1 always 1, 0 gone by"},
			did:         "CONTINUE",
		},
		"a step to its line is a pass, and stops": {
			breakpoints: []*dbselectv1.DebugBreakpoint{third},
			start:       true,
			stops:       []engine.DebugStop{at(atStart, 1, 5, "third"), at(step, 1, 6), at(step, 1, 5, "third"), at(here, 1, 5, "third")},
			steps:       []dbselectv1.DebugStep{over, over, goOn},
			stood:       []string{"START 1:5, third 1, 0 gone by", "STEP 1:6, third 1, 0 gone by", "STEP 1:5, third 2, 0 gone by", "BREAKPOINT 1:5 third, third 3, 0 gone by"},
			did:         "INTO OVER OVER CONTINUE",
		},
		"a step out that ends back in its line is no pass": {
			breakpoints: []*dbselectv1.DebugBreakpoint{point("call", 2, nil), point("inner", 0, nil)},
			stops:       []engine.DebugStop{at(here, 1, 100, "call"), at(here, 2, 1, "inner"), at(step, 1, 100, "call"), at(here, 1, 100, "call")},
			steps:       []dbselectv1.DebugStep{out, goOn},
			stood:       []string{"BREAKPOINT 2:1 inner, call 1 inner 1, 1 gone by", "STEP 1:100, call 1 inner 1, 0 gone by", "BREAKPOINT 1:100 call, call 2 inner 1, 0 gone by"},
			did:         "CONTINUE CONTINUE OUT CONTINUE",
		},
		"an exception on its line is no pass": {
			breakpoints: []*dbselectv1.DebugBreakpoint{third},
			stops:       []engine.DebugStop{at(here, 1, 5, "third"), at(raise, 1, 5, "third")},
			stood:       []string{"EXCEPTION 1:5 third, third 1, 1 gone by"},
			did:         "CONTINUE CONTINUE",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := 0
				f := &fake{run: &fakeRun{stops: tt.stops}}
				f.run.variable = func(_ context.Context, path string) (*dbselectv1.DebugVariable, error) {
					if path == "broken" {
						return nil, errors.New("no luck")
					}
					x++
					return holding(dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, strconv.Itoa(x)), nil
				}
				s := start(t, f, Options{Breakpoints: tt.breakpoints, StopAtStart: tt.start})
				var stood []string
				for i := 0; ; i++ {
					time.Sleep(20 * time.Second)
					s.mu.Lock()
					p, passed, passes := s.paused, s.passed, s.passes
					s.mu.Unlock()
					where := strings.TrimPrefix(p.GetReason().String(), "DEBUG_PAUSE_REASON_") + " " + strconv.Itoa(len(p.GetFrames())) + ":" + strconv.Itoa(int(p.GetFrames()[0].GetLine()))
					if ids := p.GetBreakpointIds(); len(ids) > 0 {
						where += " " + strings.Join(ids, " ")
					}
					if len(p.GetUnjudged()) > 0 {
						where += " unjudged"
					}
					for _, n := range passes {
						where += fmt.Sprintf("%s %s %d", map[bool]string{true: ",", false: ""}[n == passes[0]], n.GetBreakpointId(), n.GetPasses())
					}
					stood = append(stood, where+fmt.Sprintf(", %d gone by", passed))
					if i == len(tt.steps) {
						break
					}
					mustResume(t, s, tt.steps[i])
				}
				if got, want := strings.Join(stood, "; "), strings.Join(tt.stood, "; "); got != want {
					t.Errorf("stood at %q, want %q", got, want)
				}
				if got := strings.Join(f.run.done()[1:], " "); got != tt.did {
					t.Errorf("the engine did %q, want %q", got, tt.did)
				}
				s.cancel()
				s.over(t)
			})
		})
	}
}

// TestRecount is a breakpoint changed under a run: its passes stay with it, but under another condition.
func TestRecount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stop := at(atBreakpoint, 1, 5, "one", "two")
		f := &fake{run: &fakeRun{stops: []engine.DebugStop{stop, stop}}}
		f.run.variable = func(context.Context, string) (*dbselectv1.DebugVariable, error) {
			return holding(dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "3"), nil
		}
		point := func(id string, pass uint32, value string) *dbselectv1.DebugBreakpoint {
			return dbselectv1.DebugBreakpoint_builder{Id: proto.String(id), Pass: proto.Uint32(pass), Condition: condition("x", equal, value)}.Build()
		}
		s := start(t, f, Options{Breakpoints: []*dbselectv1.DebugBreakpoint{point("one", 0, "3"), point("two", 0, "3"), point("gone", 0, "3")}})
		time.Sleep(2 * time.Second)
		if _, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{point("one", 2, "3"), point("two", 2, "3.0")}, false); err != nil {
			t.Fatal(err)
		}
		said := func() string {
			var all []string
			for _, p := range s.Passes() {
				all = append(all, fmt.Sprintf("%s %d", p.GetBreakpointId(), p.GetPasses()))
			}
			return strings.Join(all, ", ")
		}
		if got := said(); got != "one 1" {
			t.Errorf("after the change the passes are %q, want one's alone", got)
		}
		mustResume(t, s, dbselectv1.DebugStep_DEBUG_STEP_CONTINUE)
		time.Sleep(2 * time.Second)
		s.mu.Lock()
		ids := s.paused.GetBreakpointIds()
		s.mu.Unlock()
		if got := said(); got != "one 2, two 1" || len(ids) != 1 || ids[0] != "one" {
			t.Errorf("stopped by %v with the passes %q, want by one at its second", ids, got)
		}
		s.cancel()
		s.over(t)
	})
}
