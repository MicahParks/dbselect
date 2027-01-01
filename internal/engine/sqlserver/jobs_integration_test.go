package sqlserver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// jobSchedules is a schedule of each kind the Agent has, as msdb takes it, by the words it is shown in.
var jobSchedules = map[string]string{
	"Once, on 2099-03-04 at 05:06:07":                                             "@freq_type = 1, @active_start_date = 20990304, @active_start_time = 50607",
	"Every day at 02:00:00":                                                       "@freq_type = 4, @freq_interval = 1, @active_start_time = 20000",
	"Every 3 days, every 10 seconds from 00:00:00 to 23:59:59":                    "@freq_type = 4, @freq_interval = 3, @freq_subday_type = 2, @freq_subday_interval = 10",
	"Every 2 weeks on Sunday, Monday, every 15 minutes from 08:00:00 to 18:00:00": "@freq_type = 8, @freq_interval = 3, @freq_recurrence_factor = 2, @freq_subday_type = 4, @freq_subday_interval = 15, @active_start_time = 80000, @active_end_time = 180000",
	"Every month on day 31, every 2 hours from 00:00:00 to 23:59:59":              "@freq_type = 16, @freq_interval = 31, @freq_recurrence_factor = 1, @freq_subday_type = 8, @freq_subday_interval = 2",
	"Every 2 months on the last Friday at 01:00:00, until 2098-01-02":             "@freq_type = 32, @freq_interval = 6, @freq_relative_interval = 16, @freq_recurrence_factor = 2, @active_start_time = 10000, @active_end_date = 20980102",
	"Every month on the first weekday at 00:00:00":                                "@freq_type = 32, @freq_interval = 9, @freq_relative_interval = 1, @freq_recurrence_factor = 1",
	"When SQL Server Agent starts":                                                "@freq_type = 64",
	"When the server is idle":                                                     "@freq_type = 128",
}

func makeJob(name, owner string, enabled bool, commands ...string) string {
	s := "DECLARE @id UNIQUEIDENTIFIER;\nEXEC msdb.dbo.sp_add_job @job_name = " + engine.Literal(name) + ", @owner_login_name = " + engine.Literal(owner) +
		", @description = 'made by a test', @enabled = " + map[bool]string{true: "1", false: "0"}[enabled] + ", @job_id = @id OUTPUT;\n"
	for i, command := range commands {
		next := map[bool]string{true: "1", false: "3"}[i == len(commands)-1]
		s += "EXEC msdb.dbo.sp_add_jobstep @job_id = @id, @step_name = 'step " + string(rune('a'+i)) + "', @on_success_action = " + next + ", @database_name = 'dbselect', @command = " + engine.Literal(command) + ";\n"
	}
	return s + "EXEC msdb.dbo.sp_add_jobserver @job_id = @id;"
}

const jobPrefix = "dbselect_jobs_"

var dropJobs = []string{
	`DECLARE @name SYSNAME;
DECLARE made CURSOR LOCAL STATIC FOR SELECT name FROM msdb.dbo.sysjobs WHERE name LIKE 'dbselect[_]jobs[_]%';
OPEN made;
FETCH NEXT FROM made INTO @name;
WHILE @@FETCH_STATUS = 0
BEGIN
    EXEC msdb.dbo.sp_delete_job @job_name = @name;
    FETCH NEXT FROM made INTO @name;
END`,
	"EXEC msdb.sys.sp_executesql N'DROP USER IF EXISTS dbselect_jobs_user; DROP USER IF EXISTS dbselect_jobs_reader; DROP USER IF EXISTS dbselect_jobs_operator'",
	"DROP LOGIN dbselect_jobs_user", "DROP LOGIN dbselect_jobs_reader", "DROP LOGIN dbselect_jobs_operator",
}

// batches runs each batch whole, which a console would split at its semicolons, and returns their errors.
func batches(t *testing.T, db *DB, all ...string) error {
	var errs []error
	for _, batch := range all {
		if _, err := db.db.ExecContext(context.WithoutCancel(t.Context()), batch); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", batch, err))
		}
	}
	return errors.Join(errs...)
}

func runBatches(t *testing.T, db *DB, all ...string) {
	t.Helper()
	if err := batches(t, db, all...); err != nil {
		t.Fatal(err)
	}
}

