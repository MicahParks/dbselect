package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var (
	// ErrDebugRunning is a request that only a paused run takes.
	ErrDebugRunning = errors.New("the routine is running: this waits for its next stop")
	// ErrDebugEnded is a request to a run that has ended, or never was.
	ErrDebugEnded = errors.New("this debugging has ended")
	// ErrDebugStep is a step the debugger does not take from where the run stands, which stays paused.
	ErrDebugStep = errors.New("the debugger cannot take this step from here")
	// ErrDebugPath is a path that names no variable the debugger can read.
	ErrDebugPath = errors.New("there is no such variable in this frame")
	// ErrDebugValue is a value its variable does not take. It names neither.
	ErrDebugValue = errors.New("the variable does not take this value")
	// ErrDebugUnkept is a choice to keep that was sent, and whose answer never came.
	ErrDebugUnkept = errors.New("the server did not answer, so whether it kept what the routine wrote is not known: read the tables to see")
)

// Debugger is an engine that runs a routine step by step: CAPABILITY_DEBUG_ROUTINES. Package debugger runs it, and
// alone keeps the limit on a pause, the order of the events, and the calls apart.
type Debugger interface {
	RoutineRunner
	// CheckDebug fills in all but the limits, from the catalog alone. StartDebug is refused for a problem that blocks.
	CheckDebug(ctx context.Context, call *dbselectv1.DebugCall) (*dbselectv1.CheckDebugResponse, error)
	// DebugSource reads a unit's source, ErrRoutineNotFound where there is none.
	DebugSource(ctx context.Context, unit *dbselectv1.DebugUnit) (*dbselectv1.DebugSource, error)
	// OpenDebug opens the run's connections and starts nothing on them that holds a lock. ctx ends the opening alone.
	OpenDebug(ctx context.Context, call DebugCall) (DebugRun, error)
}

// DebugPreparer is a Debugger that can debug some routines only after a change of them. The change leaves in the
// database what undoes it, so that a killed app, or another one, can still put a unit back.
type DebugPreparer interface {
	DDLApplier
	// PlanPrepareDebug renders the change of each unit that needs it, or its undoing, as the statements ApplyDDL runs.
	PlanPrepareDebug(ctx context.Context, units []*dbselectv1.DebugUnit, putBack bool) (DebugPreparation, error)
}

// DebugPreparation is a change of units so that they can be debugged.
type DebugPreparation struct {
	Statements []Statement
	// Effects are what the statements do beyond that.
	Effects []string
}

// DebugCall is a call to debug.
type DebugCall struct {
	// Routine is the routine and its values, its Routine nil where Statement is what runs.
	RoutineCall
	Statement string
	// NoTransaction runs the call outside a transaction of ours.
	NoTransaction bool
	// StopOnExceptions stops at each exception as it is raised.
	StopOnExceptions bool
	// Abandoned is how long after the last KeepAlive the server itself ends the run.
	Abandoned time.Duration
	// Send takes what the call prints and returns, from any goroutine until Stop has returned.
	Send SendRoutine
}

// DebugRun is one run of a call, which Resume starts. Its methods are called one at a time, but for Waiting, Holds,
// KeepAlive, and Stop, which are also called while any other runs.
type DebugRun interface {
	// Resume lets the call go on, and returns at its next stop or its end. Its first call starts the routine, and with
	// DEBUG_STEP_INTO stops on its first line. Where ctx ends first it returns ctx's error, and only Stop may follow. An
	// ErrDebugStep leaves the run paused where it was; any other error ends it.
	Resume(ctx context.Context, step dbselectv1.DebugStep) (DebugStop, error)
	// SetBreakpoints replaces the breakpoints, and returns each with what became of it. Before the first Resume, it may
	// leave them pending, and set them as the call begins.
	SetBreakpoints(ctx context.Context, breakpoints []*dbselectv1.DebugBreakpoint, onExceptions bool) ([]*dbselectv1.DebugBreakpoint, error)
	// Variables reads a frame's variables where path is empty, and else the parts of the variable at path, at most limit
	// from the skipth on. more says there are others after them.
	Variables(ctx context.Context, frame uint32, path string, skip, limit int) (page DebugVariables, err error)
	Variable(ctx context.Context, frame uint32, path string) (*dbselectv1.DebugVariable, error)
	// SetVariable sets one value, written into the engine's SQL as a literal and never as the customer's text.
	SetVariable(ctx context.Context, frame uint32, path string, value *dbselectv1.Cell) (*dbselectv1.DebugVariable, error)
	// Waiting says which session holds the lock the call waits for, empty where it waits for none or the login may not
	// know.
	Waiting(ctx context.Context) (string, error)
	Holds(ctx context.Context) (*dbselectv1.GetDebugHoldsResponse, error)
	// KeepAlive tells the server that the app is still there, each third of DebugCall.Abandoned from OpenDebug to the
	// end, paused or not.
	KeepAlive(ctx context.Context) error
	// Leaves is what a rollback leaves of a run that ends before the call does, as far as the source says.
	Leaves() []string
	// Finish commits what a call that returned wrote, or rolls it back: ErrDebugUnkept where it may have committed, and
	// ErrConnectionLost where it has not.
	Finish(ctx context.Context, keep bool) error
	// Stop ends the run wherever it is, rolls back what is open, and closes its connections. It is called once at the
	// end of every run, one that Finish ended too, and returns what is left on the server and when that goes, empty
	// where nothing is. ctx bounds how long it waits, not whether the connections are closed.
	Stop(ctx context.Context) (left string)
}

// DebugVariables is a page of a frame's variables, or of a variable's parts.
type DebugVariables struct {
	Variables []*dbselectv1.DebugVariable
	More      bool
	// Incomplete says why there may be variables that are not among them.
	Incomplete string
}

// DebugStop is where Resume left the call.
type DebugStop struct {
	// Paused is a stop, without its time. It is nil where the call has ended.
	Paused *dbselectv1.DebugPaused
	// Returned is a call that ran to its end, its transaction open. One that ran outside ours wrote nothing that can be
	// rolled back: its wrote is false, and not_undone says what it committed.
	Returned *dbselectv1.DebugReturned
	// Err is the database's refusal that ended the call, and Frames where it was raised.
	Err    error
	Frames []*dbselectv1.DebugFrame
	// Lost is a connection of the run's that ended under it.
	Lost bool
}

// DebugVersion is DebugSource.version of a source.
func DebugVersion(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:8])
}

// DebugLine is the line a breakpoint asked for on line stands on: itself, or the next of lines, in order. It is zero
// where there is none.
func DebugLine(lines []uint32, line uint32) uint32 {
	at, _ := slices.BinarySearch(lines, line)
	if at == len(lines) {
		return 0
	}
	return lines[at]
}
