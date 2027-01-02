package debugger

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// fake is an engine whose calls stop as its stops say, each after a second.
type fake struct {
	engine.Debugger
	run *fakeRun
	err error
}

func (f *fake) OpenDebug(_ context.Context, call engine.DebugCall) (engine.DebugRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.run.call = call
	return f.run, nil
}

type fakeRun struct {
	call  engine.DebugCall
	stops []engine.DebugStop
	errs  map[int]error
	// left is what Stop answers, finishErr Finish, and aliveErr KeepAlive.
	left                string
	finishErr, aliveErr error
	waiting             string
	// again repeats the last of stops for good.
	again bool
	// variable reads a variable, and named are those of a frame.
	variable func(ctx context.Context, path string) (*dbselectv1.DebugVariable, error)
	named    []*dbselectv1.DebugVariable
	// deaf is a server that answers nothing until it is closed, whatever the context says.
	deaf chan struct{}

	mu    sync.Mutex
	did   []string
	alive int
}

func (f *fakeRun) note(what string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, what)
}

func (f *fakeRun) done() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.did)
}

func (f *fakeRun) Resume(ctx context.Context, step dbselectv1.DebugStep) (engine.DebugStop, error) {
	f.note(strings.TrimPrefix(step.String(), "DEBUG_STEP_"))
	select {
	case <-ctx.Done():
		return engine.DebugStop{}, ctx.Err()
	case <-time.After(time.Second):
	}
	f.mu.Lock()
	n := 0
	for _, d := range f.did {
		if d == "CONTINUE" || d == "INTO" || d == "OVER" || d == "OUT" {
			n++
		}
	}
	f.mu.Unlock()
	if err := f.errs[n]; err != nil {
		return engine.DebugStop{}, err
	}
	if f.again {
		n = min(n, len(f.stops))
	}
	if n > len(f.stops) {
		if f.deaf != nil {
			<-f.deaf
		}
		<-ctx.Done()
		return engine.DebugStop{}, ctx.Err()
	}
	stop := f.stops[n-1]
	if stop.Paused != nil {
		stop.Paused = proto.CloneOf(stop.Paused)
	}
	return stop, nil
}

func (f *fakeRun) SetBreakpoints(_ context.Context, breakpoints []*dbselectv1.DebugBreakpoint, _ bool) ([]*dbselectv1.DebugBreakpoint, error) {
	f.note("breakpoints")
	var out []*dbselectv1.DebugBreakpoint
	for _, b := range breakpoints {
		b = proto.CloneOf(b)
		b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET)
		out = append(out, b)
	}
	return out, nil
}

func (f *fakeRun) Variables(context.Context, uint32, string, int, int) (engine.DebugVariables, error) {
	return engine.DebugVariables{Variables: f.named}, nil
}

func (f *fakeRun) Variable(ctx context.Context, _ uint32, path string) (*dbselectv1.DebugVariable, error) {
	if f.variable == nil {
		return nil, engine.ErrDebugPath
	}
	return f.variable(ctx, path)
}

func (f *fakeRun) SetVariable(context.Context, uint32, string, *dbselectv1.Cell) (*dbselectv1.DebugVariable, error) {
	return nil, engine.ErrDebugPath
}

func (f *fakeRun) Waiting(context.Context) (string, error) {
	if f.deaf != nil {
		<-f.deaf
	}
	return f.waiting, nil
}

func (f *fakeRun) Holds(context.Context) (*dbselectv1.GetDebugHoldsResponse, error) {
	return &dbselectv1.GetDebugHoldsResponse{}, nil
}

func (f *fakeRun) KeepAlive(context.Context) error {
	f.mu.Lock()
	f.alive++
	f.mu.Unlock()
	if f.deaf != nil {
		<-f.deaf
	}
	return f.aliveErr
}

func (f *fakeRun) Leaves() []string { return []string{"what it commits"} }

func (f *fakeRun) Finish(_ context.Context, keep bool) error {
	if keep {
		f.note("commit")
	} else {
		f.note("rollback")
	}
	return f.finishErr
}

func (f *fakeRun) Stop(context.Context) string {
	f.note("stop")
	if f.deaf != nil {
		<-f.deaf
	}
	return f.left
}

func pausedStop() engine.DebugStop {
	return engine.DebugStop{Paused: dbselectv1.DebugPaused_builder{Reason: dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_BREAKPOINT.Enum()}.Build()}
}

func returnedStop(wrote bool) engine.DebugStop {
	return engine.DebugStop{Returned: dbselectv1.DebugReturned_builder{Wrote: proto.Bool(wrote)}.Build()}
}

// started is a run going on, and what it has sent.
type started struct {
	*Run
	runs   *Runs
	cancel context.CancelFunc
	out    chan error

	mu     sync.Mutex
	events []string
	last   *dbselectv1.DebugEnded
	paused *dbselectv1.DebugPaused
	passed uint32
	passes []*dbselectv1.DebugPasses
}