func TestJobs(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, _, url string) {
		admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "sa", "Dbselect-sa-1")).(*DB)
		_ = batches(t, admin, dropJobs...)
		t.Cleanup(func() { _ = batches(t, admin, dropJobs...) })
		for login, role := range map[string]string{"user": "SQLAgentUserRole", "reader": "SQLAgentReaderRole", "operator": "SQLAgentOperatorRole"} {
			name := jobPrefix + login
			runBatches(t, admin,
				"CREATE LOGIN "+name+" WITH PASSWORD = 'Dbselect-1', CHECK_POLICY = OFF, DEFAULT_DATABASE = msdb",
				"EXEC msdb.sys.sp_executesql N'CREATE USER "+name+" FOR LOGIN "+name+"; ALTER ROLE "+role+" ADD MEMBER "+name+"'")
		}
		runBatches(t, admin,
			makeJob(jobPrefix+"failing", "sa", true, "SELECT 1", "SELECT 1/0"),
			makeJob(jobPrefix+"slow", "sa", true, "WAITFOR DELAY '00:00:08'"),
			makeJob(jobPrefix+"disabled", "sa", false, "SELECT 1"),
			makeJob(jobPrefix+"owned", jobPrefix+"user", true, "SELECT 1"))
		for text, schedule := range jobSchedules {
			runBatches(t, admin, "EXEC msdb.dbo.sp_add_jobschedule @job_name = '"+jobPrefix+"disabled', @name = "+engine.Literal(text)+", "+schedule)
		}

		jobs, err := admin.Jobs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		runs := jobs.Scheduler.GetState() == dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_RUNNING
		t.Logf("SQL Server Agent runs: %v; the server's clock reads %s, %s", runs, jobs.ReadTime.GetClock(), jobs.ReadTime.GetZone())
		if state := jobs.Scheduler.GetState(); !runs && (state != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_STOPPED || jobs.Scheduler.GetReason() == "") {
			t.Errorf("the Agent's state is %s: %q", state, jobs.Scheduler.GetReason())
		}
		if jobs.Scheduler.GetHidden() != "" {
			t.Errorf("a sysadmin is told jobs are hidden: %q", jobs.Scheduler.GetHidden())
		}

		disabled := enginetest.Job(jobs, "", jobPrefix+"disabled")
		if disabled.GetEnabled() || disabled.GetLastRun() != nil || disabled.GetNextRunTime() != nil || disabled.GetOwner() != "sa" || disabled.GetDescription() != "made by a test" || disabled.GetCreateTime().GetClock() == "" {
			t.Errorf("a disabled job that never ran = %v", disabled)
		}
		var texts []string
		for _, s := range disabled.GetSchedules() {
			texts = append(texts, s.GetText())
			if s.GetText() != s.GetName() {
				t.Errorf("schedule %q reads %q", s.GetName(), s.GetText())
			}
		}
		if len(texts) != len(jobSchedules) {
			t.Errorf("%d schedules, want %v", len(texts), slices.Sorted(maps.Keys(jobSchedules)))
		}
		failing := enginetest.Job(jobs, "", jobPrefix+"failing")
		if steps := failing.GetSteps(); len(steps) != 2 || steps[1].GetCommand() != "SELECT 1/0" || steps[1].GetKind() != "T-SQL" || steps[1].GetDatabase() != "dbselect" || steps[1].GetName() != "step b" {
			t.Errorf("steps = %v", steps)
		}

		t.Run("enable and disable", func(t *testing.T) {
			for _, enabled := range []bool{false, true} {
				said, err := admin.SetJobEnabled(t.Context(), failing.GetKey(), enabled)
				if err != nil {
					t.Fatal(err)
				}
				if !runs && !strings.Contains(said, "not currently running") {
					t.Errorf("the server said %q", said)
				}
				jobs, err := admin.Jobs(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				now := enginetest.Job(jobs, "", jobPrefix+"failing")
				if now.GetEnabled() != enabled || now.GetOwner() != failing.GetOwner() || now.GetDescription() != failing.GetDescription() || len(now.GetSteps()) != 2 {
					t.Errorf("enabled %v left %v", enabled, now)
				}
			}
		})
		t.Run("run now", func(t *testing.T) {
			if !runs {
				_, err := admin.RunJob(t.Context(), failing.GetKey())
				if refused := admin.Describe(err); refused.GetCode() != "22022" {
					t.Errorf("a stopped Agent's refusal = %v", err)
				}
				return
			}
			testRuns(t, admin, failing.GetKey(), enginetest.Job(jobs, "", jobPrefix+"slow").GetKey())
		})
		t.Run("a failed run's history", func(t *testing.T) {
			if runs {
				t.Skip("the Agent wrote its own, above")
			}
			runBatches(t, admin, agentHistory)
			job := enginetest.JobWhen(t, admin, "", jobPrefix+"failing", time.Second, func(j *dbselectv1.ServerJob) bool { return j.GetLastRun() != nil })
			if last := job.GetLastRun(); last.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED || last.GetStartTime().GetClock() != "2026-01-02T23:59:58" || !strings.HasPrefix(last.GetMessage(), "Divide by zero") {
				t.Errorf("last run = %v", last)
			}
			checkHistory(t, admin, job.GetKey())
		})
		t.Run("logins", func(t *testing.T) { testJobLogins(t, url, runs) })
	})
}

