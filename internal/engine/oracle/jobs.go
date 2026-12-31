package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// clocked writes a TIMESTAMP WITH TIME ZONE as its own zone's clock reads it, that zone, and the same in UTC.
func clocked(expr string) string {
	const layout = `'YYYY-MM-DD"T"HH24:MI:SS'`
	return "TO_CHAR(" + expr + ", " + layout + "), TO_CHAR(" + expr + ", 'TZR'), TO_CHAR(SYS_EXTRACT_UTC(" + expr + "), " + layout + ")"
}

func secondsOf(interval string) string {
	return "EXTRACT(DAY FROM " + interval + ") * 86400 + EXTRACT(HOUR FROM " + interval + ") * 3600 + EXTRACT(MINUTE FROM " + interval + ") * 60 + EXTRACT(SECOND FROM " + interval + ")"
}

// Each statement below reads the dictionary's views by a prefix: DBA_, every job, which SELECT_CATALOG_ROLE grants, or
// ALL_, those the login may reach. None is of a pack Oracle licenses apart.
var (
	jobClockSQL = "SELECT " + clocked("SYSTIMESTAMP") + `, USER,
       (SELECT COUNT(*) FROM session_privs WHERE privilege = 'CREATE ANY JOB'),
       (SELECT MAX(value) FROM all_scheduler_global_attribute WHERE attribute_name = 'SCHEDULER_DISABLED')
FROM dual`

	jobsSQL = `
SELECT j.owner, j.job_name, j.job_type, j.job_action, j.program_owner, j.program_name, p.program_type, p.program_action,
       j.schedule_type, j.schedule_owner, j.schedule_name, j.repeat_interval, s.repeat_interval, j.event_condition,
       ` + clocked("j.start_date") + `, ` + clocked("j.last_start_date") + `, ` + clocked("j.next_run_date") + `,
       ` + secondsOf("j.last_run_duration") + `, j.enabled, j.state, j.system, j.comments,
       NVL2(g.table_name, 1, 0)
FROM %[1]s_scheduler_jobs j
LEFT JOIN %[1]s_scheduler_programs p ON p.owner = j.program_owner AND p.program_name = j.program_name
LEFT JOIN %[1]s_scheduler_schedules s ON s.owner = j.schedule_owner AND s.schedule_name = j.schedule_name
LEFT JOIN (SELECT DISTINCT table_schema, table_name FROM all_tab_privs WHERE privilege = 'ALTER') g ON g.table_schema = j.owner AND g.table_name = j.job_name
WHERE j.job_subname IS NULL
ORDER BY j.owner, j.job_name`

	jobRunColumns = "log_id, status, " + clocked("actual_start_date") + ", " + secondsOf("run_duration") + ", errors, additional_info"

	lastRunsSQL = "SELECT owner, job_name, " + jobRunColumns + `
FROM (
    SELECT owner, job_name, log_id, status, actual_start_date, run_duration, errors, additional_info,
           ROW_NUMBER() OVER (PARTITION BY owner, job_name ORDER BY log_id DESC) AS newest
    FROM %s_scheduler_job_run_details
    WHERE job_subname IS NULL
)
WHERE newest = 1`

	jobRunsSQL = "SELECT owner, job_name, " + jobRunColumns + `
FROM %s_scheduler_job_run_details
WHERE owner = :1 AND job_name = :2 AND job_subname IS NULL
ORDER BY log_id DESC
FETCH FIRST :3 ROWS ONLY`
)

// clock is a time as clocked writes it.
type clock struct{ wall, zone, utc sql.NullString }

func (c *clock) dest() []any { return []any{&c.wall, &c.zone, &c.utc} }

func (c clock) instant() time.Time {
	t, _ := time.Parse("2006-01-02T15:04:05", c.utc.String)
	return t
}

func (c clock) time() *dbselectv1.ServerTime {
	wall, _ := time.Parse("2006-01-02T15:04:05", c.wall.String)
	return engine.ServerTime(wall, c.zone.String, c.instant())
}

// everyJob runs read on every job's views, or on those the login may reach where it may not read them.
func everyJob(read func(prefix string) error) (every bool, err error) {
	err = read("dba")
	var refused *network.OracleError
	if errors.As(err, &refused) && (refused.ErrCode == 942 || refused.ErrCode == 1031) {
		return false, read("all")
	}
	return true, err
}

