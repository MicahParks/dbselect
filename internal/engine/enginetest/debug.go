package enginetest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/debugger"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Debugging is a database for the debugger suite. Its routine writes one row to a table and calls another, and the
// lines the suite stops at end in a comment with their name:
//
//	-- blank    a line that holds no code, before first
//	-- first    the first statement: total := n
//	-- write    inserts the row
//	-- call     total := inner(total), which returns twice its argument x
//	-- after    the statement after it
//	-- twice    the first statement of inner
type Debugging struct {
	DB engine.DB
	// Call is the call of the routine with n = 21.
	Call *dbselectv1.DebugCall
	// Unit is the routine's, and Inner inner's.
	Unit, Inner *dbselectv1.DebugUnit
	// N, Total, and X are the variables' paths.
	N, Total, X string
	// Rows counts the rows the routine wrote, and Clear deletes them.
	Rows  func(t *testing.T) int
	Clear func(t *testing.T)
	// Left is what runs have left on the server: their sessions, and the locks they hold.
	Left func(t *testing.T) []string
	// Locks are those of Left that are locks.
	Locks func(t *testing.T) []string
	// Spins is a call that writes a row and then runs for minutes, and Waits one that writes a row and then waits for
	// the row Lock holds. Spun is the unit of Spins, whose loop adds 1 to its variable i on a line of its own:
	//
	//	-- again    i := i + 1
	Spins, Waits *dbselectv1.DebugCall
	Spun         *dbselectv1.DebugUnit
	Lock         func(t *testing.T) (release func())
	// Raises is a call whose routine writes a row and raises an exception nothing handles, on the line boom of Raised.
	Raises *dbselectv1.DebugCall
	Raised *dbselectv1.DebugUnit
	// Commits is a call whose routine writes a row and then commits, on the line commit of Committed. It is nil where a
	// routine cannot.
	Commits   *dbselectv1.DebugCall
	Committed *dbselectv1.DebugUnit
	// Stays is a run that waits for a lock and may stay on the server until it has it, where the login may end no session.
	Stays bool
	// LateBreak is a server that may take the break of a run that stays after all, once the app has said that it stays.
	LateBreak bool
}

// Debug is the suite.
func Debug(t *testing.T, d Debugging) {
	if name := os.Getenv(debugChild); name != "" {
		d.child(t, name)
		return
	}
	for name, test := range map[string]func(*testing.T, Debugging){
		"steps":              debugSteps,
		"kept":               debugKept,
		"raises":             debugRaises,
		"ends":               debugEnds,
		"breakpoints":        debugBreakpoints,
		"conditions":         debugConditions,
		"passes":             debugPasses,
		"waits for a lock":   DebugWaits,
		"a killed app":       debugKilled,
		"refuses its states": debugRefuses,
	} {
		t.Run(name, func(t *testing.T) {
			d.Clear(t)
			test(t, d)
			d.clean(t, 20*time.Second)
		})
	}
}

// clean waits until the runs have left nothing on the server.
func (d Debugging) clean(t *testing.T, within time.Duration) {
	t.Helper()
	soonNone(t, d.Left, within)
}

func soonNone(t *testing.T, leaves func(t *testing.T) []string, within time.Duration) {
	t.Helper()
	var left []string
	for until := time.Now().Add(within); time.Now().Before(until); time.Sleep(200 * time.Millisecond) {
		if left = leaves(t); len(left) == 0 {
			return
		}
	}
	t.Errorf("left on the server after %s: %s", within, strings.Join(left, "; "))
}

func (d Debugging) debugger(t *testing.T) engine.Debugger {
	t.Helper()
	db, ok := d.DB.(engine.Debugger)
	if !ok {
		t.Fatal("the database is no Debugger")
	}
	return db
}

