package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	stepContinue = dbselectv1.DebugStep_DEBUG_STEP_CONTINUE
	stepInto     = dbselectv1.DebugStep_DEBUG_STEP_INTO
	stepOver     = dbselectv1.DebugStep_DEBUG_STEP_OVER
	stepOut      = dbselectv1.DebugStep_DEBUG_STEP_OUT
)

const (
	// plShown is how much of a value a list shows, and plWhole how much one read alone does, in characters.
	plShown = 1_000
	plWhole = 10_000_000

	// plWatchMost is how many callers of a routine with a breakpoint are watched, the nearest first.
	plWatchMost = 12
)

// plRun is one debugged call.
type plRun struct {
	d    *PostgreSQL
	call engine.DebugCall
	s    *plSession
	// entry is the routine called, nil where a statement is what runs.
	entry *plUnit
	// helper is the statement that calls a routine of our own on the target, where the debugger meets it before any of
	// the customer's code runs: what a DECLARE calls runs before its routine's first statement. It is empty where the
	// login makes no temporary function.
	helper string
	// units are the routines met, by oid, nil for one the catalog does not show.
	units map[uint32]*plUnit
	// replaced are the units whose routine was replaced or dropped since.
	replaced map[uint32]bool
	// callers are the routines that call each, as far as their text says, and watched those that keep a breakpoint
	// where no line is (plWatch): they lead to a routine with one. pldbgapi asks as a call begins whether its routine
	// has any, and never stops in a call whose routine had none, whatever is set later.
	callers map[uint32][]uint32
	watched map[uint32]bool
	// breakpoints are the ids asked for at each place, by its own line.
	breakpoints map[plPlace][]string
	begun, over bool
	// at is the last stop, and calls are its stack, the outermost first.
	at    plStopped
	calls []plCall
	// stays is a step that ends in the call it began in, or deeper.
	stays   bool
	stopped bool
	// variables are the last stop's, by frame, as they were read.
	variables map[uint32][]plVariable

	// done is closed once the call has ended, and err, wrote, and notUndone say how.
	done      chan struct{}
	err       error
	wrote     bool
	notUndone []string
	// notifies and elsewhere are what the source says of the call and the server does not (plWalk).
	notifies, elsewhere bool
	leaves              []string
}

var _ engine.DebugRun = (*plRun)(nil)

type plCall struct {
	routine uint32
	known   bool
	// sure is a call that runs the source its unit holds: it was met before its routine was replaced, if it was.
	sure bool
	// stops is a call that can be stopped in: its routine had a breakpoint as it began, or it was stepped into.
	stops bool
}

func (r *plRun) transaction() bool { return !r.call.NoTransaction }

func (r *plRun) notice(n *pgconn.Notice) {
	text := n.Message
	if n.Severity != "NOTICE" {
		text = n.Severity + ": " + text
	}
	_ = r.call.Send.Message(text)
}

// work runs the call on the target, whose connection is its alone until it is done.
func (r *plRun) work() {
	defer close(r.done)
	defer crash.Reported(&r.err)
	r.err = r.execute(context.Background())
}

