package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// plLost is how long the target takes to end, once its proxy says its connection to it is gone.
	plLost = 2 * time.Second
	// plMark is how long the notice after a stop may take to come after the stop itself.
	plMark = time.Second
	// plAbort is how long a run's own abort is waited for before the guard is left to end it.
	plAbort = 3 * time.Second
	// plPatience is how long an answer of a paused target's may take, and plPatient the most that one is waited for which
	// may still be running.
	plPatience = 500 * time.Millisecond
	plPatient  = 30 * time.Second
	// plSilent is how long a paused target is asked for its place.
	plSilent = 20 * time.Second
	// plGone is how soon a target whose client is gone ends itself, which the server looks for while it runs.
	plGone = "100ms"

	// plEntry is the line of a routine's first statement in a breakpoint: pldbgapi stops there as the routine begins,
	// and never for the line itself.
	plEntry = -1
	// plWatch is a line no statement has, and so are plMarkers and those below it (plSession.resync).
	plWatch   = -2
	plMarkers = -1000

	plMarker = "dbselect_stack_"
)

// plPlace is a place to stop at: a routine, and a line of its body or plEntry.
type plPlace struct {
	routine uint32
	line    int
}

// plSession is pldbgapi at work, by three connections: the target runs the customer's call, the proxy commands it, and
// the guard, a loop on the server, ends the target when the app or the proxy is gone. Nobody else can: a target that
// stands at a breakpoint takes no cancel and no timeout, and one whose proxy is gone waits for another for ever.
type plSession struct {
	d *PostgreSQL
	// schema is the extension's, quoted.
	schema string
	// super may attach to any target. Another login may only to one that runs as itself, and a target in a routine that
	// runs as its owner, whose proxy is gone, would wait at a breakpoint for a proxy the guard may not be: so a
	// breakpoint is taken off while the target stands on it (plSession.stop).
	super bool
	// role is the login, or the role it connects as.
	role string
	// traps are a database whose domains or casts run its own routines, in which the server's list of the call stack
	// can end the server (plSession.read).
	traps bool

	target, proxy, guard *console
	// pid is the target's, since when it is on the server, and port what pldbgapi knows it by.
	pid   uint32
	since string
	port  int

	// armed are the breakpoints the target has.
	armed map[plPlace]bool
	// markers counts those set to find the protocol again (plSession.resync).
	markers int
	// marks are the call stacks of the notices that answer a stop's, by its number.
	marks chan plMarkAt
	mark  int
	// deaf is a routine that turned notices off for itself.
	deaf bool
	// names are the routines a context names, where one schema alone has the name.
	names map[string]uint32

	// asking is held by whoever uses the proxy. life ends as the session does, and with it what the proxy waits for.
	asking  sync.Mutex
	life    context.Context
	closing context.CancelFunc
	// guarded is closed once the guard has ended, and missed counts the beats in a row that did not reach the server.
	guarded chan struct{}
	missed  atomic.Int32
}

type plMarkAt struct {
	mark  int
	where string
}

// plStopped is a stop of the target.
type plStopped struct {
	routine uint32
	line    int
	// where is the call stack as PostgreSQL tells it in an error's context, empty where the routine turned notices off.
	where string
	// frames are the stack, the innermost first. whole says that each has its routine, and cut that there may be more.
	frames     []plFrame
	whole, cut bool
}

type plFrame struct {
	routine uint32
	name    string
	line    int
}

// connect opens one of the session's connections, with settings the server takes or not, and runs then.
func (s *plSession) connect(ctx context.Context, name string, notice func(*pgconn.Notice), settings map[string]string, then string) (*console, error) {
	cfg := s.d.console.Copy()
	if app := cfg.RuntimeParams["application_name"]; app != "" {
		cfg.RuntimeParams["application_name"] = app + " " + name
	}
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		if notice != nil {
			notice(n)
		}
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	c := &console{d: s.d.DB, conn: conn}
	// A setting this version has not is done without, and so is one this platform refuses, which then are set one by one.
	each := make([]string, 0, len(settings))
	for _, setting := range slices.Sorted(maps.Keys(settings)) {
		each = append(each, fmt.Sprintf("SELECT pg_catalog.set_config(name, %s, false) FROM pg_catalog.pg_settings WHERE name = %s", literal(settings[setting]), literal(setting)))
	}
	if _, err := conn.PgConn().Exec(ctx, "BEGIN;"+strings.Join(each, ";")+";COMMIT;"+then).ReadAll(); err == nil {
		return c, nil
	}
	for _, sql := range append(append([]string{"ROLLBACK"}, each...), then) {
		if _, err := conn.PgConn().Exec(ctx, sql).ReadAll(); err != nil && c.Lost() {
			return nil, err
		}
	}
	return c, nil
}

