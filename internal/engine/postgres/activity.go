package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const activitySQL = `
SELECT pid::int8, COALESCE(datname, ''), COALESCE(usename, ''), application_name, COALESCE(client_addr::text, ''),
       COALESCE(backend_type, ''), COALESCE(state, ''), COALESCE(wait_event_type, ''), COALESCE(wait_event, ''), COALESCE(query, ''),
       backend_start, query_start, state_change, pg_catalog.now(),
       CASE WHEN wait_event_type = 'Lock' THEN pg_catalog.pg_blocking_pids(pid)::int8[] ELSE '{}' END
FROM pg_catalog.pg_stat_activity
ORDER BY backend_start`

// ListsLockWaits: pg_blocking_pids names the sessions a waiting one waits for, asked only of a session waiting
// for a lock, since each call holds the lock manager.
func (*PostgreSQL) ListsLockWaits() {}

func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	if d.cockroach {
		return d.cockroachActivity(ctx)
	}
	rows, err := d.pool.Query(ctx, activitySQL)
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.BackendActivity
	var read time.Time
	for rows.Next() {
		var a dbselectv1.BackendActivity
		var pid int64
		var database, username, appName, client, backendType, state, waitType, wait, query string
		var backendStart, queryStart, stateChange *time.Time
		var blocking []int64
		err := rows.Scan(&pid, &database, &username, &appName, &client, &backendType, &state, &waitType, &wait, &query,
			&backendStart, &queryStart, &stateChange, &read, &blocking)
		if err != nil {
			return engine.Activity{}, fmt.Errorf("failed to scan activity: %w", err)
		}
		a.SetPid(pid)
		a.SetDatabase(database)
		a.SetUsername(username)
		a.SetApplicationName(appName)
		a.SetClientAddress(client)
		a.SetBackendType(backendType)
		a.SetState(state)
		a.SetWaitEventType(waitType)
		a.SetWaitEvent(wait)
		a.SetQuery(query)
		if backendStart != nil {
			a.SetBackendStartTime(timestamppb.New(*backendStart))
		}
		if queryStart != nil {
			a.SetQueryStartTime(timestamppb.New(*queryStart))
		}
		if stateChange != nil {
			a.SetStateChangeTime(timestamppb.New(*stateChange))
		}
		a.SetIsSelf(appName != "" && appName == d.params.ApplicationName)
		a.SetClient(backendType == "client backend")
		a.SetBlockedBy(engine.Holders(pid, blocking))
		out = append(out, &a)
	}
	if err := rows.Err(); err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	return engine.Activity{Backends: out, ReadTime: read}, nil
}

func (d *DB) Terminate(ctx context.Context, s engine.Session) error {
	if d.cockroach {
		return d.cockroachCancel(ctx, s, true)
	}
	return d.signal(ctx, "pg_terminate_backend", s)
}

func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	if d.cockroach {
		return d.cockroachCancel(ctx, s, false)
	}
	return d.signal(ctx, "pg_cancel_backend", s)
}

// signal sends a backend fn, unless its state changed since it was listed: a pooler's server connection serves
// whichever client's transaction it lends it next.
func (d *DB) signal(ctx context.Context, fn string, s engine.Session) error {
	sql := "SELECT pg_catalog." + fn + "($1::int4)"
	args := []any{s.PID}
	if !s.StateChange.IsZero() {
		sql += " FROM pg_catalog.pg_stat_activity WHERE pid = $1::int4 AND state_change IS NOT DISTINCT FROM $2::timestamptz"
		args = append(args, s.StateChange)
	}
	var ok bool
	err := d.pool.QueryRow(ctx, sql, args...).Scan(&ok)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return engine.ErrSessionChanged
	case err != nil:
		return err
	case !ok:
		return fmt.Errorf("backend %d was not signalled; it may have already exited", s.PID)
	}
	return nil
}