func (r *plRun) execute(ctx context.Context) error {
	pc := r.s.target.conn.PgConn()
	run := func(statements ...string) error {
		for _, sql := range statements {
			if _, err := pc.Exec(ctx, sql).ReadAll(); err != nil {
				return err
			}
		}
		return nil
	}
	if r.helper != "" {
		if err := run(r.helper); err != nil {
			return err
		}
	}
	switch {
	case r.d.info.ReadOnly:
		if err := run(r.d.readOnlyBegin()...); err != nil {
			return err
		}
	case r.transaction():
		if err := run("BEGIN"); err != nil {
			return err
		}
	}
	send, start := r.call.Send, time.Now()
	length := len([]rune(r.call.Statement))
	if err := send.Event(dbselectv1.ExecuteQueryResponse_builder{
		Started: dbselectv1.StatementStarted_builder{Index: proto.Uint32(0), Offset: proto.Uint32(0), Length: proto.Uint32(uint32(length))}.Build(),
	}.Build()); err != nil {
		return err
	}
	done, err := r.main(ctx, pc, send)
	if err != nil {
		return err
	}
	done.SetDurationMillis(uint64(time.Since(start).Milliseconds()))
	if err := send.Event(dbselectv1.ExecuteQueryResponse_builder{Done: done}.Build()); err != nil {
		return err
	}
	if !r.transaction() || pc.TxStatus() == 'I' {
		if !r.transaction() {
			r.notUndone = []string{"What it wrote is committed: it ran outside a transaction of ours"}
		}
		return nil
	}
	// What is deferred to the COMMIT runs now, while it can be debugged and refused: at the COMMIT itself, a trigger
	// that met a breakpoint would wait for a debugger that is gone.
	if err := run("SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
		return err
	}
	left, err := pc.Exec(ctx, plLeftSQL).ReadAll()
	if err != nil {
		return err
	}
	r.wrote = r.notifies
	if r.elsewhere {
		r.notUndone = append(r.notUndone, plElsewhere)
	}
	for _, row := range left[0].Rows {
		r.wrote = r.wrote || string(row[0]) == "t"
		if row[1] != nil {
			r.notUndone = append(r.notUndone, "Numbers taken from the sequence "+string(row[1]))
		}
	}
	return nil
}

// plLeftSQL says whether the transaction changed anything, and the sequences it took numbers from, each of which it
// holds such a lock on. What it wrote to a foreign table gives it no id of its own, and only the lock shows it.
const plLeftSQL = `SELECT pg_catalog.txid_current_if_assigned() IS NOT NULL OR EXISTS (
    SELECT FROM pg_catalog.pg_locks l JOIN pg_catalog.pg_class c ON c.oid = l.relation
    WHERE l.pid = pg_catalog.pg_backend_pid() AND l.mode NOT IN ('AccessShareLock', 'RowShareLock') AND c.relkind = 'f'),
  l.relation::pg_catalog.regclass::text
FROM (SELECT) one LEFT JOIN (
  SELECT l.relation FROM pg_catalog.pg_locks l JOIN pg_catalog.pg_class c ON c.oid = l.relation
  WHERE l.pid = pg_catalog.pg_backend_pid() AND l.mode = 'RowExclusiveLock' AND c.relkind = 'S') l ON true
ORDER BY 2`

// main is the customer's own call.
func (r *plRun) main(ctx context.Context, pc *pgconn.PgConn, send engine.SendRoutine) (*dbselectv1.StatementDone, error) {
	if r.entry != nil {
		args, err := r.call.Arguments()
		if err != nil {
			return nil, err
		}
		sql, values, err := callOf(r.call.Routine, args)
		if err != nil {
			return nil, err
		}
		return r.d.call(ctx, pc, r.call.RoutineCall, sql, values, send)
	}
	rr := pc.ExecParams(ctx, r.call.Statement, nil, nil, nil, nil)
	columns, err := r.d.columnsBeside(ctx, rr.FieldDescriptions())
	if err != nil {
		_, _ = rr.Close()
		return nil, err
	}
	results := routineResults{send: send, max: r.call.MaxRows}
	return results.stream(columns, rr)
}

// wait runs ask, which waits for the target's next stop, beside the target, whose end ends it too.
func (r *plRun) wait(ctx context.Context, ask func(context.Context) (plStopped, error)) (stopped bool, err error) {
	askCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		at  plStopped
		err error
	}
	answered := make(chan answer, 1)
	crash.Go(func() {
		var a answer
		defer func() { answered <- a }()
		defer crash.Reported(&a.err)
		a.at, a.err = ask(askCtx)
	})
	var lost <-chan time.Time
	var failed error
	for {
		select {
		case a := <-answered:
			at := a.at
			if failed = a.err; failed == nil {
				r.name(ctx, at.frames)
				r.meet(ctx, at.frames)
				for _, f := range at.frames {
					if u := r.units[f.routine]; u != nil && (u.alone || strings.HasPrefix(f.name, u.schema+".")) {
						r.s.names[f.name] = u.oid
					}
				}
				r.at, r.stopped = at, true
				return true, nil
			}
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			// A target that ends takes the proxy's wait with it, and says itself how it ended.
			answered, lost = nil, time.After(plLost)
		case <-lost:
			return false, failed
		case <-r.done:
			if answered != nil {
				cancel()
				<-answered
			}
			return false, nil
		}
	}
}

