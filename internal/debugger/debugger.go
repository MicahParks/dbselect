// Package debugger runs an engine's debugger for a client: one run a call, which ends with the stream that started it.
// It keeps the limit on a pause, puts the events in order, and lets a request reach the engine only while the run is in
// a state that takes it.
package debugger

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// Pause is how long a run may stand paused, and ConfirmedPause on a connection that confirms writes, whose locks
	// other people wait for.
	Pause          = 15 * time.Minute
	ConfirmedPause = 2 * time.Minute
	MaxPause       = time.Hour
	// Abandoned is how long the server keeps a run whose app is gone. A keepalive lost once must not end one.
	Abandoned = 30 * time.Second

	waitingEvery = 2 * time.Second
	// stopWithin is how long a stop waits for the server.
	stopWithin = 15 * time.Second
	// cancelWithin is how long what was cancelled may take to return.
	cancelWithin = 5 * time.Second

	unanswered = "The server did not answer. It ends the routine and rolls it back by itself once it finds the app gone."
)

var (
	// ErrTaken is a second run under an id.
	ErrTaken = errors.New("a debugging with this id is already going on")
	errLate  = errors.New("the server did not answer in time")
	// ErrNotReturned is a request to keep what a routine that has not ended wrote.
	ErrNotReturned = errors.New("the routine has not run to its end, so there is nothing to keep yet")
)

// Options are a run's, beside its call.
type Options struct {
	Breakpoints []*dbselectv1.DebugBreakpoint
	StopAtStart bool
	// Pause is how long the run may stand paused.
	Pause time.Duration
	// Describe turns a refusal of the database's into what the client shows: engine.DB's.
	Describe func(error) *dbselectv1.QueryError
	// Send takes the events, one at a time. The run ends where it fails.
	Send func(*dbselectv1.StartDebugResponse) error
}

// Runs are a connection's runs, by id.
type Runs struct {
	mu     sync.Mutex
	runs   map[string]*Run
	closed bool
}

// Get is the run of id, ErrDebugEnded where there is none.
func (r *Runs) Get(id string) (*Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.runs[id]
	if !ok {
		return nil, engine.ErrDebugEnded
	}
	return run, nil
}

func (r *Runs) add(id string, run *Run) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return engine.ErrDebugEnded
	}
	if _, ok := r.runs[id]; ok {
		return ErrTaken
	}
	if r.runs == nil {
		r.runs = map[string]*Run{}
	}
	r.runs[id] = run
	return nil
}

func (r *Runs) drop(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, id)
}

// Close stops every run and waits until each is off the server, or for as long as a stop may take.
func (r *Runs) Close() {
	r.mu.Lock()
	r.closed = true
	runs := make([]*Run, 0, len(r.runs))
	for _, run := range r.runs {
		runs = append(runs, run)
	}
	r.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
	for _, run := range runs {
		<-run.done
	}
}

type state int

const (
	opening state = iota
	running
	paused
	returned
	ended
)

// Run is one run of a call.
type Run struct {
	opts   Options
	engine engine.DebugRun
	cancel context.CancelFunc

	// turn is held by whoever uses the engine's run: Resume, or one request while it is paused.
	turn sync.Mutex

	// mu guards what follows.
	mu      sync.Mutex
	state   state
	until   time.Time
	limit   *time.Timer
	timed   bool
	stopped bool
	lost    bool
	waiting string
	// passed counts the breakpoints gone by since the run was last resumed, and passedSaid those the client knows of.
	passed, passedSaid uint32
	// passes are each breakpoint's since the run began, and counted is a change in them the client has not heard of.
	passes  map[string]uint32
	counted bool
	// breakpoints and exceptions are what the client asked for last, and unset is some of it not yet the engine's.
	breakpoints []*dbselectv1.DebugBreakpoint
	exceptions  bool
	unset       bool

	steps chan dbselectv1.DebugStep
	// finish is the client's choice on a returned run, and expire the end of its time.
	finish chan bool
	expire chan struct{}

	// sending orders the events, and told is set with the last: what a call given up still sends goes nowhere.
	sending sync.Mutex
	told    bool
	// silent is closed once the engine is waited for no more.
	silent  chan struct{}
	silence sync.Once
	done    chan struct{}
	// end is the last event, once done is closed.
	end *dbselectv1.DebugEnded
}

