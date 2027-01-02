package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	goora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// DBMS_DEBUG's numbers, as its specification has them.
const (
	flagException = 2
	flagInto      = 12
	flagOver      = 32
	flagOut       = 512
	flagAbort     = 8192
	// synchronize waits for an event without letting the target go on.
	synchronize = -1

	reasonStarting   = 2
	reasonBreakpoint = 3
	reasonReturn     = 7
	reasonFinish     = 8
	reasonLine       = 9
	reasonException  = 11
	// A line too, which the package's specification does not name.
	reasonLineToo = 31

	statusOK      = 0
	statusTimeout = 31
)

const (
	// The separators of what the debugger's blocks hand back: no name or value is asked for with one in it.
	fieldEnd = "\x1f"
	rowEnd   = "\x1e"

	// The actions the two sessions show in V$SESSION.
	debuggedAction = "debugged call"
	debuggerAction = "debugger"

	// targetSQL makes the session one to debug. All of it is one block: each later one waits for a debugger.
	targetSQL = `
DECLARE
  id VARCHAR2(200);
  n BINARY_INTEGER;
  serial NUMBER := 0;
BEGIN
  SYS.DBMS_OUTPUT.ENABLE(NULL);
  SYS.DBMS_APPLICATION_INFO.SET_ACTION(%s);
  BEGIN
    EXECUTE IMMEDIATE 'BEGIN :1 := SYS.DBMS_DEBUG_JDWP.CURRENT_SESSION_SERIAL; END;' USING OUT serial;
  EXCEPTION WHEN OTHERS THEN
    serial := 0;
  END;
  id := SYS.DBMS_DEBUG.INITIALIZE();
  n := SYS.DBMS_DEBUG.SET_TIMEOUT(%d);
  SYS.DBMS_DEBUG.SET_TIMEOUT_BEHAVIOUR(3);
  :1 := id || CHR(31) || SYS_CONTEXT('USERENV', 'SID') || CHR(31) || serial || CHR(31) || SYS_CONTEXT('USERENV', 'INSTANCE');
  SYS.DBMS_DEBUG.DEBUG_ON();
END;`

	attachSQL = `
DECLARE
  n BINARY_INTEGER;
BEGIN
  SYS.DBMS_APPLICATION_INFO.SET_ACTION(%s);
  SYS.DBMS_DEBUG.ATTACH_SESSION(:1);
  n := SYS.DBMS_DEBUG.SET_TIMEOUT(10);
END;`

	// stepSQL lets the target go on, or only waits for it, for a second, and returns where it is with its stack, the
	// innermost frame first.
	stepSQL = `
DECLARE
  i SYS.DBMS_DEBUG.RUNTIME_INFO;
  t SYS.DBMS_DEBUG.BACKTRACE_TABLE;
  st BINARY_INTEGER;
  n BINARY_INTEGER;
  r VARCHAR2(32767);
BEGIN
  n := SYS.DBMS_DEBUG.SET_TIMEOUT(1);
  st := SYS.DBMS_DEBUG.%s;
  n := SYS.DBMS_DEBUG.SET_TIMEOUT(10);
  r := st || CHR(31) || i.reason || CHR(31) || i.terminated || CHR(31) || i.oer;
  IF st = 0 AND i.reason <> 2 AND NVL(i.terminated, 0) = 0 THEN
    SYS.DBMS_DEBUG.PRINT_BACKTRACE(t);
    FOR f IN REVERSE 1 .. t.COUNT LOOP
      EXIT WHEN LENGTHB(r) > 30000;
      r := r || CHR(30) || f || CHR(31) || t(f).line# || CHR(31) || t(f).libunittype || CHR(31) || t(f).owner
        || CHR(31) || t(f).name || CHR(31) || t(f).entrypointname;
    END LOOP;
  END IF;
  :1 := r;
END;`

	breakSQL = `
DECLARE
  p SYS.DBMS_DEBUG.PROGRAM_INFO;
  b BINARY_INTEGER;
  st BINARY_INTEGER;
BEGIN
  p.namespace := %d;
  p.owner := :1;
  p.name := :2;
  st := SYS.DBMS_DEBUG.SET_BREAKPOINT(p, %d, b);
  :3 := st || CHR(31) || b;
END;`

	unbreakSQL = `DECLARE st BINARY_INTEGER; BEGIN st := SYS.DBMS_DEBUG.DELETE_BREAKPOINT(%d); END;`

	pingSQL = `BEGIN SYS.DBMS_DEBUG.PING; END;`

	// holdSQL follows the call, and waits in the debugger for the client to choose: where nobody does, it rolls back.
	// It holds on holdLine, where choice is set. What choice was before comes from a function: the compiler works out
	// an IF on a constant, and the debugger's change of it would do nothing. :1 says what the block did.
	holdSQL = `DECLARE
  choice VARCHAR2(200);
  tx VARCHAR2(200);
BEGIN
  SYS.DBMS_DEBUG.SET_TIMEOUT_BEHAVIOUR(2);
  tx := SYS.DBMS_TRANSACTION.LOCAL_TRANSACTION_ID;
  choice := SYS_CONTEXT('USERENV', 'SID');
  IF choice = 'keep' THEN
    COMMIT;
    :1 := 'kept';
  ELSE
    ROLLBACK;
    :1 := 'rolled back';
  END IF;
END;`
	holdLine = 8

	// outputSQL hands back what the target has printed and nobody has read, in pieces a collection holds: each begins
	// with a mark, and > says that the line goes on.
	outputSQL = `DECLARE
  l VARCHAR2(32767);
  s INTEGER;
  c SYS.DBMS_DEBUG_VC2COLL := SYS.DBMS_DEBUG_VC2COLL();
BEGIN
  WHILE c.COUNT < 200 LOOP
    SYS.DBMS_OUTPUT.GET_LINE(l, s);
    EXIT WHEN s <> 0;
    WHILE LENGTH(l) > 240 LOOP
      c.EXTEND;
      c(c.COUNT) := '>' || SUBSTR(l, 1, 240);
      l := SUBSTR(l, 241);
    END LOOP;
    c.EXTEND;
    c(c.COUNT) := '.' || l;
  END LOOP;
  :1 := c;
END;`

	// executeSQL runs a block in the target, whose one parameter hands back a collection.
	executeSQL = `
DECLARE
  c SYS.DBMS_DEBUG_VC2COLL;
  e VARCHAR2(32767);
  r CLOB;
  dbselect_rows SYS_REFCURSOR;
BEGIN
  SYS.DBMS_DEBUG.EXECUTE(:1, -1, 1, c, e);
  IF c IS NOT NULL THEN
    FOR i IN 1 .. c.COUNT LOOP
      -- A value may hold the separator itself.
      r := r || REPLACE(REPLACE(TO_CLOB(c(i)), CHR(27), CHR(27) || '0'), CHR(30), CHR(27) || '1') || CHR(30);
    END LOOP;
  END IF;
  OPEN dbselect_rows FOR SELECT r FROM sys.dual;
  SYS.DBMS_SQL.RETURN_RESULT(dbselect_rows);
END;`
)