func (s *started) sent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.events, " ")
}

func name(event *dbselectv1.StartDebugResponse) string {
	switch event.WhichEvent() {
	case dbselectv1.StartDebugResponse_Started_case:
		return "started"
	case dbselectv1.StartDebugResponse_Paused_case:
		if event.GetPaused().GetRefused() != "" {
			return "refused"
		}
		return "paused"
	case dbselectv1.StartDebugResponse_Running_case:
		if event.GetRunning().GetWaiting() != "" {
			return "waiting"
		}
		if event.GetRunning().GetPassed() > 0 {
			return "passed"
		}
		return "running"
	case dbselectv1.StartDebugResponse_Breakpoints_case:
		return "breakpoints"
	case dbselectv1.StartDebugResponse_Returned_case:
		return "returned"
	case dbselectv1.StartDebugResponse_Ended_case:
		return strings.TrimPrefix(event.GetEnded().GetReason().String(), "DEBUG_END_REASON_")
	}
	return "other"
}

func start(t *testing.T, f *fake, opts Options) *started {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	s := &started{runs: &Runs{}, cancel: cancel, out: make(chan error, 1)}
	if opts.Pause == 0 {
		opts.Pause = time.Minute
	}
	opts.Describe = func(err error) *dbselectv1.QueryError { return nil }
	opts.Send = func(event *dbselectv1.StartDebugResponse) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.events = append(s.events, name(event))
		if event.HasEnded() {
			s.last = event.GetEnded()
		}
		if event.HasPaused() {
			s.paused = event.GetPaused()
		}
		if event.HasRunning() {
			s.passed = event.GetRunning().GetPassed()
			s.passes = event.GetRunning().GetPasses()
		}
		return nil
	}
	go func() { s.out <- s.runs.Run(ctx, "one", f, engine.DebugCall{}, opts) }()
	synctest.Wait()
	s.Run, _ = s.runs.Get("one")
	return s
}

// over waits until the run has returned.
func (s *started) over(t *testing.T) {
	t.Helper()
	if err := <-s.out; err != nil {
		t.Error(err)
	}
}