// Run runs call from its start to its end, and returns once it is off the server. The run ends with ctx. The error is a
// call that could not start, and nothing was sent for it.
func (r *Runs) Run(ctx context.Context, id string, db engine.Debugger, call engine.DebugCall, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := &Run{
		opts:        opts,
		cancel:      cancel,
		breakpoints: opts.Breakpoints,
		exceptions:  call.StopOnExceptions,
		steps:       make(chan dbselectv1.DebugStep, 1),
		finish:      make(chan bool, 1),
		expire:      make(chan struct{}, 1),
		silent:      make(chan struct{}),
		done:        make(chan struct{}),
	}
	if err := r.add(id, run); err != nil {
		return err
	}
	defer r.drop(id)
	defer close(run.done)

	call.Abandoned = Abandoned
	call.Send = func(event *dbselectv1.RunRoutineResponse) error {
		switch {
		case event.HasRun():
			return run.send(dbselectv1.StartDebugResponse_builder{Run: event.GetRun()}.Build())
		case event.HasOutputs():
			return run.send(dbselectv1.StartDebugResponse_builder{Outputs: event.GetOutputs()}.Build())
		}
		return run.send(dbselectv1.StartDebugResponse_builder{Message: proto.String(event.GetMessage())}.Build())
	}
	var err error
	run.engine, err = db.OpenDebug(ctx, call)
	if err != nil {
		return err
	}
	giveUp := context.AfterFunc(ctx, func() {
		select {
		case <-run.done:
		case <-time.After(cancelWithin):
			run.hush()
		}
	})
	defer giveUp()
	alive, stopKeeping := context.WithCancel(context.WithoutCancel(ctx))
	kept, watched := make(chan struct{}), make(chan struct{})
	crash.Go(func() {
		defer close(kept)
		run.keepAlive(alive)
	})
	crash.Go(func() {
		defer close(watched)
		run.watch(alive)
	})

	end := run.steer(ctx)

	stopKeeping()
	stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), stopWithin)
	defer stopCancel()
	<-kept
	select {
	case <-watched:
	case <-run.silent:
	case <-stopCtx.Done():
	}
	run.mu.Lock()
	run.state = ended
	if run.limit != nil {
		run.limit.Stop()
	}
	run.mu.Unlock()
	left, err := answered(stopCtx.Done(), func() (string, error) { return run.engine.Stop(stopCtx), nil })
	if err != nil {
		left = unanswered
	}
	end.SetLeft(left)
	run.end = end
	_ = run.send(dbselectv1.StartDebugResponse_builder{Ended: end}.Build())
	return nil
}

// answered is what do returns, or a lost connection once over is closed: a driver waits for the server's answer even to
// a cancel, and a network that is gone brings none. do is then left to return when it may.
func answered[T any](over <-chan struct{}, do func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	back := make(chan result, 1)
	crash.Go(func() {
		var r result
		defer func() { back <- r }()
		defer crash.Reported(&r.err)
		r.value, r.err = do()
	})
	select {
	case r := <-back:
		return r.value, r.err
	case <-over:
	}
	// What came at the same time is an answer.
	select {
	case r := <-back:
		return r.value, r.err
	default:
		var none T
		return none, engine.ErrConnectionLost
	}
}

func (r *Run) hush() { r.silence.Do(func() { close(r.silent) }) }

// setOn sets the engine's breakpoints. Its caller has the turn.
func (r *Run) setOn(ctx context.Context, breakpoints []*dbselectv1.DebugBreakpoint, exceptions bool) ([]*dbselectv1.DebugBreakpoint, error) {
	return answered(r.silent, func() ([]*dbselectv1.DebugBreakpoint, error) {
		return r.engine.SetBreakpoints(ctx, breakpoints, exceptions)
	})
}