// debugRun is a call in a session of its own, and a second session that debugs it.
type debugRun struct {
	*debugging
	call  engine.DebugCall
	start callStart
	code  routineCall

	target *sqldb.HeldRoutine
	self   engine.Session
	// stopCall breaks what the target runs.
	stopCall context.CancelFunc
	callCtx  context.Context
	// called ends once the customer's call is over and its rows are read, with callErr, and drained lets it send what
	// it handed back. sent ends with its last event.
	called, drained, sent chan struct{}
	callErr               error
	// held ends once the session holds nothing more, with heldErr.
	held    chan struct{}
	heldErr error
	// became is what the transaction became, as the block that held it says.
	became string

	// mu is held by whoever asks the debugger's session.
	mu       sync.Mutex
	debugger *sqldb.HeldRoutine
	// asked is when the debugger's session was last asked something it has not answered, in nanoseconds.
	asked atomic.Int64

	started, paused, holding bool
	frames                   []frame
	set                      []setBreakpoint
	want                     []*dbselectv1.DebugBreakpoint
	exceptions               bool
	lines                    map[entry][]uint32
	types                    map[string]valueShape
	relations                map[string][]field
	// leaves is what a rollback leaves, as far as the source says.
	leaves   []string
	synonyms map[string]entry
	wrote    bool
}

// frame is a frame as DBMS_DEBUG numbers it, from the outermost.
type frame struct {
	index, line  int
	owner, name  string
	routine      string
	unit         *debugUnit
	undebuggable string
}

type setBreakpoint struct {
	// id is empty for one the client did not ask for.
	id     string
	number int
	unit   entry
	line   int
}

// event is where the target stands.
type event struct {
	status, reason int
	terminated     bool
	oer            int
	frames         []frame
}

func (d *DB) OpenDebug(ctx context.Context, call engine.DebugCall) (engine.DebugRun, error) {
	if d.info.ReadOnly {
		return nil, errors.New(readOnlyRoutine)
	}
	r := &debugRun{
		debugging:  d.debugging(),
		call:       call,
		called:     make(chan struct{}),
		drained:    make(chan struct{}),
		sent:       make(chan struct{}),
		exceptions: call.StopOnExceptions,
		lines:      map[entry][]uint32{},
		types:      map[string]valueShape{},
		relations:  map[string][]field{},
		synonyms:   map[string]entry{},
	}
	if err := r.readRights(ctx); err != nil {
		return nil, err
	}
	var err error
	if call.Statement == "" {
		args, err := call.Arguments()
		if err != nil {
			return nil, err
		}
		if r.code, err = d.callOf(ctx, call.Routine, args); err != nil {
			return nil, err
		}
		r.start, err = r.debugging.start(ctx, dbselectv1.DebugCall_builder{Routine: dbselectv1.DebugRoutineCall_builder{
			Schema: proto.String(call.Routine.GetSchema()),
			Id:     proto.String(call.Routine.GetId()),
		}.Build()}.Build())
		if err != nil {
			return nil, err
		}
	} else {
		statements, err := sqlsplit.Split(call.Statement, sqlsplit.Oracle)
		if err != nil {
			return nil, err
		}
		if len(statements) != 1 {
			return nil, engine.ErrEmptyQuery
		}
		r.start.statement = statements[0].SQL
	}
	reach, err := r.reach(ctx, r.start)
	if err != nil {
		return nil, err
	}
	r.leaves = reach.kept
	if r.target, err = d.HoldRoutine(ctx); err != nil {
		return nil, err
	}
	if r.debugger, err = d.HoldRoutine(ctx); err == nil {
		err = r.pair(ctx)
	}
	if err != nil {
		r.target.Close()
		if r.debugger != nil {
			r.debugger.Close()
		}
		return nil, err
	}
	r.callCtx, r.stopCall = context.WithCancel(context.WithoutCancel(ctx))
	return r, nil
}