// line is the line of a unit's source that ends in the comment.
func (d Debugging) line(t *testing.T, unit *dbselectv1.DebugUnit, comment string) uint32 {
	t.Helper()
	source, err := d.debugger(t).DebugSource(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(source.GetSource(), "\n") {
		if strings.HasSuffix(strings.TrimSpace(line), "-- "+comment) {
			return uint32(i + 1)
		}
	}
	t.Fatalf("no line of %s ends in -- %s", unit.GetId(), comment)
	return 0
}

// At is a breakpoint on the line of the unit that ends in the comment.
func (d Debugging) At(t *testing.T, unit *dbselectv1.DebugUnit, comment string) *dbselectv1.DebugBreakpoint {
	t.Helper()
	return dbselectv1.DebugBreakpoint_builder{Id: proto.String(comment), Unit: unit, Line: proto.Uint32(d.line(t, unit, comment))}.Build()
}

// DebugSession is a run a test drives.
type DebugSession struct {
	*debugger.Run
	Runs    *debugger.Runs
	Started *dbselectv1.DebugStarted
	// Rows is how many rows the results held.
	Rows int
	// Gone is the client's going away.
	Gone   context.CancelFunc
	events chan *dbselectv1.StartDebugResponse
	done   chan error

	messages []string
	outputs  []*dbselectv1.RoutineOutput
	// passed is how many breakpoints the run has gone by since it was last resumed, and passes each one's passes since
	// the run began.
	passed uint32
	passes map[string]uint32
}

// StartDebug starts a run of the call, which ends with the test.
func StartDebug(t *testing.T, db engine.DB, call *dbselectv1.DebugCall, opts debugger.Options) *DebugSession {
	t.Helper()
	return startDebug(t, db, call, opts, false)
}

// StartDebugOnExceptions is StartDebug of a run that stops where an exception is raised.
func StartDebugOnExceptions(t *testing.T, db engine.DB, call *dbselectv1.DebugCall, opts debugger.Options) *DebugSession {
	t.Helper()
	return startDebug(t, db, call, opts, true)
}

func startDebug(t *testing.T, db engine.DB, call *dbselectv1.DebugCall, opts debugger.Options, onExceptions bool) *DebugSession {
	t.Helper()
	dbg, ok := db.(engine.Debugger)
	if !ok {
		t.Fatal("the database is no Debugger")
	}
	made := engine.DebugCall{Statement: call.GetStatement(), StopOnExceptions: onExceptions}
	made.MaxRows = 100
	if r := call.GetRoutine(); r != nil {
		routine, err := dbg.Routine(t.Context(), r.GetSchema(), r.GetId())
		if err != nil {
			t.Fatal(err)
		}
		made.Routine, made.Values = routine, r.GetValues()
	}
	ctx, gone := context.WithCancel(context.WithoutCancel(t.Context()))
	s := &DebugSession{Runs: &debugger.Runs{}, Gone: gone, events: make(chan *dbselectv1.StartDebugResponse, 1000), done: make(chan error, 1)}
	if opts.Pause == 0 {
		opts.Pause = 2 * time.Minute
	}
	opts.Describe = db.Describe
	opts.Send = func(e *dbselectv1.StartDebugResponse) error {
		s.events <- e
		return nil
	}
	go func() {
		s.done <- s.Runs.Run(ctx, "run", dbg, made, opts)
		close(s.events)
	}()
	t.Cleanup(func() {
		gone()
		for range s.events {
		}
	})
	s.Started = s.next(t, "started", (*dbselectv1.StartDebugResponse).HasStarted).GetStarted()
	var err error
	if s.Run, err = s.Runs.Get("run"); err != nil {
		t.Fatal(err)
	}
	return s
}

// next is the next event of a kind, past the others.
func (s *DebugSession) next(t *testing.T, what string, is func(*dbselectv1.StartDebugResponse) bool) *dbselectv1.StartDebugResponse {
	t.Helper()
	timeout := time.After(90 * time.Second)
	for {
		select {
		case e, ok := <-s.events:
			if !ok {
				t.Fatalf("the run ended before it was %s: %v", what, <-s.done)
			}
			if e.HasMessage() {
				s.messages = append(s.messages, e.GetMessage())
			}
			s.Rows += len(e.GetRun().GetRows().GetRows())
			if e.HasOutputs() {
				s.outputs = e.GetOutputs().GetOutputs()
			}
			if e.HasRunning() {
				s.passed = e.GetRunning().GetPassed()
				s.passes = map[string]uint32{}
				for _, p := range e.GetRunning().GetPasses() {
					s.passes[p.GetBreakpointId()] = p.GetPasses()
				}
			}
			if is(e) {
				return e
			}
			if e.HasEnded() {
				t.Fatalf("the run ended before it was %s: %v", what, e.GetEnded())
			}
		case <-timeout:
			t.Fatalf("the run was not %s in time", what)
		}
	}
}

func (s *DebugSession) Paused(t *testing.T) *dbselectv1.DebugPaused {
	t.Helper()
	return s.next(t, "paused", (*dbselectv1.StartDebugResponse).HasPaused).GetPaused()
}

func (s *DebugSession) Returned(t *testing.T) *dbselectv1.DebugReturned {
	t.Helper()
	return s.next(t, "returned", (*dbselectv1.StartDebugResponse).HasReturned).GetReturned()
}

func (s *DebugSession) Ended(t *testing.T) *dbselectv1.DebugEnded {
	t.Helper()
	return s.next(t, "ended", (*dbselectv1.StartDebugResponse).HasEnded).GetEnded()
}

// Messages are the lines printed so far, and Outputs what the routine handed back.
func (s *DebugSession) Messages() []string                   { return s.messages }
func (s *DebugSession) Outputs() []*dbselectv1.RoutineOutput { return s.outputs }

// Step lets the run go on, and returns where it stops.
func (s *DebugSession) Step(t *testing.T, step dbselectv1.DebugStep) *dbselectv1.DebugPaused {
	t.Helper()
	if err := s.Resume(step); err != nil {
		t.Fatal(err)
	}
	return s.Paused(t)
}

// Go lets the run go on to wherever it goes.
func (s *DebugSession) Go(t *testing.T) {
	t.Helper()
	if err := s.Resume(dbselectv1.DebugStep_DEBUG_STEP_CONTINUE); err != nil {
		t.Fatal(err)
	}
}

// Value is a variable of a frame.
func (s *DebugSession) Value(t *testing.T, frame uint32, path string) *dbselectv1.DebugVariable {
	t.Helper()
	var v *dbselectv1.DebugVariable
	err := s.Use(func(run engine.DebugRun) (err error) {
		v, err = run.Variable(t.Context(), frame, path)
		return err
	})
	if err != nil {
		t.Fatalf("%s in frame %d: %v", path, frame, err)
	}
	return v
}

// List are a frame's variables, or a variable's parts.
func (s *DebugSession) List(t *testing.T, frame uint32, path string) engine.DebugVariables {
	t.Helper()
	var page engine.DebugVariables
	err := s.Use(func(run engine.DebugRun) (err error) {
		page, err = run.Variables(t.Context(), frame, path, 0, 1000)
		return err
	})
	if err != nil {
		t.Fatalf("the variables of %q in frame %d: %v", path, frame, err)
	}
	return page
}

// Set sets a variable of a frame.
func (s *DebugSession) Set(t *testing.T, frame uint32, path string, value *dbselectv1.Cell) (*dbselectv1.DebugVariable, error) {
	t.Helper()
	var v *dbselectv1.DebugVariable
	err := s.Use(func(run engine.DebugRun) (err error) {
		v, err = run.SetVariable(t.Context(), frame, path, value)
		return err
	})
	return v, err
}

func cellText(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func wantAt(t *testing.T, p *dbselectv1.DebugPaused, reason dbselectv1.DebugPauseReason, unit *dbselectv1.DebugUnit, line uint32, frames int) {
	t.Helper()
	if len(p.GetFrames()) != frames || p.GetReason() != reason {
		t.Fatalf("paused for %s with %d frames, want %s with %d: %v", p.GetReason(), len(p.GetFrames()), reason, frames, p)
	}
	top := p.GetFrames()[0]
	if top.GetUnit().GetId() != unit.GetId() || top.GetUnit().GetPart() != unit.GetPart() || top.GetLine() != line {
		t.Fatalf("paused in %s at %d, want %s at %d", top.GetUnit().GetId(), top.GetLine(), unit.GetId(), line)
	}
}

const (
	atStart      = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_START
	atBreakpoint = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_BREAKPOINT
	atStep       = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_STEP

	goOn = dbselectv1.DebugStep_DEBUG_STEP_CONTINUE
	into = dbselectv1.DebugStep_DEBUG_STEP_INTO
	over = dbselectv1.DebugStep_DEBUG_STEP_OVER
	out  = dbselectv1.DebugStep_DEBUG_STEP_OUT
)

// debugSteps walks the call through, and rolls back.
func debugSteps(t *testing.T, d Debugging) {
	s := StartDebug(t, d.DB, d.Call, debugger.Options{StopAtStart: true, Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "call")}})
	p := s.Paused(t)
	if p.GetReason() != atStart || len(p.GetFrames()) != 1 || p.GetFrames()[0].GetUnit().GetId() != d.Unit.GetId() {
		t.Fatalf("the start: %v", p)
	}
	if until := time.Until(p.GetEndTime().AsTime()); until < time.Minute || until > 2*time.Minute {
		t.Errorf("the pause ends in %s", until)
	}
	for first := d.line(t, d.Unit, "first"); p.GetFrames()[0].GetLine() != first; {
		p = s.Step(t, over)
	}
	if v := s.Value(t, 0, d.N); v.GetValue().GetText() != "21" {
		t.Errorf("n is %v", v)
	}
	names := map[string]bool{}
	for _, v := range s.List(t, 0, "").Variables {
		names[v.GetPath()] = true
	}
	if !names[d.N] || !names[d.Total] {
		t.Errorf("the variables listed are %v", names)
	}

	p = s.Step(t, goOn)
	wantAt(t, p, atBreakpoint, d.Unit, d.line(t, d.Unit, "call"), 1)
	if !slices.Equal(p.GetBreakpointIds(), []string{"call"}) {
		t.Errorf("stopped at the breakpoints %v", p.GetBreakpointIds())
	}
	if v, err := s.Set(t, 0, d.Total, cellText("50")); err != nil || v.GetValue().GetText() != "50" {
		t.Errorf("total set to %v: %v", v, err)
	}
	if _, err := s.Set(t, 0, d.Total, cellText("50 + 1")); !errors.Is(err, engine.ErrDebugValue) {
		t.Errorf("total set to an expression: %v", err)
	}
	holds, err := s.Holds(t.Context())
	if err != nil || holds.GetUnreadable() == "" && !holds.GetTransaction() {
		t.Errorf("holds after a write: %v %v", holds, err)
	}

	p = s.Step(t, into)
	for twice := d.line(t, d.Inner, "twice"); p.GetFrames()[0].GetLine() != twice; {
		p = s.Step(t, over)
	}
	wantAt(t, p, atStep, d.Inner, d.line(t, d.Inner, "twice"), 2)
	if f := p.GetFrames()[1]; f.GetUnit().GetId() != d.Unit.GetId() || f.GetLine() != d.line(t, d.Unit, "call") {
		t.Errorf("the caller's frame is %v", f)
	}
	if v := s.Value(t, 0, d.X); v.GetValue().GetText() != "50" {
		t.Errorf("x is %v", v)
	}
	p = s.Step(t, out)
	if len(p.GetFrames()) != 1 || p.GetFrames()[0].GetUnit().GetId() != d.Unit.GetId() {
		t.Fatalf("after a step out: %v", p)
	}
	for after := d.line(t, d.Unit, "after"); p.GetFrames()[0].GetLine() != after; {
		p = s.Step(t, over)
	}
	if v := s.Value(t, 0, d.Total); v.GetValue().GetText() != "100" {
		t.Errorf("total is %v after inner", v)
	}
	s.Go(t)
	if r := s.Returned(t); !r.GetWrote() {
		t.Error("the routine is said to have written nothing")
	}
	if d.Rows(t) != 0 {
		t.Error("another session sees the row before it is kept")
	}
	if len(s.Messages()) != 1 || !strings.Contains(s.Messages()[0], "100") {
		t.Errorf("printed %q", s.Messages())
	}
	if o := s.Outputs(); len(o) != 1 || o[0].GetValue().GetText() != "100" {
		t.Errorf("handed back %v", o)
	}
	end, err := s.End(t.Context(), false)
	if err != nil || end.GetKept() || end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_RETURNED || end.GetLeft() != "" {
		t.Errorf("rolled back: %v %v", end, err)
	}
	if n := d.Rows(t); n != 0 {
		t.Errorf("%d rows after a rollback", n)
	}
}

