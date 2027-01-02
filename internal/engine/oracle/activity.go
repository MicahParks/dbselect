package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// activitySQL is every session the login may see in V$SESSION, with its statement's text from V$SQL. A DATE is
// the server's local time: FROM_TZ gives it the server's offset, so it is an instant. LAST_CALL_ET is the seconds
// since the session's state changed, which for an active one is its call's start. BLOCKING_SESSION is a SID of
// BLOCKING_INSTANCE, and V$SESSION lists this instance's sessions alone, so another instance's is left out.
const activitySQL = `
SELECT s.sid, s.serial#, NVL((SELECT c.name FROM sys.v_$containers c WHERE c.con_id = s.con_id), SYS_CONTEXT('USERENV', 'CON_NAME')),
       s.username, s.program, s.machine, s.type, s.status, s.event, s.wait_class,
       (SELECT q.sql_text FROM sys.v_$sql q WHERE q.sql_id = s.sql_id AND q.child_number = s.sql_child_number),
       FROM_TZ(CAST(s.logon_time AS TIMESTAMP), TO_CHAR(SYSTIMESTAMP, 'TZH:TZM')), s.last_call_et, CASE WHEN s.taddr IS NOT NULL THEN 1 ELSE 0 END,
       CASE WHEN s.blocking_session_status = 'VALID' AND s.blocking_instance = USERENV('INSTANCE') THEN s.blocking_session ELSE 0 END
FROM sys.v_$session s
ORDER BY s.sid`

// ownSQL is the login's own session, for a login without V$SESSION: the one the pool asked on.
const ownSQL = `
SELECT TO_NUMBER(SYS_CONTEXT('USERENV', 'SID')), SYS_CONTEXT('USERENV', 'CON_NAME'), USER,
       SYS_CONTEXT('USERENV', 'HOST')
FROM sys.dual`

// Activity lists the server's sessions. A login without V$SESSION sees only its own.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	out, err := d.activity(ctx)
	var refused *network.OracleError
	if errors.As(err, &refused) && refused.ErrCode == 942 {
		own, err := d.own(ctx)
		return engine.Activity{Backends: own}, err
	}
	return out, err
}

func (d *DB) activity(ctx context.Context) (engine.Activity, error) {
	rows, err := d.db.QueryContext(ctx, activitySQL)
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.BackendActivity
	now := time.Now()
	for rows.Next() {
		var a dbselectv1.BackendActivity
		var sid, serial, idle, blocking int64
		var inTransaction int
		var database, sessionType, status string
		var user, program, machine, event, waitClass, text sql.NullString
		var logon sql.NullTime
		err := rows.Scan(&sid, &serial, &database, &user, &program, &machine, &sessionType, &status, &event, &waitClass,
			&text, &logon, &idle, &inTransaction, &blocking)
		if err != nil {
			return engine.Activity{}, fmt.Errorf("failed to scan activity: %w", err)
		}
		client := sessionType == "USER"
		a.SetPid(sid)
		a.SetSerial(serial)
		a.SetDatabase(database)
		a.SetUsername(user.String)
		a.SetApplicationName(program.String)
		a.SetClientAddress(machine.String)
		a.SetBackendType(sessionType)
		a.SetQuery(text.String)
		a.SetClient(client)
		a.SetIsSelf(program.String != "" && program.String == d.params.ApplicationName)
		a.SetBlockedBy(engine.Holders(sid, []int64{blocking}))
		if logon.Valid {
			a.SetBackendStartTime(timestamppb.New(logon.Time))
		}
		changed := timestamppb.New(now.Add(-time.Duration(idle) * time.Second))
		a.SetStateChangeTime(changed)
		switch {
		case !client:
			a.SetState(status)
		case status == "ACTIVE":
			a.SetState("active")
			a.SetWaitEventType(waitClass.String)
			a.SetWaitEvent(event.String)
			a.SetQueryStartTime(changed)
		case status == "INACTIVE" && inTransaction == 1:
			a.SetState("idle in transaction")
		case status == "INACTIVE":
			a.SetState("idle")
		default:
			a.SetState(status)
		}
		out = append(out, &a)
	}
	if err := rows.Err(); err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	return engine.Activity{Backends: out, ReadTime: now}, nil
}

func (d *DB) own(ctx context.Context) ([]*dbselectv1.BackendActivity, error) {
	var a dbselectv1.BackendActivity
	var sid int64
	var database, user string
	var host sql.NullString
	if err := d.db.QueryRowContext(ctx, ownSQL).Scan(&sid, &database, &user, &host); err != nil {
		return nil, fmt.Errorf("failed to read activity: %w", err)
	}
	a.SetPid(sid)
	a.SetDatabase(database)
	a.SetUsername(user)
	a.SetApplicationName(d.params.ApplicationName)
	a.SetClientAddress(host.String)
	a.SetBackendType("USER")
	a.SetState("active")
	a.SetClient(true)
	a.SetIsSelf(true)
	return []*dbselectv1.BackendActivity{&a}, nil
}

// session is the 'sid,serial#' ALTER SYSTEM names a session by: the serial keeps a SID that a later session took
// from being ended for this one.
func session(s engine.Session) string {
	return "'" + strconv.FormatInt(s.PID, 10) + "," + strconv.FormatInt(s.Serial, 10) + "'"
}

// ListsLockWaits: V$SESSION names the session a waiting one waits for, BLOCKING_SESSION.
func (*DB) ListsLockWaits() {}

// Terminate ends a session, which needs ALTER SYSTEM. ORA-00031 is a session marked to end once its call returns,
// which it then does.
func (d *DB) Terminate(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "ALTER SYSTEM KILL SESSION "+session(s)+" IMMEDIATE")
	var refused *network.OracleError
	if errors.As(err, &refused) && refused.ErrCode == 31 {
		return nil
	}
	return err
}

// CancelQuery stops a session's statement and leaves it connected, which needs ALTER SYSTEM.
func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "ALTER SYSTEM CANCEL SQL "+session(s))
	return err
}
