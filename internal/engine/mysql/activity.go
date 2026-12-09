package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Activity is the server's threads: a login without PROCESS sees only its own account's. MariaDB adds a column
// after the eight both servers have.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	rows, err := d.db.QueryContext(ctx, "SHOW FULL PROCESSLIST")
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	read := time.Now()
	var out []*dbselectv1.BackendActivity
	for rows.Next() {
		var id, seconds sql.NullInt64
		var user, host, database, command, state, info sql.NullString
		dest := []any{&id, &user, &host, &database, &command, &seconds, &state, &info}
		for range len(columns) - len(dest) {
			dest = append(dest, new(sql.RawBytes))
		}
		if err := rows.Scan(dest...); err != nil {
			return engine.Activity{}, fmt.Errorf("failed to scan activity: %w", err)
		}
		out = append(out, thread(id.Int64, user.String, host.String, database.String, command.String,
			state.String, info.String, read.Add(-time.Duration(seconds.Int64)*time.Second), d.open.Has(id.Int64)))
	}
	if err := rows.Err(); err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	return engine.Activity{Backends: out, ReadTime: read}, nil
}

// thread is one row of the process list. A client's thread is idle while its command is Sleep and active
// otherwise; since is when its command, or its sleep, began.
func thread(id int64, user, host, database, command, state, info string, since time.Time, self bool) *dbselectv1.BackendActivity {
	var a dbselectv1.BackendActivity
	a.SetPid(id)
	a.SetUsername(user)
	a.SetClientAddress(host)
	a.SetDatabase(database)
	a.SetBackendType(command)
	a.SetQuery(info)
	a.SetIsSelf(self)
	client := command != "Daemon" && !strings.HasPrefix(command, "Binlog Dump") &&
		user != "system user" && user != "event_scheduler"
	a.SetClient(client)
	switch {
	case !client:
		a.SetState(strings.ToLower(command))
	case command == "Sleep":
		a.SetState("idle")
		a.SetStateChangeTime(timestamppb.New(since))
	case command == "Killed":
		a.SetState("killed")
	default:
		a.SetState("active")
		a.SetWaitEvent(state)
		a.SetQueryStartTime(timestamppb.New(since))
	}
	return &a
}

func (d *DB) Terminate(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "KILL CONNECTION "+strconv.FormatInt(s.PID, 10))
	return err
}

func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	_, err := d.db.ExecContext(ctx, "KILL QUERY "+strconv.FormatInt(s.PID, 10))
	return err
}