// send hands the client an event. A client that takes none ends the run.
func (r *Run) send(event *dbselectv1.StartDebugResponse) error {
	return r.sendIf(event, func() bool { return true })
}

// sendIf sends the event where still holds once the events before it are out.
func (r *Run) sendIf(event *dbselectv1.StartDebugResponse, still func() bool) error {
	r.sending.Lock()
	defer r.sending.Unlock()
	if r.told || !still() {
		return nil
	}
	r.told = event.HasEnded()
	err := r.opts.Send(event)
	if err != nil {
		r.cancel()
	}
	return err
}

// steer takes the call from stop to stop, and returns how it ended.
func (r *Run) steer(ctx context.Context) *dbselectv1.DebugEnded {
	r.turn.Lock()
	breakpoints, err := r.setOn(ctx, r.breakpoints, r.exceptions)
	r.turn.Unlock()
	if err != nil {
		return r.ending(err)
	}
	r.note(breakpoints)
	_ = r.send(dbselectv1.StartDebugResponse_builder{Started: dbselectv1.DebugStarted_builder{Breakpoints: breakpoints}.Build()}.Build())

	step := dbselectv1.DebugStep_DEBUG_STEP_CONTINUE
	if r.opts.StopAtStart {
		step = dbselectv1.DebugStep_DEBUG_STEP_INTO
	}
	var last *dbselectv1.DebugPaused
	for {
		stop, err := r.resume(ctx, step, last)
		if errors.Is(err, engine.ErrDebugStep) && last != nil {
			stop = engine.DebugStop{Paused: proto.CloneOf(last)}
			stop.Paused.SetRefused(err.Error())
			err = nil
		}
		switch {
		case ctx.Err() != nil && stop.Returned == nil:
			return r.ending(ctx.Err())
		case err != nil:
			return r.ending(err)
		case stop.Lost:
			return r.lostEnd(stop.Err)
		case stop.Returned != nil:
			return r.decide(ctx, stop.Returned)
		case stop.Paused == nil:
			return dbselectv1.DebugEnded_builder{
				Reason:    dbselectv1.DebugEndReason_DEBUG_END_REASON_FAILED.Enum(),
				Error:     r.describe(stop.Err),
				Frames:    stop.Frames,
				NotUndone: r.engine.Leaves(),
			}.Build()
		}
		last = stop.Paused
		if err := r.pause(ctx, last); err != nil {
			return r.ending(err)
		}
		select {
		case <-ctx.Done():
			return r.ending(ctx.Err())
		case <-r.expire:
			return r.ending(context.DeadlineExceeded)
		case step = <-r.steps:
		}
	}
}

// resume lets the call go on from the stop at from until the next.
func (r *Run) resume(ctx context.Context, step dbselectv1.DebugStep, from *dbselectv1.DebugPaused) (engine.DebugStop, error) {
	r.turn.Lock()
	defer r.turn.Unlock()
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return engine.DebugStop{}, context.Canceled
	}
	r.state, r.waiting, r.passed, r.passedSaid, r.counted = running, "", 0, 0, false
	if r.limit != nil {
		r.limit.Stop()
	}
	passes := r.counts()
	r.mu.Unlock()
	_ = r.send(dbselectv1.StartDebugResponse_builder{Running: dbselectv1.DebugRunning_builder{Passes: passes}.Build()}.Build())
	stop, err := r.onward(ctx, step, from)
	r.sayRunning(nil)
	return stop, err
}