// debugKept runs through with no stop, and keeps what the routine wrote.
func debugKept(t *testing.T, d Debugging) {
	s := StartDebug(t, d.DB, d.Call, debugger.Options{})
	s.Returned(t)
	if end, err := s.End(t.Context(), true); err != nil || !end.GetKept() {
		t.Fatalf("kept: %v %v", end, err)
	}
	if n := d.Rows(t); n != 1 {
		t.Errorf("%d rows were kept", n)
	}
}

func debugRaises(t *testing.T, d Debugging) {
	s := StartDebug(t, d.DB, d.Raises, debugger.Options{})
	end := s.Ended(t)
	if end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_FAILED || end.GetError().GetMessage() == "" {
		t.Errorf("ended with %v", end)
	}
	if f := end.GetFrames(); len(f) == 0 || f[0].GetLine() != d.line(t, d.Raised, "boom") {
		t.Errorf("raised at %v", f)
	}
	if n := d.Rows(t); n != 0 {
		t.Errorf("%d rows after an exception", n)
	}
}

// debugEnds stops a run in each state, by each way out, and finds what it wrote rolled back.
func debugEnds(t *testing.T, d Debugging) {
	after := []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "after")}
	const (
		stopped  = dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED
		timedOut = dbselectv1.DebugEndReason_DEBUG_END_REASON_TIMED_OUT
	)
	stop := func(t *testing.T, s *DebugSession) {
		if _, err := s.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	}
	wait := func(*testing.T, *DebugSession) {}
	gone := func(_ *testing.T, s *DebugSession) { s.Gone() }
	closed := func(_ *testing.T, s *DebugSession) { s.Runs.Close() }
	paused := func(t *testing.T, s *DebugSession) { s.Paused(t) }
	returned := func(t *testing.T, s *DebugSession) { s.Returned(t) }
	spins := func(*testing.T, *DebugSession) { time.Sleep(2 * time.Second) }
	for name, tt := range map[string]struct {
		call  *dbselectv1.DebugCall
		opts  debugger.Options
		until func(*testing.T, *DebugSession)
		end   func(*testing.T, *DebugSession)
		want  dbselectv1.DebugEndReason
	}{
		"stopped while paused":    {d.Call, debugger.Options{Breakpoints: after}, paused, stop, stopped},
		"client gone, paused":     {d.Call, debugger.Options{Breakpoints: after}, paused, gone, stopped},
		"connection closed":       {d.Call, debugger.Options{Breakpoints: after}, paused, closed, stopped},
		"left paused":             {d.Call, debugger.Options{Breakpoints: after, Pause: time.Second}, paused, wait, timedOut},
		"left undecided":          {d.Call, debugger.Options{Pause: time.Second}, returned, wait, timedOut},
		"client gone, undecided":  {d.Call, debugger.Options{}, returned, gone, dbselectv1.DebugEndReason_DEBUG_END_REASON_RETURNED},
		"stopped while it runs":   {d.Spins, debugger.Options{}, spins, stop, stopped},
		"client gone, it runs":    {d.Spins, debugger.Options{}, spins, gone, stopped},
		"stopped before its call": {d.Spins, debugger.Options{}, wait, stop, stopped},
	} {
		t.Run(name, func(t *testing.T) {
			s := StartDebug(t, d.DB, tt.call, tt.opts)
			tt.until(t, s)
			start := time.Now()
			tt.end(t, s)
			end := s.Ended(t)
			if end.GetReason() != tt.want || end.GetKept() || end.GetLeft() != "" {
				t.Errorf("ended with %v", end)
			}
			if took := time.Since(start); took > 8*time.Second {
				t.Errorf("it took %s", took)
			}
			d.clean(t, 5*time.Second)
			if n := d.Rows(t); n != 0 {
				t.Errorf("%d rows are left", n)
			}
		})
	}
}

