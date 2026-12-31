package postgres

import (
	"context"
	neturl "net/url"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// cronTablesSQL is what pg_cron 1.6 makes, but for the worker that runs the jobs: the postgres image lacks the
// extension, so these tests read tables of its shape, with its policies and grants, and rows as it writes them.
const cronTablesSQL = `
CREATE SCHEMA cron;
CREATE SEQUENCE cron.jobid_seq;
CREATE SEQUENCE cron.runid_seq;
CREATE TABLE cron.job (
	jobid bigint PRIMARY KEY DEFAULT nextval('cron.jobid_seq'), schedule text NOT NULL, command text NOT NULL,
	nodename text NOT NULL DEFAULT 'localhost', nodeport int NOT NULL DEFAULT 5432, database text NOT NULL DEFAULT current_database(),
	username text NOT NULL DEFAULT current_user, active boolean NOT NULL DEFAULT true, jobname text, UNIQUE (jobname, username)
);
CREATE TABLE cron.job_run_details (
	jobid bigint, runid bigint PRIMARY KEY DEFAULT nextval('cron.runid_seq'), job_pid integer, database text, username text,
	command text, status text, return_message text, start_time timestamptz, end_time timestamptz
);
GRANT SELECT ON cron.job, cron.job_run_details TO public;
ALTER TABLE cron.job ENABLE ROW LEVEL SECURITY;
ALTER TABLE cron.job_run_details ENABLE ROW LEVEL SECURITY;
CREATE POLICY cron_job_policy ON cron.job USING (username = current_user);
CREATE POLICY cron_job_run_details_policy ON cron.job_run_details USING (username = current_user);
CREATE FUNCTION cron.alter_job(job_id bigint, schedule text DEFAULT NULL, command text DEFAULT NULL, database text DEFAULT NULL, username text DEFAULT NULL, active boolean DEFAULT NULL)
RETURNS void LANGUAGE plpgsql SECURITY DEFINER AS $$
BEGIN
	UPDATE cron.job j SET active = COALESCE(alter_job.active, j.active), schedule = COALESCE(alter_job.schedule, j.schedule), command = COALESCE(alter_job.command, j.command)
	WHERE j.jobid = job_id AND (j.username = session_user OR (SELECT rolsuper FROM pg_roles WHERE rolname = session_user));
	IF NOT FOUND THEN RAISE EXCEPTION 'Job % does not exist or you don''t own it', job_id; END IF;
END $$;
REVOKE ALL ON FUNCTION cron.alter_job(bigint, text, text, text, text, boolean) FROM public;
INSERT INTO cron.job (jobname, schedule, command, username, active) VALUES
	('failing', '0 3 * * *', 'VACUUM nowhere', 'dbselect_jobs_owner', true),
	('running', '30 seconds', 'SELECT pg_sleep(60)', 'dbselect', true),
	('off', '*/5 * * * *', 'SELECT 1', 'dbselect', false),
	(NULL, '0 0 $ * *', 'SELECT 2', 'dbselect', true);
INSERT INTO cron.job_run_details (jobid, job_pid, database, username, command, status, return_message, start_time, end_time)
SELECT 1, 100 + n, 'dbselect', 'dbselect_jobs_owner', 'VACUUM nowhere', CASE WHEN n = 3 THEN 'failed' ELSE 'succeeded' END,
       CASE WHEN n = 3 THEN E'ERROR:  relation "nowhere" does not exist\n' ELSE 'VACUUM' END,
       timestamptz '2026-01-01 03:00:00+05:30' + n * interval '1 day', timestamptz '2026-01-01 03:00:01.5+05:30' + n * interval '1 day'
FROM generate_series(1, 3) n;
INSERT INTO cron.job_run_details (jobid, job_pid, database, username, command, status, start_time) VALUES
	(2, 200, 'dbselect', 'dbselect', 'SELECT pg_sleep(60)', 'running', now());
`

const cronDatabase = "dbselect_jobs"

func TestJobs(t *testing.T) { eachServer(t, testJobs) }

func testJobs(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("databases and roles are the cluster's, and the server's own run makes them")
	}
	admin := testDB(t, url)
	at := func(database, user string) *PostgreSQL {
		t.Helper()
		u, err := neturl.Parse(url)
		if err != nil {
			t.Fatal(err)
		}
		if u.Path = "/" + database; user != "" {
			u.User = neturl.UserPassword(user, "dbselect")
		}
		return enginetest.OpenURL(t, Driver{}, u.String()).(*PostgreSQL)
	}
	missing, err := at("dbselect", "").Jobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s := missing.Scheduler; s.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_MISSING || s.GetRemedy() != "CREATE EXTENSION pg_cron;" || !strings.Contains(s.GetRemedyNote(), "shared_preload_libraries") {
		t.Errorf("a server without pg_cron is told %v", s)
	}

	drop := []string{"DROP DATABASE IF EXISTS " + cronDatabase + " WITH (FORCE)", "DROP ROLE IF EXISTS dbselect_jobs_owner, dbselect_jobs_blind"}
	each := func(all ...string) {
		t.Helper()
		for _, sql := range all {
			if _, err := admin.pool.Exec(context.WithoutCancel(t.Context()), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	each(drop...)
	t.Cleanup(func() { each(drop...) })
	each("CREATE DATABASE "+cronDatabase,
		"CREATE ROLE dbselect_jobs_owner LOGIN PASSWORD 'dbselect'", "CREATE ROLE dbselect_jobs_blind LOGIN PASSWORD 'dbselect'",
		"ALTER DATABASE "+cronDatabase+" SET cron.database_name = '"+cronDatabase+"'",
		"ALTER DATABASE "+cronDatabase+" SET cron.timezone = 'Asia/Kolkata'")

	loaded, err := at(cronDatabase, "").Jobs(t.Context())
	if err != nil || loaded.Scheduler.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_MISSING || loaded.Scheduler.GetRemedy() == "" || loaded.Scheduler.GetRemedyNote() != "" {
		t.Errorf("a server that loaded pg_cron is told %v, %v", loaded.Scheduler, err)
	}
	db := at(cronDatabase, "")
	if _, err := db.pool.Exec(t.Context(), cronTablesSQL+"GRANT USAGE ON SCHEMA cron TO dbselect_jobs_owner;"); err != nil {
		t.Fatal(err)
	}
	jobs, err := db.Jobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s := jobs.Scheduler; s.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING || s.GetHidden() != "" || jobs.ReadTime.GetZone() != "Asia/Kolkata" || len(jobs.Jobs) != 4 {
		t.Fatalf("scheduler = %v, %d jobs read at %v", s, len(jobs.Jobs), jobs.ReadTime)
	}
	failing := enginetest.Job(jobs, "", "failing")
	last := failing.GetLastRun()
	if last.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED || last.GetMessage() != `ERROR:  relation "nowhere" does not exist` || last.GetStartTime().GetClock() != "2026-01-04T03:00:00" ||
		last.GetRunDuration().AsDuration() != 1500*time.Millisecond || !strings.HasSuffix(failing.GetNextRunTime().GetClock(), "T03:00:00") || failing.GetNextRunTime().GetZone() != "Asia/Kolkata" || failing.GetOwner() != "dbselect_jobs_owner" {
		t.Errorf("a job that failed = %v", failing)
	}
	if running := enginetest.Job(jobs, "", "running"); !running.GetRunning() || running.GetLastRun().GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING || running.GetNextRunTime().GetInstant() == nil {
		t.Errorf("a job running = %v", running)
	}
	if off := enginetest.Job(jobs, "", "off"); off.GetEnabled() || off.GetNextRunTime() != nil || off.GetLastRun() != nil {
		t.Errorf("a disabled job that never ran = %v", off)
	}
	if unnamed := enginetest.Job(jobs, "", "Job 4"); unnamed.GetKey().GetId() != "4" || unnamed.GetNextRunTime() == nil {
		t.Errorf("a job without a name = %v", unnamed)
	}
	runs, err := db.JobRuns(t.Context(), failing.GetKey(), 2)
	if err != nil || len(runs.Runs) != 2 || !runs.More || runs.Runs[1].GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED || runs.Note != "" {
		t.Errorf("runs = %v, %v", runs, err)
	}

	for _, enabled := range []bool{false, true} {
		if _, err := db.SetJobEnabled(t.Context(), failing.GetKey(), enabled); err != nil {
			t.Fatal(err)
		}
		after, err := db.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if job := enginetest.Job(after, "", "failing"); job.GetEnabled() != enabled || job.GetOwner() != failing.GetOwner() || job.GetSteps()[0].GetCommand() != "VACUUM nowhere" {
			t.Errorf("enabled %v left %v", enabled, job)
		}
	}
	gone := dbselectv1.ServerJobKey_builder{Id: new("99")}.Build()
	if _, err := db.SetJobEnabled(t.Context(), gone, true); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a job that is not there: %v", err)
	}

	t.Run("logins", func(t *testing.T) {
		owner := at(cronDatabase, "dbselect_jobs_owner")
		own, err := owner.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		job := enginetest.Job(own, "", "failing")
		if len(own.Jobs) != 1 || own.Scheduler.GetHidden() == "" || job.GetRefusal() == "" || job.GetLastRun().GetMessage() == "" {
			t.Errorf("a job's owner sees %v, told %v", own.Jobs, own.Scheduler)
		}
		if own.Scheduler.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_UNSPECIFIED || own.Scheduler.GetReason() == "" || job.GetNextRunTime() != nil {
			t.Errorf("a login that may not read pg_cron's settings is told %v, and runs next at %v", own.Scheduler, job.GetNextRunTime())
		}
		enginetest.JobRefused(t, owner, job.GetKey())
		blind := at(cronDatabase, "dbselect_jobs_blind")
		none, err := blind.Jobs(t.Context())
		if err != nil || len(none.Jobs) != 0 || none.Scheduler.GetHidden() == "" || !strings.HasPrefix(none.Scheduler.GetGrant(), "GRANT USAGE ON SCHEMA cron") {
			t.Errorf("a login that may not read the schema sees %v, told %v, %v", none.Jobs, none.Scheduler, err)
		}
		enginetest.JobRefused(t, blind, job.GetKey())
	})

	t.Run("stopped", func(t *testing.T) {
		tests := map[string]struct {
			set      string
			reason   string
			database string
		}{
			"launches none":       {set: "cron.launch_active_jobs = 'off'", reason: "cron.launch_active_jobs"},
			"runs another's jobs": {set: "cron.database_name = 'postgres'", reason: "of the database postgres", database: "postgres"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				each("ALTER DATABASE " + cronDatabase + " SET " + tt.set)
				defer each("ALTER DATABASE "+cronDatabase+" RESET cron.launch_active_jobs", "ALTER DATABASE "+cronDatabase+" SET cron.database_name = '"+cronDatabase+"'")
				jobs, err := at(cronDatabase, "").Jobs(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				s := jobs.Scheduler
				if s.GetState() != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED || !strings.Contains(s.GetReason(), tt.reason) || s.GetDatabase() != tt.database || len(jobs.Jobs) != 4 {
					t.Errorf("scheduler = %v over %d jobs", s, len(jobs.Jobs))
				}
				if next := enginetest.Job(jobs, "", "failing").GetNextRunTime(); next != nil {
					t.Errorf("a job runs next at %v while no job starts", next)
				}
			})
		}
	})
}

var _ engine.JobKeeper = (*PostgreSQL)(nil)