// ask runs sql on the proxy and returns the rows of every statement in it, as text. It ends with the session.
func (s *plSession) ask(ctx context.Context, sql string) ([][][]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.asking.Lock()
	defer s.asking.Unlock()
	defer context.AfterFunc(s.life, cancel)()
	rows, err := s.tell(ctx, sql)
	if err != nil && s.proxy.Lost() {
		err = fmt.Errorf("%w: %w", engine.ErrConnectionLost, err)
	}
	return rows, err
}

// tell runs sql on the proxy, which is in a transaction from its first message on. A session that is idle outside one
// has its statistics written ten seconds later, by a signal that comes whatever it does then, and pldbgapi loses count
// of the bytes it reads where one comes between a text's length and the text.
func (s *plSession) tell(ctx context.Context, sql string) ([][][]byte, error) {
	pc := s.proxy.conn.PgConn()
	results, err := pc.Exec(ctx, sql).ReadAll()
	var rows [][][]byte
	for _, r := range results {
		rows = append(rows, r.Rows...)
	}
	if err != nil && pc.TxStatus() == 'E' {
		if _, err := pc.Exec(ctx, "ROLLBACK; BEGIN").ReadAll(); err != nil {
			return nil, err
		}
	}
	return rows, err
}

func (s *plSession) call(function, args string) string {
	if args != "" {
		args = ", " + args
	}
	return s.schema + ".pldbg_" + function + "(0" + args + ")"
}

const plIdentitySQL = `SELECT pg_catalog.pg_backend_pid(), (SELECT pg_catalog.split_part(l.virtualtransaction, '/', 1) FROM pg_catalog.pg_locks l WHERE l.pid = pg_catalog.pg_backend_pid() LIMIT 1),
  (SELECT a.backend_start::text FROM pg_catalog.pg_stat_activity a WHERE a.pid = pg_catalog.pg_backend_pid())`

// open makes the three connections. abandoned is how long after the last beat the guard ends the target.
func (s *plSession) open(ctx context.Context, abandoned time.Duration, notice func(*pgconn.Notice)) (err error) {
	s.armed, s.marks, s.names = map[plPlace]bool{}, make(chan plMarkAt, 16), map[string]uint32{}
	s.guarded = make(chan struct{})
	s.life, s.closing = context.WithCancel(context.Background())
	every := map[string]string{
		"statement_timeout": "0", "transaction_timeout": "0", "idle_session_timeout": "0",
		"tcp_keepalives_idle": "10", "tcp_keepalives_interval": "5", "tcp_keepalives_count": "3",
	}
	with := func(more map[string]string) map[string]string {
		for name, value := range every {
			more[name] = value
		}
		return more
	}
	s.target, err = s.connect(ctx, "debugged", func(n *pgconn.Notice) { s.hear(n, notice) }, with(map[string]string{
		"client_connection_check_interval": plGone,
		"client_min_messages":              "notice",
		// A parallel worker runs a routine without its breakpoints.
		"max_parallel_workers_per_gather": "0",
	}), "")
	if err != nil {
		return err
	}
	identity, err := s.target.conn.PgConn().Exec(ctx, plIdentitySQL).ReadAll()
	if err != nil {
		return err
	}
	pid, err := strconv.ParseUint(string(identity[0].Rows[0][0]), 10, 32)
	if err != nil {
		return err
	}
	s.pid, s.since = uint32(pid), string(identity[0].Rows[0][2])
	if s.port, err = strconv.Atoi(string(identity[0].Rows[0][1])); err != nil {
		return err
	}
	// pldbgapi looks for its own types without a schema. Any signal ends the proxy's wait, so the server's look at its
	// client is off there, and so is the writing of its statistics (plSession.tell).
	s.proxy, err = s.connect(ctx, "debugger", nil, with(map[string]string{"search_path": s.schema, "client_connection_check_interval": "0", "idle_in_transaction_session_timeout": "0"}), "BEGIN")
	if err != nil {
		return err
	}
	proxy, err := s.ask(ctx, "SELECT pg_catalog.pg_backend_pid()")
	if err != nil {
		return err
	}

	on := make(chan struct{}, 1)
	s.guard, err = s.connect(ctx, "debug guard", func(n *pgconn.Notice) {
		if strings.Contains(n.Message, plGuardOn) {
			select {
			case on <- struct{}{}:
			default:
			}
		}
	}, with(map[string]string{"client_connection_check_interval": "0", "client_min_messages": "notice"}), "")
	if err != nil {
		return err
	}
	crash.Go(func() {
		defer close(s.guarded)
		sql := fmt.Sprintf(plGuardSQL, s.pid, proxy[0][0], s.port, max(int(abandoned/time.Millisecond), 1000), s.schema, s.schema, plGuardOn)
		for {
			_, err := s.guard.conn.PgConn().Exec(context.Background(), sql).ReadAll()
			// A beat that comes between two of the loop's statements ends it.
			if !isCode(err, "57014") || s.guard.Lost() {
				return
			}
		}
	})
	select {
	case <-on:
		return nil
	case <-s.guarded:
		return errors.New("the session that watches over the debugging ended at once")
	case <-ctx.Done():
		return ctx.Err()
	}
}

