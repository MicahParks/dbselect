package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// plHoldsSQL is what the session $1 holds on the customer's tables and rows, and how many sessions wait for each. An
// index's locks are its table's, and the catalogs' are every session's.
const plHoldsSQL = `
WITH waiters AS MATERIALIZED (SELECT DISTINCT l.pid FROM pg_catalog.pg_locks l WHERE NOT l.granted),
blocked AS MATERIALIZED (SELECT w.pid FROM waiters w WHERE $1::int = ANY(pg_catalog.pg_blocking_pids(w.pid))),
held AS (
  SELECT l.locktype, l.mode, l.relation FROM pg_catalog.pg_locks l
  WHERE l.pid = $1 AND l.granted AND (l.database IS NULL OR l.database IN (0::oid, (SELECT d.oid FROM pg_catalog.pg_database d WHERE d.datname = pg_catalog.current_database())))
)
SELECT h.locktype, h.mode, COALESCE(n.nspname, ''), COALESCE(c.relname, ''),
       (SELECT pg_catalog.count(DISTINCT w.pid) FROM pg_catalog.pg_locks w JOIN blocked b ON b.pid = w.pid
        WHERE NOT w.granted AND CASE h.locktype WHEN 'relation' THEN w.locktype = 'relation' AND w.relation = h.relation
                                                WHEN 'advisory' THEN w.locktype = 'advisory' ELSE w.locktype IN ('transactionid', 'tuple') END)
FROM held h
LEFT JOIN pg_catalog.pg_class c ON c.oid = h.relation
LEFT JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE h.locktype IN ('advisory', 'transactionid')
   OR h.locktype = 'relation' AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname::text !~ '^pg_(toast|temp)'
GROUP BY h.locktype, h.mode, h.relation, n.nspname, c.relname
ORDER BY h.locktype = 'relation', n.nspname, c.relname, h.mode`

// plHeldUpSQL counts the sessions that wait for every other to notice a change, which a paused target does not.
const plHeldUpSQL = `SELECT pg_catalog.count(*) FROM pg_catalog.pg_stat_activity a WHERE pg_catalog.lower(a.wait_event) = 'procsignalbarrier'`

// plModes say in words what a session that holds a table in a mode has done to it, and what that keeps from others. Each
// goes on from the table's name.
var plModes = map[string]string{
	"AccessShareLock":          "was read: nobody can change or drop the table itself",
	"RowShareLock":             "has rows it locked: nobody can lock the whole table for themselves",
	"RowExclusiveLock":         "has rows it wrote: nobody can add an index the plain way, or change the table itself",
	"ShareUpdateExclusiveLock": "cannot be vacuumed, and nobody can change the table itself",
	"ShareLock":                "can be written by nobody else",
	"ShareRowExclusiveLock":    "can be written by nobody else",
	"ExclusiveLock":            "can only be read by others",
	"AccessExclusiveLock":      "can be read or written by nobody else",
}

// Holds asks by the pool, for the run's own sessions are taken while the call runs.
func (r *plRun) Holds(ctx context.Context) (*dbselectv1.GetDebugHoldsResponse, error) {
	rows, err := r.d.pool.Query(ctx, plHoldsSQL, r.s.pid)
	if err != nil {
		return nil, fmt.Errorf("failed to read the run's locks: %w", err)
	}
	out := &dbselectv1.GetDebugHoldsResponse{}
	locks, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*dbselectv1.DebugLock, error) {
		var kind, mode, schema, name string
		var waiting uint32
		if err := row.Scan(&kind, &mode, &schema, &name, &waiting); err != nil {
			return nil, err
		}
		lock := dbselectv1.DebugLock_builder{Schema: proto.String(schema), Name: proto.String(name), What: proto.String(plModes[mode]), Mode: proto.String(mode), Waiting: proto.Uint32(waiting)}.Build()
		switch kind {
		case "transactionid":
			lock.SetWhat("the rows it changed or locked: nobody else can change them")
			out.SetTransaction(true)
		case "advisory":
			lock.SetWhat("an advisory lock, which is the routine's own")
		}
		if mode != "AccessShareLock" {
			out.SetTransaction(true)
		}
		return lock, nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the run's locks: %w", err)
	}
	var heldUp uint32
	if err := r.d.pool.QueryRow(ctx, plHeldUpSQL).Scan(&heldUp); err != nil {
		return nil, fmt.Errorf("failed to read whom the run holds up: %w", err)
	}
	if heldUp > 0 {
		locks = append(locks, dbselectv1.DebugLock_builder{
			Schema: proto.String(""), Name: proto.String(""), Mode: proto.String("ProcSignalBarrier"), Waiting: proto.Uint32(heldUp),
			What: proto.String("the whole server: a statement such as DROP DATABASE waits until every session takes note, which a paused one does not"),
		}.Build())
	}
	out.SetLocks(locks)
	return out, nil
}