// sayRunning tells the client what a running routine waits for, nil for what was said before, and how often it has
// passed a breakpoint, where any of it has changed.
func (r *Run) sayRunning(waiting *string) {
	now := &dbselectv1.DebugRunning{}
	_ = r.sendIf(dbselectv1.StartDebugResponse_builder{Running: now}.Build(), func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if waiting == nil {
			waiting = &r.waiting
		}
		if r.state != running || *waiting == r.waiting && r.passed == r.passedSaid && !r.counted {
			return false
		}
		r.waiting, r.passedSaid, r.counted = *waiting, r.passed, false
		now.SetWaiting(r.waiting)
		now.SetPassed(r.passed)
		now.SetPasses(r.counts())
		return true
	})
}

// pause tells the client of a stop, once the breakpoints asked for meanwhile are set.
func (r *Run) pause(ctx context.Context, stop *dbselectv1.DebugPaused) error {
	r.turn.Lock()
	defer r.turn.Unlock()
	if err := r.settle(ctx); err != nil {
		return err
	}
	stop.SetEndTime(timestamppb.New(r.enter(paused)))
	_ = r.send(dbselectv1.StartDebugResponse_builder{Paused: stop}.Build())
	return nil
}

// settle sets the breakpoints that were pending. Its caller has the turn.
func (r *Run) settle(ctx context.Context) error {
	r.mu.Lock()
	unset, want, exceptions := r.unset, r.breakpoints, r.exceptions
	r.mu.Unlock()
	if !unset {
		return nil
	}
	breakpoints, err := r.setOn(ctx, want, exceptions)
	if err != nil {
		return err
	}
	r.note(breakpoints)
	_ = r.send(dbselectv1.StartDebugResponse_builder{Breakpoints: dbselectv1.DebugBreakpoints_builder{Breakpoints: breakpoints}.Build()}.Build())
	return nil
}

func (r *Run) note(breakpoints []*dbselectv1.DebugBreakpoint) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unset = false
	for _, b := range breakpoints {
		if b.GetState() == dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_PENDING {
			r.unset = true
		}
	}
}

// enter starts the time of a pause or of a choice, and returns its end.
func (r *Run) enter(s state) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state, r.waiting = s, ""
	r.restart()
	return r.until
}

// restart gives the run its whole time again. Its caller holds mu.
func (r *Run) restart() {
	r.until = time.Now().Add(r.opts.Pause)
	if r.limit != nil {
		r.limit.Stop()
	}
	until := r.until
	r.limit = time.AfterFunc(r.opts.Pause, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		// A timer that fired as the run was resumed or extended is an older pause's.
		if (r.state == paused || r.state == returned) && r.until.Equal(until) {
			r.timed = true
			r.expire <- struct{}{}
		}
	})
}

// decide waits for the client to keep what a routine that returned wrote, which is else rolled back.
func (r *Run) decide(ctx context.Context, stop *dbselectv1.DebugReturned) *dbselectv1.DebugEnded {
	end := dbselectv1.DebugEnded_builder{
		Reason:    dbselectv1.DebugEndReason_DEBUG_END_REASON_RETURNED.Enum(),
		NotUndone: stop.GetNotUndone(),
	}.Build()
	keep := false
	if stop.GetWrote() {
		stop.SetEndTime(timestamppb.New(r.enter(returned)))
		_ = r.send(dbselectv1.StartDebugResponse_builder{Returned: stop}.Build())
		select {
		case <-ctx.Done():
		case <-r.expire:
			end.SetReason(dbselectv1.DebugEndReason_DEBUG_END_REASON_TIMED_OUT)
		case keep = <-r.finish:
		}
		// A choice made as the time ran out, or as the client left, is still the client's.
		select {
		case keep = <-r.finish:
			end.SetReason(dbselectv1.DebugEndReason_DEBUG_END_REASON_RETURNED)
		default:
		}
	}
	if r.isLost() {
		return r.lostEnd(nil)
	}
	r.mu.Lock()
	r.state = ended
	r.mu.Unlock()
	r.turn.Lock()
	defer r.turn.Unlock()
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWithin)
	defer cancel()
	_, err := answered(finishCtx.Done(), func() (struct{}, error) { return struct{}{}, r.engine.Finish(finishCtx, keep) })
	if keep && finishCtx.Err() != nil && err != nil {
		err = engine.ErrDebugUnkept
	}
	if err != nil {
		end.SetReason(dbselectv1.DebugEndReason_DEBUG_END_REASON_FAILED)
		end.SetKeptUnknown(errors.Is(err, engine.ErrDebugUnkept))
		if end.GetKeptUnknown() || errors.Is(err, engine.ErrConnectionLost) {
			end.SetReason(dbselectv1.DebugEndReason_DEBUG_END_REASON_LOST)
		}
		end.SetError(r.describe(err))
		return end
	}
	end.SetKept(keep)
	return end
}

