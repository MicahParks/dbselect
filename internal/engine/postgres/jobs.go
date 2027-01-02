package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// cronSQL is what of pg_cron this database has and this login may read. Its settings show only to a superuser or a
// member of pg_read_all_settings, and to ask for one without being either is an error.
//
// Any login that may create a schema can make one named cron where there is no pg_cron, whose views and functions would
// run with the rights of whoever reads the jobs. So its tables and its function count only as the extension's own, or as
// a superuser's.
const cronSQL = `
WITH cron AS MATERIALIZED (
    SELECT n.oid AS schema, x.class, x.id, x.name, x.kind
    FROM pg_catalog.pg_namespace n
    CROSS JOIN LATERAL (
        SELECT 'pg_catalog.pg_class'::regclass AS class, c.oid AS id, c.relname AS name, c.relkind AS kind, c.relowner AS owner
        FROM pg_catalog.pg_class c WHERE c.relnamespace = n.oid AND c.relname IN ('job', 'job_run_details')
        UNION ALL
        SELECT 'pg_catalog.pg_proc'::regclass, p.oid, p.proname, p.prokind, p.proowner
        FROM pg_catalog.pg_proc p WHERE p.pronamespace = n.oid AND p.proname = 'alter_job'
    ) x
    WHERE n.nspname = 'cron' AND (EXISTS (SELECT FROM pg_catalog.pg_roles r WHERE r.oid = x.owner AND r.rolsuper) OR EXISTS (
        SELECT FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_extension e ON e.oid = d.refobjid
        WHERE d.classid = x.class AND d.objid = x.id AND d.refclassid = 'pg_catalog.pg_extension'::regclass AND d.deptype = 'e' AND e.extname = 'pg_cron'))
)
SELECT pg_catalog.current_database(), current_user::text, pg_catalog.pg_is_in_recovery(), reads,
       CASE WHEN reads THEN pg_catalog.current_setting('cron.database_name', true) END,
       CASE WHEN reads THEN COALESCE(pg_catalog.current_setting('cron.launch_active_jobs', true), 'on') END,
       CASE WHEN reads THEN COALESCE(pg_catalog.current_setting('cron.log_run', true), 'on') END,
       CASE WHEN reads THEN COALESCE(pg_catalog.current_setting('cron.match_dom_and_dow', true), 'off') END,
       CASE WHEN reads THEN COALESCE(NULLIF(pg_catalog.current_setting('cron.timezone', true), ''), 'GMT') END,
       job IS NOT NULL,
       COALESCE(pg_catalog.has_schema_privilege(schema, 'USAGE') AND pg_catalog.has_table_privilege(job, 'SELECT'), false),
       COALESCE(pg_catalog.row_security_active(job), false),
       COALESCE((SELECT pg_catalog.bool_or(pg_catalog.has_function_privilege(f.id, 'EXECUTE')) FROM cron f WHERE f.name = 'alter_job'), false)
FROM (SELECT pg_catalog.pg_has_role(current_user, 'pg_read_all_settings', 'USAGE') AS reads) login
LEFT JOIN (
    SELECT j.schema, j.id AS job FROM cron j JOIN cron r ON r.name = 'job_run_details' AND r.kind = 'r' WHERE j.name = 'job' AND j.kind = 'r'
) tables ON true`

const cronRunColumns = `r.runid, COALESCE(r.status, ''), COALESCE(r.return_message, ''), r.start_time, r.start_time AT TIME ZONE $1, r.end_time`

const cronJobsSQL = `
SELECT pg_catalog.now(), pg_catalog.now() AT TIME ZONE $1, j.jobid, COALESCE(j.jobname::text, ''), j.schedule, j.command, j.database, j.username, j.active, ` + cronRunColumns + `
FROM cron.job j
LEFT JOIN (SELECT jobid, pg_catalog.max(runid) AS runid FROM cron.job_run_details GROUP BY jobid) newest ON newest.jobid = j.jobid
LEFT JOIN cron.job_run_details r ON r.runid = newest.runid
ORDER BY j.jobid`

const cronRunsSQL = `
SELECT ` + cronRunColumns + `
FROM cron.job_run_details r
WHERE r.jobid = $2
ORDER BY r.runid DESC
LIMIT $3`

// cronServer is a row of cronSQL. A setting is nil where the login may not read it, and kept where no server loaded
// pg_cron.
type cronServer struct {
	database, user                          string
	standby, reads                          bool
	kept, launches, logs, bothDays, zone    *string
	installed, readable, filtered, mayAlter bool
}

func (d *PostgreSQL) cron(ctx context.Context) (cronServer, error) {
	var c cronServer
	err := d.pool.QueryRow(ctx, cronSQL).Scan(&c.database, &c.user, &c.standby, &c.reads, &c.kept, &c.launches, &c.logs, &c.bothDays,
		&c.zone, &c.installed, &c.readable, &c.filtered, &c.mayAlter)
	if err != nil {
		return cronServer{}, fmt.Errorf("failed to look for pg_cron: %w", err)
	}
	return c, nil
}