// debugBreakpoints sets them on a line with no code, in code that is gone, and while the routine runs.
func debugBreakpoints(t *testing.T, d Debugging) {
	blank := d.At(t, d.Unit, "blank")
	nowhere := dbselectv1.DebugBreakpoint_builder{Id: proto.String("nowhere"), Unit: d.Unit, Line: proto.Uint32(100000)}.Build()
	lost := dbselectv1.DebugBreakpoint_builder{Id: proto.String("lost"), Unit: proto.CloneOf(d.Unit), Line: proto.Uint32(1)}.Build()
	lost.GetUnit().SetId(d.Unit.GetId() + "gone")
	off := d.At(t, d.Unit, "call")
	off.SetDisabled(true)
	s := StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{blank}})
	p := s.Paused(t)
	wantAt(t, p, atBreakpoint, d.Unit, d.line(t, d.Unit, "first"), 1)
	set, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{blank, nowhere, lost, off, d.At(t, d.Inner, "twice")}, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []dbselectv1.DebugBreakpointState{
		dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_MOVED,
		dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_REFUSED,
		dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_REFUSED,
		dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET,
		dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET,
	} {
		if set[i].GetState() != want || want != dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET && set[i].GetWhy() == "" {
			t.Errorf("%s: %v", set[i].GetId(), set[i])
		}
	}
	if set[0].GetLine() != d.line(t, d.Unit, "first") {
		t.Errorf("moved to %d", set[0].GetLine())
	}
	wantAt(t, s.Step(t, goOn), atBreakpoint, d.Inner, d.line(t, d.Inner, "twice"), 2)
	// Taken off again, nothing stops the run.
	if _, err := s.SetBreakpoints(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	s.Go(t)
	s.Returned(t)
	if _, err := s.End(t.Context(), false); err != nil {
		t.Error(err)
	}
}

