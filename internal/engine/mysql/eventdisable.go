package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// eventPatience is how late the scheduler may write an event's state back before it counts as not having to.
const eventPatience = 10 * time.Second

// heldEventSQL is one event with what its disable is judged by: when it last ran and was altered, when the server
// started, and now, each on the event's own clock and in UTC.
const heldEventSQL = `
SELECT DEFINER, STATUS, CHARACTER_SET_CLIENT, COLLATION_CONNECTION,
       DATE_FORMAT(EXECUTE_AT, ` + clockFormat + `), INTERVAL_VALUE, INTERVAL_FIELD,
       DATE_FORMAT(STARTS, ` + clockFormat + `), DATE_FORMAT(ENDS, ` + clockFormat + `),
       DATE_FORMAT(LAST_EXECUTED, ` + clockFormat + `), DATE_FORMAT(CONVERT_TZ(LAST_EXECUTED, TIME_ZONE, '+00:00'), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(CONVERT_TZ(LAST_ALTERED, @@SESSION.time_zone, '+00:00'), '+00:00', TIME_ZONE), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(LAST_ALTERED, @@SESSION.time_zone, '+00:00'), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(UTC_TIMESTAMP() - INTERVAL ? SECOND, '+00:00', TIME_ZONE), ` + clockFormat + `),
       DATE_FORMAT(UTC_TIMESTAMP() - INTERVAL ? SECOND, ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(UTC_TIMESTAMP(), '+00:00', TIME_ZONE), ` + clockFormat + `), DATE_FORMAT(UTC_TIMESTAMP(), ` + clockFormat + `)
FROM information_schema.EVENTS
WHERE EVENT_SCHEMA = ? AND EVENT_NAME = ?`

// takenEventsSQL is how many names of events MySQL's scheduler holds, and how many it ever held. It copies an event's
// as it takes the event up, under the lock that a disable takes too, and hands them on once it has written the state.
const takenEventsSQL = `
SELECT SUM(m.CURRENT_COUNT_USED), SUM(m.COUNT_ALLOC)
FROM performance_schema.threads t
JOIN performance_schema.memory_summary_by_thread_by_event_name m ON m.THREAD_ID = t.THREAD_ID
JOIN performance_schema.setup_instruments i ON i.NAME = m.EVENT_NAME
WHERE t.NAME = 'thread/sql/event_scheduler' AND m.EVENT_NAME = 'memory/sql/Event_queue_element_for_exec::names'
  AND t.INSTRUMENTED = 'YES' AND i.ENABLED = 'YES'
  AND NOT EXISTS (
      SELECT 1 FROM performance_schema.setup_consumers
      WHERE NAME IN ('global_instrumentation', 'thread_instrumentation') AND ENABLED = 'NO'
  )`

// schedulerSQL is the scheduler's state, and its threads as far as the login sees them: one that was just turned off
// still ends what it does.
const schedulerSQL = `
SELECT @@GLOBAL.event_scheduler,
       (SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = 'event_scheduler' AND COMMAND = 'Daemon')`

// eventClock is one moment on an event's own clock and in UTC.
type eventClock struct{ local, utc time.Time }

func (c eventClock) offset() time.Duration { return c.local.Sub(c.utc) }

func (c eventClock) earlier(by time.Duration) eventClock {
	return eventClock{local: c.local.Add(-by), utc: c.utc.Add(-by)}
}

type heldEvent struct {
	event
	charset, collation           string
	ran, changed, started, clock eventClock
}

// eventToChange is an event about to change, with no later a start of its server than it had.
func (d *DB) eventToChange(ctx context.Context, conn *sql.Conn, job *dbselectv1.ServerJobKey) (heldEvent, error) {
	began := time.Now()
	uptime, err := globalStatus(ctx, conn, "Uptime")
	if err != nil {
		return heldEvent{}, err
	}
	e, err := d.heldEvent(ctx, conn, job, uptime)
	late := time.Since(began).Truncate(time.Second) + time.Second
	e.started = e.started.earlier(late)
	return e, err
}