// agentHistory is two runs of the failing job as the Agent writes them, for a server whose Agent is stopped: one that
// succeeded and one that failed at its second step, past midnight.
const agentHistory = `
DECLARE @id UNIQUEIDENTIFIER = (SELECT job_id FROM msdb.dbo.sysjobs WHERE name = 'dbselect_jobs_failing');
INSERT INTO msdb.dbo.sysjobhistory (job_id, step_id, step_name, sql_message_id, sql_severity, message, run_status, run_date, run_time, run_duration,
                                    operator_id_emailed, operator_id_netsent, operator_id_paged, retries_attempted, server)
VALUES (@id, 1, 'step a', 0, 0, 'The step succeeded.', 1, 20260101, 20000, 5, 0, 0, 0, 0, @@SERVERNAME),
       (@id, 2, 'step b', 0, 0, 'The step succeeded.', 1, 20260101, 20005, 1, 0, 0, 0, 0, @@SERVERNAME),
       (@id, 0, '(Job outcome)', 0, 0, 'The job succeeded.', 1, 20260101, 20000, 1000006, 0, 0, 0, 0, @@SERVERNAME),
       (@id, 1, 'step a', 0, 0, 'The step succeeded.', 1, 20260102, 235958, 5, 0, 0, 0, 0, @@SERVERNAME),
       (@id, 2, 'step b', 8134, 16, 'Executed as user: NT SERVICE\SQLSERVERAGENT. Divide by zero error encountered. [SQLSTATE 22012] (Error 8134).  The step failed.', 0, 20260103, 3, 1, 0, 0, 0, 0, @@SERVERNAME),
       (@id, 0, '(Job outcome)', 0, 0, 'The job failed.  The last step to run was step 2 (step b).', 0, 20260102, 235958, 6, 0, 0, 0, 0, @@SERVERNAME);
UPDATE msdb.dbo.sysjobservers SET last_run_outcome = 0, last_run_date = 20260102, last_run_time = 235958, last_run_duration = 6 WHERE job_id = @id;`

func checkHistory(t *testing.T, admin *DB, key *dbselectv1.ServerJobKey) {
	t.Helper()
	got, err := admin.JobRuns(t.Context(), key, 50)
	if err != nil || got.More || len(got.Runs) != 2 {
		t.Fatalf("history = %v, %v", got, err)
	}
	failed, succeeded := got.Runs[0], got.Runs[1]
	if len(failed.GetSteps()) != 2 || failed.GetSteps()[1].GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_FAILED || failed.GetSteps()[0].GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED ||
		failed.GetRunDuration().AsDuration() != 6*time.Second || !strings.HasSuffix(failed.GetMessage(), "(step b).") {
		t.Errorf("the failed run = %v", failed)
	}
	if succeeded.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED || succeeded.GetRunDuration().AsDuration() != 100*time.Hour+6*time.Second || succeeded.GetMessage() != "The job succeeded." {
		t.Errorf("the run that succeeded = %v", succeeded)
	}
	one, err := admin.JobRuns(t.Context(), key, 1)
	if err != nil || !one.More || len(one.Runs) != 1 || one.Runs[0].GetId() != failed.GetId() {
		t.Errorf("the newest run alone = %v, %v", one, err)
	}
}