const plGuardOn = "dbselect guard"

// plGuardSQL ends the target once no beat has come for a time, or the proxy is gone. A beat is a cancel request, which
// needs no session. A target told to end does so when it goes on, and one that waits for a proxy is given one that
// aborts it. pldbgapi refuses that to a session whose own client is gone, once the target has taken it for its proxy:
// then the guard goes, and its end lets the target go on, to its own. Having given up it goes last, for its client may
// have left without a word.
const plGuardSQL = `DO $guard$
DECLARE
  target CONSTANT int := %d;
  proxy CONSTANT int := %s;
  port CONSTANT int := %d;
  patience CONSTANT interval := '%d milliseconds';
  target_start CONSTANT timestamptz := (SELECT a.backend_start FROM pg_catalog.pg_stat_activity a WHERE a.pid = target);
  proxy_start CONSTANT timestamptz := (SELECT a.backend_start FROM pg_catalog.pg_stat_activity a WHERE a.pid = proxy);
  beat timestamptz := pg_catalog.clock_timestamp();
  given_up boolean := false;
BEGIN
  LOOP
    BEGIN
      RAISE NOTICE '%[7]s';
      LOOP
        PERFORM pg_catalog.pg_stat_clear_snapshot();
        IF NOT EXISTS (SELECT FROM pg_catalog.pg_stat_activity a WHERE a.pid = target AND a.backend_start = target_start) THEN
          IF given_up THEN
            PERFORM pg_catalog.pg_terminate_backend(pg_catalog.pg_backend_pid());
          END IF;
          RETURN;
        END IF;
        IF pg_catalog.clock_timestamp() > beat + patience
           OR NOT EXISTS (SELECT FROM pg_catalog.pg_stat_activity a WHERE a.pid = proxy AND a.backend_start = proxy_start) THEN
          given_up := true;
          PERFORM pg_catalog.pg_terminate_backend(target);
          PERFORM pg_catalog.pg_terminate_backend(a.pid) FROM pg_catalog.pg_stat_activity a WHERE a.pid = proxy AND a.backend_start = proxy_start;
          PERFORM pg_catalog.pg_sleep(0.1);
          BEGIN
            PERFORM %[5]s.pldbg_abort_target(%[6]s.pldbg_attach_to_port(port));
          EXCEPTION WHEN connection_failure THEN
            PERFORM pg_catalog.pg_terminate_backend(pg_catalog.pg_backend_pid());
          WHEN OTHERS THEN
            NULL;
          END;
        END IF;
        PERFORM pg_catalog.pg_sleep(0.2);
      END LOOP;
    EXCEPTION WHEN query_canceled THEN
      beat := pg_catalog.clock_timestamp();
    END;
  END LOOP;
END $guard$`