func (r *Run) isLost() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lost
}

func (r *Run) lostEnd(err error) *dbselectv1.DebugEnded {
	if err == nil {
		err = engine.ErrConnectionLost
	}
	return dbselectv1.DebugEnded_builder{
		Reason:    dbselectv1.DebugEndReason_DEBUG_END_REASON_LOST.Enum(),
		NotUndone: r.engine.Leaves(),
		Error:     r.describe(err),
	}.Build()
}

// ending is the end err brought: the client's, the clock's, a connection's, or the database's.
func (r *Run) ending(err error) *dbselectv1.DebugEnded {
	r.mu.Lock()
	timed, lost := r.timed, r.lost
	r.mu.Unlock()
	end := dbselectv1.DebugEnded_builder{NotUndone: r.engine.Leaves()}
	switch {
	case lost:
		return r.lostEnd(nil)
	case timed:
		end.Reason = dbselectv1.DebugEndReason_DEBUG_END_REASON_TIMED_OUT.Enum()
	case errors.Is(err, context.Canceled):
		end.Reason = dbselectv1.DebugEndReason_DEBUG_END_REASON_STOPPED.Enum()
	default:
		end.Reason = dbselectv1.DebugEndReason_DEBUG_END_REASON_FAILED.Enum()
		end.Error = r.describe(err)
	}
	return end.Build()
}

func (r *Run) describe(err error) *dbselectv1.QueryError {
	if err == nil {
		return nil
	}
	if described := r.opts.Describe(err); described != nil {
		return described
	}
	return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
}

// keepAlive tells the server the app is there, and ends a run whose connection no longer takes it.
func (r *Run) keepAlive(ctx context.Context) {
	tick := time.NewTicker(Abandoned / 3)
	defer tick.Stop()
	heard := time.Now()
	var ping chan error
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if ping == nil {
			ping = make(chan error, 1)
			back := ping
			crash.Go(func() {
				pingCtx, cancel := context.WithTimeout(ctx, Abandoned/3)
				defer cancel()
				var err error
				defer func() { back <- err }()
				defer crash.Reported(&err)
				if err = r.engine.KeepAlive(pingCtx); pingCtx.Err() != nil {
					err = errors.Join(errLate, err)
				}
			})
		}
		err := errLate
		select {
		case <-ctx.Done():
			return
		case err = <-ping:
			ping = nil
		case <-time.After(Abandoned / 3):
		}
		if err == nil {
			heard = time.Now()
			continue
		}
		// One late answer is a slow network. None for as long as the server waits is a run that the server has ended.
		if ctx.Err() != nil || errors.Is(err, errLate) && time.Since(heard) < Abandoned {
			continue
		}
		r.mu.Lock()
		r.lost = true
		r.mu.Unlock()
		r.cancel()
		r.hush()
		return
	}
}

// watch tells the client, while the routine runs, which session's lock it waits for and what it has passed.
func (r *Run) watch(ctx context.Context) {
	tick := time.NewTicker(waitingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		r.mu.Lock()
		on := r.state == running
		r.mu.Unlock()
		if !on {
			continue
		}
		askCtx, cancel := context.WithTimeout(ctx, waitingEvery)
		waiting, err := r.engine.Waiting(askCtx)
		cancel()
		if err != nil {
			r.sayRunning(nil)
			continue
		}
		r.sayRunning(&waiting)
	}
}

