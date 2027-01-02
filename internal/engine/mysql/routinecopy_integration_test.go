package mysql

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// cutAt is the way to the server at raw that ends for good before the first message that holds marker, as it does for an
// app that is killed there.
func cutAt(t *testing.T, raw, marker string) (way string, cut <-chan struct{}) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	done := make(chan struct{})
	end := sync.OnceFunc(func() {
		_ = listener.Close()
		close(done)
	})
	address := u.Host
	pass := func(client net.Conn) {
		defer func() { _ = client.Close() }()
		server, err := net.Dial("tcp", address)
		if err != nil {
			return
		}
		defer func() { _ = server.Close() }()
		go func() {
			_, _ = io.Copy(client, server)
			_ = client.Close()
		}()
		buf := make([]byte, 64<<10)
		for {
			n, err := client.Read(buf)
			if bytes.Contains(buf[:n], []byte(marker)) {
				end()
				return
			}
			if _, wrote := server.Write(buf[:n]); wrote != nil || err != nil {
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
			go pass(client)
		}
	}()
	u.Host = listener.Addr().String()
	// Over TLS the message can't be told.
	u.RawQuery = "tls=disabled"
	return u.String(), done
}

// TestRoutineCutOff ends the app after the new source is made and before its grants are sent, which go by themselves
// after a source whose end the server keeps.
func TestRoutineCutOff(t *testing.T) {
	const schema = "dbselect_cut_routine"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				t.Skip("MariaDB drops nothing")
			}
			if os.Getenv(server.env) == "" {
				t.Skipf("%s is not set", server.env)
			}
			root := asRoot(t, server.env)
			db := enginetest.OpenURL(t, Driver{}, root)
			pool := db.(*MySQL)
			one, two := "'dbselect_cut_1'@'%'", "'dbselect_cut_2'@'%'"
			drop := []string{"DROP DATABASE IF EXISTS " + schema, "DROP USER IF EXISTS " + one + ", " + two}
			enginetest.Exec(t, db, drop...)
			t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
			target := "PROCEDURE `" + schema + "`.`kept`"
			enginetest.Exec(t, db,
				"CREATE DATABASE "+schema,
				"CREATE USER "+one+" IDENTIFIED BY 'dbselect', "+two+" IDENTIFIED BY 'dbselect'",
				"CREATE PROCEDURE "+schema+".kept(a INT) COMMENT 'its own' SELECT a + 1 AS n",
				"GRANT EXECUTE ON "+target+" TO "+one,
				"GRANT EXECUTE, ALTER ROUTINE ON "+target+" TO "+two+" WITH GRANT OPTION",
			)
			planned := func(t *testing.T, of engine.DB, old, new string) engine.RoutinePlan {
				t.Helper()
				alterer := of.(engine.RoutineAlterer)
				routine, err := alterer.Routine(t.Context(), schema, "PROCEDURE kept")
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(routine.GetSource(), old) {
					t.Fatalf("%q is not in %s", old, routine.GetSource())
				}
				plan, err := alterer.PlanRoutine(t.Context(), routine, routineSource, strings.Replace(routine.GetSource(), old, new, 1))
				if err != nil {
					t.Fatal(err)
				}
				return plan
			}
			copies := func(t *testing.T) []leftCopy {
				t.Helper()
				left, err := pool.leftCopies(t.Context(), schema, "PROCEDURE")
				if err != nil {
					t.Fatal(err)
				}
				return left
			}

			grants := []string{"GRANT EXECUTE ON " + target + " TO " + one, "GRANT EXECUTE, ALTER ROUTINE ON " + target + " TO " + two + " WITH GRANT OPTION"}
			way, cut := cutAt(t, root, grants[0])
			killed := enginetest.OpenURL(t, Driver{}, way)
			plan := planned(t, killed, "a + 1", "a + 2")
			if !slices.Equal(plan.Warnings, []string{droppedWithGrants}) {
				t.Errorf("the preview says %q", plan.Warnings)
			}
			ended := make(chan error, 1)
			go func() { ended <- killed.(*MySQL).ApplyRoutine(t.Context(), plan) }()
			select {
			case <-cut:
			case err := <-ended:
				t.Fatalf("the grants were never sent: %v", err)
			}

			held, _, err := pool.routineGrants(t.Context(), schema, "kept", "PROCEDURE")
			if err != nil {
				t.Fatal(err)
			}
			if len(held) != 0 {
				t.Fatalf("the change was not cut off where it has to be: %v", held)
			}
			left := copies(t)
			if len(left) != 1 || left[0].old {
				t.Fatalf("the copies left are %v", left)
			}
			for _, want := range []string{"copy of " + target + ", ", "Routine_name = '" + left[0].name + "'", "DROP PROCEDURE IF EXISTS `" + schema + "`.`" + left[0].name + "`"} {
				if !strings.Contains(left[0].comment, want) {
					t.Errorf("%q is not in the copy's comment: %s", want, left[0].comment)
				}
			}
			if strings.Contains(left[0].comment, "dbselect_cut_1") {
				t.Errorf("the copy's comment names an account: %s", left[0].comment)
			}

			said := planned(t, db, "a + 2", "a + 3")
			if len(said.Warnings) != 1 {
				t.Fatalf("the next change says %q", said.Warnings)
			}
			for _, want := range append([]string{left[0].name}, grants...) {
				if !strings.Contains(said.Warnings[0], want) {
					t.Errorf("%q is not in %q", want, said.Warnings[0])
				}
			}
			// A change made all the same leaves the copy, and says so again.
			if err := pool.ApplyRoutine(t.Context(), said); err != nil {
				t.Fatal(err)
			}
			if now := copies(t); len(now) != 1 || now[0].name != left[0].name {
				t.Errorf("the next change left the copies %v", now)
			}
			enginetest.Exec(t, db, grants...)
			if said := planned(t, db, "a + 3", "a + 4"); !slices.Equal(said.Warnings, []string{droppedWithGrants}) {
				t.Errorf("with its grants back, the next change says %q", said.Warnings)
			}
		})
	}
}