// Resume implements engine.DebugRun.
func (r *plRun) Resume(ctx context.Context, step dbselectv1.DebugStep) (engine.DebugStop, error) {
	if r.over {
		return engine.DebugStop{}, engine.ErrDebugEnded
	}
	if step == stepInto && (r.begun || r.entry == nil) {
		trap, err := r.trapped(ctx)
		if err != nil {
			return engine.DebugStop{}, err
		}
		if trap != nil {
			return engine.DebugStop{}, fmt.Errorf("%w: it may step into %s.%s, which has no statement and should return a value, and there the debugger ends PostgreSQL itself. Step over the line, or put a breakpoint in the routine it calls", engine.ErrDebugStep, trap.schema, trap.id)
		}
	}
	switch n := len(r.calls); {
	case step != stepOut || !r.begun:
	case !r.at.whole:
		return engine.DebugStop{}, fmt.Errorf("%w: PostgreSQL does not show here what called this routine. Step over to its end, or continue", engine.ErrDebugStep)
	case n > 1 && !r.calls[n-2].stops:
		return engine.DebugStop{}, fmt.Errorf("%w: PostgreSQL's debugger cannot stop in the routine that called this one, for the call began with no breakpoint in it. Continue, or put a breakpoint there and start again", engine.ErrDebugStep)
	}
	r.variables = map[uint32][]plVariable{}
	first := !r.begun
	command := map[dbselectv1.DebugStep]string{stepInto: "step_into", stepOver: "step_over"}[step]
	if command == "" {
		command = "continue"
	}
	if first {
		stopped, err := r.begin(ctx)
		if !stopped {
			return r.ended(ctx, err)
		}
		if r.helper == "" && (step != stepContinue || len(r.breakpoints[r.place()]) > 0) {
			return r.paused(ctx, step != stepContinue)
		}
	}
	depth := len(r.at.frames)
	known := depth > 0 && r.at.whole
	want, held := r.arms(step)
	if err := r.spare(ctx, want); err != nil {
		return engine.DebugStop{}, err
	}
	if first && r.helper != "" {
		r.at, r.calls, depth = plStopped{}, nil, 0
		switch {
		case step == stepContinue:
		case r.entry != nil:
			command = "continue"
			want[plPlace{r.entry.oid, plEntry}] = true
		default:
			command = "step_into"
		}
	}
	for {
		stopped, err := r.wait(ctx, func(ctx context.Context) (plStopped, error) { return r.s.resume(ctx, command, want) })
		if !stopped {
			return r.ended(ctx, err)
		}
		if first && !r.at.whole && r.entry != nil && r.at.routine == r.entry.oid {
			// Nothing calls it but the call itself.
			r.at.frames, r.at.whole, r.at.cut = []plFrame{{routine: r.at.routine, line: r.at.line}}, true, false
		}
		r.trace(want, held)
		if len(r.breakpoints[r.place()]) > 0 || step == stepInto || step != stepContinue && first {
			break
		}
		if step == stepOver && (!known || !r.at.whole || len(r.at.frames) <= depth) || step == stepOut && (!known || !r.at.whole || len(r.at.frames) < depth) {
			break
		}
		// A routine that was stepped out of stops at its caller's next line, and a caller's breakpoint may be met in a
		// deeper call of it.
		command = "continue"
	}
	return r.paused(ctx, first && step != stepContinue && (r.entry == nil || r.at.routine == r.entry.oid))
}

