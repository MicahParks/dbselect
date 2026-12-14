package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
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
	_ = rows.Close()
	waits, err := d.lockWaits(ctx, slices.ContainsFunc(out, waitsOnMetadata))
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read lock waits: %w", err)
	}
	for _, a := range out {
		a.SetBlockedBy(engine.Holders(a.GetPid(), waits[a.GetPid()]))
	}
	return engine.Activity{Backends: out, ReadTime: read}, nil
}

// Each lock wait statement lists a waiting thread's id and the id of a thread it waits for.
const (
	// rowWaitsSQL is MySQL's InnoDB lock waits.
	rowWaitsSQL = `
SELECT w.PROCESSLIST_ID, h.PROCESSLIST_ID
FROM performance_schema.data_lock_waits l
JOIN performance_schema.threads w ON w.THREAD_ID = l.REQUESTING_THREAD_ID
JOIN performance_schema.threads h ON h.THREAD_ID = l.BLOCKING_THREAD_ID`

	// mariadbRowWaitsSQL is MariaDB's, which needs PROCESS.
	mariadbRowWaitsSQL = `
SELECT w.trx_mysql_thread_id, h.trx_mysql_thread_id
FROM information_schema.INNODB_LOCK_WAITS l
JOIN information_schema.INNODB_TRX w ON w.trx_id = l.requesting_trx_id
JOIN information_schema.INNODB_TRX h ON h.trx_id = l.blocking_trx_id`

	// metadataWaitsSQL is a pending metadata lock against the locks other threads hold on its object, as MySQL's
	// sys.schema_table_lock_waits pairs them. MariaDB fills the table only with its performance schema on.
	metadataWaitsSQL = `
SELECT w.PROCESSLIST_ID, h.PROCESSLIST_ID
FROM performance_schema.metadata_locks p
JOIN performance_schema.metadata_locks g ON g.OBJECT_TYPE = p.OBJECT_TYPE AND g.OBJECT_SCHEMA <=> p.OBJECT_SCHEMA
     AND g.OBJECT_NAME <=> p.OBJECT_NAME AND g.LOCK_STATUS = 'GRANTED' AND g.OWNER_THREAD_ID <> p.OWNER_THREAD_ID
JOIN performance_schema.threads w ON w.THREAD_ID = p.OWNER_THREAD_ID
JOIN performance_schema.threads h ON h.THREAD_ID = g.OWNER_THREAD_ID
WHERE p.LOCK_STATUS = 'PENDING'`

	// mariadbUpgradeWaitsSQL is MariaDB's metadata_lock_info plugin, which lists the locks held and no pending
	// one: a thread waiting for a table's metadata lock while it holds one of the locks a schema change upgrades
	// is waiting for every other holder of that table's.
	mariadbUpgradeWaitsSQL = `
SELECT w.THREAD_ID, h.THREAD_ID
FROM information_schema.METADATA_LOCK_INFO w
JOIN information_schema.PROCESSLIST p ON p.ID = w.THREAD_ID AND p.STATE = 'Waiting for table metadata lock'
JOIN information_schema.METADATA_LOCK_INFO h ON h.LOCK_TYPE = w.LOCK_TYPE AND h.TABLE_SCHEMA = w.TABLE_SCHEMA
     AND h.TABLE_NAME = w.TABLE_NAME AND h.THREAD_ID <> w.THREAD_ID
WHERE w.LOCK_TYPE = 'Table metadata lock'
  AND w.LOCK_MODE IN ('MDL_SHARED_UPGRADABLE', 'MDL_SHARED_NO_WRITE', 'MDL_SHARED_NO_READ_WRITE')`
)

// ListsLockWaits: a thread's lock waits are read from the tables the login may read, and are none where it may
// read none.
func (*DB) ListsLockWaits() {}

// waitsOnMetadata is a thread whose state says it waits for a metadata lock: "Waiting for table metadata lock",
// and the like for a schema, a routine, the global read lock.
func waitsOnMetadata(a *dbselectv1.BackendActivity) bool {
	return strings.HasPrefix(a.GetWaitEvent(), "Waiting for ") && strings.HasSuffix(a.GetWaitEvent(), " lock")
}

// lockWaits is each waiting thread's holders by its id. A statement the server refuses adds none: a login
// without the privilege, a table the server lacks, a plugin not loaded.
func (d *DB) lockWaits(ctx context.Context, metadata bool) (map[int64][]int64, error) {
	mariadb := d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB
	statements := []string{rowWaitsSQL}
	if mariadb {
		statements = []string{mariadbRowWaitsSQL}
	}
	if metadata {
		statements = append(statements, metadataWaitsSQL)
		if mariadb {
			statements = append(statements, mariadbUpgradeWaitsSQL)
		}
	}
	waits := make(map[int64][]int64)
	for _, statement := range statements {
		var refused *mysql.MySQLError
		if err := d.pairs(ctx, statement, waits); err != nil && !errors.As(err, &refused) {
			return nil, err
		}
	}
	return waits, nil
}

func (d *DB) pairs(ctx context.Context, statement string, waits map[int64][]int64) error {
	rows, err := d.db.QueryContext(ctx, statement)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var waiter, holder sql.NullInt64
		if err := rows.Scan(&waiter, &holder); err != nil {
			return err
		}
		if waiter.Valid && holder.Valid {
			waits[waiter.Int64] = append(waits[waiter.Int64], holder.Int64)
		}
	}
	return rows.Err()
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