// pair makes the target a session to debug, and the other its debugger.
func (r *debugRun) pair(ctx context.Context) error {
	if r.call.Statement != "" {
		// A block is compiled as its session says, and has a line to stop on only at this level.
		if _, err := r.target.Conn().ExecContext(ctx, "ALTER SESSION SET PLSQL_OPTIMIZE_LEVEL = 1"); err != nil {
			return err
		}
	}
	var out string
	timeout := max(int(r.call.Abandoned.Seconds()), 5)
	if _, err := r.target.Conn().ExecContext(ctx, fmt.Sprintf(targetSQL, engine.Literal(debuggedAction), timeout), goora.Out{Dest: &out, Size: 1000}); err != nil {
		return fmt.Errorf("failed to start the session to debug: %w", err)
	}
	parts := strings.Split(out, fieldEnd)
	if len(parts) != 4 {
		return errors.New("DBMS_DEBUG gave the session no id")
	}
	r.self.PID, _ = strconv.ParseInt(parts[1], 10, 64)
	r.self.Serial, _ = strconv.ParseInt(parts[2], 10, 64)
	var instance string
	if err := r.debugger.Conn().QueryRowContext(ctx, "SELECT SYS_CONTEXT('USERENV', 'INSTANCE') FROM sys.dual").Scan(&instance); err != nil {
		return err
	}
	if instance != parts[3] {
		return errors.New("the two sessions of the debugger came to different instances of the cluster, which Oracle's debugger does not reach across: connect to one instance by name")
	}
	if _, err := r.debugger.Conn().ExecContext(ctx, fmt.Sprintf(attachSQL, engine.Literal(debuggerAction)), parts[0]); err != nil {
		return fmt.Errorf("failed to attach to the session: %w", err)
	}
	return nil
}

// ask runs a block of the debugger's session that hands back one text. Its caller holds mu. No context ends it: a
// break would leave the two sessions apart, and each block waits for seconds at most.
func (r *debugRun) ask(query string, args ...any) (string, error) {
	r.asked.Store(time.Now().UnixNano())
	defer r.asked.Store(0)
	var out string
	_, err := r.debugger.Conn().ExecContext(context.Background(), query, append(args, goora.Out{Dest: &out, Size: 32767})...)
	return out, err
}