// begin starts the call, and waits for the target's first stop: in the helper where there is one, before any of the
// customer's code has run, and else at the routine's first statement.
func (r *plRun) begin(ctx context.Context) (stopped bool, err error) {
	r.begun = true
	if r.helper == "" {
		r.s.armed[plPlace{r.entry.oid, plEntry}] = true
	}
	crash.Go(r.work)
	if stopped, err = r.wait(ctx, r.s.attach); stopped {
		r.calls = []plCall{{routine: r.at.routine, known: true, stops: true}}
	}
	return stopped, err
}

// trapped is the routine that a step into may fall into: one that the line reaches as far as its text says, or that
// something other than a routine's text uses, as a view, a default, or a trigger does.
func (r *plRun) trapped(ctx context.Context) (*plUnit, error) {
	// They are read at each step: one may have been made since the run began.
	traps, err := r.d.plTraps(ctx, "true")
	if err != nil || len(traps) == 0 {
		return nil, err
	}
	if i := slices.IndexFunc(traps, func(u *plUnit) bool { return u.used }); i >= 0 {
		return traps[i], nil
	}
	texts := []plText{{tokens: sqlsplit.Tokens(r.call.Statement, sqlsplit.PostgreSQL)}}
	if r.begun {
		frames := r.at.frames[:1]
		if u := r.unitIn(0); u != nil && u.err == nil && u.body.returnsAt(r.at.line) {
			// The step goes on into what a caller's line calls next.
			if frames = r.at.frames; !r.at.whole {
				return traps[0], nil
			}
		} else {
			texts = nil
		}
		for i, f := range frames {
			u := r.unitIn(i)
			if u == nil || u.err != nil {
				return traps[0], nil
			}
			for _, s := range u.body.statements {
				if s.line == f.line {
					texts = append(texts, plText{tokens: s.tokens, unit: u})
				}
			}
		}
	}
	w, err := r.d.walk(ctx, texts...)
	if err != nil {
		return nil, err
	}
	if w.dynamic || w.unread || w.many || len(texts) == 0 {
		return traps[0], nil
	}
	if i := slices.IndexFunc(traps, func(u *plUnit) bool { return w.met[u.oid] }); i >= 0 {
		return traps[i], nil
	}
	return nil, nil
}

// spare leaves out the breakpoints in a routine that was replaced by one that traps: met, they end the server as well.
func (r *plRun) spare(ctx context.Context, want map[plPlace]bool) error {
	routines := map[uint32]bool{}
	for p := range want {
		routines[p.routine] = true
	}
	if len(routines) == 0 {
		return nil
	}
	traps, err := r.d.plTraps(ctx, "p.oid = ANY($1)", slices.Collect(maps.Keys(routines)))
	for _, u := range traps {
		maps.DeleteFunc(want, func(p plPlace, _ bool) bool { return p.routine == u.oid })
	}
	return err
}

func (r *plRun) place() plPlace { return plPlace{r.at.routine, r.at.line} }

// stood is the place as a breakpoint on it is set.
func (r *plRun) stood() plPlace {
	at := r.place()
	if u := r.unitIn(0); u != nil && u.err == nil {
		at = u.raw(at.line)
	}
	return at
}

// raw is where pldbgapi takes a breakpoint for a line of a unit.
func (u *plUnit) raw(line int) plPlace {
	if line == u.body.first() {
		line = plEntry
	}
	return plPlace{u.oid, line}
}

