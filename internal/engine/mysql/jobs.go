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
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// clockFormat is how each statement below writes a time, as clockLayout reads it.
const (
	clockFormat = `'%Y-%m-%dT%H:%i:%s'`
	clockLayout = "2006-01-02T15:04:05"
)

// eventServerSQL is the event scheduler's state, and the server's clock and zone whatever the session's time_zone is.
const eventServerSQL = `
SELECT @@GLOBAL.event_scheduler, @@system_time_zone, DATE_FORMAT(CONVERT_TZ(UTC_TIMESTAMP(), '+00:00', 'SYSTEM'), ` + clockFormat + `),
       DATE_FORMAT(UTC_TIMESTAMP(), ` + clockFormat + `), CURRENT_USER()`

// everyEventSQL names no event there is, and is refused as access denied to a session without EVENT on every
// database. The catalog's grants cannot say it: they hold one the session began too early for, and none of a role's.
const everyEventSQL = "SHOW CREATE EVENT mysql.dbselect"

const accessDeniedToDatabase = 1044

// eventsSQL is the events of the databases the login holds EVENT on. An event's times are in the zone it was made in,
// but for when it was made and altered, which are in the session's.
const eventsSQL = `
SELECT EVENT_SCHEMA, EVENT_NAME, DEFINER, TIME_ZONE, EVENT_DEFINITION, EVENT_COMMENT, STATUS,
       DATE_FORMAT(EXECUTE_AT, ` + clockFormat + `), INTERVAL_VALUE, INTERVAL_FIELD,
       DATE_FORMAT(STARTS, ` + clockFormat + `), DATE_FORMAT(ENDS, ` + clockFormat + `),
       DATE_FORMAT(LAST_EXECUTED, ` + clockFormat + `), DATE_FORMAT(CONVERT_TZ(LAST_EXECUTED, TIME_ZONE, '+00:00'), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(UTC_TIMESTAMP(), '+00:00', TIME_ZONE), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(CREATED, @@SESSION.time_zone, 'SYSTEM'), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(LAST_ALTERED, @@SESSION.time_zone, 'SYSTEM'), ` + clockFormat + `)
FROM information_schema.EVENTS
ORDER BY EVENT_SCHEMA, EVENT_NAME`

// runningEventsSQL is the events whose statement has not ended.
const runningEventsSQL = `
SELECT DISTINCT OBJECT_SCHEMA, OBJECT_NAME
FROM performance_schema.events_statements_current
WHERE OBJECT_TYPE = 'EVENT' AND END_EVENT_ID IS NULL`

// eventError is what the error log holds of an event's failure: "Event Scheduler: [definer][schema.name] message".
const eventError = `ERROR_CODE = 'MY-010045' AND PRIO = 'Error'`

// lastEventErrorsSQL is each event's newest error in the error log MySQL keeps in memory from 8.0.22 on.
const lastEventErrorsSQL = `
SELECT DATE_FORMAT(CONVERT_TZ(l.LOGGED, @@SESSION.time_zone, '+00:00'), ` + clockFormat + `), l.DATA
FROM (
    SELECT MAX(LOGGED) AS LOGGED FROM performance_schema.error_log WHERE ` + eventError + `
    GROUP BY SUBSTRING_INDEX(DATA, '] ', 1)
) newest
JOIN performance_schema.error_log l ON l.LOGGED = newest.LOGGED
WHERE ` + eventError

// eventErrorsSQL is one event's errors, the newest first.
const eventErrorsSQL = `
SELECT DATE_FORMAT(CONVERT_TZ(LOGGED, @@SESSION.time_zone, '+00:00'), ` + clockFormat + `),
       DATE_FORMAT(CONVERT_TZ(LOGGED, @@SESSION.time_zone, 'SYSTEM'), ` + clockFormat + `), DATA
FROM performance_schema.error_log
WHERE ` + eventError + ` AND LOCATE(?, DATA) > 0
ORDER BY LOGGED DESC
LIMIT ?`

