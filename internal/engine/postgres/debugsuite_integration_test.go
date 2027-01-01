package postgres

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const debugSuiteSQL = `
CREATE EXTENSION pldbgapi;
CREATE SCHEMA dbgsuite;
CREATE TABLE dbgsuite.debugged (n int);
CREATE TABLE dbgsuite.lines (id int PRIMARY KEY);
INSERT INTO dbgsuite.lines VALUES (1);
CREATE FUNCTION dbgsuite.inner_f(x int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  twice int;
BEGIN
  twice := x * 2; -- twice
  RETURN twice;
END $$;
CREATE FUNCTION dbgsuite.work(n int) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  total int;
BEGIN
  -- blank
  total := n; -- first
  INSERT INTO dbgsuite.debugged VALUES (total); -- write
  total := dbgsuite.inner_f(total); -- call
  RAISE NOTICE 'total %', total; -- after
  RETURN total;
END $$;
CREATE FUNCTION dbgsuite.spins() RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  i int := 0;
BEGIN
  INSERT INTO dbgsuite.debugged VALUES (1);
  WHILE clock_timestamp() < now() + interval '5 minutes' LOOP
    i := i + 1; -- again
  END LOOP;
  RETURN i;
END $$;
CREATE FUNCTION dbgsuite.waits() RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO dbgsuite.debugged VALUES (1);
  UPDATE dbgsuite.lines SET id = 1 WHERE id = 1;
  RETURN 1;
END $$;
CREATE FUNCTION dbgsuite.raises() RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO dbgsuite.debugged VALUES (1);
  RAISE EXCEPTION 'on purpose'; -- boom
END $$;
`

func suiteCall(id string, values ...string) *dbselectv1.DebugCall {
	call := dbselectv1.DebugRoutineCall_builder{Schema: proto.String("dbgsuite"), Id: proto.String(id)}
	for i, v := range values {
		call.Values = append(call.Values, dbselectv1.ArgumentValue_builder{Index: proto.Uint32(uint32(i)), Value: dbselectv1.Cell_builder{Text: proto.String(v)}.Build()}.Build())
	}
	return dbselectv1.DebugCall_builder{Routine: call.Build()}.Build()
}

func suiteUnit(id string) *dbselectv1.DebugUnit {
	return dbselectv1.DebugUnit_builder{
		Kind: dbselectv1.DebugUnitKind_DEBUG_UNIT_KIND_ROUTINE.Enum(), Schema: proto.String("dbgsuite"), Id: proto.String(id),
		Part: dbselectv1.RoutinePart_ROUTINE_PART_SOURCE.Enum(),
	}.Build()
}

// debugSuite is the shared suite's database. debugged is the one that debugs, and admin another way to its server.
func debugSuite(t *testing.T, debugged, admin *PostgreSQL) enginetest.Debugging {
	t.Helper()
	if !enginetest.DebugsAgain() {
		enginetest.Exec(t, admin, debugSuiteSQL)
	}
	left := func(t *testing.T) []string {
		t.Helper()
		// The three sessions of a run say what they are after the app's own name.
		return texts(t, admin, `
SELECT a.application_name || ' ' || COALESCE(a.state, '') || ' ' || COALESCE(a.wait_event, '') FROM pg_stat_activity a
WHERE a.datname = current_database() AND a.application_name LIKE 'dbselect/suite debug%'
UNION ALL
SELECT 'lock ' || l.locktype || ' ' || l.mode FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
WHERE a.datname = current_database() AND a.application_name LIKE 'dbselect/suite debugged%' AND l.locktype IN ('relation', 'transactionid', 'tuple')`)
	}
	return enginetest.Debugging{
		DB:    debugged,
		Call:  suiteCall("work(integer)", "21"),
		Unit:  suiteUnit("work(integer)"),
		Inner: suiteUnit("inner_f(integer)"),
		N:     "n@0", Total: "total@3", X: "x@0",
		Rows:  func(t *testing.T) int { return len(texts(t, admin, "SELECT n::text FROM dbgsuite.debugged")) },
		Clear: func(t *testing.T) { enginetest.Exec(t, admin, "DELETE FROM dbgsuite.debugged") },
		Left:  left,
		Locks: func(t *testing.T) []string {
			return slices.DeleteFunc(left(t), func(what string) bool { return !strings.HasPrefix(what, "lock") })
		},
		Spins: suiteCall("spins()"),
		Spun:  suiteUnit("spins()"),
		Waits: suiteCall("waits()"),
		Lock: func(t *testing.T) func() {
			tx, err := admin.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(t.Context(), "SELECT FROM dbgsuite.lines WHERE id = 1 FOR UPDATE"); err != nil {
				t.Fatal(err)
			}
			return func() { _ = tx.Rollback(t.Context()) }
		},
		Raises: suiteCall("raises()"),
		Raised: suiteUnit("raises()"),
	}
}

func suiteName(p *engine.Params) { p.ApplicationName = "dbselect/suite" }

func TestDebugSuite(t *testing.T) {
	eachDebugServer(t, func(t *testing.T, address string) {
		enginetest.Debug(t, debugSuite(t, openDebugAs(t, address, "", "", suiteName), openDebugAs(t, address, "", "", nil)))
	})
}

// TestDebugDeaf is a network that is lost and says so to neither end.
func TestDebugDeaf(t *testing.T) { throughMute(t, enginetest.DebugDeaf) }

func TestDebugUnanswered(t *testing.T) { throughMute(t, enginetest.DebugUnanswered) }

func throughMute(t *testing.T, test func(t *testing.T, d enginetest.Debugging, mute *enginetest.Mute)) {
	eachDebugServer(t, func(t *testing.T, address string) {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		mute := enginetest.NewMute(t, u.Host)
		u.Host = mute.Address
		test(t, debugSuite(t, openDebugAs(t, fmt.Sprint(u), "", "", suiteName), openDebugAs(t, address, "", "", nil)), mute)
	})
}