// debugPasses goes by a breakpoint until its pass has come, and stops at that one and at each after it. With a
// condition only the passes on which it holds count, and a step that comes to the line is a pass too.
func debugPasses(t *testing.T, d Debugging) {
	t.Run("in a loop", func(t *testing.T) { debugPassesLoop(t, d) })
	// The line that called is come to once, however the step out of what it called ends.
	t.Run("back from a call", func(t *testing.T) {
		s := StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "call"), d.At(t, d.Inner, "twice")}})
		wantAt(t, s.Paused(t), atBreakpoint, d.Unit, d.line(t, d.Unit, "call"), 1)
		wantAt(t, s.Step(t, goOn), atBreakpoint, d.Inner, d.line(t, d.Inner, "twice"), 2)
		p := s.Step(t, out)
		if len(p.GetFrames()) != 1 || s.passes["call"] != 1 || s.passes["twice"] != 1 {
			t.Errorf("out to %v with the passes %v, want one of each", p, s.passes)
		}
		if _, err := s.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	})
}

func debugPassesLoop(t *testing.T, d Debugging) {
	again := func(pass uint32) *dbselectv1.DebugBreakpoint {
		b := d.At(t, d.Spun, "again")
		b.SetPass(pass)
		return b
	}
	s := StartDebug(t, d.DB, d.Spins, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{again(5)}})
	// The line adds 1 to i, which is 0 at the first pass: i is one less than the pass.
	stood := func(p *dbselectv1.DebugPaused, i string, passes, passed uint32) {
		t.Helper()
		if f := p.GetFrames()[0]; f.GetLine() != d.line(t, d.Spun, "again") {
			t.Fatalf("paused at %v, want the loop's line", p)
		}
		got := "none"
		for _, v := range s.List(t, 0, "").Variables {
			if strings.EqualFold(v.GetName(), "i") {
				got = v.GetValue().GetText()
			}
		}
		if got != i || s.passes["again"] != passes || s.passed != passed {
			t.Fatalf("i is %s at pass %d, %d gone by since; want %s at pass %d, %d gone by", got, s.passes["again"], s.passed, i, passes, passed)
		}
	}
	p := s.Paused(t)
	stood(p, "4", 5, 4)
	if p.GetReason() != atBreakpoint || len(p.GetBreakpointIds()) != 1 {
		t.Errorf("paused as %v", p)
	}
	stood(s.Step(t, goOn), "5", 6, 0)

	// A step is taken whatever the pass, and counts as one where it comes to the line.
	if _, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{again(100)}, false); err != nil {
		t.Fatal(err)
	}
	line := d.line(t, d.Spun, "again")
	for steps := 0; ; steps++ {
		if p = s.Step(t, over); p.GetFrames()[0].GetLine() == line {
			break
		}
		if steps == 5 {
			t.Fatalf("the steps did not come back to the loop's line: %v", p)
		}
	}
	stood(p, "6", 7, 0)
	if len(p.GetBreakpointIds()) != 0 {
		t.Errorf("a step to a breakpoint whose pass has not come names it: %v", p)
	}

	// Another condition counts anew, and only where it holds: i is 10, 11, and 12 at its passes.
	when := again(3)
	when.SetCondition(dbselectv1.DebugCondition_builder{
		Path: proto.String("i"), Comparison: dbselectv1.DebugComparison_DEBUG_COMPARISON_GREATER_OR_EQUAL.Enum(), Value: proto.String("10"),
	}.Build())
	if _, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{when}, false); err != nil {
		t.Fatal(err)
	}
	stood(s.Step(t, goOn), "12", 3, 5)

	if _, err := s.End(t.Context(), false); err != nil {
		t.Error(err)
	}
	if e := s.Ended(t); e.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED || e.GetLeft() != "" {
		t.Errorf("ended with %v", e)
	}
	d.clean(t, 5*time.Second)
	if n := d.Rows(t); n != 0 {
		t.Errorf("%d rows are left", n)
	}
}