// arms are the breakpoints for a step: the customer's, and where the step may end without them. pldbgapi stops by itself
// at the next statement of a call it has stepped in, and in no other, so a caller the run never stopped in gets a
// breakpoint wherever it may go on. Few of them, for each costs 80 ms: pldbgapi writes to its socket in pieces, which
// waits for the other side's late acknowledgement.
//
// held says of each call of the stack whether it cannot end and its routine be called again unseen.
func (r *plRun) arms(step dbselectv1.DebugStep) (want map[plPlace]bool, held []bool) {
	want = map[plPlace]bool{}
	for p := range r.breakpoints {
		want[r.units[p.routine].raw(p.line)] = true
		r.watch(p.routine)
	}
	for oid := range r.watched {
		want[plPlace{oid, plWatch}] = true
	}
	n := len(r.at.frames)
	held = make([]bool, n)
	r.stays = false
	if step == stepContinue || !r.at.whole {
		return want, held
	}
	leaves := false
	for i, f := range r.at.frames {
		u := r.units[f.routine]
		if u == nil || u.err != nil {
			continue
		}
		next, ends := u.body.after(f.line)
		at := n - 1 - i
		// A breakpoint in a routine that calls itself is met by every deeper call, each to be passed by.
		again := i == 0 && u.recursive() || i > 0 && f.routine == r.at.routine
		leaves = leaves || i == 0 && ends
		r.stays = r.stays || i == 0 && !ends && step != stepOut
		switch {
		case i == 0 && step == stepInto && u.body.returnsAt(f.line):
			// The step is kept to the next routine that begins, whatever returns before.
			held[at] = true
		case i == 0 && step == stepOut:
		case i == 0 || r.calls[at].known:
			held[at] = !ends || !again
			if ends && !again {
				want[plPlace{u.oid, plEntry}] = true
			}
		case !again || step == stepOut || leaves:
			for _, line := range next {
				want[u.raw(line)] = true
			}
		}
	}
	return want, held
}

// watch watches what leads to a routine, the nearest callers first.
func (r *plRun) watch(routine uint32) {
	near := []uint32{routine}
	for i := 0; i < len(near) && len(near) <= plWatchMost; i++ {
		for _, caller := range r.callers[near[i]] {
			if !slices.Contains(near, caller) {
				near = append(near, caller)
				r.watched[caller] = true
			}
		}
	}
}

// trace says for each frame of the new stop whether the run stopped in that very call of its routine, before or now.
// Selecting another frame ends the server: pldbgapi keeps what it makes for one in the memory of the routine that runs,
// which goes with it. want and held are arms'.
func (r *plRun) trace(want map[plPlace]bool, held []bool) {
	armed := map[uint32]bool{}
	for p := range want {
		armed[p.routine] = true
	}
	was := r.calls
	n := len(r.at.frames)
	r.calls = make([]plCall, n)
	for i, f := range r.at.frames {
		at := n - 1 - i
		r.calls[at].routine = f.routine
		r.calls[at].stops = i == 0 || armed[f.routine] || at < len(was) && was[at].stops && was[at].routine == f.routine
	}
	if !r.at.whole {
		r.calls = r.calls[n-1:]
		n = 1
	}
	for i := 0; i < min(n, len(was), len(held)) && was[i].routine == r.calls[i].routine && was[i].known && held[i]; i++ {
		r.calls[i].sure = was[i].sure
	}
	if r.stays && n == len(was) && was[n-1].routine == r.calls[n-1].routine {
		r.calls[n-1].sure = was[n-1].sure
	}
	r.calls[n-1].known = true
	for i := 0; i < min(n-1, len(was), len(held)) && was[i].routine == r.calls[i].routine && was[i].known && held[i]; i++ {
		r.calls[i].known = true
	}
}

// known reports whether a frame's variables can be read.
func (r *plRun) known(frame int) bool {
	i := len(r.calls) - 1 - frame
	return frame == 0 || r.at.whole && i >= 0 && r.calls[i].known
}

