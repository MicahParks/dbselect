package postgres

import (
	"bufio"
	"context"
	"fmt"
	"math/rand/v2"
	neturl "net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const debugEndsSQL = `
CREATE TABLE dbgtest.held (id int PRIMARY KEY, n int);
INSERT INTO dbgtest.held VALUES (1, 0), (2, 0);
CREATE FUNCTION dbgtest.holds() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 0;
BEGIN
  UPDATE dbgtest.held SET n = 1 WHERE id = 1;
  n := n + 1;
  PERFORM pg_sleep(0.2);
  n := n + 1;
  INSERT INTO dbgtest.log VALUES (n, 'past');
  RETURN n;
END $$;
CREATE FUNCTION dbgtest.sleeps() RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  UPDATE dbgtest.held SET n = 1 WHERE id = 1;
  PERFORM pg_sleep(60);
  INSERT INTO dbgtest.log VALUES (0, 'past');
  RETURN 1;
END $$;
CREATE FUNCTION dbgtest.stubborn() RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  UPDATE dbgtest.held SET n = 1 WHERE id = 1;
  PERFORM pg_sleep(0);
  RETURN 1;
EXCEPTION WHEN query_canceled OR OTHERS THEN
  INSERT INTO dbgtest.log VALUES (0, 'past');
  RETURN 2;
END $$;
CREATE FUNCTION dbgtest.loops() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int := 0;
BEGIN
  UPDATE dbgtest.held SET n = 1 WHERE id = 1;
  WHILE n >= 0 LOOP
    n := n + 1;
    PERFORM pg_sleep(0.001);
  END LOOP;
  RETURN n;
END $$;
CREATE PROCEDURE dbgtest.commits() LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO dbgtest.log VALUES (1, 'committed');
  COMMIT;
  INSERT INTO dbgtest.log VALUES (2, 'committed');
  COMMIT;
  INSERT INTO dbgtest.log VALUES (3, 'committed');
END $$;
`

func debugEndsDB(t *testing.T, url string) *PostgreSQL {
	t.Helper()
	db := debugDB(t, url)
	if _, err := db.pool.Exec(t.Context(), debugEndsSQL); err != nil {
		t.Fatal(err)
	}
	return db
}

func (g *debugged) pids() []uint32 {
	s := g.run.(*plRun).s
	return []uint32{s.pid, s.proxy.conn.PgConn().PID(), s.guard.conn.PgConn().PID()}
}

// gone waits until none of the run's sessions is on the server and nothing it locked is held, and fails the test where
// one still is after within.
func gone(t *testing.T, db *PostgreSQL, pids []uint32, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		left := texts(t, db, "SELECT a.pid || ' ' || a.application_name || ' ' || COALESCE(a.state, '') || ' ' || COALESCE(a.wait_event, '') FROM pg_stat_activity a WHERE a.pid = ANY('"+pgArray(pids)+"')")
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after %s the server still has %q", within, left)
		}
		time.Sleep(50 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := db.pool.Exec(ctx, "UPDATE dbgtest.held SET n = 9 WHERE id = 1"); err != nil {
		t.Errorf("a row the run changed is still locked: %v", err)
	}
	if past := texts(t, db, "SELECT note FROM dbgtest.log WHERE note = 'past'"); len(past) > 0 {
		t.Errorf("what the run wrote past its stop was kept: %q", past)
	}
}

// unlisted fails where pldbgapi still lists a target that is gone as one that waits. It has few places, which only a
// session of the same number frees.
func unlisted(t *testing.T, db *PostgreSQL, port int) {
	t.Helper()
	_, err := db.pool.Exec(context.WithoutCancel(t.Context()), fmt.Sprintf(`SELECT "dbg ext".pldbg_attach_to_port(%d)`, port))
	if err == nil || !strings.Contains(err.Error(), "not listening") {
		t.Errorf("the target that is gone is listed still: %v", err)
	}
}

func pgArray(pids []uint32) string {
	return "{" + strings.ReplaceAll(strings.Trim(fmt.Sprint(pids), "[]"), " ", ",") + "}"
}

func stop(t *testing.T, g *debugged) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if left := g.run.Stop(ctx); left != "" {
		t.Errorf("Stop left: %s", left)
	}
}

func TestDebugEnds(t *testing.T) { eachDebugServer(t, testDebugEnds) }

func testDebugEnds(t *testing.T, url string) {
	db := debugEndsDB(t, url)
	kill := func(t *testing.T, pid uint32) {
		t.Helper()
		if _, err := db.pool.Exec(t.Context(), "SELECT pg_terminate_backend($1)", pid); err != nil {
			t.Fatal(err)
		}
	}
	pause := func(t *testing.T, routine string, line int) *debugged {
		t.Helper()
		g := callDebug(t, db, routine+"()")
		g.breakAt(fmt.Sprintf("%s():%d", routine, line))
		if got := g.resume(goOn); !strings.HasPrefix(got, "breakpoint "+routine) {
			t.Fatalf("the run did not stop: %s", got)
		}
		return g
	}

	t.Run("stopped while paused", func(t *testing.T) {
		g := pause(t, "holds", 8)
		pids := g.pids()
		stop(t, g)
		gone(t, db, pids[:1], 0)
		gone(t, db, pids, time.Second)
	})
	t.Run("stopped after an interrupted wait", func(t *testing.T) {
		g := pause(t, "holds", 11)
		pids := g.pids()
		stop(t, g)
		gone(t, db, pids[:1], 0)
		gone(t, db, pids, time.Second)
	})
	t.Run("stopped where the routine catches a cancel", func(t *testing.T) {
		g := pause(t, "stubborn", 7)
		pids := g.pids()
		stop(t, g)
		gone(t, db, pids[:1], 0)
		gone(t, db, pids, time.Second)
	})
	t.Run("stopped while it runs", func(t *testing.T) {
		g := callDebug(t, db, "sleeps()")
		pids := g.pids()
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() {
			_, err := g.run.Resume(ctx, goOn)
			ended <- err
		}()
		time.Sleep(time.Second)
		cancel()
		if err := <-ended; err == nil {
			t.Error("Resume says nothing of its context's end")
		}
		stop(t, g)
		gone(t, db, pids[:1], 0)
		gone(t, db, pids, time.Second)
	})
	t.Run("stopped beside a running step", func(t *testing.T) {
		g := callDebug(t, db, "sleeps()")
		pids := g.pids()
		ended := make(chan string, 1)
		go func() { ended <- g.resume(goOn) }()
		time.Sleep(time.Second)
		stop(t, g)
		if got := <-ended; strings.HasPrefix(got, "returned") {
			t.Errorf("Resume says %s", got)
		}
		gone(t, db, pids[:1], 0)
		gone(t, db, pids, time.Second)
	})
	t.Run("stopped while it waits for a lock", func(t *testing.T) {
		tx, err := db.pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), "UPDATE dbgtest.held SET n = 5 WHERE id = 1"); err != nil {
			t.Fatal(err)
		}
		g := callDebug(t, db, "holds()")
		pids := g.pids()
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() {
			_, err := g.run.Resume(ctx, goOn)
			ended <- err
		}()
		time.Sleep(time.Second)
		if who, err := g.run.Waiting(t.Context()); err != nil || !strings.Contains(who, fmt.Sprint("session ", tx.Conn().PgConn().PID())) {
			t.Errorf("Waiting = %q, %v", who, err)
		}
		cancel()
		if err := <-ended; err == nil {
			t.Error("Resume says nothing of its context's end")
		}
		stop(t, g)
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		gone(t, db, pids[:1], 0)
		gone(t, db, pids, time.Second)
	})

	// Each of the three sessions is ended by an administrator, at a breakpoint and past one.
	for i, name := range []string{"the target", "the proxy", "the guard"} {
		for _, line := range []int{8, 11} {
			t.Run(fmt.Sprintf("%s killed at line %d", name, line), func(t *testing.T) {
				g := pause(t, "holds", line)
				pids := g.pids()
				kill(t, pids[i])
				if i == 2 {
					time.Sleep(100 * time.Millisecond)
					if err := g.run.KeepAlive(t.Context()); err == nil {
						t.Error("KeepAlive says nothing of a lost guard")
					}
					stop(t, g)
				} else if got := g.resume(goOn); !strings.HasPrefix(got, "lost") {
					t.Errorf("Resume = %s", got)
				}
				gone(t, db, pids[:1], 3*time.Second)
				stop(t, g)
				gone(t, db, pids, time.Second)
			})
		}
	}
	t.Run("the target and the proxy killed", func(t *testing.T) {
		g := pause(t, "holds", 8)
		pids := g.pids()
		kill(t, pids[0])
		kill(t, pids[1])
		gone(t, db, pids[:2], 3*time.Second)
	})
	t.Run("the app goes quiet", func(t *testing.T) {
		call := engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "holds()")}}
		g := openDebugFor(t, db, call, 2*time.Second)
		pids := g.pids()
		g.breakAt("holds():8")
		g.want(goOn, "breakpoint holds:8")
		for range 6 {
			time.Sleep(500 * time.Millisecond)
			if err := g.run.KeepAlive(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := g.variables(0); got != "n@3=0" {
			t.Errorf("a run that is kept alive shows %s", got)
		}
		gone(t, db, pids, 5*time.Second)
	})
	t.Run("the app goes quiet while it runs", func(t *testing.T) {
		call := engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "sleeps()")}}
		g := openDebugFor(t, db, call, 2*time.Second)
		pids := g.pids()
		if got := g.resume(goOn); !strings.HasPrefix(got, "lost") {
			t.Errorf("Resume = %s", got)
		}
		gone(t, db, pids, 5*time.Second)
	})
	for _, routine := range []string{"holds", "sleeps"} {
		t.Run("the network goes without a word under "+routine, func(t *testing.T) {
			u, err := neturl.Parse(url)
			if err != nil {
				t.Fatal(err)
			}
			mute := enginetest.NewMute(t, u.Host)
			defer mute.End()
			u.Host = mute.Address
			far := openDebugAs(t, u.String(), "", "", nil)
			g := openDebugFor(t, far, engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, routine+"()")}}, 3*time.Second)
			pids := g.pids()
			if routine == "holds" {
				g.breakAt("holds():8")
				g.want(goOn, "breakpoint holds:8")
			} else {
				go func() { _, _ = g.run.Resume(t.Context(), goOn) }()
				time.Sleep(time.Second)
			}
			mute.Fall()
			gone(t, db, pids, 7*time.Second)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if left := g.run.Stop(ctx); left == "" {
				t.Error("Stop says the sessions are gone, and could not ask")
			}
			g.cut = true
		})
	}
}

// TestDebugKilled kills the app itself, a child process, with a run paused and with one running.
func TestDebugKilled(t *testing.T) { eachDebugServer(t, testDebugKilled) }

const debugChild = "DBSELECT_TEST_DEBUG_CHILD"

func testDebugKilled(t *testing.T, url string) {
	db := debugEndsDB(t, url)
	hows := []string{"holds:8", "holds:11", "sleeps:0", "commits:5", "commits:6"}
	// Killed between two stops, wherever that is.
	for i := range 5 {
		hows = append(hows, fmt.Sprintf("loops:10 %d", i))
	}
	for i, how := range hows {
		t.Run(how, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run", "^TestDebugChild$", "-test.v")
			cmd.Env = append(os.Environ(), debugChild+"="+how, "DBSELECT_TEST_DEBUG_URL="+url)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var pids []uint32
			var port int
			for lines := bufio.NewScanner(out); lines.Scan(); {
				if rest, ok := strings.CutPrefix(lines.Text(), "pids "); ok {
					pids = make([]uint32, 3)
					if _, err := fmt.Sscan(rest, &pids[0], &pids[1], &pids[2], &port); err != nil {
						t.Fatal(err)
					}
					break
				}
			}
			if pids == nil {
				_ = cmd.Wait()
				t.Fatal("the child never said its sessions")
			}
			switch {
			case how == "sleeps:0":
				time.Sleep(time.Second)
			case strings.HasPrefix(how, "loops"):
				time.Sleep(time.Duration(300+i*37) * time.Millisecond)
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			gone(t, db, pids, 3*time.Second)
			// Between a stop and its mark the target's errno may be one that lets it list itself (plSession.markSQL).
			if !strings.HasPrefix(how, "loops") {
				unlisted(t, db, port)
			}
			if strings.HasPrefix(how, "commits") {
				if got := texts(t, db, "SELECT note FROM dbgtest.log"); len(got) > 0 {
					t.Errorf("the procedure went on and committed %q", got)
				}
			}
		})
	}
}

// TestDebugChild is the app that testDebugKilled kills.
func TestDebugChild(t *testing.T) {
	how := os.Getenv(debugChild)
	if how == "" {
		t.Skip("testDebugKilled runs it")
	}
	routine, line, _ := strings.Cut(how, ":")
	line, _, _ = strings.Cut(line, " ")
	db := &PostgreSQL{openDB(t, os.Getenv("DBSELECT_TEST_DEBUG_URL"))}
	call := engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, routine+"()")}, NoTransaction: routine == "commits"}
	g := openDebug(t, db, call)
	say := func() { fmt.Println("pids", g.pids()[0], g.pids()[1], g.pids()[2], g.run.(*plRun).s.port) }
	if line == "0" {
		say()
	} else if routine == "commits" {
		g.want(into, "start commits:5")
		if line == "6" {
			g.want(over, "step commits:6")
		}
	} else {
		g.breakAt(routine + "():" + line)
	}
	if routine != "commits" {
		t.Log(g.resume(goOn))
	}
	if line != "0" {
		say()
	}
	for routine == "loops" {
		g.resume([]dbselectv1.DebugStep{goOn, over}[rand.IntN(2)])
	}
	time.Sleep(time.Minute)
}

func TestDebugCommits(t *testing.T) { eachDebugServer(t, testDebugCommits) }

func testDebugCommits(t *testing.T, url string) {
	db := debugEndsDB(t, url)
	checked, err := db.CheckDebug(t.Context(), dbselectv1.DebugCall_builder{Routine: dbselectv1.DebugRoutineCall_builder{Schema: proto.String("dbgtest"), Id: proto.String("commits()")}.Build()}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if !checked.GetCommitsItself() {
		t.Error("CheckDebug does not say that the procedure commits itself")
	}
	g := openDebug(t, db, engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "commits()")}, NoTransaction: true})
	g.want(into, "start commits:5")
	g.want(over, "step commits:6")
	g.want(over, "step commits:7")
	if left := g.run.Stop(t.Context()); left != "" {
		t.Error(left)
	}
	if got := texts(t, db, "SELECT note FROM dbgtest.log ORDER BY id"); len(got) != 1 {
		t.Errorf("after one COMMIT and a stop the log holds %q", got)
	}

	// Its client is still there, so only the breakpoint under it keeps the procedure from its COMMIT until the guard comes.
	g = openDebug(t, db, engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "commits()")}, NoTransaction: true})
	g.want(into, "start commits:5")
	g.want(over, "step commits:6")
	pids := g.pids()
	enginetest.Exec(t, db, fmt.Sprintf("SELECT pg_terminate_backend(%d)", pids[1]))
	gone(t, db, pids[:2], 4*time.Second)
	if got := texts(t, db, "SELECT note FROM dbgtest.log ORDER BY id"); len(got) != 1 {
		t.Errorf("after its proxy was ended the procedure went on, and the log holds %q", got)
	}
	stop(t, g)
}

// TestDebugWrote is what a transaction does that gives it no id: it is asked about as any other write.
func TestDebugWrote(t *testing.T) { eachDebugServer(t, testDebugWrote) }

func testDebugWrote(t *testing.T, url string) {
	db := debugDB(t, url)
	if err := db.pool.QueryRow(t.Context(), "SELECT 1 FROM pg_available_extensions HAVING count(*) FILTER (WHERE name IN ('postgres_fdw', 'dblink')) = 2").Scan(new(int)); err != nil {
		t.Skip("the server has no postgres_fdw and dblink")
	}
	const itself = "host=/var/run/postgresql dbname=" + debugDatabase + " user=dbselect password=dbselect"
	enginetest.Exec(t, db, "CREATE EXTENSION postgres_fdw", "CREATE EXTENSION dblink",
		"CREATE SERVER itself FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host '/var/run/postgresql', dbname '"+debugDatabase+"')",
		"CREATE USER MAPPING FOR CURRENT_USER SERVER itself OPTIONS (user 'dbselect', password 'dbselect')",
		"CREATE FOREIGN TABLE dbgtest.far (id int, note text) SERVER itself OPTIONS (schema_name 'dbgtest', table_name 'log')",
		"CREATE FUNCTION dbgtest.faraway() RETURNS int LANGUAGE plpgsql AS $$ BEGIN INSERT INTO dbgtest.far VALUES (1, 'far'); RETURN 1; END $$",
		"CREATE FUNCTION dbgtest.reads_far() RETURNS int LANGUAGE plpgsql AS $$ BEGIN PERFORM 1 FROM dbgtest.far; RETURN 1; END $$",
		"CREATE FUNCTION dbgtest.notifies() RETURNS int LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_notify('jobs', 'go'); RETURN 1; END $$",
		"CREATE FUNCTION dbgtest.links() RETURNS int LANGUAGE plpgsql AS $$ BEGIN PERFORM dblink_exec('"+itself+"', $x$INSERT INTO dbgtest.log VALUES (2, 'link')$x$); RETURN 1; END $$")
	for id, want := range map[string]string{
		"faraway()": "returned wrote=true ", "reads_far()": "returned wrote=false ", "notifies()": "returned wrote=true ", "links()": "returned wrote=false " + plElsewhere,
	} {
		g := callDebug(t, db, id)
		g.want(goOn, want)
		if err := g.run.Finish(t.Context(), true); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	if got := texts(t, db, "SELECT note FROM dbgtest.log ORDER BY note"); !slices.Equal(got, []string{"far", "link"}) {
		t.Errorf("kept %q", got)
	}
}