// clockTime reads clockFormat's text, zero for a NULL.
func clockTime(s sql.NullString) time.Time {
	t, err := time.Parse(clockLayout, s.String)
	if err != nil {
		return time.Time{}
	}
	return t
}

type event struct {
	schema, name, definer, zone, body, comment, status string
	at, every, unit, starts, ends, last, lastUTC, now  sql.NullString
	created, altered                                   sql.NullString
}

// Jobs lists the server's events. MySQL and MariaDB keep when an event last ran and not how it went.
func (d *DB) Jobs(ctx context.Context) (engine.Jobs, error) {
	// Each connection of the pool has the privileges it began with, and one alone answers for what it lists.
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the server's events: %w", err)
	}
	defer conn.Close()
	var state, zone, account string
	var clock, utc sql.NullString
	if err := conn.QueryRowContext(ctx, eventServerSQL).Scan(&state, &zone, &clock, &utc, &account); err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the event scheduler's state: %w", err)
	}
	every := true
	if _, err := conn.ExecContext(ctx, everyEventSQL); err != nil {
		var refused *mysql.MySQLError
		if !errors.As(err, &refused) {
			return engine.Jobs{}, fmt.Errorf("failed to read the login's rights on events: %w", err)
		}
		every = refused.Number != accessDeniedToDatabase
	}
	out := engine.Jobs{
		Scheduler: eventScheduler(d.product(), state, account, every),
		ReadTime:  engine.ServerTime(clockTime(clock), zone, clockTime(utc)),
	}
	events, err := readEvents(ctx, conn)
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the server's events: %w", err)
	}
	running, err := runningEvents(ctx, conn)
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the events running: %w", err)
	}
	failures, err := d.lastEventErrors(ctx, conn)
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the events' errors: %w", err)
	}
	runs := out.Scheduler.GetState() == dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING
	for _, e := range events {
		out.Jobs = append(out.Jobs, e.job(zone, runs, running[[2]string{e.schema, e.name}], failures[e.schema+"."+e.name]))
	}
	return out, nil
}

func (d *DB) product() string {
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		return "MariaDB"
	}
	return "MySQL"
}

func eventScheduler(product, state, account string, every bool) *dbselectv1.JobScheduler {
	s := dbselectv1.JobScheduler_builder{
		Name:  proto.String(product + " events"),
		State: dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING.Enum(),
	}.Build()
	switch state {
	case "ON", "1":
	case "DISABLED":
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("The server was started with event_scheduler=DISABLED, so no event below runs until its configuration changes and it restarts.")
	default:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("The event scheduler is off. No event below runs until it is on.")
		s.SetRemedy("SET GLOBAL event_scheduler = ON;")
		s.SetRemedyNote("It lasts until the server restarts, unless the server's configuration sets it too.")
	}
	if !every {
		s.SetHidden("This login sees the events of the databases where it holds the EVENT privilege. The server may run others. A grant counts from its next connection on.")
		s.SetGrant("GRANT EVENT ON *.* TO " + accountSQL(account) + ";")
	}
	return s
}

// accountSQL quotes an account as the catalog names it, user@host: a role has no host.
func accountSQL(account string) string {
	i := strings.LastIndex(account, "@")
	if i < 0 || i == len(account)-1 {
		return quote(strings.TrimSuffix(account, "@"))
	}
	return quote(account[:i]) + "@" + quote(account[i+1:])
}