// Resume lets a paused run go on.
func (r *Run) Resume(step dbselectv1.DebugStep) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.takes(paused); err != nil {
		return err
	}
	// The run is going from now on, so a second request waits for the next stop.
	r.state = running
	r.steps <- step
	return nil
}

// takes is the refusal of a request that only a run in state s takes. Its caller holds mu.
func (r *Run) takes(s state) error {
	switch r.state {
	case s:
		if r.timed || r.stopped {
			return engine.ErrDebugEnded
		}
		return nil
	case returned, ended:
		return engine.ErrDebugEnded
	}
	return engine.ErrDebugRunning
}

// Use runs use while the run is paused, and nothing else uses it. A run that is going refuses at once.
func (r *Run) Use(use func(engine.DebugRun) error) error {
	stands := func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.takes(paused)
	}
	if err := stands(); err != nil {
		return err
	}
	r.turn.Lock()
	defer r.turn.Unlock()
	if err := stands(); err != nil {
		return err
	}
	_, err := answered(r.silent, func() (struct{}, error) { return struct{}{}, use(r.engine) })
	return err
}

// Holds reads what the run holds, whatever it does.
func (r *Run) Holds(ctx context.Context) (*dbselectv1.GetDebugHoldsResponse, error) {
	r.mu.Lock()
	s := r.state
	r.mu.Unlock()
	switch s {
	case opening:
		return &dbselectv1.GetDebugHoldsResponse{}, nil
	case ended:
		return nil, engine.ErrDebugEnded
	}
	return answered(r.silent, func() (*dbselectv1.GetDebugHoldsResponse, error) { return r.engine.Holds(ctx) })
}

// SetBreakpoints replaces the run's breakpoints, at its next stop where it is running.
func (r *Run) SetBreakpoints(ctx context.Context, breakpoints []*dbselectv1.DebugBreakpoint, onExceptions bool) ([]*dbselectv1.DebugBreakpoint, error) {
	r.mu.Lock()
	if r.state == returned || r.state == ended || r.timed || r.stopped {
		r.mu.Unlock()
		return nil, engine.ErrDebugEnded
	}
	r.recount(breakpoints)
	r.breakpoints, r.exceptions, r.unset = breakpoints, onExceptions, true
	r.mu.Unlock()

	var now []*dbselectv1.DebugBreakpoint
	if r.turn.TryLock() {
		defer r.turn.Unlock()
		r.mu.Lock()
		still := r.state == paused
		r.mu.Unlock()
		if still {
			var err error
			if now, err = r.setOn(ctx, breakpoints, onExceptions); err != nil {
				return nil, err
			}
			r.note(now)
			return now, nil
		}
	}
	for _, b := range breakpoints {
		b = proto.CloneOf(b)
		b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_PENDING)
		now = append(now, b)
	}
	return now, nil
}

// Passes are each breakpoint's passes since the run began, those it has had none of left out.
func (r *Run) Passes() []*dbselectv1.DebugPasses {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts()
}

// Extend gives a paused or a returned run its whole time again, and returns its end.
func (r *Run) Extend() (time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	want := paused
	if r.state == returned {
		want = returned
	}
	if err := r.takes(want); err != nil {
		return time.Time{}, err
	}
	r.restart()
	return r.until, nil
}

// End ends the run, keeping what a routine that returned wrote where keep says so, and waits until it is off the server.
func (r *Run) End(ctx context.Context, keep bool) (*dbselectv1.DebugEnded, error) {
	r.mu.Lock()
	switch {
	case r.state == ended:
	case r.state == returned:
		if !r.timed && !r.stopped {
			r.stopped = true
			r.finish <- keep
		}
	case keep:
		r.mu.Unlock()
		return nil, ErrNotReturned
	default:
		r.stopped = true
		r.cancel()
	}
	r.mu.Unlock()
	select {
	case <-r.done:
		if r.end == nil {
			return nil, engine.ErrDebugEnded
		}
		return r.end, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