// heldEvent reads an event of a server that has been up for so many seconds.
func (d *DB) heldEvent(ctx context.Context, conn *sql.Conn, job *dbselectv1.ServerJobKey, uptime int64) (heldEvent, error) {
	var e heldEvent
	var changed, changedUTC, started, startedUTC, utc sql.NullString
	err := conn.QueryRowContext(ctx, heldEventSQL, uptime, uptime, job.GetSchema(), job.GetName()).Scan(&e.definer, &e.status, &e.charset, &e.collation,
		&e.at, &e.every, &e.unit, &e.starts, &e.ends, &e.last, &e.lastUTC, &changed, &changedUTC, &started, &startedUTC, &e.now, &utc)
	if errors.Is(err, sql.ErrNoRows) {
		return heldEvent{}, engine.ErrJobNotFound
	}
	if err != nil {
		return heldEvent{}, err
	}
	e.ran = eventClock{clockTime(e.last), clockTime(e.lastUTC)}
	e.changed = eventClock{clockTime(changed), clockTime(changedUTC)}
	e.started = eventClock{clockTime(started), clockTime(startedUTC)}
	e.clock = eventClock{clockTime(e.now), clockTime(utc)}
	return e, nil
}

// written says that the scheduler cannot have taken the event up by the time off without having written so: no run was
// due between the last it wrote and then. was is the event before it was disabled.
func (e heldEvent) written(was heldEvent, off eventClock) bool {
	if off.local.IsZero() || off.utc.IsZero() {
		return false
	}
	// Altered just before, it may have been taken up by a schedule it no longer has, or twice in one second: an enable
	// counts the next run from when it was sent, and puts the event in the queue later.
	if was.changed.utc.IsZero() || e.clock.utc.Sub(was.changed.utc) < eventPatience {
		return false
	}
	if was.status != "ENABLED" {
		return true
	}
	altered := e.ran.utc.Before(was.changed.utc) || e.ran.utc.IsZero()
	// It may have been due in the very second of its change, or of the server's start, and not in that of its last run.
	since := e.ran
	if altered {
		since = was.changed.earlier(time.Second)
	}
	if started := was.started.earlier(time.Second); started.utc.After(since.utc) {
		since = started
	}
	if since.local.IsZero() || since.utc.After(off.utc) {
		return false
	}
	var due time.Time
	if e.at.Valid {
		if !altered {
			return true
		}
		due = clockTime(e.at)
	} else {
		var known bool
		if due, known = e.nextAfter(since.local); !known {
			return false
		}
	}
	// The event's clock may have been put forward or back since.
	moved := (off.offset() - since.offset()).Abs()
	if due.IsZero() {
		return !e.at.Valid && moved == 0
	}
	return due.After(off.local.Add(moved))
}

// schedulerWatch tells from what the server shows of its scheduler when that holds no event it took up before the
// first look. It takes one up at a time.
type schedulerWatch struct {
	d     *DB
	began map[string]int64
}

func (w *schedulerWatch) moved(counter string, n int64) bool {
	first, seen := w.began[counter]
	if !seen {
		w.began[counter] = n
	}
	return seen && n != first
}

func (w *schedulerWatch) idle(ctx context.Context, conn *sql.Conn) (bool, error) {
	if w.d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		// Counted once the event's state is written.
		ran, err := globalStatus(ctx, conn, "Executed_events")
		if err != nil {
			return false, err
		}
		if w.moved("executed", ran) {
			return true, nil
		}
	} else {
		var held, taken sql.NullInt64
		if err := unlessRefused(conn.QueryRowContext(ctx, takenEventsSQL).Scan(&held, &taken)); err != nil {
			return false, err
		}
		if held.Valid && taken.Valid {
			return held.Int64 == 0 || w.moved("taken", taken.Int64), nil
		}
	}
	var state string
	var threads int
	if err := conn.QueryRowContext(ctx, schedulerSQL).Scan(&state, &threads); err != nil {
		return false, unlessRefused(err)
	}
	return state != "ON" && state != "1" && threads == 0, nil
}

// globalStatus is a counter of the server's, zero where it has none of the name.
func globalStatus(ctx context.Context, conn *sql.Conn, name string) (int64, error) {
	var n int64
	err := eachRow(ctx, conn, "SHOW GLOBAL STATUS LIKE "+engine.Literal(name), func(rows *sql.Rows) error {
		var variable, value string
		if err := rows.Scan(&variable, &value); err != nil {
			return err
		}
		var err error
		n, err = strconv.ParseInt(value, 10, 64)
		return err
	})
	return n, err
}

// disableProof is why a disable holds, for a test to say.
type disableProof string

const (
	provenWritten  disableProof = "the scheduler wrote over it, and it was sent again"
	provenSchedule disableProof = "no run was due"
	provenIdle     disableProof = "the scheduler held nothing"
	notProven      disableProof = "none"
)

// eventDisables is how often a disable is sent before the server is said not to keep it.
const eventDisables = 20