func readEvents(ctx context.Context, conn *sql.Conn) ([]event, error) {
	rows, err := conn.QueryContext(ctx, eventsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []event
	for rows.Next() {
		var e event
		err := rows.Scan(&e.schema, &e.name, &e.definer, &e.zone, &e.body, &e.comment, &e.status, &e.at, &e.every, &e.unit,
			&e.starts, &e.ends, &e.last, &e.lastUTC, &e.now, &e.created, &e.altered)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// runningEvents is the events running now, by schema and name: none where the server refuses the statement, to a login
// without SELECT on performance_schema, or has the performance schema off.
func runningEvents(ctx context.Context, conn *sql.Conn) (map[[2]string]bool, error) {
	running := make(map[[2]string]bool)
	err := eachRow(ctx, conn, runningEventsSQL, func(rows *sql.Rows) error {
		var schema, name sql.NullString
		if err := rows.Scan(&schema, &name); err != nil {
			return err
		}
		running[[2]string{schema.String, name.String}] = true
		return nil
	})
	return running, unlessRefused(err)
}

type eventFailure struct {
	at      time.Time
	message string
}

// lastEventErrors is each event's newest error, by schema.name: none where the login may not read the error log, or
// the server keeps it in a file alone, as MariaDB and MySQL before 8.0.22 do.
func (d *DB) lastEventErrors(ctx context.Context, conn *sql.Conn) (map[string]eventFailure, error) {
	failures := make(map[string]eventFailure)
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		return failures, nil
	}
	err := eachRow(ctx, conn, lastEventErrorsSQL, func(rows *sql.Rows) error {
		var at, data sql.NullString
		if err := rows.Scan(&at, &data); err != nil {
			return err
		}
		if _, rest, ok := strings.Cut(data.String, "]["); ok {
			name, message, _ := strings.Cut(rest, "] ")
			failures[name] = eventFailure{at: clockTime(at), message: message}
		}
		return nil
	})
	return failures, unlessRefused(err)
}

func eachRow(ctx context.Context, q sqldb.Queryer, query string, row func(*sql.Rows) error, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// unlessRefused is err but for the server's own refusal: a table the login may not read, or the server lacks.
func unlessRefused(err error) error {
	var refused *mysql.MySQLError
	if errors.As(err, &refused) {
		return nil
	}
	return err
}

func (e event) job(system string, scheduled, running bool, failure eventFailure) *dbselectv1.ServerJob {
	zone := e.zone
	if zone == "SYSTEM" {
		zone = system
	}
	// SLAVESIDE_DISABLED and REPLICA_SIDE_DISABLED are an event of the source's, which its replica does not run.
	enabled := e.status == "ENABLED"
	job := dbselectv1.ServerJob_builder{
		Key:         dbselectv1.ServerJobKey_builder{Schema: proto.String(e.schema), Name: proto.String(e.name)}.Build(),
		Owner:       proto.String(e.definer),
		Description: proto.String(e.comment),
		Enabled:     proto.Bool(enabled),
		Running:     proto.Bool(running),
		Schedules:   []*dbselectv1.ServerJobSchedule{dbselectv1.ServerJobSchedule_builder{Text: proto.String(e.schedule())}.Build()},
		Steps: []*dbselectv1.ServerJobStep{dbselectv1.ServerJobStep_builder{
			Number:   proto.Uint32(1),
			Kind:     proto.String("SQL"),
			Command:  proto.String(e.body),
			Database: proto.String(e.schema),
		}.Build()},
		CreateTime: engine.ServerTime(clockTime(e.created), system, time.Time{}),
		UpdateTime: engine.ServerTime(clockTime(e.altered), system, time.Time{}),
	}.Build()
	if !enabled && e.status != "DISABLED" {
		job.SetState(e.status)
	}
	if last := engine.ServerTime(clockTime(e.last), zone, clockTime(e.lastUTC)); last != nil {
		run := dbselectv1.ServerJobRun_builder{StartTime: last}.Build()
		began := clockTime(e.lastUTC)
		switch {
		case running:
			run.SetOutcome(dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING)
		case !began.IsZero() && !failure.at.Before(began):
			run.SetOutcome(dbselectv1.JobOutcome_JOB_OUTCOME_FAILED)
			run.SetMessage(failure.message)
		}
		job.SetLastRun(run)
	}
	if enabled && scheduled {
		job.SetNextRunTime(engine.ServerTime(e.next(), zone, time.Time{}))
	}
	return job
}

// schedule is an event's as ON SCHEDULE takes it.
func (e event) schedule() string {
	if e.at.Valid {
		return "AT '" + clockTime(e.at).Format(time.DateTime) + "'"
	}
	s := "EVERY " + e.every.String + " " + e.unit.String
	if e.starts.Valid {
		s += " STARTS '" + clockTime(e.starts).Format(time.DateTime) + "'"
	}
	if e.ends.Valid {
		s += " ENDS '" + clockTime(e.ends).Format(time.DateTime) + "'"
	}
	return s
}

// next is when an event runs next, which the server does not say: counted from its start by its interval on its own
// zone's clock, as the scheduler counts it. Zero where it does not run again.
func (e event) next() time.Time {
	now := clockTime(e.now)
	if now.IsZero() {
		return time.Time{}
	}
	if e.at.Valid {
		if at := clockTime(e.at); at.After(now) {
			return at
		}
		return time.Time{}
	}
	starts := clockTime(e.starts)
	months, seconds, ok := interval(e.every.String, e.unit.String)
	if starts.IsZero() || !ok {
		return time.Time{}
	}
	next := starts
	if !starts.After(now) {
		if months > 0 {
			n := ((now.Year()-starts.Year())*12 + int(now.Month()-starts.Month())) / months
			for next = addMonths(starts, n*months); !next.After(now); next = addMonths(starts, n*months) {
				n++
			}
		} else {
			step := time.Duration(seconds) * time.Second
			next = starts.Add((now.Sub(starts)/step + 1) * step)
		}
	}
	if ends := clockTime(e.ends); !ends.IsZero() && next.After(ends) {
		return time.Time{}
	}
	return next
}

// addMonths keeps a day its month has not to the month's last, as INTERVAL n MONTH does.
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
	return first.AddDate(0, 0, min(t.Day(), first.AddDate(0, 1, -1).Day())-1)
}

// intervalParts are the units each INTERVAL of the server counts, a compound one's from its first word to its last.
var (
	intervalOrder   = []string{"DAY", "HOUR", "MINUTE", "SECOND"}
	intervalSeconds = map[string]int64{"WEEK": 7 * 86400, "DAY": 86400, "HOUR": 3600, "MINUTE": 60, "SECOND": 1}
	intervalMonths  = map[string]int{"MONTH": 1, "QUARTER": 3, "YEAR": 12}
)

// interval is an event's, 1 DAY or '1:30' HOUR_MINUTE, in months or in seconds.
func interval(value, unit string) (months int, seconds int64, ok bool) {
	var counts []int64
	for _, digits := range strings.FieldsFunc(value, func(r rune) bool { return r < '0' || r > '9' }) {
		n, err := strconv.ParseInt(digits, 10, 32)
		if err != nil {
			return 0, 0, false
		}
		counts = append(counts, n)
	}
	first, last, compound := strings.Cut(unit, "_")
	units := []string{first}
	if compound {
		if unit == "YEAR_MONTH" {
			units = []string{"YEAR", "MONTH"}
		} else if from, to := slices.Index(intervalOrder, first), slices.Index(intervalOrder, last); from >= 0 && to > from {
			units = intervalOrder[from : to+1]
		}
	}
	if len(counts) == 0 || len(counts) > len(units) {
		return 0, 0, false
	}
	// A value of fewer parts than its unit leaves out the first.
	for i, name := range units[len(units)-len(counts):] {
		months += int(counts[i]) * intervalMonths[name]
		seconds += counts[i] * intervalSeconds[name]
	}
	return months, seconds, months > 0 || seconds > 0
}

// JobRuns is what the server's error log still holds of an event: MySQL's from 8.0.22 on, to a login that may read it.
func (d *DB) JobRuns(ctx context.Context, job *dbselectv1.ServerJobKey, limit int) (engine.JobRuns, error) {
	keeps := d.product() + " keeps no history of an event: only when it last ran, not how it went. "
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		return engine.JobRuns{Note: keeps + "A failure is written to the server's error log."}, nil
	}
	var zone string
	if err := d.db.QueryRowContext(ctx, "SELECT @@system_time_zone").Scan(&zone); err != nil {
		return engine.JobRuns{}, err
	}
	who := "][" + job.GetSchema() + "." + job.GetName() + "] "
	var runs []*dbselectv1.ServerJobRun
	err := eachRow(ctx, d.db, eventErrorsSQL, func(rows *sql.Rows) error {
		var utc, clock, data sql.NullString
		if err := rows.Scan(&utc, &clock, &data); err != nil {
			return err
		}
		_, message, _ := strings.Cut(data.String, who)
		runs = append(runs, dbselectv1.ServerJobRun_builder{
			Id:        proto.String(utc.String + " " + strconv.Itoa(len(runs))),
			StartTime: engine.ServerTime(clockTime(clock), zone, clockTime(utc)),
			Outcome:   dbselectv1.JobOutcome_JOB_OUTCOME_FAILED.Enum(),
			Message:   proto.String(message),
		}.Build())
		return nil
	}, who, limit+1)
	switch {
	case err != nil && unlessRefused(err) == nil:
		return engine.JobRuns{Note: keeps + "A failure is written to the server's error log, which this login may read here with SELECT on performance_schema.error_log, from MySQL 8.0.22 on."}, nil
	case err != nil:
		return engine.JobRuns{}, err
	}
	out := engine.Newest(runs, limit)
	out.Note = keeps + "The failures below are what its error log still holds in memory."
	if len(runs) == 0 {
		out.Note = keeps + "Its error log holds no failure of this one."
	}
	return out, nil
}

// disableEvent sends alter until it holds. The scheduler takes an event up, and only then writes the time it ran and
// the state it had: a disable between the two is written over, and the event left enabled, to run again once the
// server restarts. By then the scheduler no longer holds it, so the next one stays.
func (d *DB) disableEvent(ctx context.Context, conn *sql.Conn, alter string, job *dbselectv1.ServerJobKey) error {
	for range 5 {
		if _, err := conn.ExecContext(ctx, alter); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		var status string
		err := conn.QueryRowContext(ctx, "SELECT STATUS FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ? AND EVENT_NAME = ?", job.GetSchema(), job.GetName()).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return engine.ErrJobNotFound
		}
		if err != nil || status != "ENABLED" {
			return err
		}
	}
	return errors.New(d.product() + "'s event scheduler enabled the event again as it ran: disable it once more")
}