func TestRun(t *testing.T) {
	for name, tt := range map[string]struct {
		stops  []engine.DebugStop
		errs   map[int]error
		opts   Options
		left   string
		finish error
		alive  error
		do     func(t *testing.T, s *started)
		events string
		did    string
		kept   bool
	}{
		"kept": {
			stops: []engine.DebugStop{pausedStop(), returnedStop(true)},
			do: func(t *testing.T, s *started) {
				if _, err := s.End(t.Context(), true); !errors.Is(err, ErrNotReturned) {
					t.Errorf("keeping what a paused routine wrote: %v", err)
				}
				mustResume(t, s, dbselectv1.DebugStep_DEBUG_STEP_OVER)
				time.Sleep(2 * time.Second)
				end, err := s.End(t.Context(), true)
				if err != nil || !end.GetKept() {
					t.Errorf("kept: %v %v", end, err)
				}
			},
			events: "started running paused running returned RETURNED",
			did:    "breakpoints CONTINUE OVER commit stop",
			kept:   true,
		},
		"rolled back": {
			stops:  []engine.DebugStop{returnedStop(true)},
			do:     func(t *testing.T, s *started) { _, _ = s.End(t.Context(), false) },
			events: "started running returned RETURNED",
			did:    "breakpoints CONTINUE rollback stop",
		},
		"wrote nothing": {
			stops:  []engine.DebugStop{returnedStop(false)},
			events: "started running RETURNED",
			did:    "breakpoints CONTINUE rollback stop",
		},
		"undecided": {
			stops:  []engine.DebugStop{returnedStop(true)},
			do:     func(*testing.T, *started) { time.Sleep(2 * time.Minute) },
			events: "started running returned TIMED_OUT",
			did:    "breakpoints CONTINUE rollback stop",
		},
		"client gone before it chose": {
			stops:  []engine.DebugStop{returnedStop(true)},
			do:     func(_ *testing.T, s *started) { s.cancel() },
			events: "started running returned RETURNED",
			did:    "breakpoints CONTINUE rollback stop",
		},
		"commit refused": {
			stops:  []engine.DebugStop{returnedStop(true)},
			finish: errors.New("refused"),
			do:     func(t *testing.T, s *started) { _, _ = s.End(t.Context(), true) },
			events: "started running returned FAILED",
			did:    "breakpoints CONTINUE commit stop",
		},
		"lost before the commit": {
			stops:  []engine.DebugStop{returnedStop(true)},
			finish: engine.ErrConnectionLost,
			do:     func(t *testing.T, s *started) { _, _ = s.End(t.Context(), true) },
			events: "started running returned LOST",
			did:    "breakpoints CONTINUE commit stop",
		},
		"lost in the commit": {
			stops:  []engine.DebugStop{returnedStop(true)},
			finish: fmt.Errorf("%w: reset", engine.ErrDebugUnkept),
			do: func(t *testing.T, s *started) {
				if end, err := s.End(t.Context(), true); err != nil || !end.GetKeptUnknown() {
					t.Errorf("a commit without an answer: %v %v", end, err)
				}
			},
			events: "started running returned LOST",
			did:    "breakpoints CONTINUE commit stop",
		},
		"left paused": {
			stops:  []engine.DebugStop{pausedStop()},
			opts:   Options{StopAtStart: true},
			left:   "a session that waits for a lock",
			do:     func(*testing.T, *started) { time.Sleep(61 * time.Second) },
			events: "started running paused TIMED_OUT",
			did:    "breakpoints INTO stop",
		},
		"extended": {
			stops: []engine.DebugStop{pausedStop()},
			do: func(t *testing.T, s *started) {
				time.Sleep(50 * time.Second)
				until, err := s.Extend()
				if err != nil || time.Until(until) != time.Minute {
					t.Errorf("extended to %s: %v", time.Until(until), err)
				}
				time.Sleep(50 * time.Second)
				if got := s.sent(); got != "started running paused" {
					t.Errorf("an extended run sent %q", got)
				}
				time.Sleep(11 * time.Second)
			},
			events: "started running paused TIMED_OUT",
			did:    "breakpoints CONTINUE stop",
		},
		"stopped while it runs": {
			do: func(t *testing.T, s *started) {
				if err := s.Resume(dbselectv1.DebugStep_DEBUG_STEP_OVER); !errors.Is(err, engine.ErrDebugRunning) {
					t.Errorf("a step of a running routine: %v", err)
				}
				if end, err := s.End(t.Context(), false); err != nil || end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED {
					t.Errorf("stopped: %v %v", end, err)
				}
			},
			events: "started running STOPPED",
			did:    "breakpoints CONTINUE stop",
		},
		"client gone while paused": {
			stops:  []engine.DebugStop{pausedStop()},
			do:     func(_ *testing.T, s *started) { s.cancel() },
			events: "started running paused STOPPED",
			did:    "breakpoints CONTINUE stop",
		},
		"connection closed": {
			stops:  []engine.DebugStop{pausedStop()},
			do:     func(_ *testing.T, s *started) { s.runs.Close() },
			events: "started running paused STOPPED",
			did:    "breakpoints CONTINUE stop",
		},
		"raised": {
			stops:  []engine.DebugStop{{Err: errors.New("boom")}},
			events: "started running FAILED",
			did:    "breakpoints CONTINUE stop",
		},
		"lost": {
			stops:  []engine.DebugStop{pausedStop()},
			alive:  errors.New("closed"),
			do:     func(*testing.T, *started) { time.Sleep(Abandoned) },
			events: "started running paused LOST",
			did:    "breakpoints CONTINUE stop",
		},
		"a step refused": {
			stops:  []engine.DebugStop{pausedStop(), {}, returnedStop(false)},
			errs:   map[int]error{2: engine.ErrDebugStep},
			do:     func(t *testing.T, s *started) { stepTwice(t, s) },
			events: "started running paused running refused running RETURNED",
			did:    "breakpoints CONTINUE INTO CONTINUE rollback stop",
		},
		"breakpoints set while it runs": {
			stops: []engine.DebugStop{pausedStop(), pausedStop()},
			do: func(t *testing.T, s *started) {
				mustResume(t, s, dbselectv1.DebugStep_DEBUG_STEP_CONTINUE)
				time.Sleep(time.Millisecond)
				set, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{{}}, false)
				if err != nil || set[0].GetState() != dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_PENDING {
					t.Errorf("set while it runs: %v %v", set, err)
				}
				time.Sleep(2 * time.Second)
				set, err = s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{{}}, false)
				if err != nil || set[0].GetState() != dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET {
					t.Errorf("set while it is paused: %v %v", set, err)
				}
				s.cancel()
			},
			events: "started running paused running breakpoints paused STOPPED",
			did:    "breakpoints CONTINUE CONTINUE breakpoints breakpoints stop",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{run: &fakeRun{stops: tt.stops, errs: tt.errs, left: tt.left, finishErr: tt.finish, aliveErr: tt.alive}}
				s := start(t, f, tt.opts)
				time.Sleep(1500 * time.Millisecond)
				if tt.do != nil {
					tt.do(t, s)
				}
				if err := <-s.out; err != nil {
					t.Fatal(err)
				}
				if got := s.sent(); got != tt.events {
					t.Errorf("events:\n got %s\nwant %s", got, tt.events)
				}
				if got := strings.Join(f.run.done(), " "); got != tt.did {
					t.Errorf("the engine did:\n got %s\nwant %s", got, tt.did)
				}
				if before := !strings.Contains(tt.events, "RETURNED") && !strings.Contains(tt.events, "returned"); before != (len(s.last.GetNotUndone()) == 1) {
					t.Errorf("not undone: %q", s.last.GetNotUndone())
				}
				if s.last.GetKept() != tt.kept || s.last.GetLeft() != tt.left {
					t.Errorf("ended: %v", s.last)
				}
				if _, err := s.runs.Get("one"); !errors.Is(err, engine.ErrDebugEnded) {
					t.Errorf("an ended run is still there: %v", err)
				}
				if err := s.Resume(dbselectv1.DebugStep_DEBUG_STEP_OVER); !errors.Is(err, engine.ErrDebugEnded) {
					t.Errorf("a step of an ended run: %v", err)
				}
			})
		})
	}
}