// ended is the end of the call, or err, which kept the debugger from seeing one.
func (r *plRun) ended(ctx context.Context, err error) (engine.DebugStop, error) {
	r.over = true
	if err != nil {
		if ctx.Err() != nil {
			return engine.DebugStop{}, ctx.Err()
		}
		if errors.Is(err, engine.ErrConnectionLost) {
			return engine.DebugStop{Lost: true, Err: err}, nil
		}
		return engine.DebugStop{}, err
	}
	pg, refused := errors.AsType[*pgconn.PgError](r.err)
	switch {
	case r.err == nil:
		if r.entry != nil && !r.stopped {
			_ = r.call.Send.Message(plNeverStopped)
		}
		return engine.DebugStop{Returned: dbselectv1.DebugReturned_builder{Wrote: proto.Bool(r.wrote), NotUndone: r.notUndone}.Build()}, nil
	case r.s.target.Lost() || refused && pg.Severity == "FATAL":
		return engine.DebugStop{Lost: true, Err: r.err}, nil
	case refused:
		return engine.DebugStop{Err: r.err, Frames: r.raisedIn(ctx, pg.Where)}, nil
	}
	return engine.DebugStop{}, r.err
}

// plNeverStopped is a call that the debugger let by: not even the first routine, which always stops, did.
const plNeverStopped = "PostgreSQL ran the routine without a stop: another library that looks into PL/pgSQL, as plprofiler and plpgsql_check do, took the debugger's place. Put plugin_debugger after it in shared_preload_libraries"

// raisedIn are the frames an error's context names.
func (r *plRun) raisedIn(ctx context.Context, where string) []*dbselectv1.DebugFrame {
	frames := plFramesOf(where)
	for i, f := range frames {
		frames[i].routine = r.s.names[f.name]
	}
	r.name(ctx, frames)
	return r.frames(ctx, frames, nil)
}

// name finds the routines of the frames that say only a name, as the login's search_path finds them.
func (r *plRun) name(ctx context.Context, frames []plFrame) {
	for i, f := range frames {
		if f.routine != 0 || !strings.HasSuffix(f.name, ")") {
			continue
		}
		var oid *uint32
		if err := r.d.pool.QueryRow(ctx, "SELECT pg_catalog.to_regprocedure($1)::oid", f.name).Scan(&oid); err == nil && oid != nil {
			frames[i].routine = *oid
		}
	}
}

// frames are the stack as it is shown, and calls what is known of it.
func (r *plRun) frames(ctx context.Context, stack []plFrame, calls []plCall) []*dbselectv1.DebugFrame {
	r.meet(ctx, stack)
	r.renew(ctx, stack)
	for i := range calls {
		calls[i].sure = calls[i].sure || !r.replaced[calls[i].routine]
	}
	var out []*dbselectv1.DebugFrame
	for i, f := range stack {
		frame := dbselectv1.DebugFrame_builder{Index: proto.Uint32(uint32(i)), Name: proto.String(f.name), Line: proto.Uint32(0)}.Build()
		if strings.HasPrefix(f.name, "inline_code_block") {
			frame.SetName("a DO block")
		}
		if u := r.units[f.routine]; u != nil {
			frame.SetUnit(u.unit())
			frame.SetName(u.schema + "." + u.id)
			if at := len(calls) - 1 - i; !r.replaced[f.routine] || at >= 0 && calls[at].sure {
				frame.SetVersion(engine.DebugVersion(u.source))
				if f.line > 0 {
					frame.SetLine(uint32(f.line + u.offset))
				}
			}
		}
		out = append(out, frame)
	}
	return out
}

// meet reads the routines of a stack that were not met before. One the catalog does not show, as one the call itself
// made, is a frame without a source.
func (r *plRun) meet(ctx context.Context, stack []plFrame) {
	var oids []uint32
	for _, f := range stack {
		if _, ok := r.units[f.routine]; !ok && f.routine != 0 {
			oids = append(oids, f.routine)
		}
	}
	if len(oids) == 0 {
		return
	}
	units, err := r.d.plUnits(ctx, "p.oid = ANY($1)", oids)
	if err != nil {
		return
	}
	for _, oid := range oids {
		r.units[oid] = nil
	}
	for _, u := range units {
		r.units[u.oid] = u
	}
}