// Jobs lists the scheduler's jobs. DBMS_JOB's are among them from 19c on, where the scheduler runs them.
func (d *DB) Jobs(ctx context.Context) (engine.Jobs, error) {
	var now clock
	var user string
	var createsAny int
	var disabled sql.NullString
	if err := d.db.QueryRowContext(ctx, jobClockSQL).Scan(append(now.dest(), &user, &createsAny, &disabled)...); err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the scheduler's state: %w", err)
	}
	var processes sql.NullString
	err := d.db.QueryRowContext(ctx, "SELECT value FROM v$parameter WHERE name = 'job_queue_processes'").Scan(&processes)
	var refused *network.OracleError
	if err != nil && !errors.As(err, &refused) {
		return engine.Jobs{}, fmt.Errorf("failed to read job_queue_processes: %w", err)
	}
	var out engine.Jobs
	every, err := everyJob(func(prefix string) error {
		scheduler := jobScheduler(disabled.String == "TRUE", processes)
		out = engine.Jobs{Scheduler: scheduler, ReadTime: now.time()}
		last := make(map[[2]string]*dbselectv1.ServerJobRun)
		err := d.jobRuns(ctx, fmt.Sprintf(lastRunsSQL, prefix), func(owner, name string, run *dbselectv1.ServerJobRun) {
			last[[2]string{owner, name}] = run
		})
		if err != nil {
			return err
		}
		rows, err := d.db.QueryContext(ctx, fmt.Sprintf(jobsSQL, prefix))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j job
			if err := rows.Scan(j.dest()...); err != nil {
				return err
			}
			listed := j.proto(last[[2]string{j.owner, j.name}])
			if stopped := scheduler.GetState() == dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED; stopped || !j.next.instant().After(now.instant()) {
				listed.ClearNextRunTime()
			}
			if j.owner != user && createsAny == 0 && j.alters == 0 {
				listed.SetRefusal("Only its owner, " + j.owner + ", or a login with CREATE ANY JOB may change it.")
			}
			out.Jobs = append(out.Jobs, listed)
		}
		return rows.Err()
	})
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read the scheduler's jobs: %w", err)
	}
	if !every {
		out.Scheduler.SetHidden("This login sees only its own jobs and those it holds a privilege on. The server may run others.")
		out.Scheduler.SetGrant("GRANT SELECT_CATALOG_ROLE TO " + quote(user) + ";")
	}
	return out, nil
}

func jobScheduler(disabled bool, processes sql.NullString) *dbselectv1.JobScheduler {
	s := dbselectv1.JobScheduler_builder{
		Name:  proto.String("Oracle Scheduler"),
		State: dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING.Enum(),
	}.Build()
	switch {
	case disabled:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("Oracle's scheduler is disabled, by its attribute SCHEDULER_DISABLED, so no job below runs.")
		s.SetRemedy("BEGIN DBMS_SCHEDULER.SET_SCHEDULER_ATTRIBUTE('SCHEDULER_DISABLED', 'FALSE'); END;")
	case processes.String == "0":
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("The parameter job_queue_processes is 0, so Oracle starts no job below.")
		s.SetRemedy("ALTER SYSTEM SET job_queue_processes = 20;")
		s.SetRemedyNote("The number is how many jobs may run at once.")
	case !processes.Valid:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_UNSPECIFIED)
		s.SetReason("This login may not see whether the scheduler starts jobs, which the parameter job_queue_processes says.")
	}
	return s
}

// job is a row of jobsSQL.
type job struct {
	owner, name                                                   string
	kind, action, programOwner, program, programKind, programDoes sql.NullString
	scheduleType, scheduleOwner, schedule, repeats, scheduled     sql.NullString
	event                                                         sql.NullString
	starts, last, next                                            clock
	took                                                          sql.NullFloat64
	enabled, state, system, comments                              sql.NullString
	alters                                                        int
}

func (j *job) dest() []any {
	dest := []any{&j.owner, &j.name, &j.kind, &j.action, &j.programOwner, &j.program, &j.programKind, &j.programDoes,
		&j.scheduleType, &j.scheduleOwner, &j.schedule, &j.repeats, &j.scheduled, &j.event}
	dest = append(dest, j.starts.dest()...)
	dest = append(dest, j.last.dest()...)
	dest = append(dest, j.next.dest()...)
	return append(dest, &j.took, &j.enabled, &j.state, &j.system, &j.comments, &j.alters)
}

func (j *job) proto(last *dbselectv1.ServerJobRun) *dbselectv1.ServerJob {
	step := dbselectv1.ServerJobStep_builder{Number: proto.Uint32(1), Kind: proto.String(j.kind.String), Command: proto.String(j.action.String)}.Build()
	if j.program.Valid {
		step.SetName(j.programOwner.String + "." + j.program.String)
		step.SetKind(j.programKind.String)
		step.SetCommand(j.programDoes.String)
	}
	running := j.state.String == "RUNNING"
	out := dbselectv1.ServerJob_builder{
		Key:         dbselectv1.ServerJobKey_builder{Schema: proto.String(j.owner), Name: proto.String(j.name)}.Build(),
		Owner:       proto.String(j.owner),
		Description: proto.String(j.comments.String),
		Enabled:     proto.Bool(j.enabled.String == "TRUE"),
		Running:     proto.Bool(running),
		System:      proto.Bool(j.system.String == "TRUE"),
		Steps:       []*dbselectv1.ServerJobStep{step},
	}.Build()
	if text := j.scheduleText(); text != "" {
		out.SetSchedules([]*dbselectv1.ServerJobSchedule{dbselectv1.ServerJobSchedule_builder{Text: proto.String(text), Name: proto.String(j.schedule.String)}.Build()})
	}
	switch j.state.String {
	case "SCHEDULED", "DISABLED", "RUNNING":
	default:
		out.SetState(j.state.String)
	}
	if out.GetEnabled() {
		out.SetNextRunTime(j.next.time())
	}
	// The log lacks a run still going, one purged after log_history days, and those of a job that logs none. It keeps
	// the runs of a dropped job, whose name another may have: a job that has not started has none of its own.
	started := j.last.time()
	switch {
	case started == nil:
		last = nil
	case running:
		last = dbselectv1.ServerJobRun_builder{StartTime: started, Outcome: dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING.Enum()}.Build()
	case last == nil:
		last = dbselectv1.ServerJobRun_builder{StartTime: started, RunDuration: duration(j.took), Outcome: jobOutcome(j.state.String).Enum()}.Build()
	}
	out.SetLastRun(last)
	return out
}