// TestRoutineCopiesCleared changes a routine beside copies of an hour ago: it drops those that hold nothing.
func TestRoutineCopiesCleared(t *testing.T) {
	const schema = "dbselect_old_copies"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				t.Skip("MariaDB drops nothing")
			}
			db := enginetest.OpenURL(t, Driver{}, asRoot(t, server.env))
			one, two := "'dbselect_old_1'@'%'", "'dbselect_old_2'@'%'"
			drop := []string{"DROP DATABASE IF EXISTS " + schema, "DROP USER IF EXISTS " + one + ", " + two}
			enginetest.Exec(t, db, drop...)
			t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
			target := "FUNCTION `" + schema + "`.`kept`"
			noted := func(target string) string { return literal(noteOn(target, "x", "DROP x")) }
			function := func(name, comment string) string {
				return "CREATE FUNCTION " + schema + "." + name + "() RETURNS INT DETERMINISTIC COMMENT " + comment + " RETURN 1"
			}
			enginetest.Exec(t, db,
				"CREATE DATABASE "+schema,
				"CREATE USER "+one+" IDENTIFIED BY 'dbselect', "+two+" IDENTIFIED BY 'dbselect'",
				"SET SESSION timestamp = UNIX_TIMESTAMP() - 7200",
				function("kept", "''"),
				function("dbselect_try_00000001", "'its own'"),
				function("dbselect_try_00000002", noted(target)),
				function("dbselect_try_00000003", noted(target)),
				function("dbselect_try_00000004", noted("FUNCTION `"+schema+"`.`other`")),
				function("dbselect_try_mine", "''"),
				"SET SESSION timestamp = DEFAULT",
				function("dbselect_try_00000005", "'its own'"),
				"GRANT EXECUTE ON FUNCTION "+schema+".kept TO "+one,
				"GRANT EXECUTE ON FUNCTION "+schema+".dbselect_try_00000002 TO "+one,
				"GRANT EXECUTE ON FUNCTION "+schema+".dbselect_try_00000003 TO "+two,
			)
			plan, err := enginetest.SaveRoutine(t, db, schema, "FUNCTION kept", routineSource, func(s string) string { return strings.Replace(s, "RETURN 1", "RETURN 2", 1) })
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Warnings) != 2 || !strings.Contains(plan.Warnings[1], "dbselect_try_00000003, has these, which the routine lacks: GRANT EXECUTE ON "+target+" TO "+two+".") {
				t.Errorf("the preview says %q", plan.Warnings)
			}
			got := enginetest.Answer(t, db, fmt.Sprintf("SELECT GROUP_CONCAT(ROUTINE_NAME ORDER BY ROUTINE_NAME) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = '%s'", schema))
			if want := "dbselect_try_00000003,dbselect_try_00000004,dbselect_try_00000005,dbselect_try_mine,kept"; got != want {
				t.Errorf("the functions are %s, want %s", got, want)
			}
		})
	}
}