// debugConditions goes past the breakpoints whose condition does not hold, and stops at those it cannot judge.
func debugConditions(t *testing.T, d Debugging) {
	on := func(unit *dbselectv1.DebugUnit, comment, path string, is dbselectv1.DebugComparison, value string) *dbselectv1.DebugBreakpoint {
		b := d.At(t, unit, comment)
		b.SetCondition(dbselectv1.DebugCondition_builder{Path: proto.String(path), Comparison: is.Enum(), Value: proto.String(value)}.Build())
		return b
	}
	const (
		equal   = dbselectv1.DebugComparison_DEBUG_COMPARISON_EQUAL
		greater = dbselectv1.DebugComparison_DEBUG_COMPARISON_GREATER
		isNull  = dbselectv1.DebugComparison_DEBUG_COMPARISON_IS_NULL
	)
	end := func(t *testing.T, s *DebugSession) {
		t.Helper()
		if _, err := s.End(t.Context(), false); err != nil {
			t.Error(err)
		}
	}
	line := func(t *testing.T, p *dbselectv1.DebugPaused, unit *dbselectv1.DebugUnit, comment string) {
		t.Helper()
		if f := p.GetFrames()[0]; f.GetUnit().GetId() != unit.GetId() || f.GetLine() != d.line(t, unit, comment) {
			t.Fatalf("paused at %v, want %s", p, comment)
		}
	}
	name, _, _ := strings.Cut(d.N, "@")

	t.Run("holds or not", func(t *testing.T) {
		off := on(d.Unit, "first", "no_such_variable", equal, "1")
		off.SetDisabled(true)
		s := StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{
			off, on(d.Unit, "write", d.N, greater, "21"), on(d.Unit, "call", name, equal, "21.0"), on(d.Inner, "twice", d.X, isNull, ""),
		}})
		p := s.Paused(t)
		line(t, p, d.Unit, "call")
		if p.GetReason() != atBreakpoint || len(p.GetUnjudged()) > 0 || s.passed != 1 {
			t.Errorf("past %d: %v", s.passed, p)
		}
		// The step goes on past the breakpoint in what the line calls.
		p = s.Step(t, over)
		line(t, p, d.Unit, "after")
		if p.GetReason() != atStep || len(p.GetFrames()) != 1 || s.passed != 1 {
			t.Errorf("past %d: %v", s.passed, p)
		}
		end(t, s)
	})
	t.Run("cannot be judged", func(t *testing.T) {
		s := StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{
			on(d.Unit, "first", d.Total, isNull, ""), on(d.Unit, "write", "no_such_variable", equal, "1"), on(d.Unit, "call", d.Total, equal, "twenty"),
		}})
		p := s.Paused(t)
		line(t, p, d.Unit, "first")
		for _, comment := range []string{"write", "call"} {
			p = s.Step(t, goOn)
			line(t, p, d.Unit, comment)
			if u := p.GetUnjudged(); len(u) != 1 || u[0].GetBreakpointId() != comment || u[0].GetWhy() == "" {
				t.Errorf("unjudged at %s: %v", comment, u)
			}
		}
		end(t, s)
	})
	t.Run("in a loop", func(t *testing.T) {
		s := StartDebug(t, d.DB, d.Spins, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{on(d.Spun, "again", "i", equal, "50")}})
		began := time.Now()
		line(t, s.Paused(t), d.Spun, "again")
		t.Logf("%s each of %d times", time.Since(began)/50, s.passed)
		if s.passed != 50 {
			t.Errorf("past %d", s.passed)
		}
		if _, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{on(d.Spun, "again", "i", equal, "-1")}, false); err != nil {
			t.Fatal(err)
		}
		s.Go(t)
		s.next(t, "passing", func(e *dbselectv1.StartDebugResponse) bool { return e.GetRunning().GetPassed() > 0 })
		stop := time.Now()
		end(t, s)
		if e := s.Ended(t); e.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED || e.GetLeft() != "" {
			t.Errorf("ended with %v", e)
		}
		if took := time.Since(stop); took > 5*time.Second {
			t.Errorf("it took %s to stop", took)
		}
		d.clean(t, 5*time.Second)
		if n := d.Rows(t); n != 0 {
			t.Errorf("%d rows are left", n)
		}
	})
}