// testRuns runs both jobs on a server whose Agent runs.
func testRuns(t *testing.T, admin *DB, failing, slow *dbselectv1.ServerJobKey) {
	said, err := admin.RunJob(t.Context(), failing)
	if err != nil || !strings.Contains(said, "started successfully") {
		t.Fatalf("the server said %q: %v", said, err)
	}
	job := enginetest.JobWhen(t, admin, "", failing.GetName(), 30*time.Second, func(j *dbselectv1.ServerJob) bool {
		return j.GetLastRun().GetOutcome() == dbselectv1.JobOutcome_JOB_OUTCOME_FAILED && j.GetLastRun().GetId() != ""
	})
	if !strings.HasPrefix(job.GetLastRun().GetMessage(), "Divide by zero") {
		t.Errorf("the error = %q", job.GetLastRun().GetMessage())
	}
	history, err := admin.JobRuns(t.Context(), failing, 50)
	if err != nil || len(history.Runs) != 1 || len(history.Runs[0].GetSteps()) != 2 {
		t.Errorf("history = %v, %v", history, err)
	}
	if _, err := admin.RunJob(t.Context(), slow); err != nil {
		t.Fatal(err)
	}
	running := enginetest.JobWhen(t, admin, "", slow.GetName(), 10*time.Second, func(j *dbselectv1.ServerJob) bool { return j.GetRunning() })
	if run := running.GetLastRun(); run.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_RUNNING || run.GetStartTime().GetClock() == "" {
		t.Errorf("a running job's run = %v", run)
	}
	_, err = admin.RunJob(t.Context(), slow)
	if admin.Describe(err).GetCode() != "22022" {
		t.Errorf("a second start of a running job = %v", err)
	}
	ended := enginetest.JobWhen(t, admin, "", slow.GetName(), 30*time.Second, func(j *dbselectv1.ServerJob) bool { return !j.GetRunning() && j.GetLastRun() != nil })
	if run := ended.GetLastRun(); run.GetOutcome() != dbselectv1.JobOutcome_JOB_OUTCOME_SUCCEEDED || run.GetRunDuration().AsDuration() < 7*time.Second {
		t.Errorf("the run that ended = %v", run)
	}
}

func testJobLogins(t *testing.T, url string, runs bool) {
	tests := map[string]struct {
		login string
		// sees are the test's jobs the login lists, refused those it is told it may not change.
		sees, refused int
		wantHidden    string
		// changes is a job the login may run, enable, and disable.
		changes string
	}{
		"no role":              {login: "dbselect_plain", wantHidden: "may see no job"},
		"SQLAgentUserRole":     {login: jobPrefix + "user", sees: 1, wantHidden: "only the jobs it owns", changes: "owned"},
		"SQLAgentReaderRole":   {login: jobPrefix + "reader", sees: 4, refused: 4},
		"SQLAgentOperatorRole": {login: jobPrefix + "operator", sees: 4, changes: "failing"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// The Agent's logins are msdb's, and no user of the test database.
			db := openAs(t, strings.Replace(url, "database=dbselect", "database=master", 1), tt.login)
			jobs, err := db.Jobs(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if hidden := jobs.Scheduler.GetHidden(); (tt.wantHidden == "") != (hidden == "") || !strings.Contains(hidden, tt.wantHidden) {
				t.Errorf("hidden = %q, want %q", hidden, tt.wantHidden)
			}
			if (jobs.Scheduler.GetGrant() == "") != (tt.wantHidden == "") {
				t.Errorf("grant = %q", jobs.Scheduler.GetGrant())
			}
			if state := jobs.Scheduler.GetState(); state != dbselectv1.JobSchedulerState_JOB_SCHEDULER_STATE_UNSPECIFIED || jobs.Scheduler.GetReason() == "" {
				t.Errorf("a login that may not see the Agent is told %s: %q", state, jobs.Scheduler.GetReason())
			}
			var seen, refused int
			for _, job := range jobs.Jobs {
				if !strings.HasPrefix(job.GetKey().GetName(), jobPrefix) {
					continue
				}
				seen++
				if job.GetRefusal() == "" {
					continue
				}
				refused++
				enginetest.JobRefused(t, db, job.GetKey())
			}
			if seen != tt.sees || refused != tt.refused {
				t.Errorf("sees %d jobs and may not change %d, want %d and %d", seen, refused, tt.sees, tt.refused)
			}
			if tt.changes != "" {
				key := enginetest.Job(jobs, "", jobPrefix+tt.changes).GetKey()
				for _, enabled := range []bool{false, true} {
					if _, err := db.SetJobEnabled(t.Context(), key, enabled); err != nil {
						t.Errorf("enabled %v: %v", enabled, err)
					}
				}
				if _, err := db.RunJob(t.Context(), key); runs != (err == nil) {
					t.Errorf("run: %v", err)
				}
			}
		})
	}
}
