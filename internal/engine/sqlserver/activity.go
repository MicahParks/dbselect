package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// activitySQL is every session, with its statement's text, which needs VIEW SERVER PERFORMANCE STATE (VIEW
// SERVER STATE before 2022). Its first %s is the text and its second what reads it: withoutText leaves both out.
const activitySQL = `
SELECT CAST(s.session_id AS BIGINT), COALESCE(DB_NAME(s.database_id), ''), COALESCE(s.login_name, ''),
       COALESCE(s.program_name, ''), COALESCE(s.host_name, ''), s.is_user_process, COALESCE(r.status, ''),
       s.status, s.open_transaction_count, COALESCE(r.wait_type, ''), %s,
       s.login_time, r.start_time, s.last_request_end_time, SYSDATETIME(),
       CAST(COALESCE(r.blocking_session_id, 0) AS BIGINT)
FROM sys.dm_exec_sessions s
LEFT JOIN sys.dm_exec_requests r ON r.session_id = s.session_id
%s
ORDER BY s.session_id`

var (
	withText    = fmt.Sprintf(activitySQL, "COALESCE(t.text, '')", "OUTER APPLY sys.dm_exec_sql_text(r.sql_handle) t")
	withoutText = fmt.Sprintf(activitySQL, "''", "")
)

// Activity lists the server's sessions. A login that may not see the server's state sees only its own session,
// and no statement's text.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	out, err := d.activity(ctx, withText)
	var refused mssql.Error
	if errors.As(err, &refused) && (refused.Number == 297 || refused.Number == 300 || refused.Number == 371) {
		out, err = d.activity(ctx, withoutText)
	}
	return out, err
}

func (d *DB) activity(ctx context.Context, query string) (engine.Activity, error) {
	rows, err := d.db.QueryContext(ctx, query)
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.BackendActivity
	var read time.Time
	for rows.Next() {
		var a dbselectv1.BackendActivity
		var id int64
		var openTransactions int
		var database, login, program, host, request, status, wait, text string
		var user bool
		var loginTime time.Time
		var started, ended sql.NullTime
		var blocking int64
		err := rows.Scan(&id, &database, &login, &program, &host, &user, &request, &status, &openTransactions, &wait,
			&text, &loginTime, &started, &ended, &read, &blocking)
		if err != nil {
			return engine.Activity{}, fmt.Errorf("failed to scan activity: %w", err)
		}
		a.SetPid(id)
		a.SetDatabase(database)
		a.SetUsername(login)
		a.SetApplicationName(program)
		a.SetClientAddress(host)
		a.SetBackendType(status)
		a.SetQuery(text)
		a.SetBackendStartTime(timestamppb.New(loginTime))
		a.SetClient(user)
		a.SetIsSelf(program != "" && program == d.params.ApplicationName)
		switch {
		case !user:
			a.SetState(status)
		case request != "":
			a.SetState("active")
			a.SetWaitEvent(wait)
			if started.Valid {
				a.SetQueryStartTime(timestamppb.New(started.Time))
			}
		case status == "sleeping" && openTransactions > 0:
			a.SetState("idle in transaction")
		case status == "sleeping":
			a.SetState("idle")
		default:
			a.SetState(status)
		}
		// A blocking_session_id below zero is no session: an orphaned distributed transaction, a latch's owner.
		if blocking > 0 {
			a.SetBlockedBy(engine.Holders(id, []int64{blocking}))
		}
		if ended.Valid && request == "" {
			a.SetStateChangeTime(timestamppb.New(ended.Time))
		}
		out = append(out, &a)
	}
	if err := rows.Err(); err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	return engine.Activity{Backends: out, ReadTime: read}, nil
}

// ListsLockWaits: a request names the session it waits behind, blocking_session_id.
func (*DB) ListsLockWaits() {}

// Terminate ends a session with KILL, which needs ALTER ANY CONNECTION. SQL Server cannot cancel a session's
// statement and leave it connected.
func (d *DB) Terminate(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "KILL "+strconv.FormatInt(s.PID, 10))
	return err
}