// DebugWaits stops a run that waits for another session's lock.
func DebugWaits(t *testing.T, d Debugging) {
	release := d.Lock(t)
	released := false
	defer func() {
		if !released {
			release()
		}
	}()
	s := StartDebug(t, d.DB, d.Waits, debugger.Options{})
	e := s.next(t, "waiting", func(e *dbselectv1.StartDebugResponse) bool { return e.GetRunning().GetWaiting() != "" })
	t.Logf("waits for %s", e.GetRunning().GetWaiting())
	start := time.Now()
	end, err := s.End(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 16*time.Second {
		t.Errorf("it took %s", took)
	}
	t.Logf("left: %q", end.GetLeft())
	switch {
	case end.GetLeft() == "":
		d.clean(t, 5*time.Second)
	case !d.Stays:
		t.Error("it stays, where the login may end it")
	case !d.LateBreak && len(d.Left(t)) == 0:
		t.Error("nothing is left")
	}
	release()
	released = true
	d.clean(t, 10*time.Second)
	if n := d.Rows(t); n != 0 {
		t.Errorf("%d rows are left", n)
	}
}

// DebugDeaf stands paused as the network is lost, and finds the run given up, ended by the server, and rolled back. Its
// sessions stay, idle and with no lock, until the server finds the connections dead.
func DebugDeaf(t *testing.T, d Debugging, mute *Mute) {
	// A driver that closes its connections waits for the server to say goodbye.
	defer mute.End()
	s := StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "after")}})
	s.Paused(t)
	start := time.Now()
	mute.Fall()
	soonNone(t, d.Locks, debugger.Abandoned+30*time.Second)
	t.Logf("the server rolled it back after %s", time.Since(start).Round(time.Second))
	if end := s.Ended(t); end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_LOST || end.GetLeft() == "" {
		t.Errorf("ended with %v", end)
	}
	t.Logf("the app gave it up after %s", time.Since(start).Round(time.Second))
	if n := d.Rows(t); n != 0 {
		t.Errorf("%d rows are left", n)
	}
}

// DebugUnanswered keeps what a run wrote as the network is lost between the COMMIT and its answer: nobody can say that
// it is rolled back, or that it is kept.
func DebugUnanswered(t *testing.T, d Debugging, mute *Mute) {
	s := StartDebug(t, d.DB, d.Call, debugger.Options{})
	s.Returned(t)
	mute.Cut()
	end, err := s.End(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if end.GetReason() != dbselectv1.DebugEndReason_DEBUG_END_REASON_LOST || !end.GetKeptUnknown() || end.GetKept() {
		t.Errorf("ended with %v", end)
	}
	soonNone(t, d.Locks, debugger.Abandoned+30*time.Second)
	t.Logf("%d rows are kept", d.Rows(t))
}

// debugRefuses sends requests to a run in a state that does not take them.
func debugRefuses(t *testing.T, d Debugging) {
	s := StartDebug(t, d.DB, d.Spins, debugger.Options{})
	time.Sleep(time.Second)
	read := func(run engine.DebugRun) error {
		_, err := run.Variables(t.Context(), 0, "", 0, 10)
		return err
	}
	if err := s.Use(read); !errors.Is(err, engine.ErrDebugRunning) {
		t.Errorf("variables of a running routine: %v", err)
	}
	if set, err := s.SetBreakpoints(t.Context(), []*dbselectv1.DebugBreakpoint{d.At(t, d.Inner, "twice")}, false); err != nil || set[0].GetState() != dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_PENDING {
		t.Errorf("a breakpoint of a running routine: %v %v", set, err)
	}
	if _, err := s.End(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if err := s.Use(read); !errors.Is(err, engine.ErrDebugEnded) {
		t.Errorf("variables of an ended run: %v", err)
	}

	s = StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "call")}})
	s.Paused(t)
	for _, tt := range []struct {
		frame uint32
		path  string
	}{{0, "no_such_variable"}, {7, d.N}, {0, d.N + " + 1"}, {0, "'x'"}, {0, ""}} {
		err := s.Use(func(run engine.DebugRun) error {
			_, err := run.Variable(t.Context(), tt.frame, tt.path)
			return err
		})
		if !errors.Is(err, engine.ErrDebugPath) {
			t.Errorf("%q in frame %d: %v", tt.path, tt.frame, err)
		}
	}
	if _, err := s.End(t.Context(), false); err != nil {
		t.Error(err)
	}
}