// disableEvent disables an event for good. The scheduler takes an event up, and only then writes the time it ran and
// the state it had: a disable between the two is written over, and the event left enabled, to run again once the
// server restarts.
//
// A disable takes the event out of the scheduler's queue before it returns, so one write at most is still to come. It
// is waited for until it came, or until the server shows that there is none. MariaDB reads the event again for that
// without keeping its table locked, and puts it back in the queue where the scheduler wrote in between. The event is
// then enabled as the disable returns, and all of it starts again. Seen disabled once, it is out of the queue.
func (d *DB) disableEvent(ctx context.Context, conn *sql.Conn, alter string, was heldEvent, job *dbselectv1.ServerJobKey) (string, disableProof, error) {
	for range eventDisables {
		if _, err := alterEvent(ctx, conn, alter, was); err != nil {
			return "", notProven, err
		}
		now, err := d.heldEvent(ctx, conn, job, 0)
		if err != nil {
			return "", notProven, err
		}
		if now.status != "ENABLED" {
			return d.holdDisabled(ctx, conn, alter, was, now, job)
		}
		// It may have been put in the queue again by the disable just sent.
		was.status, was.changed = now.status, now.changed
	}
	return "", notProven, errors.New(d.product() + "'s event scheduler enabled the event again each time it was disabled: disable it once more")
}

// holdDisabled ends the disable of an event that now is out of the scheduler's queue.
func (d *DB) holdDisabled(ctx context.Context, conn *sql.Conn, alter string, was, now heldEvent, job *dbselectv1.ServerJobKey) (string, disableProof, error) {
	off := now.clock
	watch := schedulerWatch{d: d, began: make(map[string]int64)}
	// The event is disabled by now, which a query's timeout must not hide.
	until := time.Now().Add(eventPatience)
	if ends, ok := ctx.Deadline(); ok && ends.Add(-time.Second).Before(until) {
		until = ends.Add(-time.Second)
	}
	for idle := false; ; {
		if now.status == "ENABLED" {
			_, err := alterEvent(ctx, conn, alter, was)
			return "", provenWritten, err
		}
		if idle {
			return "", provenIdle, nil
		}
		if now.written(was, off) {
			return "", provenSchedule, nil
		}
		if time.Now().After(until) {
			return "It was due to run just then, and " + d.product() + " doesn't show whether its scheduler had already started it. If it had, " + d.product() + " may still enable it again: refresh in a minute to check.", notProven, nil
		}
		var err error
		if idle, err = watch.idle(ctx, conn); err != nil {
			return "", notProven, err
		}
		if !idle {
			select {
			case <-ctx.Done():
				return "", notProven, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
		if now, err = d.heldEvent(ctx, conn, job, 0); err != nil {
			return "", notProven, err
		}
	}
}

// alterEvent sends alter in the character set and collation the event was made in, and returns what the server said.
// ALTER EVENT stores the session's over them, and the event's text would be read in another character set from then on.
func alterEvent(ctx context.Context, conn *sql.Conn, alter string, e heldEvent) (said string, err error) {
	var charset, collation string
	if err := conn.QueryRowContext(ctx, "SELECT @@SESSION.character_set_client, @@SESSION.collation_connection").Scan(&charset, &collation); err != nil {
		return "", err
	}
	if charset != e.charset || collation != e.collation {
		var encoded []byte
		var same bool
		there, back := "CONVERT(? USING "+e.charset+")", "CONVERT(? USING utf8mb4)"
		err := conn.QueryRowContext(ctx, "SELECT CAST("+there+" AS BINARY), CAST(CONVERT("+there+" USING utf8mb4) AS BINARY) = CAST("+back+" AS BINARY)", alter, alter, alter).Scan(&encoded, &same)
		if err != nil {
			return "", err
		}
		if !same {
			return "", fmt.Errorf("the event was made in the character set %s, which can't spell its name or its definer's: nothing was changed", e.charset)
		}
		alter = string(encoded)
		defer func() {
			if _, back := conn.ExecContext(context.WithoutCancel(ctx), sessionCharset(charset, collation)); back != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}()
		if _, err := conn.ExecContext(ctx, sessionCharset(e.charset, e.collation)); err != nil {
			return "", err
		}
	}
	if _, err := conn.ExecContext(ctx, alter); err != nil {
		return "", err
	}
	var messages []string
	err = eachRow(ctx, conn, "SHOW WARNINGS", func(rows *sql.Rows) error {
		var level, message string
		var code int
		if err := rows.Scan(&level, &code, &message); err != nil {
			return err
		}
		messages = append(messages, message)
		return nil
	})
	return strings.Join(messages, "\n"), err
}

func sessionCharset(charset, collation string) string {
	return "SET SESSION character_set_client = " + charset + ", collation_connection = " + collation
}