// askText is ask for a block that returns a CLOB as its result.
func (r *debugRun) askText(query string, args ...any) (string, error) {
	r.asked.Store(time.Now().UnixNano())
	defer r.asked.Store(0)
	rows, err := r.debugger.Conn().QueryContext(context.Background(), query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for {
		if columns, err := rows.Columns(); err != nil {
			return "", err
		} else if len(columns) > 0 {
			break
		}
		if !rows.NextResultSet() {
			return "", rows.Err()
		}
	}
	var out sql.NullString
	for rows.Next() {
		if err := rows.Scan(&out); err != nil {
			return "", err
		}
	}
	return out.String, rows.Err()
}

func number(text string) int {
	n, _ := strconv.Atoi(text)
	return n
}

// step lets the target go on with flags, or waits for it where they are synchronize.
func (r *debugRun) step(flags int) (event, error) {
	call := "SYNCHRONIZE(i, 46)"
	if flags != synchronize {
		call = "CONTINUE(i, " + strconv.Itoa(flags) + ", 46)"
	}
	out, err := r.ask(fmt.Sprintf(stepSQL, call))
	if err != nil {
		return event{}, err
	}
	rows := strings.Split(out, rowEnd)
	head := strings.Split(rows[0], fieldEnd)
	if len(head) != 4 || head[0] == "" {
		// A CONTINUE of a target that has ended hands back nothing.
		return event{status: statusTimeout}, nil
	}
	e := event{status: number(head[0]), reason: number(head[1]), terminated: head[2] == "1", oer: number(head[3])}
	for _, row := range rows[1:] {
		f := strings.Split(row, fieldEnd)
		if len(f) == 6 {
			e.frames = append(e.frames, frame{index: number(f[0]), line: number(f[1]), owner: f[3], name: f[4], routine: f[5], unit: &debugUnit{entry: entry{f[3], f[4], kindOf(number(f[2]))}}})
		}
	}
	return e, nil
}

// kindOf is the kind of a library unit by DBMS_DEBUG's number.
func kindOf(unit int) string {
	switch unit {
	case 7:
		return "PROCEDURE"
	case 8:
		return "FUNCTION"
	case 9:
		return packageKind
	case 11:
		return packageBodyKind
	case 12:
		return triggerKind
	case 13:
		return typeKind
	case 14:
		return typeBodyKind
	}
	return ""
}

func over(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// next lets the target go on and waits for its next event, or for done, which is not ok. Its caller holds mu.
func (r *debugRun) next(ctx context.Context, flags int, done chan struct{}) (e event, ok bool, err error) {
	// A statement's triggers each end an interpreter of their own, so an end is the call's only where done says so. It
	// waits for done after the first few, and after the others asks at once.
	for ends := 0; ; {
		if over(done) {
			return event{}, false, nil
		}
		if err := ctx.Err(); err != nil {
			return event{}, false, err
		}
		e, err := r.step(flags)
		if err != nil {
			select {
			case <-done:
				return event{}, false, nil
			case <-time.After(time.Second):
				return event{}, false, fmt.Errorf("%w: %w", engine.ErrConnectionLost, err)
			}
		}
		flags = synchronize
		switch {
		case e.status == statusOK && !e.terminated:
			return e, true, nil
		case e.status == statusOK:
			if ends++; ends < 10 {
				select {
				case <-done:
				case <-time.After(50 * time.Millisecond):
				}
			}
		case e.status != statusTimeout:
			select {
			case <-done:
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}

func (r *debugRun) Resume(ctx context.Context, step dbselectv1.DebugStep) (engine.DebugStop, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	flags := 0
	switch step {
	case dbselectv1.DebugStep_DEBUG_STEP_INTO:
		flags = flagInto
	case dbselectv1.DebugStep_DEBUG_STEP_OVER:
		flags = flagOver
	case dbselectv1.DebugStep_DEBUG_STEP_OUT:
		flags = flagOut
	}
	from := r.frames
	r.paused, r.frames = false, nil
	starting := !r.started
	if starting {
		r.started = true
		crash.Go(r.run)
		if _, ok, err := r.next(ctx, synchronize, r.called); err != nil || !ok {
			return r.ended(ctx, err)
		}
		if _, err := r.setBreakpoints(ctx); err != nil {
			return engine.DebugStop{}, err
		}
	}
	stands := from
	for {
		with := flags
		if flags == 0 && r.inCompound(stands) {
			with = flagOver
		}
		if r.exceptions {
			with |= flagException
		}
		e, ok, err := r.next(ctx, with, r.called)
		if err != nil || !ok {
			return r.ended(ctx, err)
		}
		frames := r.ours(e.frames)
		stands = frames
		if e.reason == reasonStarting || len(frames) == 0 {
			continue
		}
		reason := dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_STEP
		switch e.reason {
		case reasonBreakpoint:
			if len(r.hit(frames[0])) == 0 {
				continue
			}
			reason = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_BREAKPOINT
		case reasonException:
			if !r.exceptions {
				continue
			}
			reason = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_EXCEPTION
		case reasonReturn, reasonFinish:
			if flags != flagOut {
				continue
			}
		case reasonLine, reasonLineToo:
			if flags == 0 {
				if with&flagOver == 0 || len(r.hit(frames[0])) == 0 {
					continue
				}
				reason = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_BREAKPOINT
				break
			}
			if r.heads(frames[0]) || starting && !r.begins(frames[0]) || instantiates(frames[0], from) {
				continue
			}
			if starting {
				reason = dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_START
			}
		default:
			continue
		}
		return r.stop(ctx, reason, frames, e.oer)
	}
}

// ours are the customer's frames: the outermost is the block that calls the routine, which is the app's.
func (r *debugRun) ours(frames []frame) []frame {
	if r.start.statement == "" {
		frames = slices.DeleteFunc(slices.Clone(frames), func(f frame) bool { return f.index == 1 && f.name == "" })
	}
	return frames
}

// begins reports a frame of the routine that was called, and of a statement any.
func (r *debugRun) begins(f frame) bool {
	u := r.start.routine
	return u == nil || f.owner == u.owner && f.name == u.name && f.unit.kind == u.kind && f.routine == r.start.name || u.kind != packageBodyKind && f.owner == u.owner && f.name == u.name
}

// instantiates reports a step that came into a package's own declarations, which Oracle runs at its first use.
func instantiates(f frame, from []frame) bool {
	if f.unit.kind != packageKind && f.unit.kind != packageBodyKind || f.routine != "" {
		return false
	}
	return len(from) == 0 || from[0].unit.entry != f.unit.entry || from[0].routine != ""
}

// hit are the client's breakpoints on the line the frame is at, which is still the unit's own.
func (r *debugRun) hit(f frame) []string {
	var ids []string
	u := r.units[f.unit.entry]
	for _, b := range r.set {
		if u != nil && b.id != "" && b.unit == u.entry && b.line == f.line+u.code.body-1 {
			ids = append(ids, b.id)
		}
	}
	return ids
}

// inCompound reports a compound trigger with breakpoints at the head of the stack. DBMS_DEBUG stops at them in the first
// of its sections that runs, and then no more: it is gone through by lines instead.
func (r *debugRun) inCompound(frames []frame) bool {
	return len(frames) > 0 && slices.ContainsFunc(r.set, func(b setBreakpoint) bool { return b.id == "" && b.unit == frames[0].unit.entry })
}

// heads reports a line of a compound trigger that is the head of it or of a section, where a step comes by again and
// again.
func (r *debugRun) heads(f frame) bool {
	u := r.units[f.unit.entry]
	if u == nil || !u.code.compound {
		return false
	}
	line := f.line + u.code.body - 1
	s := u.code.within("", line)
	return s == nil || s.outer == nil || s.outer.outer == nil && line == s.from
}

// stop describes where the target stands.
func (r *debugRun) stop(ctx context.Context, reason dbselectv1.DebugPauseReason, frames []frame, oer int) (engine.DebugStop, error) {
	hit := r.hit(frames[0])
	if err := r.place(ctx, frames); err != nil {
		return engine.DebugStop{}, err
	}
	r.paused, r.frames = true, frames
	if err := r.printed(); err != nil {
		return engine.DebugStop{}, err
	}
	paused := dbselectv1.DebugPaused_builder{Reason: reason.Enum(), Frames: r.shown(frames), BreakpointIds: hit}
	if reason == dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_EXCEPTION {
		paused.Exception = r.raised(ctx, oer)
	}
	return engine.DebugStop{Paused: paused.Build()}, nil
}

// raised is an exception by its number: its text is not to be read while the target stands at it.
func (r *debugRun) raised(ctx context.Context, oer int) *dbselectv1.QueryError {
	out := dbselectv1.QueryError_builder{Code: proto.String(fmt.Sprintf("ORA-%05d", oer)), Severity: proto.String("ERROR"), Message: proto.String("an exception was raised")}.Build()
	switch {
	case oer == 6510:
		out.SetMessage("an exception the code declares was raised")
	case oer >= 20000 && oer < 21000:
		out.SetMessage("RAISE_APPLICATION_ERROR was called: Oracle shows its text once it is handled, or ends the call")
	default:
		var text string
		if _, err := r.db.ExecContext(ctx, "DECLARE n NUMBER := :1; BEGIN :2 := SQLERRM(n); END;", -oer, goora.Out{Dest: &text, Size: 2000}); err == nil {
			out.SetMessage(strings.TrimPrefix(text, out.GetCode()+": "))
		}
	}
	return out
}

// place finds the units of the frames, and turns the debugger's lines into the source's.
func (r *debugRun) place(ctx context.Context, frames []frame) error {
	var objects []entry
	for _, f := range frames {
		if f.unit.kind != "" && f.name != "" && f.owner != "" {
			objects = append(objects, entry{owner: f.owner, name: f.name})
		}
	}
	if err := r.load(ctx, objects); err != nil {
		return err
	}
	for i := range frames {
		f := &frames[i]
		switch u := r.units[f.unit.entry]; {
		case u != nil:
			f.unit = u
			if f.line > 0 {
				f.line += u.code.body - 1
			}
			f.undebuggable, _ = r.undebuggable(u)
		case f.name == "" && f.owner == "":
			f.unit = &debugUnit{code: parsePLSQL(r.start.statement)}
			if f.index > 1 {
				f.unit.code = parsePLSQL("")
				f.undebuggable = "this is a block that was built as the call runs, and Oracle does not show it"
			}
		default:
			f.unit.code = parsePLSQL("")
			f.undebuggable = "Oracle shows this login nothing of the code it is in"
		}
	}
	return nil
}

func (r *debugRun) shown(frames []frame) []*dbselectv1.DebugFrame {
	out := make([]*dbselectv1.DebugFrame, len(frames))
	for i, f := range frames {
		d := dbselectv1.DebugFrame_builder{
			Index:               proto.Uint32(uint32(i)),
			Name:                proto.String(f.routine),
			Line:                proto.Uint32(uint32(f.line)),
			VariablesUnreadable: proto.String(f.undebuggable),
		}
		switch {
		case f.unit.kind != "" && f.name != "":
			d.Unit = f.unit.debugUnit()
			if f.unit.statement != "" {
				d.Version = proto.String(engine.DebugVersion(f.unit.statement))
			}
			if f.routine == "" {
				d.Name = proto.String(f.name)
			}
		case f.index == 1:
			d.Source, d.Name = proto.String(r.start.statement), proto.String("the statement")
		default:
			d.Name = proto.String("a block")
		}
		out[i] = d.Build()
	}
	return out
}

// printed sends what the target has printed since it was last asked.
func (r *debugRun) printed() error {
	line := ""
	for {
		out, err := r.askText(executeSQL, outputSQL)
		if err != nil {
			return fmt.Errorf("failed to read what the routine printed: %w", err)
		}
		pieces := strings.Split(strings.TrimSuffix(out, rowEnd), rowEnd)
		if out == "" {
			return nil
		}
		for _, p := range pieces {
			if p == "" {
				continue
			}
			line += unmarked.Replace(p[1:])
			if p[0] == '>' {
				continue
			}
			if err := r.call.Send.Message(line); err != nil {
				return err
			}
			line = ""
		}
	}
}

// run makes the customer's call in the target, and sends what it hands back.
func (r *debugRun) run() {
	defer close(r.sent)
	var err error
	defer func() {
		if !over(r.called) {
			r.callErr = err
			close(r.called)
		}
	}()
	defer crash.Reported(&err)
	err = r.target.Run(r.callCtx, r.call.RoutineCall, false, r.call.Send, func(ctx context.Context, run *sqldb.RoutineRun) (string, error) {
		outputs, tag, err := r.make(ctx, run)
		r.callErr = err
		close(r.called)
		<-r.drained
		if err != nil {
			return "", unplaced(err)
		}
		return tag, run.Send.Outputs(outputs)
	})
}

func (r *debugRun) make(ctx context.Context, run *sqldb.RoutineRun) ([]*dbselectv1.RoutineOutput, string, error) {
	if r.start.statement == "" {
		outputs, err := r.code.run(ctx, run)
		return outputs, "CALL", err
	}
	verb := sqldb.Verb(r.start.statement)
	if verb != "SELECT" && verb != "WITH" {
		result, err := run.Conn.ExecContext(ctx, r.start.statement)
		if err != nil {
			return nil, "", err
		}
		if n, err := result.RowsAffected(); err == nil && slices.Contains([]string{"INSERT", "UPDATE", "DELETE", "MERGE"}, verb) {
			verb += " " + strconv.FormatInt(n, 10)
		}
		return nil, verb, nil
	}
	rows, err := run.Conn.QueryContext(ctx, r.start.statement)
	if err != nil {
		return nil, "", err
	}
	return nil, verb, run.Results(rows)
}

// ended is the end of the call, err the reason the run stops waiting for it. Its caller holds mu.
func (r *debugRun) ended(ctx context.Context, err error) (engine.DebugStop, error) {
	if err != nil {
		if errors.Is(err, engine.ErrConnectionLost) {
			return engine.DebugStop{Lost: true, Err: engine.ErrConnectionLost}, nil
		}
		return engine.DebugStop{}, err
	}
	refused := r.callErr
	if refused != nil && !alive(refused) {
		return engine.DebugStop{Lost: true, Err: refused}, nil
	}
	holdErr := r.hold(ctx)
	close(r.drained)
	<-r.sent
	if refused != nil {
		return engine.DebugStop{Err: unplaced(refused), Frames: r.raisedAt(ctx, refused)}, nil
	}
	if holdErr != nil {
		return engine.DebugStop{}, holdErr
	}
	return engine.DebugStop{Returned: dbselectv1.DebugReturned_builder{Wrote: proto.Bool(r.wrote), NotUndone: r.leaves}.Build()}, nil
}

// alive reports a refusal that leaves the session there to go on with.
func alive(err error) bool {
	var refused *network.OracleError
	return errors.As(err, &refused) && !slices.Contains([]int{28, 1012, 2396, 3113, 3114, 3135, 12570}, refused.ErrCode)
}

// unmarked puts back what the debugger's blocks write for the separator of their rows.
var unmarked = strings.NewReplacer("\x1b0", "\x1b", "\x1b1", rowEnd)

// hold runs the block that keeps the transaction open until the client chooses, and reads what was printed last. It
// leaves the target in it, where the server itself rolls back when the app goes away.
func (r *debugRun) hold(ctx context.Context) error {
	if _, err := r.target.Conn().ExecContext(r.callCtx, "ALTER SESSION SET PLSQL_OPTIMIZE_LEVEL = 1"); err != nil {
		return err
	}
	r.held = make(chan struct{})
	crash.Go(func() {
		defer close(r.held)
		defer crash.Reported(&r.heldErr)
		_, r.heldErr = r.target.Conn().ExecContext(r.callCtx, holdSQL, goora.Out{Dest: &r.became, Size: 200})
	})
	if _, ok, err := r.next(ctx, synchronize, r.held); err != nil || !ok {
		return errors.Join(err, r.unheld(ok))
	}
	for flags := flagInto; ; flags = flagOver {
		e, ok, err := r.next(ctx, flags, r.held)
		if err != nil || !ok {
			return errors.Join(err, r.unheld(ok))
		}
		if len(e.frames) > 0 && e.frames[0].line >= holdLine {
			break
		}
	}
	r.paused, r.holding = true, true
	r.frames = []frame{{index: 1, unit: &debugUnit{code: parsePLSQL(holdSQL)}}}
	values, err := r.values(0, entry{}, []string{"TX"})
	if err != nil {
		return err
	}
	r.wrote = values[0].status == statusOK && values[0].text != ""
	return r.printed()
}

func (r *debugRun) unheld(ok bool) error {
	if ok {
		return nil
	}
	if r.heldErr != nil {
		return r.heldErr
	}
	return errors.New("the session did not wait for the choice to keep what the routine wrote, which is rolled back")
}

var raisedPlace = regexp.MustCompile(`ORA-06512: at "([^"]+)\.([^".]+)", line (\d+)`)

// raisedAt are the frames an error's own text names, the innermost first.
func (r *debugRun) raisedAt(ctx context.Context, err error) []*dbselectv1.DebugFrame {
	var frames []frame
	var objects []entry
	for _, m := range raisedPlace.FindAllStringSubmatch(err.Error(), -1) {
		frames = append(frames, frame{index: len(frames) + 2, line: number(m[3]), owner: m[1], name: m[2], unit: &debugUnit{}})
		objects = append(objects, entry{owner: m[1], name: m[2]})
	}
	if r.load(ctx, objects) != nil {
		return nil
	}
	for i := range frames {
		f := &frames[i]
		for _, kind := range []string{packageBodyKind, packageKind, "PROCEDURE", "FUNCTION", triggerKind, typeBodyKind} {
			if u := r.units[entry{f.owner, f.name, kind}]; u != nil {
				f.unit = &debugUnit{entry: u.entry}
				break
			}
		}
	}
	if r.place(ctx, frames) != nil {
		return nil
	}
	out := r.shown(frames)
	for i, f := range out {
		f.SetVariablesUnreadable("the call has ended")
		if s := frames[i].unit.code.within("", frames[i].line).routineAt(); s != nil {
			f.SetName(s.name)
		}
	}
	return out
}

func (r *debugRun) SetBreakpoints(ctx context.Context, breakpoints []*dbselectv1.DebugBreakpoint, onExceptions bool) ([]*dbselectv1.DebugBreakpoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.want, r.exceptions = breakpoints, onExceptions
	return r.setBreakpoints(ctx)
}

// setBreakpoints sets the breakpoints wanted in place of those that are. Before the call begins it only finds their
// lines, for DBMS_DEBUG sets none then. Its caller holds mu.
func (r *debugRun) setBreakpoints(ctx context.Context) ([]*dbselectv1.DebugBreakpoint, error) {
	for _, b := range r.set {
		if r.started {
			if _, err := r.debugger.Conn().ExecContext(context.Background(), fmt.Sprintf(unbreakSQL, b.number)); err != nil {
				return nil, err
			}
		}
	}
	r.set = nil
	out := make([]*dbselectv1.DebugBreakpoint, len(r.want))
	for i, b := range r.want {
		b = proto.CloneOf(b)
		out[i] = b
		refuse := func(why string) {
			b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_REFUSED)
			b.SetWhy(why)
		}
		u, err := r.unitOf(ctx, b.GetUnit())
		if errors.Is(err, engine.ErrRoutineNotFound) {
			refuse("there is no such code in the database any more")
			continue
		}
		if err != nil {
			return nil, err
		}
		if why, preparable := r.undebuggable(u); why != "" {
			if preparable {
				why += ": compile it for debugging first"
			}
			refuse(why)
			continue
		}
		lines, read := r.lines[u.entry]
		if !read {
			if lines, err = r.breakable(ctx, u); err != nil {
				return nil, err
			}
			r.lines[u.entry] = lines
		}
		line := engine.DebugLine(lines, b.GetLine())
		if line == 0 {
			refuse("no line from here on holds code to stop at")
			continue
		}
		b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET)
		if line != b.GetLine() {
			b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_MOVED)
			b.SetWhy(fmt.Sprintf("line %d holds no code to stop at", b.GetLine()))
			b.SetLine(line)
		}
		if b.GetDisabled() || !r.started {
			continue
		}
		if u.code.compound && !slices.ContainsFunc(r.set, func(b setBreakpoint) bool { return b.unit == u.entry }) {
			// It stops as the trigger begins, to go through it from there.
			if _, err := r.setBreakpoint("", u, int(lines[0])); err != nil {
				return nil, err
			}
		}
		status, err := r.setBreakpoint(b.GetId(), u, int(line))
		if err != nil {
			return nil, err
		}
		if status != "0" {
			refuse("Oracle's debugger refused it, with status " + status)
		}
	}
	return out, nil
}

// setBreakpoint sets one, on a line of the source.
func (r *debugRun) setBreakpoint(id string, u *debugUnit, line int) (status string, err error) {
	answer, err := r.ask(fmt.Sprintf(breakSQL, u.namespace(), line-u.code.body+1), u.owner, u.name)
	if err != nil {
		return "", err
	}
	status, n, _ := strings.Cut(answer, fieldEnd)
	if status == "0" {
		r.set = append(r.set, setBreakpoint{id: id, number: number(n), unit: u.entry, line: line})
	}
	return status, nil
}

// waitingSQL is who holds the lock a session waits for.
const waitingSQL = `
SELECT b.sid, b.username, b.program FROM sys.v_$session s JOIN sys.v_$session b ON b.sid = s.blocking_session
WHERE s.sid = :1 AND s.blocking_session_status = 'VALID' AND s.blocking_instance = USERENV('INSTANCE')`

// hidden reports the refusal of a login that may not read V$SESSION or V$LOCK.
func hidden(err error) bool {
	var refused *network.OracleError
	return errors.As(err, &refused) && slices.Contains([]int{942, 1031, 41900}, refused.ErrCode)
}

func (r *debugRun) Waiting(ctx context.Context) (string, error) {
	var sid int64
	var user, program sql.NullString
	err := r.db.QueryRowContext(ctx, waitingSQL, r.self.PID).Scan(&sid, &user, &program)
	if errors.Is(err, sql.ErrNoRows) || hidden(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	text := "session " + strconv.FormatInt(sid, 10)
	if user.Valid {
		text += " of " + user.String
	}
	if program.Valid {
		text += " (" + program.String + ")"
	}
	return text, nil
}

// locksSQL are a session's locks on rows, on tables, and of DBMS_LOCK, with the sessions that wait for each. The lock
// of a transaction stands for the rows it changed.
const locksSQL = `
SELECT l.type, l.lmode, o.owner, o.object_name,
       (SELECT COUNT(*) FROM sys.v_$lock w WHERE w.type = l.type AND w.id1 = l.id1 AND w.id2 = l.id2 AND w.request > 0)
FROM sys.v_$lock l LEFT JOIN sys.all_objects o ON l.type = 'TM' AND o.object_id = l.id1
WHERE l.sid = :1 AND l.type IN ('TM', 'TX', 'UL') AND l.lmode > 0
ORDER BY l.type, o.owner, o.object_name`

// pinnedSQL counts the sessions that wait for the code a session runs: those that compile it, and behind them those
// that call it.
const pinnedSQL = `
SELECT COUNT(CASE WHEN LEVEL > 1 AND event LIKE 'library cache%' THEN 1 END) FROM sys.v_$session
START WITH sid = :1 CONNECT BY NOCYCLE PRIOR sid = blocking_session`

var lockModes = map[int][2]string{
	2: {"row share", "rows it may have locked"},
	3: {"row exclusive", "rows it changed or locked"},
	4: {"share", "the whole table, against writes"},
	5: {"share row exclusive", "the whole table, against writes"},
	6: {"exclusive", "the whole table, against writes"},
}

func (r *debugRun) Holds(ctx context.Context) (*dbselectv1.GetDebugHoldsResponse, error) {
	out := &dbselectv1.GetDebugHoldsResponse{}
	err := r.each(ctx, locksSQL, []any{r.self.PID}, func(rows *sql.Rows) error {
		var kind string
		var mode, waiting int
		var owner, name sql.NullString
		if err := rows.Scan(&kind, &mode, &owner, &name, &waiting); err != nil {
			return err
		}
		what := lockModes[mode]
		switch kind {
		case "TX":
			out.SetTransaction(true)
			what[1] = "its transaction, which others wait for where they want a row it changed"
		case "UL":
			what[1] = "a lock of DBMS_LOCK"
		}
		out.SetLocks(append(out.GetLocks(), dbselectv1.DebugLock_builder{
			Schema:  proto.String(owner.String),
			Name:    proto.String(name.String),
			What:    proto.String(what[1]),
			Mode:    proto.String(what[0]),
			Waiting: proto.Uint32(uint32(waiting)),
		}.Build()))
		return nil
	})
	if err == nil {
		var waiting uint32
		if err = r.db.QueryRowContext(ctx, pinnedSQL, r.self.PID).Scan(&waiting); err == nil {
			out.SetLocks(append(out.GetLocks(), dbselectv1.DebugLock_builder{
				What:    proto.String("the code it is in: a session that compiles that waits, and so does each that then calls it"),
				Mode:    proto.String("library cache pin"),
				Waiting: proto.Uint32(waiting),
			}.Build()))
		}
	}
	if hidden(err) {
		out.SetUnreadable("This login may not read which locks a session holds.")
		out.SetStatement("GRANT SELECT_CATALOG_ROLE TO " + quote(r.info.Username))
		out.SetTransaction(r.holding && r.wrote)
		return out, nil
	}
	return out, err
}

// KeepAlive pings the target where it stands in the debugger. While it runs, nothing ends it for an app that is silent.
func (r *debugRun) KeepAlive(context.Context) error {
	if !r.mu.TryLock() {
		if asked := r.asked.Load(); asked != 0 && time.Since(time.Unix(0, asked)) > r.call.Abandoned {
			return engine.ErrConnectionLost
		}
		return nil
	}
	defer r.mu.Unlock()
	if !r.paused {
		return nil
	}
	r.asked.Store(time.Now().UnixNano())
	defer r.asked.Store(0)
	_, err := r.debugger.Conn().ExecContext(context.Background(), pingSQL)
	return err
}

// release lets the target run to the end of what it is in, and waits for done.
func (r *debugRun) release(ctx context.Context, flags int, done chan struct{}) error {
	r.paused = false
	for {
		_, ok, err := r.next(ctx, flags, done)
		if err != nil || !ok {
			return err
		}
	}
}

func (r *debugRun) Leaves() []string { return r.leaves }

func (r *debugRun) Finish(ctx context.Context, keep bool) error {
	err := r.finish(ctx, keep)
	if err == nil || errors.Is(err, errRolledBack) || alive(err) {
		return err
	}
	if keep {
		return fmt.Errorf("%w: %w", engine.ErrDebugUnkept, err)
	}
	return fmt.Errorf("%w: %w", engine.ErrConnectionLost, err)
}

// errRolledBack is a choice to keep that came to nothing.
var errRolledBack = errors.New("what the routine wrote is rolled back, and was not kept")

func (r *debugRun) finish(ctx context.Context, keep bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.holding {
		return fmt.Errorf("the session has ended: %w", errRolledBack)
	}
	if keep {
		answer, err := r.ask(fmt.Sprintf(setSQL, ""), "CHOICE := 'keep';")
		if err != nil {
			return err
		}
		if answer != "0" {
			return fmt.Errorf("Oracle's debugger did not take the choice: %w", errRolledBack)
		}
	}
	r.holding = false
	if err := r.release(ctx, 0, r.held); err != nil {
		return err
	}
	if r.heldErr == nil && keep && r.became != "kept" {
		return errRolledBack
	}
	return r.heldErr
}

// Stop ends the run wherever it is. A target that stands in the debugger is aborted there, which no handler of the
// customer's sees. One that runs is broken off as a cancelled query is, and one that waits for a lock takes the break
// only once it has the lock, so its session is ended where the login may end one.
func (r *debugRun) Stop(ctx context.Context) string {
	if !r.started {
		r.stopCall()
		r.closeAll()
		return ""
	}
	done := r.called
	if r.held != nil {
		done = r.held
	}
	stopped := make(chan struct{})
	crash.Go(func() {
		defer close(stopped)
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.paused {
			r.stopCall()
		}
		if !over(done) {
			_ = r.release(ctx, flagAbort, done)
		}
	})
	waits := time.NewTicker(time.Second)
	defer waits.Stop()
	for ticks := 0; !over(done) && ctx.Err() == nil && ticks < stopTicks; ticks++ {
		select {
		case <-done:
		case <-ctx.Done():
		case <-waits.C:
			if waiting, err := r.Waiting(ctx); err == nil && waiting != "" {
				ticks = stopTicks
			}
		}
	}
	// Whoever holds the debugger's session has not answered.
	r.stopCall()
	left := ""
	if !over(done) {
		left = r.kill(ctx)
	}
	// What the call still has to send goes nowhere.
	if !over(r.drained) {
		close(r.drained)
	}
	closed := make(chan struct{})
	crash.Go(func() {
		defer close(closed)
		<-done
		<-stopped
		r.closeAll()
	})
	if left == "" {
		select {
		case <-closed:
		case <-ctx.Done():
		}
	}
	return left
}

// stopTicks is how many seconds a stop waits for the target to take its break.
const stopTicks = 5

// kill ends the target's session, or says what stays of it.
func (r *debugRun) kill(ctx context.Context) string {
	err := errors.New("no serial number")
	if r.self.Serial != 0 {
		err = r.Terminate(ctx, r.self)
	}
	if err == nil {
		return ""
	}
	waiting, _ := r.Waiting(ctx)
	if waiting != "" {
		waiting = ", which " + waiting + " holds"
	}
	return fmt.Sprintf("Session %d still waits on the server%s. It ends and is rolled back once what it waits for is over, or when a DBA runs ALTER SYSTEM KILL SESSION %s IMMEDIATE.",
		r.self.PID, waiting, session(r.self))
}

func (r *debugRun) closeAll() {
	r.target.Close()
	r.debugger.Close()
}