// clock is the zone times are shown in: pg_cron's own, and GMT, its default, for a login that may not read it.
func (c cronServer) clock() string {
	if c.zone == nil {
		return "GMT"
	}
	return *c.zone
}

func setTo(setting *string, value string) bool { return setting != nil && *setting == value }

func (c cronServer) scheduler() *dbselectv1.JobScheduler {
	s := dbselectv1.JobScheduler_builder{
		Name:  proto.String("pg_cron"),
		State: dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING.Enum(),
	}.Build()
	user := pgx.Identifier{c.user}.Sanitize()
	if !c.installed {
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_MISSING)
		switch {
		case c.kept != nil && *c.kept != c.database:
			s.SetReason("This server keeps pg_cron's jobs in the database " + *c.kept + ".")
			s.SetDatabase(*c.kept)
		case c.kept != nil:
			s.SetReason("PostgreSQL runs no job of its own without pg_cron, which this server has loaded and this database has not installed.")
			s.SetRemedy("CREATE EXTENSION pg_cron;")
		case c.reads:
			s.SetReason("PostgreSQL runs no job of its own without the extension pg_cron, which this server has not loaded.")
			s.SetRemedy("CREATE EXTENSION pg_cron;")
			s.SetRemedyNote("First the server's configuration must load it, by shared_preload_libraries = 'pg_cron', and the server restart.")
		default:
			s.SetReason("PostgreSQL runs no job of its own without the extension pg_cron, which this database has not installed. A server keeps it in one database, postgres unless its configuration names another.")
		}
		return s
	}
	switch {
	case c.reads && c.kept == nil:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("The server has not loaded pg_cron, so no job below runs.")
		s.SetRemedyNote("Its configuration must load it, by shared_preload_libraries = 'pg_cron', and the server restart.")
	case c.kept != nil && *c.kept != c.database:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("pg_cron runs the jobs of the database " + *c.kept + " and none below, by the setting cron.database_name.")
		s.SetDatabase(*c.kept)
	case c.standby:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("This server is a standby, where pg_cron runs no job: its primary runs those below.")
	case setTo(c.launches, "off"):
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED)
		s.SetReason("The setting cron.launch_active_jobs is off, so pg_cron starts no job below.")
		s.SetRemedy("ALTER SYSTEM SET cron.launch_active_jobs = on;\nSELECT pg_reload_conf();")
	case !c.reads:
		s.SetState(dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_UNSPECIFIED)
		s.SetReason("This login may not read pg_cron's settings, which say whether it starts jobs, and the time zone of their schedules.")
		s.SetGrant("GRANT pg_read_all_settings TO " + user + ";")
	}
	switch {
	case !c.readable:
		s.SetHidden("This login may not read pg_cron's jobs.")
		s.SetGrant("GRANT USAGE ON SCHEMA cron TO " + user + ";\nGRANT SELECT ON cron.job, cron.job_run_details TO " + user + ";")
	case c.filtered:
		s.SetHidden("This login sees only its own jobs. pg_cron shows every login's to a superuser, or a role with BYPASSRLS.")
	}
	return s
}

// Jobs lists pg_cron's jobs, of the one database where it is installed.
func (d *PostgreSQL) Jobs(ctx context.Context) (engine.Jobs, error) {
	c, err := d.cron(ctx)
	if err != nil {
		return engine.Jobs{}, err
	}
	out := engine.Jobs{Scheduler: c.scheduler()}
	if !c.installed || !c.readable {
		return out, nil
	}
	scheduled := out.Scheduler.GetState() == dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING
	rows, err := d.pool.Query(ctx, cronJobsSQL, c.clock())
	if err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read pg_cron's jobs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var now, wall time.Time
		var id int64
		var name, schedule, command, database, username string
		var active bool
		var run cronRun
		if err := rows.Scan(append([]any{&now, &wall, &id, &name, &schedule, &command, &database, &username, &active}, run.dest()...)...); err != nil {
			return engine.Jobs{}, fmt.Errorf("failed to scan a job of pg_cron's: %w", err)
		}
		out.ReadTime = engine.ServerTime(wall, c.clock(), now)
		last := run.proto(c.clock())
		if name == "" {
			name = "Job " + strconv.FormatInt(id, 10)
		}
		job := dbselectv1.ServerJob_builder{
			Key:       dbselectv1.ServerJobKey_builder{Name: proto.String(name), Id: proto.String(strconv.FormatInt(id, 10))}.Build(),
			Owner:     proto.String(username),
			Enabled:   proto.Bool(active),
			Running:   proto.Bool(last.GetOutcome() == dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING),
			Schedules: []*dbselectv1.ServerJobSchedule{dbselectv1.ServerJobSchedule_builder{Text: proto.String(schedule)}.Build()},
			Steps: []*dbselectv1.ServerJobStep{dbselectv1.ServerJobStep_builder{
				Number:   proto.Uint32(1),
				Kind:     proto.String("SQL"),
				Command:  proto.String(command),
				Database: proto.String(database),
			}.Build()},
			LastRun: last,
		}.Build()
		if active && scheduled {
			if seconds, ok := everySeconds(schedule); ok {
				if next := run.startWall; next != nil && next.Add(seconds).After(wall) {
					job.SetNextRunTime(engine.ServerTime(next.Add(seconds), c.clock(), run.start.Add(seconds)))
				}
			} else if next, ok := engine.NextCron(schedule, wall, setTo(c.bothDays, "on")); ok {
				job.SetNextRunTime(engine.ServerTime(next, c.clock(), time.Time{}))
			}
		}
		if !c.mayAlter {
			job.SetRefusal("pg_cron lets only a superuser enable or disable a job, or a login granted its function: GRANT EXECUTE ON FUNCTION cron.alter_job TO " + pgx.Identifier{c.user}.Sanitize() + ";")
		}
		out.Jobs = append(out.Jobs, job)
	}
	if err := rows.Err(); err != nil {
		return engine.Jobs{}, fmt.Errorf("failed to read pg_cron's jobs: %w", err)
	}
	return out, nil
}