// renew sees which routines of a stack are no longer the ones that were read.
func (r *plRun) renew(ctx context.Context, stack []plFrame) {
	read := map[uint32]string{}
	for _, f := range stack {
		if u := r.units[f.routine]; u != nil && !r.replaced[u.oid] {
			read[u.oid] = u.version
		}
	}
	if len(read) == 0 {
		return
	}
	rows, err := r.d.pool.Query(ctx, "SELECT p.oid, p.xmin::text FROM pg_catalog.pg_proc p WHERE p.oid = ANY($1)", slices.Collect(maps.Keys(read)))
	if err != nil {
		return
	}
	var oid uint32
	var version string
	if _, err := pgx.ForEachRow(rows, []any{&oid, &version}, func() error {
		if read[oid] == version {
			delete(read, oid)
		}
		return nil
	}); err != nil {
		return
	}
	for oid := range read {
		r.replaced[oid] = true
	}
}

// unitIn is the unit whose source a frame of the stop runs, nil where that is not known.
func (r *plRun) unitIn(frame int) *plUnit {
	routine := r.at.frames[frame].routine
	if at := len(r.calls) - 1 - frame; r.replaced[routine] && (at < 0 || !r.calls[at].sure) {
		return nil
	}
	return r.units[routine]
}

// stand puts a breakpoint on the line where a call that may commit by itself is paused. A target that loses its proxy
// goes on, up to where it sees that its own client is gone or the guard has ended it, and its next line may be a COMMIT.
// On a breakpoint it waits for the guard instead, where that may take it: see plSession.super.
func (r *plRun) stand(ctx context.Context) error {
	if r.transaction() {
		return nil
	}
	at := r.stood()
	if r.s.armed[at] {
		return nil
	}
	if !r.s.super {
		if itself, err := r.s.itself(ctx); err != nil || !itself {
			return err
		}
	}
	if _, err := r.s.command(ctx, r.s.each("set_breakpoint", []plPlace{at})); err != nil {
		return err
	}
	r.s.armed[at] = true
	return nil
}

func (r *plRun) paused(ctx context.Context, start bool) (engine.DebugStop, error) {
	if err := r.stand(ctx); err != nil {
		return r.ended(ctx, err)
	}
	frames := r.frames(ctx, r.at.frames, r.calls)
	for i, f := range frames {
		f.SetVariablesUnreadable(r.unreadable(i))
	}
	if r.at.cut {
		frames = append(frames, dbselectv1.DebugFrame_builder{
			Index:               proto.Uint32(uint32(len(frames))),
			Name:                proto.String("the calls before it"),
			VariablesUnreadable: proto.String("PostgreSQL does not show the whole call stack here"),
		}.Build())
	}
	paused := dbselectv1.DebugPaused_builder{
		Reason:        dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_STEP.Enum(),
		Frames:        frames,
		BreakpointIds: r.breakpoints[r.place()],
	}.Build()
	switch {
	case start:
		paused.SetReason(dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_START)
	case len(paused.GetBreakpointIds()) > 0:
		paused.SetReason(dbselectv1.DebugPauseReason_DEBUG_PAUSE_REASON_BREAKPOINT)
	}
	return engine.DebugStop{Paused: paused}, nil
}