// beat tells the guard that the app is there.
func (s *plSession) beat(ctx context.Context) error {
	select {
	case <-s.guarded:
		return engine.ErrConnectionLost
	default:
	}
	err := s.guard.conn.PgConn().CancelRequest(ctx)
	if err == nil {
		s.missed.Store(0)
		return nil
	}
	// A beat is a connection of its own, which a full server refuses. The guard waits for two more.
	if ctx.Err() == nil && s.missed.Add(1) < 2 {
		return nil
	}
	return err
}

// hear takes a notice of the target's: the debugger's own, or one of the customer's code.
func (s *plSession) hear(n *pgconn.Notice, notice func(*pgconn.Notice)) {
	if _, rest, ok := strings.Cut(n.Message, plMarker); ok {
		number, _, _ := strings.Cut(rest, "_")
		mark, err := strconv.Atoi(number)
		if err == nil {
			for heard := false; !heard; {
				select {
				case s.marks <- plMarkAt{mark: mark, where: n.Where}:
					heard = true
				default:
					// The oldest goes: only the last is waited for.
					select {
					case <-s.marks:
					default:
					}
				}
			}
		}
		return
	}
	if strings.HasPrefix(n.Message, "PLDBGBREAK:") {
		return
	}
	notice(n)
}

// attach waits until the target stops for the first time, and returns where. The notice that says so may be turned off,
// and a target nobody answers waits for ever, so the proxy is there before it, and asks until it is let in. Until the
// target waits, another login's that ended under the same number may be in its place, which pldbgapi refuses.
func (s *plSession) attach(ctx context.Context) (plStopped, error) {
	return s.stop(ctx, fmt.Sprintf(`DO $attach$
BEGIN
  LOOP
    BEGIN
      PERFORM %s.pldbg_attach_to_port(%d);
      RETURN;
    EXCEPTION WHEN internal_error THEN
      PERFORM pg_catalog.pg_sleep(0.005);
    WHEN insufficient_privilege THEN
      IF NOT pg_catalog.has_function_privilege(%s, 'EXECUTE') THEN
        RAISE;
      END IF;
      PERFORM pg_catalog.pg_sleep(0.005);
    END;
  END LOOP;
END $attach$`, s.schema, s.port, literal(s.schema+".pldbg_attach_to_port(int)")), s.call("wait_for_breakpoint", ""))
}

// resume arms the target with want alone, gives it command, and waits for its next stop.
func (s *plSession) resume(ctx context.Context, command string, want map[plPlace]bool) (plStopped, error) {
	var set, drop []plPlace
	for p := range want {
		if !s.armed[p] {
			set = append(set, p)
		}
	}
	for p := range s.armed {
		if !want[p] {
			drop = append(drop, p)
		}
	}
	s.armed = maps.Clone(want)
	if len(set)+len(drop) > 0 {
		if _, err := s.command(ctx, strings.Trim(s.each("set_breakpoint", set)+";\n"+s.each("drop_breakpoint", drop), ";\n")); err != nil {
			return plStopped{}, err
		}
	}
	return s.stop(ctx, s.call(command, ""))
}

// command runs sql that a paused target answers at once, and again where a signal kept it from the answer: none of it
// does more the second time.
func (s *plSession) command(ctx context.Context, sql string) (rows [][][]byte, err error) {
	for range 10 {
		if rows, err = s.ask(ctx, sql); !interrupted(err) {
			return rows, err
		}
		if _, err := s.resync(ctx, true); err != nil {
			return nil, err
		}
	}
	return rows, err
}

// interrupted is a wait of the proxy's that a signal ended.
func interrupted(err error) bool {
	return isCode(err, "08006") && !errors.Is(err, engine.ErrConnectionLost) && strings.Contains(err.Error(), "select()")
}