// everySeconds reads pg_cron's other schedule, 30 seconds.
func everySeconds(schedule string) (time.Duration, bool) {
	count, unit, _ := strings.Cut(strings.ToLower(strings.TrimSpace(schedule)), " ")
	n, err := strconv.Atoi(count)
	unit = strings.TrimSpace(unit)
	return time.Duration(n) * time.Second, err == nil && n > 0 && (unit == "seconds" || unit == "second")
}

// cronRun is cronRunColumns, all nil for a job that never ran.
type cronRun struct {
	id              *int64
	status, message string
	start           *time.Time
	startWall, end  *time.Time
}

func (r *cronRun) dest() []any {
	return []any{&r.id, &r.status, &r.message, &r.start, &r.startWall, &r.end}
}

func (r *cronRun) proto(zone string) *dbselectv1.ServerJobRun {
	if r.id == nil {
		return nil
	}
	run := dbselectv1.ServerJobRun_builder{
		Id:      proto.String(strconv.FormatInt(*r.id, 10)),
		Message: proto.String(strings.TrimSpace(r.message)),
	}.Build()
	if r.start != nil && r.startWall != nil {
		run.SetStartTime(engine.ServerTime(*r.startWall, zone, *r.start))
		if r.end != nil {
			run.SetRunDuration(durationpb.New(r.end.Sub(*r.start)))
		}
	}
	switch r.status {
	case "succeeded":
		run.SetOutcome(dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED)
	case "failed":
		run.SetOutcome(dbselectv1.JobOutcome_JOB_OUTCOME_FAILED)
	case "starting", "connecting", "sending", "running":
		run.SetOutcome(dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING)
	}
	return run
}

// JobRuns reads what pg_cron logged of a job, which it keeps until someone deletes it.
func (d *PostgreSQL) JobRuns(ctx context.Context, job *dbselectv1.ServerJobKey, limit int) (engine.JobRuns, error) {
	id, err := strconv.ParseInt(job.GetId(), 10, 64)
	if err != nil {
		return engine.JobRuns{}, engine.ErrJobNotFound
	}
	c, err := d.cron(ctx)
	if err != nil {
		return engine.JobRuns{}, err
	}
	rows, err := d.pool.Query(ctx, cronRunsSQL, c.clock(), id, limit+1)
	if err != nil {
		return engine.JobRuns{}, fmt.Errorf("failed to read a job's runs: %w", err)
	}
	defer rows.Close()
	var runs []*dbselectv1.ServerJobRun
	for rows.Next() {
		var run cronRun
		if err := rows.Scan(run.dest()...); err != nil {
			return engine.JobRuns{}, fmt.Errorf("failed to scan a job's run: %w", err)
		}
		runs = append(runs, run.proto(c.clock()))
	}
	if err := rows.Err(); err != nil {
		return engine.JobRuns{}, fmt.Errorf("failed to read a job's runs: %w", err)
	}
	out := engine.Newest(runs, limit)
	if setTo(c.logs, "off") {
		out.Note = "The setting cron.log_run is off, so pg_cron logs no run."
	}
	return out, nil
}

func (d *PostgreSQL) SetJobEnabled(ctx context.Context, job *dbselectv1.ServerJobKey, enabled bool) (string, error) {
	id, err := strconv.ParseInt(job.GetId(), 10, 64)
	if err != nil {
		return "", engine.ErrJobNotFound
	}
	rows, err := d.pool.Query(ctx, "SELECT cron.alter_job(job_id => $1, active => $2)", id, enabled)
	rows.Close()
	return "", errOr(err, rows.Err())
}
