package firebird

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// activitySQL is every attachment to the database with its running statement, from a snapshot MON$ takes for
// the transaction that reads it: a login without MONITOR_ANY_ATTACHMENT sees its own alone. Firebird's own,
// the garbage collector and the cache writer, carry a system flag.
const activitySQL = `
SELECT a.MON$ATTACHMENT_ID, COALESCE(TRIM(a.MON$USER), ''), COALESCE(a.MON$REMOTE_PROCESS, ''),
       COALESCE(a.MON$REMOTE_ADDRESS, ''), COALESCE(a.MON$SYSTEM_FLAG, 0), a.MON$TIMESTAMP,
       COALESCE(s.MON$SQL_TEXT, ''), s.MON$TIMESTAMP, COALESCE(a.MON$ATTACHMENT_NAME, ''), CURRENT_TIMESTAMP
FROM MON$ATTACHMENTS a
LEFT JOIN MON$STATEMENTS s ON s.MON$ATTACHMENT_ID = a.MON$ATTACHMENT_ID AND s.MON$STATE = 1
ORDER BY a.MON$ATTACHMENT_ID, s.MON$TIMESTAMP`

// Activity lists the attachments. An attachment is active while one of its statements runs, its earliest shown.
// Every attachment holds a transaction, so none is shown idle in one.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	rows, err := d.db.QueryContext(ctx, activitySQL)
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.BackendActivity
	var read time.Time
	for rows.Next() {
		var id int64
		var user, process, address, text, database string
		var systemFlag int
		var connected time.Time
		var started sql.NullTime
		if err := rows.Scan(&id, &user, &process, &address, &systemFlag, &connected, &text, &started, &database, &read); err != nil {
			return engine.Activity{}, fmt.Errorf("failed to scan activity: %w", err)
		}
		if n := len(out); n > 0 && out[n-1].GetPid() == id {
			continue
		}
		var a dbselectv1.BackendActivity
		a.SetPid(id)
		a.SetDatabase(database)
		a.SetUsername(user)
		if process != "" {
			a.SetApplicationName(filepath.Base(process))
		}
		a.SetClientAddress(address)
		a.SetBackendStartTime(timestamppb.New(connected))
		a.SetClient(systemFlag == 0)
		a.SetIsSelf(d.open.Has(id))
		switch {
		case systemFlag != 0:
			a.SetBackendType(user)
			a.SetState(user)
		case started.Valid:
			a.SetBackendType("attachment")
			a.SetState("active")
			a.SetQuery(text)
			a.SetQueryStartTime(timestamppb.New(started.Time))
		default:
			a.SetBackendType("attachment")
			a.SetState("idle")
		}
		out = append(out, &a)
	}
	if err := rows.Err(); err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	return engine.Activity{Backends: out, ReadTime: read}, nil
}

// CancelQuery cancels the attachment's running statements, Firebird's delete from MON$STATEMENTS, and leaves it
// attached.
func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "DELETE FROM MON$STATEMENTS WHERE MON$ATTACHMENT_ID = ? AND MON$STATE = 1", s.PID)
	return err
}

// Terminate ends the attachment, Firebird's delete from MON$ATTACHMENTS, which rolls back its transactions.
func (d *DB) Terminate(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "DELETE FROM MON$ATTACHMENTS WHERE MON$ATTACHMENT_ID = ?", s.PID)
	return err
}