// each calls function for every place.
func (s *plSession) each(function string, places []plPlace) string {
	if len(places) == 0 {
		return ""
	}
	routines, lines := make([]string, len(places)), make([]string, len(places))
	for i, p := range places {
		routines[i], lines[i] = strconv.FormatUint(uint64(p.routine), 10), strconv.Itoa(p.line)
	}
	return fmt.Sprintf("SELECT pg_catalog.count(%s) FROM unnest('{%s}'::oid[], '{%s}'::int[]) AS a(f, l)",
		s.call(function, "a.f, a.l"), strings.Join(routines, ","), strings.Join(lines, ","))
}

// stop runs the call that waits for a stop, which comes last of parts, and then reads the stop.
func (s *plSession) stop(ctx context.Context, parts ...string) (plStopped, error) {
	last := len(parts) - 1
	parts[last] = "SELECT p.func, p.linenumber" + s.disarm() + " FROM " + parts[last] + " p"
	s.mark++
	rows, err := s.ask(ctx, strings.Join(append(parts, s.markSQL()), ";\n"))
	if err != nil {
		if ctx.Err() != nil || !interrupted(err) {
			return plStopped{}, err
		}
		// Once it has said where it stands, the target is paused.
		if rows, err = s.resync(ctx, len(rows) > 0); err != nil {
			return plStopped{}, err
		}
	}
	return s.read(ctx, rows)
}

// disarm takes off the breakpoint the target stands on, where it stands on one (plSession.super).
func (s *plSession) disarm() string {
	if s.super {
		return ""
	}
	var out strings.Builder
	for p := range s.armed {
		line := ""
		if p.line != plEntry {
			line = fmt.Sprintf(" AND p.linenumber = %d", p.line+1)
		}
		fmt.Fprintf(&out, ", CASE WHEN p.func = %d::oid%s THEN %s END", p.routine, line, s.call("drop_breakpoint", fmt.Sprintf("p.func, %d", p.line)))
	}
	return out.String()
}

// markSQL has the target tell its call stack, and leaves ERANGE in its errno. A target whose proxy goes away while an old
// EINTR is there spins for ever, and nothing ends it. With 0 there it may list itself as one that waits before it sees
// that it has to end, and pldbgapi has few places for those, which a dead one keeps. Any other errno it logs first, and
// ends there. Both are a value deposited in FOUND, which the target refuses: the cast to float8 sets errno, and a name
// too long to be one is told of in a notice, whose context is the stack. The comment before it keeps pldbgapi from trying
// the value again as a quoted text.
func (s *plSession) markSQL() string {
	value := "/*'*/'1e999'::pg_catalog.float8 AS " + markName(s.mark)
	return "SELECT " + s.call("deposit_value", "'found', -1, "+literal(value))
}

// markName is an identifier too long to be one, which the server tells of in a notice.
func markName(mark int) string {
	name := fmt.Sprintf("%s%d_", plMarker, mark)
	return name + strings.Repeat("x", 80-len(name))
}

// itself reports whether the target runs as the login where it is paused, and not as a routine's owner or a role it was
// set to. The target tells by which of two names it takes for a type's, in a value that FOUND refuses.
func (s *plSession) itself(ctx context.Context) (bool, error) {
	s.mark += 2
	yes, no := s.mark-1, s.mark
	value := fmt.Sprintf("/*'*/pg_catalog.concat(pg_catalog.to_regtype(CASE WHEN current_user = %s THEN '%s' ELSE '%s' END), 'x')::int4", literal(s.role), markName(yes), markName(no))
	if _, err := s.command(ctx, "SELECT "+s.call("deposit_value", "'found', -1, "+literal(value))); err != nil {
		return false, err
	}
	return s.heard(ctx, yes).mark == yes, nil
}

func (s *plSession) stackSQL() string {
	return "SELECT f.func, f.targetname, f.linenumber FROM " + s.call("get_stack", "") + " f ORDER BY f.level"
}