// SetBreakpoints keeps what the next Resume sets, so nothing here waits for the target.
func (r *plRun) SetBreakpoints(ctx context.Context, breakpoints []*dbselectv1.DebugBreakpoint, _ bool) ([]*dbselectv1.DebugBreakpoint, error) {
	if r.over {
		return nil, engine.ErrDebugEnded
	}
	places := map[plPlace][]string{}
	out := make([]*dbselectv1.DebugBreakpoint, len(breakpoints))
	for i, b := range breakpoints {
		b = proto.CloneOf(b)
		out[i] = b
		u, err := r.unitOf(ctx, b.GetUnit())
		if err != nil && !errors.Is(err, engine.ErrRoutineNotFound) {
			return nil, err
		}
		refuse := func(why string) {
			b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_REFUSED)
			b.SetWhy(why)
		}
		if err != nil {
			refuse("the routine is gone")
			continue
		}
		if why := u.undebuggable(); why != "" {
			refuse(why)
			continue
		}
		line := engine.DebugLine(u.lines(), b.GetLine())
		switch {
		case line == 0:
			refuse("no statement begins on this line or after it")
			continue
		case line != b.GetLine():
			b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_MOVED)
			b.SetWhy("the next statement begins on this line")
			b.SetLine(line)
		default:
			b.SetState(dbselectv1.DebugBreakpointState_DEBUG_BREAKPOINT_STATE_SET)
			b.ClearWhy()
		}
		if !b.GetDisabled() {
			p := plPlace{u.oid, int(line) - u.offset}
			places[p] = append(places[p], b.GetId())
		}
	}
	r.breakpoints = places
	return out, nil
}

// unitOf is a unit as the run first met it: a routine replaced since runs on as it was in the calls already begun.
func (r *plRun) unitOf(ctx context.Context, unit *dbselectv1.DebugUnit) (*plUnit, error) {
	for _, u := range r.units {
		if u != nil && u.schema == unit.GetSchema() && u.id == unit.GetId() {
			return u, nil
		}
	}
	u, err := r.d.plUnit(ctx, unit.GetSchema(), unit.GetId())
	if err != nil {
		return nil, err
	}
	r.units[u.oid] = u
	return u, nil
}

// Waiting names the sessions that hold what the target waits for.
func (r *plRun) Waiting(ctx context.Context) (string, error) {
	rows, err := r.d.pool.Query(ctx, plWaitingSQL, r.s.pid)
	if err != nil {
		return "", err
	}
	who, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return strings.Join(who, ", "), err
}

// plWaitingSQL asks for who blocks a session only where it waits: the question holds up every lock on the server.
const plWaitingSQL = `
SELECT 'session ' || b.pid || COALESCE(' (' || NULLIF(pg_catalog.concat_ws(', ', NULLIF(a.usename::text, ''), NULLIF(a.application_name, '')), '') || ')', '')
FROM (SELECT DISTINCT pg_catalog.unnest(pg_catalog.pg_blocking_pids(w.pid)) AS pid FROM (SELECT DISTINCT l.pid FROM pg_catalog.pg_locks l WHERE l.pid = $1 AND NOT l.granted) w) b
LEFT JOIN pg_catalog.pg_stat_activity a ON a.pid = b.pid
ORDER BY b.pid`

func (r *plRun) KeepAlive(ctx context.Context) error { return r.s.beat(ctx) }

func (r *plRun) Leaves() []string { return r.leaves }

// Finish commits or rolls back. A call outside a transaction of ours has nothing open.
func (r *plRun) Finish(ctx context.Context, keep bool) error {
	pc := r.s.target.conn.PgConn()
	if pc.IsClosed() {
		return engine.ErrConnectionLost
	}
	if pc.TxStatus() == 'I' {
		return nil
	}
	statements := []string{"ROLLBACK"}
	switch {
	case r.d.info.ReadOnly:
		statements = r.d.readOnlyEnd()
	case keep:
		statements = []string{"COMMIT"}
	}
	for _, sql := range statements {
		if _, err := pc.Exec(ctx, sql).ReadAll(); err != nil {
			if pc.IsClosed() {
				err = fmt.Errorf("%w: %w", map[bool]error{true: engine.ErrDebugUnkept, false: engine.ErrConnectionLost}[keep], err)
			}
			return err
		}
	}
	return nil
}

func (r *plRun) Stop(ctx context.Context) string {
	if r.s.end(ctx) {
		return ""
	}
	return fmt.Sprintf("PostgreSQL has not yet ended session %d. It ends and rolls back as soon as what it is doing lets it, and no later than %s after the server last heard from dbSelect", r.s.pid, r.call.Abandoned)
}