func mustResume(t *testing.T, s *started, step dbselectv1.DebugStep) {
	t.Helper()
	if err := s.Resume(step); err != nil {
		t.Errorf("resume: %v", err)
	}
}

func stepTwice(t *testing.T, s *started) {
	t.Helper()
	mustResume(t, s, dbselectv1.DebugStep_DEBUG_STEP_INTO)
	time.Sleep(1500 * time.Millisecond)
	mustResume(t, s, dbselectv1.DebugStep_DEBUG_STEP_CONTINUE)
}

// TestNotOpened is a call that could not start: nothing is sent, and its id is free again.
func TestNotOpened(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, &fake{err: errors.New("no")}, Options{})
		if err := <-s.out; err == nil || s.sent() != "" {
			t.Errorf("sent %q, %v", s.sent(), err)
		}
		if _, err := s.runs.Get("one"); !errors.Is(err, engine.ErrDebugEnded) {
			t.Errorf("the id is still taken: %v", err)
		}
	})
}

// TestBusy is a request that only a paused run takes, sent while the routine runs for long: it is refused at once.
func TestBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(t, &fake{run: &fakeRun{}}, Options{Pause: time.Hour})
		time.Sleep(3 * time.Second)
		asked := time.Now()
		if err := s.Use(func(engine.DebugRun) error { return nil }); !errors.Is(err, engine.ErrDebugRunning) || time.Since(asked) != 0 {
			t.Errorf("refused with %v after %s", err, time.Since(asked))
		}
		s.cancel()
		s.over(t)
	})
}

// TestDeaf is a server that no longer answers and does not say so: the run is over once the server has given the app up,
// or soon after the client has gone, and nobody waits for what was asked.
func TestDeaf(t *testing.T) {
	most := 5*Abandoned/3 + stopWithin
	for name, tt := range map[string]struct {
		stops []engine.DebugStop
		gone  bool
		want  string
		least time.Duration
		most  time.Duration
	}{
		"paused":               {[]engine.DebugStop{pausedStop()}, false, "started running paused LOST", Abandoned, most},
		"running":              {nil, false, "started running LOST", Abandoned, most},
		"undecided":            {[]engine.DebugStop{returnedStop(true)}, false, "started running returned LOST", Abandoned, most},
		"running, client gone": {nil, true, "started running STOPPED", 0, 2 * stopWithin},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deaf := make(chan struct{})
				defer close(deaf)
				f := &fake{run: &fakeRun{stops: tt.stops, deaf: deaf}}
				s := start(t, f, Options{Pause: time.Hour})
				time.Sleep(3 * time.Second)
				if tt.gone {
					s.cancel()
				}
				started := time.Now()
				if err := <-s.out; err != nil {
					t.Fatal(err)
				}
				if got := time.Since(started); got < tt.least || got > tt.most {
					t.Errorf("given up after %s", got)
				}
				if got := s.sent(); got != tt.want {
					t.Errorf("sent %q", got)
				}
				if s.last.GetLeft() == "" {
					t.Error("nothing is said of what may be left")
				}
				if err := f.run.call.Send.Message("late"); err != nil || s.sent() != tt.want {
					t.Errorf("a line that came late: %v, %q", err, s.sent())
				}
			})
		})
	}
}

// TestKeptAlive is a run whose server hears of the app well within the time it waits for it, paused and running.
func TestKeptAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{run: &fakeRun{stops: []engine.DebugStop{pausedStop()}}}
		s := start(t, f, Options{Pause: time.Hour})
		time.Sleep(10*time.Minute + time.Second)
		f.run.mu.Lock()
		alive := f.run.alive
		f.run.mu.Unlock()
		if most := int(10 * time.Minute / Abandoned); alive < 2*most {
			t.Errorf("%d keepalives in ten minutes", alive)
		}
		s.cancel()
		s.over(t)
	})
}