// resync takes up the protocol again after a signal ended the proxy's wait, which the server sends each session for its
// own reasons: a database dropped is enough. What the target answered may still be unread. Where the signal came between
// a length and its text, the text is next taken for a length, and the wait has no end, but once it is cancelled it has
// read all there was. An answer may also be one to an older question, and the end of an older list hides the rest, so
// the two are in step only when the target lists a breakpoint it has just been given. That one stays, for it stops
// nothing, and to drop it is one more answer to lose.
func (s *plSession) resync(ctx context.Context, paused bool) ([][][]byte, error) {
	wait, began := plPatience, time.Now()
	// asked counts the places asked for, of which any may be unread. ending is how many of them may come before the end
	// of a list that is unread too, 0 where none is.
	asked, ending := 0, 0
	where := func() (at [][][]byte, silent bool, err error) {
		asked++
		return s.within(ctx, wait, "SELECT p.func, p.linenumber FROM "+s.call("select_frame", "0")+" p WHERE p.targetname <> ''")
	}
	for asked < 10000 && (!paused || time.Since(began) < plSilent) {
		at, silent, err := where()
		switch {
		case err == nil:
			paused = true
		case s.over(ctx, err):
			return nil, err
		case isCode(err, "55000"):
			return nil, errPLProtocol
		case silent && !paused:
			wait = min(2*wait, plPatient)
		case silent, strings.Contains(err.Error(), "protocol error"):
			paused, ending = true, 0
		}
		if err != nil || len(at) == 0 {
			continue
		}
		if ending > 0 {
			ending--
			continue
		}
		wait = plPatience
		s.markers++
		marker := plMarkers - s.markers
		set, _, err := s.within(ctx, wait, "SELECT "+s.call("set_breakpoint", fmt.Sprintf("%s::oid, %d", at[0][0], marker)))
		// Its own answer is t, which a list cannot be read past. It comes after the places still unread.
		for n := asked; err == nil && n > 0 && string(set[0][0]) != "t"; n-- {
			if _, _, err := where(); err != nil {
				break
			}
		}
		if s.over(ctx, err) {
			return nil, err
		}
		if err != nil {
			continue
		}
		listed, silent, err := s.within(ctx, wait, fmt.Sprintf("SELECT b.linenumber FROM %s b WHERE b.linenumber = %d", s.call("get_breakpoints", ""), marker))
		if s.over(ctx, err) {
			return nil, err
		}
		if err != nil || len(listed) == 0 {
			if !silent {
				ending = asked
			}
			continue
		}
		rest, _, err := s.within(ctx, 2*wait, fmt.Sprintf("SELECT p.func, p.linenumber%s FROM %s p;\n%s", s.disarm(), s.call("select_frame", "0"), s.markSQL()))
		if err == nil || s.over(ctx, err) {
			return rest, err
		}
	}
	return nil, errPLProtocol
}

// over reports whether err is the end of the run or of the wait for it, and not a question gone wrong.
func (s *plSession) over(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil || errors.Is(err, engine.ErrConnectionLost) || isCode(err, "08006") && !interrupted(err))
}

// within is ask, and cancels the proxy's wait each time it is over. It reports whether that ended it.
func (s *plSession) within(ctx context.Context, wait time.Duration, sql string) (rows [][][]byte, silent bool, err error) {
	answered, cancelled := make(chan struct{}), make(chan bool)
	crash.Go(func() {
		any, tick := false, time.NewTicker(wait)
		defer func() { cancelled <- any }()
		defer tick.Stop()
		for {
			select {
			case <-answered:
				return
			case <-tick.C:
				any = true
				_ = s.proxy.conn.PgConn().CancelRequest(ctx)
			}
		}
	})
	rows, err = s.ask(ctx, sql)
	close(answered)
	return rows, <-cancelled && err != nil, err
}

var errPLProtocol = fmt.Errorf("%w: the debugger's two sessions no longer understand each other", engine.ErrConnectionLost)