func duration(seconds sql.NullFloat64) *durationpb.Duration {
	if !seconds.Valid {
		return nil
	}
	return durationpb.New(time.Duration(seconds.Float64 * float64(time.Second)).Truncate(time.Millisecond))
}

func jobOutcome(status string) dbselectv1.JobOutcome {
	switch status {
	case "SUCCEEDED":
		return dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED
	case "FAILED", "BROKEN":
		return dbselectv1.JobOutcome_JOB_OUTCOME_FAILED
	case "STOPPED":
		return dbselectv1.JobOutcome_JOB_OUTCOME_STOPPED
	}
	return dbselectv1.JobOutcome_JOB_OUTCOME_UNSPECIFIED
}

// scheduleText is a job's schedule as Oracle holds it: its calendar or its PL/SQL, and in words where it has neither.
func (j *job) scheduleText() string {
	switch j.scheduleType.String {
	case "ONCE", "IMMEDIATE":
		if j.starts.wall.Valid {
			return "Once, at " + strings.Replace(j.starts.wall.String, "T", " ", 1) + " " + j.starts.zone.String
		}
		return "Once, as soon as it is enabled"
	case "NAMED":
		if j.scheduled.Valid {
			return j.scheduled.String
		}
		return "The schedule " + j.scheduleOwner.String + "." + j.schedule.String
	case "EVENT", "FILE_WATCHER":
		if j.event.Valid {
			return "On an event: " + j.event.String
		}
		return "On an event"
	case "WINDOW", "WINDOW_GROUP":
		return "While the window " + j.schedule.String + " is open"
	}
	return j.repeats.String
}

func (d *DB) jobRuns(ctx context.Context, query string, each func(owner, name string, run *dbselectv1.ServerJobRun), args ...any) error {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var owner, name, id string
		var status, failures, info sql.NullString
		var started clock
		var took sql.NullFloat64
		dest := append([]any{&owner, &name, &id, &status}, started.dest()...)
		if err := rows.Scan(append(dest, &took, &failures, &info)...); err != nil {
			return err
		}
		message := failures.String
		if message == "" {
			message = info.String
		}
		each(owner, name, dbselectv1.ServerJobRun_builder{
			Id:          proto.String(id),
			StartTime:   started.time(),
			RunDuration: duration(took),
			Outcome:     jobOutcome(status.String).Enum(),
			Message:     proto.String(strings.TrimSpace(message)),
		}.Build())
	}
	return rows.Err()
}

// JobRuns reads a job's log, which Oracle keeps for 30 days unless log_history says otherwise.
func (d *DB) JobRuns(ctx context.Context, job *dbselectv1.ServerJobKey, limit int) (engine.JobRuns, error) {
	var runs []*dbselectv1.ServerJobRun
	_, err := everyJob(func(prefix string) error {
		runs = nil
		return d.jobRuns(ctx, fmt.Sprintf(jobRunsSQL, prefix), func(_, _ string, run *dbselectv1.ServerJobRun) {
			runs = append(runs, run)
		}, job.GetSchema(), job.GetName(), limit+1)
	})
	if err != nil {
		return engine.JobRuns{}, err
	}
	return engine.Newest(runs, limit), nil
}

// SetJobEnabled forces nothing: Oracle refuses to disable a job that is running.
func (d *DB) SetJobEnabled(ctx context.Context, job *dbselectv1.ServerJobKey, enabled bool) (string, error) {
	call := "DISABLE"
	if enabled {
		call = "ENABLE"
	}
	_, err := d.db.ExecContext(ctx, "BEGIN DBMS_SCHEDULER."+call+"(:1); END;", quote(job.GetSchema(), job.GetName()))
	return "", err
}

// RunJob has the scheduler run the job in a session of its own, not this one, which would wait for its end.
func (d *DB) RunJob(ctx context.Context, job *dbselectv1.ServerJobKey) (string, error) {
	_, err := d.db.ExecContext(ctx, "BEGIN DBMS_SCHEDULER.RUN_JOB(:1, use_current_session => FALSE); END;", quote(job.GetSchema(), job.GetName()))
	return "", err
}