// SetJobEnabled names the event's definer again: without it ALTER EVENT makes the login that runs it the definer, and
// the event would run with that login's rights from then on. A login may name another only with SUPER or
// SET_ANY_DEFINER, so it is refused.
func (d *DB) SetJobEnabled(ctx context.Context, job *dbselectv1.ServerJobKey, enabled bool) (string, error) {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	var definer string
	err = conn.QueryRowContext(ctx, "SELECT DEFINER FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ? AND EVENT_NAME = ?", job.GetSchema(), job.GetName()).Scan(&definer)
	if errors.Is(err, sql.ErrNoRows) {
		return "", engine.ErrJobNotFound
	}
	if err != nil {
		return "", err
	}
	state := "DISABLE"
	if enabled {
		state = "ENABLE"
	}
	alter := "ALTER DEFINER = " + accountSQL(definer) + " EVENT " + quote(job.GetSchema(), job.GetName()) + " " + state
	if !enabled {
		return "", d.disableEvent(ctx, conn, alter, job)
	}
	if _, err := conn.ExecContext(ctx, alter); err != nil {
		return "", err
	}
	// An event whose time is past stays disabled, which only a note says.
	rows, err := conn.QueryContext(ctx, "SHOW WARNINGS")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var said []string
	for rows.Next() {
		var level, message string
		var code int
		if err := rows.Scan(&level, &code, &message); err != nil {
			return "", err
		}
		said = append(said, message)
	}
	return strings.Join(said, "\n"), rows.Err()
}