// debugChild names, in a child process, what it is to be killed in.
const debugChild = "DBSELECT_TEST_DEBUG_CHILD"

// DebugsAgain reports the process the suite starts to kill, which finds the routines its parent made.
func DebugsAgain() bool { return os.Getenv(debugChild) != "" }

// debugKilled kills the app, both of a run's connections with it, and finds the run ended by the server itself and
// what it wrote rolled back, never run on to its end.
func debugKilled(t *testing.T, d Debugging) {
	states := []string{"paused", "running", "undecided"}
	if d.Commits != nil {
		states = append(states, "before a commit")
	}
	for _, in := range states {
		t.Run(in, func(t *testing.T) {
			parts := strings.Split(t.Name(), "/")
			parts = parts[:len(parts)-2]
			for i, part := range parts {
				parts[i] = "^" + regexp.QuoteMeta(part) + "$"
			}
			cmd := exec.Command(os.Args[0], "-test.run="+strings.Join(parts, "/"), "-test.v")
			cmd.Env = append(os.Environ(), debugChild+"="+in)
			pipe, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ready := make(chan string, 1)
			go func() {
				var seen strings.Builder
				for lines := bufio.NewScanner(pipe); lines.Scan(); {
					if strings.Contains(lines.Text(), debugChild+" stands") {
						ready <- ""
						return
					}
					seen.WriteString(lines.Text() + "\n")
				}
				ready <- "it ended:\n" + seen.String()
			}()
			wrong := "it came to no stop in time"
			select {
			case wrong = <-ready:
			case <-time.After(time.Minute):
			}
			held := d.Left(t)
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if wrong != "" {
				t.Fatal(wrong)
			}
			if len(held) == 0 {
				t.Error("the child held nothing, so there was nothing to end")
			}
			start := time.Now()
			d.clean(t, debugger.Abandoned+30*time.Second)
			t.Logf("gone %s after the kill", time.Since(start).Round(time.Second))
			if n := d.Rows(t); n != 0 {
				t.Errorf("%d rows are left: the run went on without its app", n)
			}
		})
	}
}

// child stands where the parent kills it.
func (d Debugging) child(t *testing.T, in string) {
	var s *DebugSession
	switch in {
	case "paused":
		s = StartDebug(t, d.DB, d.Call, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Unit, "after")}})
		s.Paused(t)
	case "before a commit":
		s = StartDebug(t, d.DB, d.Commits, debugger.Options{Breakpoints: []*dbselectv1.DebugBreakpoint{d.At(t, d.Committed, "commit")}})
		s.Paused(t)
	case "running":
		StartDebug(t, d.DB, d.Spins, debugger.Options{})
		time.Sleep(3 * time.Second)
	case "undecided":
		s = StartDebug(t, d.DB, d.Call, debugger.Options{})
		s.Returned(t)
	}
	fmt.Println(debugChild + " stands")
	time.Sleep(time.Minute)
}

// Mute forwards connections to a server until Fall, after which each stays open and carries nothing, as a network that
// was lost does.
type Mute struct {
	// Address is where it listens.
	Address       string
	fallen, ended chan struct{}
	cut           atomic.Bool
	ending        sync.Once
}

// Cut has each connection closed once the client has next sent something: the server has it, and its answer is lost.
func (m *Mute) Cut() { m.cut.Store(true) }

func (m *Mute) Fall() { close(m.fallen) }

// End closes the connections it held, which nothing else does.
func (m *Mute) End() { m.ending.Do(func() { close(m.ended) }) }

// NewMute listens for the test.
func NewMute(t *testing.T, server string) *Mute {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &Mute{Address: listener.Addr().String(), fallen: make(chan struct{}), ended: make(chan struct{})}
	t.Cleanup(func() {
		m.End()
		_ = listener.Close()
	})
	carry := func(to io.Writer, from io.Reader, sends bool, done func()) {
		defer done()
		buffer := make([]byte, 64<<10)
		for {
			n, err := from.Read(buffer)
			select {
			case <-m.fallen:
				// Neither end hears of the other again until the test is over.
				<-m.ended
				return
			default:
			}
			if !sends && err == nil && m.cut.Load() {
				continue
			}
			if _, writeErr := to.Write(buffer[:n]); err != nil || writeErr != nil {
				return
			}
			if sends && m.cut.Load() {
				return
			}
		}
	}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			upstream, err := net.Dial("tcp", server)
			if err != nil {
				_ = client.Close()
				continue
			}
			var once sync.Once
			done := func() { once.Do(func() { _, _ = client.Close(), upstream.Close() }) }
			go carry(upstream, client, true, done)
			go carry(client, upstream, false, done)
		}
	}()
	return m
}