// read makes a stop of the answers: where it is, and the mark's.
func (s *plSession) read(ctx context.Context, rows [][][]byte) (plStopped, error) {
	if len(rows) == 0 || len(rows[0]) < 2 {
		return plStopped{}, errors.New("the debugger did not say where the routine stopped")
	}
	at := plStopped{routine: plOID(rows[0][0]), line: plInt(rows[0][1]) - 1}
	if !s.super {
		delete(s.armed, plPlace{at.routine, plEntry})
		delete(s.armed, plPlace{at.routine, at.line})
	}
	at.where = s.heard(ctx, s.mark).where
	at.frames = plFramesOf(at.where)
	// A context names every frame, and a routine by its name alone: it is the stack where each name was met before.
	at.whole = len(at.frames) > 0
	safe := at.whole || !s.traps
	for i, f := range at.frames {
		oid, met := s.names[f.name]
		at.frames[i].routine = oid
		at.whole, safe = at.whole && met, safe && f.line > 0
	}
	if !at.whole && safe {
		rows, err := s.command(ctx, s.stackSQL())
		if err != nil {
			return plStopped{}, err
		}
		at.frames, at.whole = nil, true
		for _, row := range rows {
			at.frames = append(at.frames, plFrame{routine: plOID(row[0]), name: string(row[1]), line: plInt(row[2])})
		}
	}
	if len(at.frames) == 0 {
		at.frames, at.cut = []plFrame{{}}, true
	}
	at.frames[0].routine, at.frames[0].line = at.routine, at.line
	return at, nil
}

// plContext begins each of PL/pgSQL's own lines of a context, in English. One that names no line is a routine that is
// being entered or left, and pldbgapi reads that frame's statement where there is none: the server ends. A routine that
// a domain's check or a cast runs as another returns stands on such a frame, so there the stack is not asked for.
const plContext = "\nPL/pgSQL function "

var plContextLine = regexp.MustCompile(`(?m)^PL/pgSQL function (.*) line (\d+) (?:at|during) `)

// plFramesOf reads a stack from an error's context.
func plFramesOf(where string) []plFrame {
	var frames []plFrame
	for line := range strings.SplitSeq(where, "\n") {
		if m := plContextLine.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[2])
			frames = append(frames, plFrame{name: m[1], line: n})
		} else if name, ok := strings.CutPrefix(line, strings.TrimPrefix(plContext, "\n")); ok {
			name, _, _ = strings.Cut(name, ") ")
			frames = append(frames, plFrame{name: strings.TrimSuffix(name, ")") + ")"})
		}
	}
	return frames
}

// heard is the first answer to the mark of that number or a later one, and none where the routine turned notices off. All
// the customer's code printed before the stop has been heard by then.
func (s *plSession) heard(ctx context.Context, mark int) plMarkAt {
	wait := plMark
	if s.deaf {
		wait /= 50
	}
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	for {
		select {
		case m := <-s.marks:
			if m.mark >= mark {
				s.deaf = false
				return m
			}
		case <-timeout.C:
			s.deaf = true
			return plMarkAt{}
		case <-ctx.Done():
			return plMarkAt{}
		}
	}
}

// end takes the target off the server and closes the connections, and reports whether it saw the target gone. The
// target is told to end before its proxy goes: in the other order it waits for another.
func (s *plSession) end(ctx context.Context) (gone bool) {
	s.closing()
	s.asking.Lock()
	defer s.asking.Unlock()
	if s.proxy != nil && !s.proxy.Lost() {
		abortCtx, cancel := context.WithTimeout(ctx, plAbort)
		_, _ = s.tell(abortCtx, fmt.Sprintf("SELECT pg_catalog.pg_terminate_backend(%d)", s.pid))
		_, _ = s.tell(abortCtx, "SELECT FROM "+s.call("abort_target", ""))
		cancel()
	}
	for _, c := range []*console{s.proxy, s.target} {
		if c != nil {
			_ = c.conn.PgConn().Conn().Close()
		}
	}
	if s.pid == 0 {
		return true
	}
	if s.guard != nil {
		// The guard ends when the target has.
		select {
		case <-s.guarded:
		case <-ctx.Done():
		}
		_ = s.guard.conn.PgConn().Conn().Close()
	}
	for {
		var there bool
		if err := s.d.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_catalog.pg_stat_activity a WHERE a.pid = $1 AND a.backend_start = $2::text::timestamptz)", s.pid, s.since).Scan(&there); err != nil {
			return false
		}
		if !there {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func isCode(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}

func plOID(b []byte) uint32 {
	n, _ := strconv.ParseUint(string(b), 10, 32)
	return uint32(n)
}

func plInt(b []byte) int {
	n, _ := strconv.Atoi(string(b))
	return n
}
